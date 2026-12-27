package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

const (
	OperatorCodeIdentityHintInvalid = "IDENTITY_HINT_INVALID"
	OperatorCodeIdentityNoConflict  = "IDENTITY_NO_CONFLICT"
)

type IdentityPreviewHint struct {
	Hint         string     `json:"hint"`
	FirstSeen    *time.Time `json:"first_seen"`
	LastSeen     *time.Time `json:"last_seen"`
	ReportCount  int        `json:"report_count"`
	FromRegistry bool       `json:"from_registry"`
	Active       bool       `json:"active"`
}

type OperatorMachineIdentityPreviewResult struct {
	MachineID                   string                `json:"machine_id"`
	DisplayName                 string                `json:"display_name"`
	PreviewedAt                 time.Time             `json:"previewed_at"`
	KeptHint                    string                `json:"kept_hint"`
	Hints                       []IdentityPreviewHint `json:"hints"`
	ConflictEnds                bool                  `json:"conflict_ends"`
	OtherReportRestoresConflict bool                  `json:"other_report_restores_conflict"`
	UnreachableAfter            bool                  `json:"unreachable_after"`
	PreviewDigest               string                `json:"preview_digest"`
}

type OperatorMachineIdentityRequest struct {
	MachineID          string
	KeptHint           string
	ConfirmDisplayName string
	PreviewDigest      string
	Reason             string
	IdempotencyKey     string
	RequestDigest      string
	Audit              AuditEntry
}

type OperatorMachineIdentityResult struct {
	MachineID   string `json:"machine_id"`
	DisplayName string `json:"display_name"`
	IdentityDecision
	PreviewDigest string `json:"preview_digest"`
	Replayed      bool   `json:"replayed"`
}

func (s *Store) PreviewOperatorMachineIdentity(machineID, keep string) (OperatorMachineIdentityPreviewResult, error) {
	tx, err := s.rdb.Begin()
	if err != nil {
		return OperatorMachineIdentityPreviewResult{}, err
	}
	defer tx.Rollback()
	return previewMachineIdentity(tx, machineID, keep, s.now().UTC())
}

func previewMachineIdentity(tx dbTx, machineID, keep string, now time.Time) (OperatorMachineIdentityPreviewResult, error) {
	var p OperatorMachineIdentityPreviewResult
	var registry string
	var retired bool
	var checkin sql.NullString
	err := tx.QueryRow(`SELECT display_name,COALESCE(machine_id_hint,''),retired_at IS NOT NULL,
 (SELECT MAX(received_at) FROM machine_checkins WHERE machine_id=?1 AND received_at<=?2)
 FROM machine_registry WHERE machine_id=?1`, machineID, fmtTime(now)).Scan(&p.DisplayName, &registry, &retired, &checkin)
	if errors.Is(err, sql.ErrNoRows) {
		return p, operatorError(OperatorCodeMachineNotFound, "Device not found.")
	}
	if err != nil {
		return p, fmt.Errorf("store: identity registration: %w", err)
	}
	if retired {
		return p, operatorError(OperatorCodeMachineRetired, "This device is retired. Restore management first.")
	}
	evidence, err := identityHintsFromAt(tx, machineID, registry, time.Time{})
	if err != nil {
		return p, err
	}
	if !evidence.conflict() {
		return p, operatorError(OperatorCodeIdentityNoConflict, "This device has no identity conflict.")
	}
	// Receipts have second precision. For ties prefer the last written
	// observation if retained. The persistent hints alone decide activity.
	hints := evidence.hints
	if hints[0].LastSeen.Equal(hints[1].LastSeen) {
		var payload string
		err := tx.QueryRow(`SELECT payload FROM observed_state
 WHERE machine_id=? AND kind=? AND subject=? AND received_at=?
 ORDER BY rowid DESC LIMIT 1`, machineID, KindIdentity, KindIdentity, fmtTime(hints[0].LastSeen)).Scan(&payload)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return p, fmt.Errorf("store: latest identity report: %w", err)
		}
		if last, ok := unmarshalInto[model.Identity](payload); ok {
			for i, h := range hints {
				if h.Hint == last.MachineIDHint && h.LastSeen.Equal(hints[0].LastSeen) {
					hints[0], hints[i] = hints[i], hints[0]
					break
				}
			}
		}
	}
	if keep == "" {
		keep = hints[0].Hint
	}
	p.MachineID, p.KeptHint, p.PreviewedAt = machineID, keep, now
	p.ConflictEnds, p.OtherReportRestoresConflict = true, true
	// Without a check-in the device stays Never reported after acceptance.
	if checkin.Valid {
		reporting, err := checkinReportingAt(tx, machineID, parseTimeNull(checkin), now)
		if err != nil {
			return p, err
		}
		p.UnreachableAfter = !reporting
	}
	// Sort the other identities independently of the display order. A kept
	// report can move to the top without invalidating a reviewed choice.
	type otherHint struct {
		Hint        string
		LastSeen    *time.Time
		ReportCount int
	}
	var others []otherHint
	found := false
	for _, h := range hints {
		item := IdentityPreviewHint{Hint: h.Hint, FromRegistry: h.FromRegistry, Active: h.Active, ReportCount: h.Count}
		if h.FromRegistry {
			item.ReportCount--
		}
		if item.ReportCount > 0 {
			item.FirstSeen, item.LastSeen = &h.FirstSeen, &h.LastSeen
		}
		p.Hints = append(p.Hints, item)
		if h.Hint == keep {
			found = true
			continue
		}
		others = append(others, otherHint{h.Hint, item.LastSeen, item.ReportCount})
	}
	if !found {
		return p, invalidIdentityHint()
	}
	sort.Slice(others, func(i, j int) bool { return others[i].Hint < others[j].Hint })
	raw, err := json.Marshal(struct {
		MachineID, DisplayName, Registry, Keep string
		Others                                 []otherHint
	}{machineID, p.DisplayName, registry, keep, others})
	if err != nil {
		return p, err
	}
	p.PreviewDigest = digestOf(string(raw))
	return p, nil
}

