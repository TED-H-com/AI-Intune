//go:build unix || windows

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

const (
	MaxStateBytes = 256 << 10
	stateSchema   = "ai-policy-helper-state/v2"
	backupSlots   = 5
	maxJobs       = 64
)

type helperState struct {
	Schema  string        `json:"schema"`
	Bundle  string        `json:"bundle"`
	Floors  []floor       `json:"floors"`
	Files   []fileRecord  `json:"files"`
	Backups []backupIndex `json:"backups"`
	Jobs    []jobRecord   `json:"jobs"`
}

type jobRecord struct {
	JobID        string `json:"job_id"`
	Outcome      string `json:"outcome"`
	VersionAfter string `json:"version_after"`
	FinishedAt   string `json:"finished_at"`
}

func (j jobRecord) result() aipolicy.RestoreResult {
	return aipolicy.RestoreResult{
		Schema: aipolicy.RestoreResultSchema, JobID: j.JobID, Outcome: j.Outcome, VersionAfter: j.VersionAfter,
	}
}

type floor struct {
	MachineID      string `json:"machine_id"`
	KeyID          string `json:"key_id"`
	IssueRevision  int64  `json:"issue_revision"`
	EnvelopeDigest string `json:"envelope_digest"`
}

type fileRecord struct {
	FileID           string   `json:"file_id"`
	Authority        string   `json:"authority"`
	Identity         string   `json:"identity"`
	Owned            []string `json:"owned"`
	ProjectionDigest string   `json:"projection_digest"`
}

type backupIndex struct {
	FileID string `json:"file_id"`
	Next   int    `json:"next"`
}

