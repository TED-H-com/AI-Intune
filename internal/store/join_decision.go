package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// OperatorCodeJoinNotWaiting says the machine is no longer waiting for this
// decision: it expired, was rejected, collected its ticket, or is already
// approved.
const OperatorCodeJoinNotWaiting = "JOIN_NOT_WAITING"
const OperatorCodeJoinInstallerNotWaiting = "JOIN_INSTALLER_NOT_WAITING"

// joinDecisionTicketTTL is how long the enrollment ticket an approval
// creates stays valid.
const joinDecisionTicketTTL = 600

// JoinDigest covers what an operator reviews about one waiting machine: its
// code, the facts it reported, when it asked, and its state. The facts never
// change after a machine asks to join, so the digest moves only when the
// state does, for example when another administrator decides first.
func JoinDigest(j JoinRequest) string {
	return digestOf(strings.Join([]string{"join:v1", j.Code, j.Hostname, j.OS, j.Arch, j.User, j.ClientIP,
		fmtTime(j.CreatedAt), fmtTime(j.ExpiresAt), j.State}, "\x00"))
}

// JoinDecision is one approve or reject of a waiting machine under the
// shared safe-write pattern. PreviewDigest is the JoinDigest of the request
// the operator reviewed.
type JoinDecision struct {
	Code             string
	DisplayName      string
	Approve          bool
	InstallerWaiting bool
	MonitorOnly      bool
	PreviewDigest    string
	IdempotencyKey   string
	Audit            AuditEntry
}

// JoinDecisionResult is the receipt kept for one key.
type JoinDecisionResult struct {
	Code      string `json:"join_code"`
	State     string `json:"state"`
	MachineID string `json:"machine_id,omitempty"`
	Replayed  bool   `json:"replayed"`
}

func (d JoinDecision) action() AuditAction {
	if d.Approve {
		return AuditJoinApprove
	}
	return AuditJoinReject
}

func (d JoinDecision) ledger() (operation, requestDigest string, audit AuditEntry, err error) {
	body, err := json.Marshal(struct {
		Code, DisplayName, PreviewDigest string
		Approve, MonitorOnly             bool
	}{d.Code, d.DisplayName, d.PreviewDigest, d.Approve, d.MonitorOnly})
	if err != nil {
		return "", "", AuditEntry{}, fmt.Errorf("store: encode join decision: %w", err)
	}
	requestDigest = digestOf(string(body))
	audit = d.Audit
	audit.Action, audit.Subject = d.action(), d.Code
	audit.IdempotencyKey, audit.RequestDigest = d.IdempotencyKey, requestDigest
	return "join-decide:v1:" + d.Code, requestDigest, audit, nil
}

func decodeJoinDecisionReceipt(code string) func(string) (any, error) {
	return func(raw string) (any, error) {
		var result JoinDecisionResult
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			return nil, err
		}
		if result.Code != code || (result.State != "approved" && result.State != "rejected") || result.Replayed {
			return nil, errors.New("cached join receipt is invalid")
		}
		return result, nil
	}
}

