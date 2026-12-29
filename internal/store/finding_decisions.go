package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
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
	ItemID           int64            `json:"item_id"`
	MachineID        string           `json:"machine_id"`
	DisplayName      string           `json:"display_name"`
	FindingKey       string           `json:"finding_key"`
	Severity         int              `json:"severity"`
	ChangedAt        time.Time        `json:"changed_at"`
	LastDecisionID   int64            `json:"last_decision_id,omitempty"`
	ActiveUntil      *time.Time       `json:"active_until,omitempty"`
	CurrentDecision  *FindingDecision `json:"current_decision,omitempty"`
	ReplacedDecision *FindingDecision `json:"replaced_decision,omitempty"`
	auditSubject     string
	endReason        string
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
	if len(r.ItemIDs) < 1 || len(r.ItemIDs) > AttentionLimit {
		return "", operatorError("FINDING_ITEMS_INVALID", fmt.Sprintf("Select 1 to %d open items.", AttentionLimit))
	}
	seen := make(map[int64]bool)
	for _, id := range r.ItemIDs {
		if id <= 0 {
			return "", operatorError("FINDING_ITEMS_INVALID", "Select items by their positive item IDs.")
		}
		if seen[id] {
			return "", operatorError("FINDING_ITEMS_INVALID", "Select each open item once.")
		}
		seen[id] = true
	}
	if boundedtext.HasControl(r.Reason) {
		return "", operatorError(OperatorCodeReasonRequired, "Enter the reason on one line without control characters.")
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
	action := AuditFindingAcknowledge
	switch r.Decision {
	case "acknowledged":
	case "deferred":
		action = AuditFindingDefer
	default:
		return "", operatorError("FINDING_DECISION_INVALID", "Choose acknowledged or deferred.")
	}
	return action, r.CheckFindingDeadline(now)
}

func (r FindingRequest) maxDays() int {
	if r.Decision == "deferred" {
		return 30
	}
	return 7
}

// CheckFindingDeadline permits a reviewed deadline less than an hour away.
func (r FindingRequest) CheckFindingDeadline(now time.Time) error {
	if r.Until == nil || !r.Until.After(now) || r.Until.After(now.AddDate(0, 0, r.maxDays())) {
		return operatorError("FINDING_UNTIL_INVALID", fmt.Sprintf("Choose a future deadline within %d days.", r.maxDays()))
	}
	return nil
}

// findingBothDeadlines refuses a request that names a duration and an end time.
func findingBothDeadlines() *OperatorRequestError {
	return operatorError("FINDING_DURATION_INVALID", "Choose a duration or an end time, not both.")
}

