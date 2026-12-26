package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
)

type FindingRequest struct {
	ForSeconds    *int64     `json:"for_seconds,omitempty"`
	ItemIDs       []int64    `json:"item_ids"`
	Decision      string     `json:"decision,omitempty"`
	Until         *time.Time `json:"until,omitempty"`
	Reason        string     `json:"reason"`
	PreviewDigest string     `json:"preview_digest,omitempty"`
	Reopen        bool       `json:"-"`
}

type FindingTarget struct {
	ItemID         int64      `json:"item_id"`
	MachineID      string     `json:"machine_id"`
	DisplayName    string     `json:"display_name"`
	FindingKey     string     `json:"finding_key"`
	Severity       int        `json:"severity"`
	ChangedAt      time.Time  `json:"changed_at"`
	LastDecisionID int64      `json:"last_decision_id,omitempty"`
	ActiveUntil    *time.Time `json:"active_until,omitempty"`
	endReason      string
}

type FindingReceipt struct {
	Action        AuditAction     `json:"action"`
	Items         []FindingTarget `json:"items"`
	Until         *time.Time      `json:"until,omitempty"`
	PreviewDigest string          `json:"preview_digest"`
	AppliedAt     *time.Time      `json:"applied_at,omitempty"`
	Replayed      bool            `json:"replayed"`
}

func (r FindingRequest) validate(now time.Time) (AuditAction, error) {
	if len(r.ItemIDs) < 1 || len(r.ItemIDs) > 50 {
		return "", operatorError("FINDING_ITEMS_INVALID", "Select 1 to 50 open items.")
	}
	seen := make(map[int64]bool)
	for _, id := range r.ItemIDs {
		if id <= 0 || seen[id] {
			return "", operatorError("FINDING_ITEMS_INVALID", "Select each open item once.")
		}
		seen[id] = true
	}
	if reason, err := boundedtext.Reason(r.Reason); err != nil || reason != r.Reason || utf8.RuneCountInString(reason) > 200 {
		return "", operatorError(OperatorCodeReasonRequired, "Enter a reason of 1 to 200 characters without credentials or surrounding spaces.")
	}
	if r.Reopen {
		if r.Decision != "" || r.Until != nil {
			return "", operatorError("FINDING_REOPEN_INVALID", "Supply item IDs and a reason to reopen.")
		}
		return AuditFindingReopen, nil
	}
	action, maxDays := AuditFindingAcknowledge, 7
	switch r.Decision {
	case "acknowledged":
	case "deferred":
		action, maxDays = AuditFindingDefer, 30
	default:
		return "", operatorError("FINDING_DECISION_INVALID", "Choose acknowledged or deferred.")
	}
	if r.Until == nil || !r.Until.After(now) || r.Until.After(now.AddDate(0, 0, maxDays)) {
		return "", operatorError("FINDING_UNTIL_INVALID", "Choose a future deadline within 7 days for acknowledgement or 30 days for deferral.")
	}
	return action, nil
}

func (s *Store) PreviewFindings(r FindingRequest) (FindingReceipt, error) {
	if r.PreviewDigest != "" {
		return FindingReceipt{}, operatorError("BAD_REQUEST", "Omit preview_digest when requesting a preview.")
	}
	return findingPreview(s.rdb, r, s.now().UTC().Truncate(time.Second))
}