// CheckJoinDecision decides whether a join decision may go ahead before the
// approval's side effects (the enrollment ticket and the Tailscale key) are
// made. A key already used replays its first answer; a refusal is audited
// and kept for the key. When the decision may go ahead nothing is written
// and the request it acts on is returned. The caller holds the join lock
// from this call until CommitJoinDecision, so the request cannot move in
// between.
func (s *Store) CheckJoinDecision(ctx context.Context, d JoinDecision, now time.Time) (JoinRequest, *JoinDecisionResult, error) {
	if strings.TrimSpace(d.IdempotencyKey) == "" || len(d.IdempotencyKey) > 200 {
		return JoinRequest{}, nil, operatorError(OperatorCodeIdempotencyKeyRequired,
			"Idempotency-Key is required and must be at most 200 bytes.")
	}
	operation, requestDigest, audit, err := d.ledger()
	if err != nil {
		return JoinRequest{}, nil, err
	}
	tx, err := s.beginWrite(ctx, string(d.action()))
	if err != nil {
		return JoinRequest{}, nil, err
	}
	defer tx.Rollback()
	replayed, rejection, err := s.policyIdempotency(tx, d.IdempotencyKey, operation, requestDigest, &audit,
		decodeJoinDecisionReceipt(d.Code), "the decision was not made again")
	if err != nil {
		return JoinRequest{}, nil, err
	}
	if rejection != nil {
		return JoinRequest{}, nil, rejection
	}
	if replayed != nil {
		result := replayed.(JoinDecisionResult)
		result.Replayed = true
		return JoinRequest{}, &result, nil
	}
	reject := func(code, detail string) (JoinRequest, *JoinDecisionResult, error) {
		return JoinRequest{}, nil, s.policyReject(tx, d.IdempotencyKey, operation, requestDigest, &audit, code, detail)
	}
	if d.PreviewDigest == "" {
		return reject(OperatorCodePreconditionRequired, "preview_digest is required: read the waiting machine and send its digest.")
	}
	notWaiting := func() (JoinRequest, *JoinDecisionResult, error) {
		standing, err := readJoinStanding(tx, d.Code, now)
		if err != nil {
			return JoinRequest{}, nil, fmt.Errorf("store: read join request: %w", err)
		}
		standing.InstallerWaiting = standing.State == JoinStandingApproved && d.InstallerWaiting
		err = s.policyReject(tx, d.IdempotencyKey, operation, requestDigest, &audit, OperatorCodeJoinNotWaiting, standing.detail())
		var rejection *OperatorRequestError
		if errors.As(err, &rejection) {
			return JoinRequest{}, nil, &JoinNotWaitingError{Standing: standing, Err: rejection}
		}
		return JoinRequest{}, nil, err
	}
	request, err := loadWaitingJoin(tx, d.Code, now)
	if errors.Is(err, sql.ErrNoRows) {
		return notWaiting()
	}
	if err != nil {
		return JoinRequest{}, nil, fmt.Errorf("store: read join request: %w", err)
	}
	if JoinDigest(request) != d.PreviewDigest {
		return reject(OperatorCodeRevisionConflict, "This machine's request changed after it was read, for example another administrator decided first.")
	}
	if d.Approve {
		if request.State == "approved" {
			return notWaiting()
		}
		if !d.InstallerWaiting {
			return reject(OperatorCodeJoinInstallerNotWaiting, "The installer on this device has not asked the Hub in the last 30 seconds. The list shows whether it is asking again; if it is not, run the join command on the device again and approve the new code.")
		}
		if err := validateOperatorEnrollTokenIntent(d.DisplayName, joinDecisionTicketTTL); err != nil {
			var rejection *OperatorRequestError
			if errors.As(err, &rejection) {
				return reject(rejection.Code, rejection.Detail)
			}
			return JoinRequest{}, nil, err
		}
	}
	return request, nil, nil
}

// CommitJoinDecision moves the request on from the state CheckJoinDecision
// returned, keeps the receipt for the key and writes the audit row, all in
// one transaction. machineID is the machine an approval's ticket created.
func (s *Store) CommitJoinDecision(ctx context.Context, d JoinDecision, from, machineID string) (JoinDecisionResult, error) {
	operation, requestDigest, audit, err := d.ledger()
	if err != nil {
		return JoinDecisionResult{}, err
	}
	to := "rejected"
	if d.Approve {
		to = "approved"
	}
	audit.MachineID = machineID
	tx, err := s.beginWrite(ctx, string(d.action()))
	if err != nil {
		return JoinDecisionResult{}, err
	}
	defer tx.Rollback()
	result, err := tx.Exec(`UPDATE join_requests SET state=? WHERE code=? AND state=? AND expires_at>?`, to, d.Code, from, fmtTime(s.now().UTC()))
	if err != nil {
		return JoinDecisionResult{}, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		if err != nil {
			return JoinDecisionResult{}, err
		}
		return JoinDecisionResult{}, ErrJoinState
	}
	receipt := JoinDecisionResult{Code: d.Code, State: to, MachineID: machineID}
	if err := s.policyCommit(tx, d.IdempotencyKey, operation, requestDigest, &audit, receipt); err != nil {
		return JoinDecisionResult{}, err
	}
	return receipt, nil
}

// Where a request stands when a decision finds it no longer waiting.
const (
	JoinStandingApproved  = "approved"
	JoinStandingCollected = "collected"
	JoinStandingRejected  = "rejected"
	JoinStandingExpired   = "expired"
	JoinStandingMissing   = "missing"
)