var (
	keyPattern    = regexp.MustCompile(`^aip1-[0-9a-f]{16}$`)
	digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

func emptyState() helperState {
	return helperState{stateSchema, "", []floor{}, []fileRecord{}, []backupIndex{}, []jobRecord{}}
}

func writable(id string) bool {
	t, ok := aipolicy.TargetByID(aipolicy.FileID(id))
	return ok && t.Writable()
}

func (rec fileRecord) valid(allowEmptyIdentity bool) bool {
	t, ok := aipolicy.TargetByID(aipolicy.FileID(rec.FileID))
	if !ok || !t.Writable() || !digestPattern.MatchString(rec.ProjectionDigest) {
		return false
	}
	if !aipolicy.Printable(rec.Identity, 128) && (!allowEmptyIdentity || rec.Identity != "") {
		return false
	}
	switch rec.Authority {
	case "created", "taken_over", "none":
	default:
		return false
	}
	universe := aipolicy.ClaudeUniverse()
	for i, key := range rec.Owned {
		if t.Mode != aipolicy.ModeOwnedKeys || !slices.Contains(universe, key) || slices.Contains(rec.Owned[:i], key) {
			return false
		}
	}
	return true
}

func (s *helperState) valid() bool {
	b, err := base64.StdEncoding.Strict().DecodeString(s.Bundle)
	if s.Schema != stateSchema || err != nil || len(b) > aipolicy.MaxBundleBytes || len(s.Floors) > 8 {
		return false
	}
	for i, f := range s.Floors {
		if !aipolicy.ValidMachineID(f.MachineID) || !keyPattern.MatchString(f.KeyID) ||
			f.IssueRevision < 1 || !digestPattern.MatchString(f.EnvelopeDigest) {
			return false
		}
		for _, prev := range s.Floors[:i] {
			if prev.MachineID == f.MachineID && prev.KeyID == f.KeyID {
				return false
			}
		}
	}
	files := make(map[string]bool)
	for _, rec := range s.Files {
		if !rec.valid(false) || files[rec.FileID] {
			return false
		}
		files[rec.FileID] = true
	}
	backups := make(map[string]bool)
	for _, slot := range s.Backups {
		if !writable(slot.FileID) || slot.Next < 0 || slot.Next >= backupSlots || backups[slot.FileID] {
			return false
		}
		backups[slot.FileID] = true
	}
	if len(s.Jobs) > maxJobs {
		return false
	}
	jobs := make(map[string]bool)
	for _, j := range s.Jobs {
		finished, err := time.Parse(time.RFC3339, j.FinishedAt)
		if err != nil || aipolicy.FormatTime(finished) != j.FinishedAt || jobs[j.JobID] ||
			!slices.Contains(aipolicy.RestoreTerminalOutcomes, j.Outcome) || aipolicy.ValidateRestoreResult(j.result()) != nil {
			return false
		}
		jobs[j.JobID] = true
	}
	return true
}

func (s *helperState) job(id string) *jobRecord {
	for i := range s.Jobs {
		if s.Jobs[i].JobID == id {
			return &s.Jobs[i]
		}
	}
	return nil
}

func (r *runner) recordJob(id, outcome, version string) {
	if r.state.job(id) == nil && slices.Contains(aipolicy.RestoreTerminalOutcomes, outcome) {
		r.state.Jobs = append(r.state.Jobs, jobRecord{id, outcome, version, aipolicy.FormatTime(r.now())})
	}
}

func (s *helperState) pruneJobs(now time.Time) {
	cutoff := now.Add(-24 * time.Hour)
	s.Jobs = slices.DeleteFunc(s.Jobs, func(j jobRecord) bool {
		finished, _ := time.Parse(time.RFC3339, j.FinishedAt)
		return finished.Before(cutoff)
	})
	if len(s.Jobs) > maxJobs {
		// Canonical UTC timestamps sort in time order. Keep insertion
		// order for jobs that finished in the same second.
		slices.SortStableFunc(s.Jobs, func(a, b jobRecord) int { return strings.Compare(a.FinishedAt, b.FinishedAt) })
		s.Jobs = s.Jobs[len(s.Jobs)-maxJobs:]
	}
}

func (s *helperState) record(id string) *fileRecord {
	for i := range s.Files {
		if s.Files[i].FileID == id {
			return &s.Files[i]
		}
	}
	return nil
}

func (s *helperState) setRecord(id string, rec *fileRecord) {
	i := slices.IndexFunc(s.Files, func(f fileRecord) bool { return f.FileID == id })
	switch {
	case rec == nil:
		if i >= 0 {
			s.Files = slices.Delete(s.Files, i, i+1)
		}
	case i >= 0:
		s.Files[i] = *rec
	default:
		s.Files = append(s.Files, *rec)
	}
}

func (s *helperState) index(id string) *backupIndex {
	for i := range s.Backups {
		if s.Backups[i].FileID == id {
			return &s.Backups[i]
		}
	}
	return nil
}

func (s *helperState) next(id string) int {
	if slot := s.index(id); slot != nil {
		return slot.Next
	}
	return 0
}

func (s *helperState) setNext(id string, next int) {
	if slot := s.index(id); slot != nil {
		slot.Next = next
	} else {
		s.Backups = append(s.Backups, backupIndex{id, next})
	}
}

func (r *runner) loadState() {
	f, _ := r.dir.InspectLimit(aipolicy.HelperStateName, MaxStateBytes)
	defer f.Close()
	r.state = emptyState()
	if f.State == safefile.Absent {
		r.last, _ = json.Marshal(r.state)
		return
	}
	r.last = f.Data
	var s helperState
	if f.State == safefile.Regular && aipolicy.DecodeStrict(f.Data, &s) == nil && s.valid() {
		if s.Floors == nil {
			s.Floors = []floor{}
		}
		if s.Files == nil {
			s.Files = []fileRecord{}
		}
		if s.Backups == nil {
			s.Backups = []backupIndex{}
		}
		if s.Jobs == nil {
			s.Jobs = []jobRecord{}
		}
		for i := range s.Files {
			if s.Files[i].Owned == nil {
				s.Files[i].Owned = []string{}
			}
		}
		r.state = s
	}
}

// A transaction always records durably. At a pass boundary only outstanding
// changes, such as an adoption or loss of authority, need a write.
func (r *runner) saveState(force bool) error {
	if len(r.state.Jobs) > 0 {
		r.state.pruneJobs(r.now())
	}
	data, err := json.Marshal(r.state)
	if err != nil || len(data) > MaxStateBytes {
		return errWrite
	}
	if !force && bytes.Equal(data, r.last) {
		return nil
	}
	if r.dir.WriteDurable(aipolicy.HelperStateName, data, 0o600) != nil {
		return errWrite
	}
	r.last = data
	return nil
}

func (r *runner) watermark() aipolicy.Watermark {
	for _, f := range r.state.Floors {
		if f.MachineID == r.cfg.MachineID && f.KeyID == r.cfg.KeyID {
			return aipolicy.Watermark{IssueRevision: f.IssueRevision, Digest: f.EnvelopeDigest}
		}
	}
	return aipolicy.Watermark{}
}

func (r *runner) store(v aipolicy.Verified) error {
	old, _ := base64.StdEncoding.DecodeString(r.state.Bundle)
	w := r.watermark()
	if bytes.Equal(v.Raw, old) && w.IssueRevision == v.Envelope.IssueRevision && w.Digest == v.Digest {
		return nil
	}
	r.state.Bundle = base64.StdEncoding.EncodeToString(v.Raw)
	head := floor{r.cfg.MachineID, r.cfg.KeyID, v.Envelope.IssueRevision, v.Digest}
	floors := []floor{head}
	for _, f := range r.state.Floors {
		if f.MachineID != head.MachineID || f.KeyID != head.KeyID {
			floors = append(floors, f)
			if len(floors) == 8 {
				break
			}
		}
	}
	r.state.Floors = floors
	if err := r.saveState(true); err != nil {
		return err
	}
	return r.event("bundle_stored")
}