func (r FindingRequest) CheckFindingDuration() error {
	if r.Until != nil && r.ForSeconds != nil {
		return findingBothDeadlines()
	}
	if r.Until != nil || r.Reopen || r.ForSeconds == nil || *r.ForSeconds < 3600 || *r.ForSeconds > int64(r.maxDays())*86400 {
		return operatorError("FINDING_DURATION_INVALID", fmt.Sprintf("Choose a duration from 1 hour to %d days.", r.maxDays()))
	}
	return nil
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
		if err := r.CheckFindingDuration(); err != nil {
			return FindingReceipt{}, err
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
	rows, err := q.Query(`SELECT i.item_id,i.machine_id,m.display_name,i.finding_key,i.severity,i.changed_at,i.code,i.subject,
 COALESCE(d.decision_id,0),d.until,d.severity_at_decision,d.ended_at,d.decision,d.reason,d.actor,COALESCE(a.username,d.actor),d.decided_at
 FROM finding_items i JOIN machine_registry m USING(machine_id)
 LEFT JOIN finding_decisions d ON d.decision_id=COALESCE(
 (SELECT decision_id FROM finding_decisions WHERE machine_id=i.machine_id AND finding_key=i.finding_key AND ended_at IS NULL),
 (SELECT MAX(decision_id) FROM finding_decisions WHERE machine_id=i.machine_id AND finding_key=i.finding_key AND ended_at IS NOT NULL))
 `+findingActorJoin+` WHERE i.resolved_at IS NULL AND m.retired_at IS NULL AND i.item_id IN (?`+strings.Repeat(",?", len(args)-1)+`) ORDER BY i.item_id`, args...)
	if err != nil {
		return FindingReceipt{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var item FindingTarget
		var changed, code, subject string
		var until, ended, decision, reason, actor, actorName, decided sql.NullString
		var severity sql.NullInt64
		if err := rows.Scan(&item.ItemID, &item.MachineID, &item.DisplayName, &item.FindingKey, &item.Severity, &changed, &code, &subject,
			&item.LastDecisionID, &until, &severity, &ended, &decision, &reason, &actor, &actorName, &decided); err != nil {
			return FindingReceipt{}, err
		}
		item.ChangedAt = parseTime(changed)
		item.auditSubject = findingAuditSubject(code, subject)
		if until.Valid && !ended.Valid {
			item.endReason = decisionEnd(now, parseTime(until.String), item.Severity, int(severity.Int64), false)
			if item.endReason == "" {
				item.ActiveUntil = parseTimePtr(until)
				item.CurrentDecision = &FindingDecision{
					DecisionID: item.LastDecisionID, Decision: decision.String, Reason: reason.String,
					Actor: actor.String, ActorName: actorName.String, DecidedAt: parseTimeNull(decided),
					Until: *item.ActiveUntil, SeverityAtDecision: int(severity.Int64),
				}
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
	// LastDecisionID and ActiveUntil bind the reviewed state. Display names
	// on decisions can change independently of that state.
	review := out
	review.Items = slices.Clone(out.Items)
	for i := range review.Items {
		review.Items[i].CurrentDecision = nil
		review.Items[i].ReplacedDecision = nil
	}
	raw, err := json.Marshal(struct {
		Receipt FindingReceipt
		Reason  string
	}{review, r.Reason})
	if err != nil {
		return FindingReceipt{}, err
	}
	out.PreviewDigest = digestOf(string(raw))
	return out, nil
}

func findingAuditSubject(code, subject string) string {
	if subject != "" {
		code += " / " + strings.ReplaceAll(subject, "\x1f", " / ")
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, code)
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
		if r.Until != nil {
			return empty, findingBothDeadlines()
		}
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
	var actorName string
	if !r.Reopen {
		if err := tx.QueryRow(`SELECT COALESCE(a.username,d.actor) FROM (SELECT ? AS actor) d`+findingActorJoin, audit.AuthSubject).Scan(&actorName); err != nil {
			return empty, err
		}
	}
	for i := range out.Items {
		item := &out.Items[i]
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
		audit.MachineID, audit.Subject = item.MachineID, item.auditSubject
		current := item.CurrentDecision
		var next *FindingDecision
		if r.Reopen {
			audit.Detail = fmt.Sprintf("item=%d reopened=%s ended_until=%s", item.ItemID, current.Decision, fmtTime(current.Until))
		} else {
			audit.Detail = fmt.Sprintf("item=%d decision=%s until=%s", item.ItemID, r.Decision, fmtTime(*r.Until))
			if current != nil {
				audit.Detail += fmt.Sprintf(" replaces=%s replaced_until=%s", current.Decision, fmtTime(current.Until))
			}
			result, err := tx.Exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision)
    VALUES(?,?,?,?,?,?,?,?)`, item.MachineID, item.FindingKey, r.Decision, r.Reason, audit.AuthSubject, fmtTime(now), fmtTime(*r.Until), item.Severity)
			if err != nil {
				return empty, err
			}
			item.LastDecisionID, err = result.LastInsertId()
			if err != nil {
				return empty, err
			}
			next = &FindingDecision{
				DecisionID: item.LastDecisionID, Decision: r.Decision, Reason: r.Reason,
				Actor: audit.AuthSubject, ActorName: actorName, DecidedAt: now,
				Until: *r.Until, SeverityAtDecision: item.Severity,
			}
		}
		item.ReplacedDecision = current
		item.CurrentDecision = next
		item.ActiveUntil = r.Until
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