// JoinStanding is where a request stands when a decision finds it no longer
// waiting. An empty State means the Hub lacks the decision's record.
type JoinStanding struct {
	State string
	// Name is the current name of the registration the approval created.
	Name string
	// At is when the request was approved or rejected, or when it expired.
	At time.Time
	// InstallerWaiting says the installer of an approved request is asking.
	InstallerWaiting bool
}

// JoinNotWaitingError is the first refusal of a decision on a request that
// no longer waits. A replay of the key returns the stored refusal alone.
type JoinNotWaitingError struct {
	Standing JoinStanding
	Err      *OperatorRequestError
}

func (e *JoinNotWaitingError) Error() string { return e.Err.Error() }
func (e *JoinNotWaitingError) Unwrap() error { return e.Err }

func (j JoinStanding) detail() string {
	at := j.At.UTC().Format("2006-01-02 15:04 UTC")
	switch j.State {
	case JoinStandingApproved:
		if j.InstallerWaiting {
			return "Already approved as " + j.Name + " at " + at + ". The installer collects the approval the next time it asks the Hub."
		}
		return "Already approved as " + j.Name + " at " + at + ". The installer stopped asking: run the join command on the device again and approve the new code."
	case JoinStandingCollected:
		return "Approved as " + j.Name + " at " + at + ". The device collected the approval."
	case JoinStandingRejected:
		return "Rejected at " + at + ". Run the join command on the device again to ask for a new code."
	case JoinStandingExpired:
		return "This request expired at " + at + ". Run the join command on the device again and approve the new code."
	case JoinStandingMissing:
		return "The Hub has no join request with this code. Run the join command on the device again and approve the new code."
	}
	return "This device is no longer waiting for a decision. Reload the page to see where it stands."
}

// readJoinStanding reads the request in any state and the audit record of
// the decision that moved it on.
func readJoinStanding(tx dbTx, code string, now time.Time) (JoinStanding, error) {
	var state, expires string
	err := tx.QueryRow(`SELECT state,expires_at FROM join_requests WHERE code=?`, code).Scan(&state, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return JoinStanding{State: JoinStandingMissing}, nil
	}
	if err != nil {
		return JoinStanding{}, err
	}
	var at, name string
	switch {
	case state == "rejected":
		err = tx.QueryRow(`SELECT at FROM audit_log WHERE action=? AND subject=? AND outcome='ok'
		 ORDER BY audit_id LIMIT 1`, string(AuditJoinReject), code).Scan(&at)
	case state == "redeemed" || (state == "approved" && parseTime(expires).After(now)):
		// The approval that created the registration is the latest one with
		// a machine; a replayed approval names none.
		err = tx.QueryRow(`SELECT a.at,coalesce(m.display_name,'') FROM audit_log a
		 LEFT JOIN machine_registry m ON m.machine_id=a.machine_id
		 WHERE a.action=? AND a.subject=? AND a.outcome='ok' AND a.machine_id IS NOT NULL
		 ORDER BY a.audit_id DESC LIMIT 1`, string(AuditJoinApprove), code).Scan(&at, &name)
	default:
		return JoinStanding{State: JoinStandingExpired, At: parseTime(expires)}, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return JoinStanding{}, nil
	}
	if err != nil {
		return JoinStanding{}, err
	}
	standing := JoinStanding{State: JoinStandingRejected, At: parseTime(at)}
	if state != "rejected" {
		standing.State, standing.Name = JoinStandingApproved, joinStandingName(name)
		if state == "redeemed" {
			standing.State = JoinStandingCollected
		}
		if standing.Name == "" {
			return JoinStanding{}, nil
		}
	}
	return standing, nil
}

// joinStandingName keeps a registry name from carrying control or format
// characters into a refusal.
func joinStandingName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(name, string(utf8.RuneError)))
}

func loadWaitingJoin(tx dbTx, code string, now time.Time) (JoinRequest, error) {
	var j JoinRequest
	var created, expires string
	err := tx.QueryRow(`SELECT code,hostname,os,arch,user,client_ip,created_at,expires_at,state FROM join_requests
	 WHERE code=? AND state IN ('pending','approved','approval_expired') AND expires_at > ?`, code, fmtTime(now)).
		Scan(&j.Code, &j.Hostname, &j.OS, &j.Arch, &j.User, &j.ClientIP, &created, &expires, &j.State)
	if err != nil {
		return JoinRequest{}, err
	}
	j.CreatedAt, j.ExpiresAt = parseTime(created), parseTime(expires)
	j.Digest = JoinDigest(j)
	return j, nil
}