func invalidIdentityHint() *OperatorRequestError {
	return operatorError(OperatorCodeIdentityHintInvalid, "Choose a listed identity for this device.")
}

func (s *Store) ApplyOperatorMachineIdentity(req OperatorMachineIdentityRequest) (OperatorMachineIdentityResult, error) {
	var result OperatorMachineIdentityResult
	if strings.TrimSpace(req.KeptHint) == "" {
		return result, invalidIdentityHint()
	}
	reason, err := boundedtext.Reason(req.Reason)
	if err != nil {
		return result, operatorError(OperatorCodeReasonRequired, "Enter a reason of up to 500 characters on one line.")
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 200 {
		return result, operatorError(OperatorCodeIdempotencyKeyRequired, "Provide an Idempotency-Key of up to 200 bytes.")
	}
	if req.RequestDigest == "" {
		return result, operatorError(OperatorCodeRequestDigestRequired, "The request digest is required.")
	}
	if req.PreviewDigest == "" {
		return result, operatorError(OperatorCodePreviewRequired, "Preview the identity change first.")
	}
	tx, err := s.beginWrite(context.Background(), "apply_operator_machine_identity")
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	// A retry returns the original decision, even if another identity has
	// reported since. Refusals and replays have no ledger or audit writes.
	operation := "identity-accept:v1:" + req.MachineID
	var op, digest string
	var receipt sql.NullString
	err = tx.QueryRow(`SELECT operation,request_digest,response_json FROM operator_idempotency WHERE idempotency_key=?`, req.IdempotencyKey).Scan(&op, &digest, &receipt)
	if err == nil {
		if op != operation || digest != req.RequestDigest {
			return result, operatorError(OperatorCodeIdempotencyConflict, idempotencyConflictDetail)
		}
		if json.Unmarshal([]byte(receipt.String), &result) != nil || result.MachineID != req.MachineID || result.KeptHint != req.KeptHint || result.DisplayName != req.ConfirmDisplayName || result.PreviewDigest != req.PreviewDigest || result.Replayed || result.DecidedAt.IsZero() || result.Actor == "" {
			return OperatorMachineIdentityResult{}, errors.New("store: invalid identity decision receipt")
		}
		result.Replayed = true
		return result, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	now := s.now().UTC().Truncate(time.Second)
	p, err := previewMachineIdentity(tx, req.MachineID, req.KeptHint, now)
	if err != nil {
		return result, err
	}
	if p.DisplayName != req.ConfirmDisplayName {
		return result, operatorError(OperatorCodeConfirmationMismatch, "Enter the current device name.")
	}
	if p.PreviewDigest != req.PreviewDigest {
		return result, operatorError(OperatorCodePreviewStale, "Device identities changed. Preview again.")
	}
	audit := req.Audit
	audit.At, audit.Action, audit.MachineID = now, AuditIdentityAccept, req.MachineID
	audit.Subject, audit.Reason = req.KeptHint, reason
	audit.IdempotencyKey, audit.RequestDigest = req.IdempotencyKey, req.RequestDigest
	actor := audit.AuthSubject
	if actor == "" {
		actor = audit.WhoUser
	}
	if actor == "" {
		actor = audit.SourceKind
	}
	if actor == "" {
		return result, errors.New("store: identity decision requires an actor")
	}
	if _, err := tx.Exec(`INSERT INTO machine_identity_decisions(machine_id,kept_hint,decided_at,actor,reason)
 VALUES(?,?,?,?,?)`, req.MachineID, req.KeptHint, fmtTime(now), actor, reason); err != nil {
		return result, fmt.Errorf("store: record identity decision: %w", err)
	}
	if _, err := tx.Exec(`UPDATE machine_registry SET machine_id_hint=? WHERE machine_id=?`, req.KeptHint, req.MachineID); err != nil {
		return result, fmt.Errorf("store: declare kept identity: %w", err)
	}
	result = OperatorMachineIdentityResult{MachineID: req.MachineID, DisplayName: p.DisplayName, PreviewDigest: p.PreviewDigest,
		IdentityDecision: IdentityDecision{KeptHint: req.KeptHint, DecidedAt: now, Actor: actor}}
	if err := s.policyCommitDetail(tx, req.IdempotencyKey, operation, req.RequestDigest, &audit, result, identityAcceptanceDetail(p)); err != nil {
		return OperatorMachineIdentityResult{}, err
	}
	return result, nil
}

// Use the writer's preview, including reports from the chosen identity that
// arrived after review. A registered identity can have no reports yet.
func identityAcceptanceDetail(p OperatorMachineIdentityPreviewResult) string {
	var b strings.Builder
	b.WriteString("Identities reported: ")
	for i, h := range p.Hints {
		if i > 0 {
			b.WriteString("; ")
		}
		// Keep device-supplied text on one line and separate from the next item.
		hint := h.Hint
		if strings.Contains(hint, "; ") || strings.IndexFunc(hint, func(r rune) bool { return !unicode.IsGraphic(r) }) >= 0 {
			hint = strings.ReplaceAll(strconv.QuoteToGraphic(hint), "; ", `\x3b `)
		}
		b.WriteString(hint)
		if h.FirstSeen != nil && h.LastSeen != nil {
			first, last := h.FirstSeen.UTC(), h.LastSeen.UTC()
			layout := "01-02 15:04:05"
			if first.Year() != p.PreviewedAt.Year() || last.Year() != p.PreviewedAt.Year() {
				layout = "2006-01-02 15:04:05"
			}
			b.WriteString(" " + first.Format(layout))
			if !first.Equal(last) {
				if first.Year() == last.Year() && first.YearDay() == last.YearDay() {
					layout = "15:04:05"
				}
				b.WriteString("–" + last.Format(layout))
			}
			b.WriteString(" UTC")
		}
		fmt.Fprintf(&b, " (%d report", h.ReportCount)
		if h.ReportCount != 1 {
			b.WriteString("s")
		}
		if h.Hint == p.KeptHint {
			b.WriteString(", kept")
		}
		b.WriteString(")")
	}
	return b.String()
}

// checkinReportingAt says whether a check-in received at last is still current
// at now, by the deadline the device's verdict uses: the intervals the Hub
// holds it to and the Hub's latest stop.
func checkinReportingAt(tx dbTx, machineID string, last, now time.Time) (bool, error) {
	var digest sql.NullString
	if err := tx.QueryRow(`SELECT settings_digest FROM machine_checkins
 WHERE machine_id=? AND received_at<=? ORDER BY received_at DESC, rowid DESC LIMIT 1`,
		machineID, fmtTime(now)).Scan(&digest); err != nil {
		return false, fmt.Errorf("store: latest check-in settings: %w", err)
	}
	intervals, err := effectiveMachineIntervals(tx, machineID, digest.String)
	if err != nil {
		return false, err
	}
	downFrom, since, err := hubStopWindow(tx, now)
	if err != nil {
		return false, err
	}
	return state.IsReportingAt(state.Facts{EverCheckedIn: true, LastCheckinReceived: last,
		CheckinInterval: intervals.checkin, HubDownFrom: downFrom, HubListeningSince: since}, now), nil
}