func findingPreview(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, r FindingRequest, now time.Time) (FindingReceipt, error) {
	if r.ForSeconds != nil {
		maxSeconds := int64(604800)
		if r.Decision == "deferred" {
			maxSeconds = 2592000
		}
		if r.Until != nil || r.Reopen || *r.ForSeconds < 3600 || *r.ForSeconds > maxSeconds {
			return FindingReceipt{}, operatorError("FINDING_DURATION_INVALID", "Choose either a deadline or a duration of 3600 to 604800 seconds for acknowledgement or 3600 to 2592000 seconds for deferral.")
		}
		until := now.Add(time.Duration(*r.ForSeconds) * time.Second)
		r.Until = &until
	}
	r.normalizeDeadline()
	action, err := r.validate(now)
	if err != nil {
		return FindingReceipt{}, err
	}
	out := FindingReceipt{Action: action, Until: r.Until}
	args := make([]any, len(r.ItemIDs))
	for i, id := range r.ItemIDs {
		args[i] = id
	}
	rows, err := q.Query(`SELECT i.item_id,i.machine_id,m.display_name,i.finding_key,i.severity,i.changed_at,
 COALESCE(d.decision_id,0),d.until,d.severity_at_decision,d.ended_at
 FROM finding_items i JOIN machine_registry m USING(machine_id)
 LEFT JOIN finding_decisions d ON d.decision_id=COALESCE(
 (SELECT decision_id FROM finding_decisions WHERE machine_id=i.machine_id AND finding_key=i.finding_key AND ended_at IS NULL),
 (SELECT MAX(decision_id) FROM finding_decisions WHERE machine_id=i.machine_id AND finding_key=i.finding_key AND ended_at IS NOT NULL))
 WHERE i.resolved_at IS NULL AND m.retired_at IS NULL AND i.item_id IN (?`+strings.Repeat(",?", len(args)-1)+`) ORDER BY i.item_id`, args...)
	if err != nil {
		return FindingReceipt{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var item FindingTarget
		var changed string
		var until, ended sql.NullString
		var severity sql.NullInt64
		if err := rows.Scan(&item.ItemID, &item.MachineID, &item.DisplayName, &item.FindingKey, &item.Severity, &changed,
			&item.LastDecisionID, &until, &severity, &ended); err != nil {
			return FindingReceipt{}, err
		}
		item.ChangedAt = parseTime(changed)
		if until.Valid && !ended.Valid {
			item.endReason = decisionEnd(now, parseTime(until.String), item.Severity, int(severity.Int64), false)
			if item.endReason == "" {
				item.ActiveUntil = parseTimePtr(until)
			}
		}
		if r.Reopen && item.ActiveUntil == nil {
			return FindingReceipt{}, operatorError("FINDING_NOT_QUIET", "Select items with active decisions.")
		}
		out.Items = append(out.Items, item)
	}
	if err := rows.Err(); err != nil {
		return FindingReceipt{}, err
	}
	if len(out.Items) != len(args) {
		return FindingReceipt{}, operatorError("FINDING_NOT_OPEN", "Select open items on active devices.")
	}
	raw, err := json.Marshal(struct {
		Receipt FindingReceipt
		Reason  string
	}{out, r.Reason})
	if err != nil {
		return FindingReceipt{}, err
	}
	out.PreviewDigest = digestOf(string(raw))
	return out, nil
}

func (r *FindingRequest) normalizeDeadline() {
	if r.Until != nil {
		u := r.Until.UTC().Truncate(time.Second)
		r.Until = &u
	}
}

const findingOperation = "finding-decision:v1"

func (s *Store) ApplyFindings(r FindingRequest, key string, audit AuditEntry) (FindingReceipt, error) {
	var empty FindingReceipt
	if strings.TrimSpace(audit.AuthSubject) == "" {
		return empty, operatorError("FINDING_ACTOR_REQUIRED", "Sign in to apply a decision.")
	}
	if r.ForSeconds != nil {
		return empty, operatorError("FINDING_DURATION_INVALID", "Apply with the deadline from the preview.")
	}
	r.normalizeDeadline()
	if strings.TrimSpace(key) == "" || len(key) > 200 {
		return empty, operatorError(OperatorCodeIdempotencyKeyRequired, "Supply an Idempotency-Key of up to 200 bytes.")
	}
	if r.PreviewDigest == "" {
		return empty, operatorError(OperatorCodePreconditionRequired, "Preview the items and supply preview_digest.")
	}
	raw, err := json.Marshal(struct {
		Request FindingRequest
		Reopen  bool
	}{r, r.Reopen})
	if err != nil {
		return empty, err
	}
	digest := digestOf(string(raw))
	tx, err := s.beginWriteInteractive(context.Background(), "apply_findings")
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	// Refused requests and replays leave all three ledgers unchanged.
	var operation, stored string
	var response sql.NullString
	err = tx.QueryRow(`SELECT operation,request_digest,response_json FROM operator_idempotency WHERE idempotency_key=?`, key).Scan(&operation, &stored, &response)
	if err == nil {
		if operation != findingOperation || stored != digest {
			return empty, operatorError(OperatorCodeIdempotencyConflict, idempotencyConflictDetail)
		}
		var cached FindingReceipt
		if err := json.Unmarshal([]byte(response.String), &cached); err != nil {
			return empty, err
		}
		if cached.PreviewDigest != r.PreviewDigest || cached.AppliedAt == nil || cached.Replayed || len(cached.Items) != len(r.ItemIDs) {
			return empty, errors.New("invalid finding receipt")
		}
		for _, item := range cached.Items {
			if !slices.Contains(r.ItemIDs, item.ItemID) {
				return empty, errors.New("invalid finding target")
			}
		}
		cached.Replayed = true
		return cached, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	}
	now := s.now().UTC().Truncate(time.Second)
	out, err := findingPreview(tx, r, now)
	if err != nil {
		return empty, err
	}
	if out.PreviewDigest != r.PreviewDigest {
		return empty, operatorError(OperatorCodePreconditionFailed, "The items or decision changed. Preview again.")
	}
	out.AppliedAt = &now
	audit.Action, audit.At, audit.Reason, audit.OK = out.Action, now, r.Reason, true
	audit.IdempotencyKey, audit.RequestDigest = key, digest
	for _, item := range out.Items {
		if item.ActiveUntil != nil || item.endReason != "" {
			end := item.endReason
			if end == "" {
				end = "replaced"
			}
			if r.Reopen {
				end = "reopened"
			}
			if err := endFindingDecision(tx, fmtTime(now), end, item.LastDecisionID); err != nil {
				return empty, err
			}
		}
		until := item.ActiveUntil
		if !r.Reopen {
			until = r.Until
			if _, err := tx.Exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision)
    VALUES(?,?,?,?,?,?,?,?)`, item.MachineID, item.FindingKey, r.Decision, r.Reason, audit.AuthSubject, fmtTime(now), fmtTime(*until), item.Severity); err != nil {
				return empty, err
			}
		}
		audit.MachineID, audit.Subject = item.MachineID, item.FindingKey
		audit.Detail = "until=" + fmtTime(*until)
		if err := s.recordAuditTx(tx, audit); err != nil {
			return empty, err
		}
	}
	raw, err = json.Marshal(out)
	if err != nil {
		return empty, err
	}
	if _, err := tx.Exec(`INSERT INTO operator_idempotency(idempotency_key,operation,request_digest,outcome,response_json,created_at)
 VALUES(?,?,?,'ok',?,?)`, key, findingOperation, digest, string(raw), fmtTime(now)); err != nil {
		return empty, err
	}
	if err := tx.Commit(); err != nil {
		return empty, err
	}
	return out, nil
}
