//go:build unix || windows

package main

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

const journalSchema = "ai-policy-helper-journal/v1"

type journal struct {
	Schema       string        `json:"schema"`
	Txn          string        `json:"txn"`
	Op           string        `json:"op"`
	FileID       string        `json:"file_id"`
	Temp         string        `json:"temp"`
	Before       journalBefore `json:"before"`
	RAfter       *fileRecord   `json:"r_after"`
	Job          *journalJob   `json:"job"`
	BackupsNext  int           `json:"backups_next"`
	TempIdentity string        `json:"temp_identity,omitempty"`
	LostEdit     bool          `json:"lost_edit,omitempty"`
}

type journalJob struct {
	JobID       string `json:"job_id"`
	TupleDigest string `json:"tuple_digest"`
}

type journalBefore struct {
	Identity string `json:"identity"`
	Version  string `json:"version"`
}

var (
	txnPattern     = regexp.MustCompile(`^[0-9a-f]{16}$`)
	versionPattern = regexp.MustCompile(`^ver:[0-9a-f]{32}$`)
)

func (j *journal) decode(data []byte, goos string) bool {
	if aipolicy.DecodeStrict(data, j) != nil || j.Schema != journalSchema || !txnPattern.MatchString(j.Txn) ||
		!writable(j.FileID) || j.BackupsNext < 0 || j.BackupsNext >= backupSlots {
		return false
	}
	if rec := j.RAfter; rec != nil && (rec.FileID != j.FileID || !rec.valid(true)) {
		return false
	}
	if job := j.Job; job != nil && (!aipolicy.ValidRestoreID(job.JobID) || !digestPattern.MatchString(job.TupleDigest) ||
		j.Op == "delete" || !j.LostEdit && (j.RAfter == nil || j.RAfter.Authority == "none")) {
		return false
	}
	// A takeover can encounter a lost edit without any previous record.
	if j.LostEdit && (j.RAfter == nil && j.Job == nil || j.RAfter != nil && j.RAfter.Identity == "") {
		return false
	}
	switch j.Op {
	case "create", "replace":
		target, _ := aipolicy.TargetByID(aipolicy.FileID(j.FileID))
		path, _ := target.Path(goos)
		suffix, ok := strings.CutPrefix(j.Temp, "."+path[len(path)-1]+".clawctl-")
		if !ok || !txnPattern.MatchString(suffix) {
			return false
		}
	case "delete":
		// Even an explicitly empty temp_identity is invalid for delete.
		var fields map[string]json.RawMessage
		if j.Temp != "" || aipolicy.DecodeStrict(data, &fields) != nil || fields["temp_identity"] != nil {
			return false
		}
	default:
		return false
	}
	if j.Op == "create" {
		return j.Before == (journalBefore{Version: aipolicy.VersionAbsent})
	}
	return j.Before.Identity != "" && versionPattern.MatchString(j.Before.Version)
}

func (r *runner) saveJournal(j *journal) error {
	data, err := json.Marshal(j)
	if err != nil || len(data) > safefile.MaxBytes || r.dir.WriteDurable(aipolicy.HelperJournalName, data, 0o600) != nil {
		return errWrite
	}
	return nil
}

func (r *runner) removeJournal() error {
	if r.dir.RemoveDurable(aipolicy.HelperJournalName) != nil {
		return errWrite
	}
	return nil
}

// The journal supplies the absolute next slot. Replaying it, including
// after a crash between recording and unlinking, cannot advance it twice.
func (r *runner) recordJournal(j *journal, point, outcome, version string) error {
	if rec := j.RAfter; rec != nil && !j.LostEdit {
		if rec.Identity == "" {
			rec.Identity = j.TempIdentity
		}
		if rec.Owned == nil {
			rec.Owned = []string{}
		}
	}
	r.state.setRecord(j.FileID, j.RAfter)
	r.state.setNext(j.FileID, j.BackupsNext)
	if j.Job != nil {
		if !aipolicy.RestorePassed(outcome) {
			version = ""
		}
		r.recordJob(j.Job.JobID, outcome, version)
	}
	if err := r.saveState(true); err != nil {
		return err
	}
	return r.event(point)
}

func (r *runner) recoverJournal() error {
	f, _ := r.dir.Inspect(aipolicy.HelperJournalName)
	f.Close()
	if f.State == safefile.Absent {
		return nil
	}
	var j journal
	if f.State != safefile.Regular || !j.decode(f.Data, r.goos) {
		return r.removeJournal()
	}
	outcome, version := "concurrent_change", ""
	target, _ := aipolicy.TargetByID(aipolicy.FileID(j.FileID))
	path, _ := target.Path(r.goos)
	last := len(path) - 1
	d, state := r.fs.OpenDir(path[:last], safefile.Rule{})
	switch state {
	case safefile.Absent:
		if j.Op != "delete" && !j.LostEdit {
			return r.removeJournal()
		}
	case safefile.OK:
		defer d.Close()
		committed, missing := false, false
		if j.Op != "delete" {
			var err error
			committed, missing, err = j.recoverTemp(d, path[last])
			if err != nil {
				return errWrite
			}
		} else if !j.LostEdit {
			leaf, _ := d.Inspect(path[last])
			leaf.Close()
			committed = leaf.State == safefile.Absent
			if !committed {
				return r.removeJournal()
			}
		}
		if d.Sync() != nil {
			return errWrite
		}
		if j.Job != nil && r.state.job(j.Job.JobID) != nil {
			// The same durable write already recorded R and this job.
			return r.removeJournal()
		}
		if j.Job != nil && !j.LostEdit {
			if committed {
				leaf, _ := d.Inspect(path[last])
				defer leaf.Close()
				if leaf.State == safefile.Regular && leaf.Identity == j.TempIdentity {
					outcome, version = "restored", leaf.Version(r.key)
				} else {
					committed, missing = false, true
				}
			}
			if missing {
				r.recordJob(j.Job.JobID, "concurrent_change", "")
				if err := r.saveState(true); err != nil {
					return err
				}
			}
		}
		if !committed && !j.LostEdit {
			return r.removeJournal()
		}
	default:
		r.halted = true
		return nil
	}
	if err := r.recordJournal(&j, "recovery_recorded", outcome, version); err != nil {
		return err
	}
	return r.removeJournal()
}

// recoverTemp reports a committed rename or cleans up the scratch file.
// A lost edit already has a known outcome, independent of the target.
func (j *journal) recoverTemp(d *safefile.Dir, name string) (committed, missing bool, err error) {
	if j.TempIdentity != "" {
		if !j.LostEdit {
			leaf, _ := d.Inspect(name)
			leaf.Close()
			if leaf.State == safefile.Regular && leaf.Identity == j.TempIdentity {
				return true, false, nil
			}
		}
		finished, err := d.FinishLink(j.Temp, name, j.TempIdentity)
		if err != nil || finished {
			return finished, false, err
		}
	}
	removed, err := d.RemoveIf(j.Temp, j.TempIdentity)
	return false, j.TempIdentity != "" && !removed, err
}
