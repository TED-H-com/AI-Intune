package store

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// An enrolled Agent authenticates with one bearer credential. The Hub keeps
// only its hash (machine_registry.agent_token_hash). This file adds the two
// operator actions on that credential:
//
//   - Rotate: the operator asks; the next check-in response tells the Agent;
//     the Agent exchanges its current credential for a new one over
//     POST /v1/agent/credential and writes it to disk. The new hash waits in
//     machine_credentials.pending_hash. The current credential keeps working
//     until the Agent authenticates with the new one, so a crash between the
//     exchange and the write strands nothing: the Agent asks again and the
//     Hub replaces the unused credential. On first use the new hash becomes
//     current and the old one keeps working for AgentCredentialOverlap, which
//     covers requests the Agent had already sent with it.
//   - Revoke: clears the current, pending and previous hashes at once. The
//     registry row and its history stay; the way back is a new enrollment
//     ticket. Revoke is not retire.

// Audit actions. Rotate and revoke are operator requests with idempotency;
// issue and switch are what the Agent did afterwards.
const (
	AuditAgentCredentialRotate AuditAction = "agent-credential-rotate"
	AuditAgentCredentialRevoke AuditAction = "agent-credential-revoke"
	AuditAgentCredentialIssue  AuditAction = "agent-credential-issue"
	AuditAgentCredentialSwitch AuditAction = "agent-credential-switch"
)

// AgentCredentialOverlap is how long the previous credential keeps working
// after the Agent first authenticates with its new one.
const AgentCredentialOverlap = 10 * time.Minute

// Credential states. They are typed so every surface shows the same words.
const (
	// AgentCredentialNone: the machine never redeemed an enrollment ticket.
	AgentCredentialNone = "none"
	// AgentCredentialActive: one credential works and nothing is pending.
	AgentCredentialActive = "active"
	// AgentCredentialRotationWaitingAgent: an operator asked for a rotation,
	// and the latest check-in came from an Agent that cannot rotate.
	AgentCredentialRotationWaitingAgent = "rotation_waiting_agent"
	// AgentCredentialRotationRequested: the Agent picks up the rotation at
	// its next check-in.
	AgentCredentialRotationRequested = "rotation_requested"
	// AgentCredentialRotationIssued: the Hub handed out the new credential
	// and waits for the Agent to use it.
	AgentCredentialRotationIssued = "rotation_issued"
	// AgentCredentialRevoked: no credential works for this machine.
	AgentCredentialRevoked = "revoked"
)

const (
	OperatorCodeAgentCredentialUnavailable          = "AGENT_CREDENTIAL_UNAVAILABLE"
	OperatorCodeAgentCredentialRotationPending      = "AGENT_CREDENTIAL_ROTATION_PENDING"
	OperatorCodeAgentCredentialConfirmationMismatch = "AGENT_CREDENTIAL_CONFIRMATION_MISMATCH"
	// OperatorCodeMachineMonitorOnly refuses a change that needs the Agent to
	// act on a device that is monitor only.
	OperatorCodeMachineMonitorOnly = "MACHINE_MONITOR_ONLY"
)

// ErrCredentialRotationNotRequested refuses a credential exchange that no
// operator asked for, or one presented with a credential that is not current.
var ErrCredentialRotationNotRequested = errors.New("store: credential rotation was not requested")

const (
	agentCredentialVersion          = "v1"
	agentCredentialRotateReplay     = "the rotation was not requested again"
	agentCredentialRevokeReplay     = "the credential was not revoked again"
	agentCredentialUnavailableText  = "This device has no working credential to change. To manage it again, enroll it with a new enrollment ticket."
	agentCredentialPendingText      = "A rotation is already waiting for this device's Agent."
	agentCredentialRetiredText      = "This device is retired. Restore management before rotating its credential."
	agentCredentialMonitorOnlyText  = "This device is monitor only. Change its machine profile to Managed before rotating its credential."
	agentCredentialMismatchText     = "The confirmation name does not match the device's display name. Preview again."
	agentCredentialPreviewNeedText  = "preview_digest is required. Preview again."
	agentCredentialPreviewStaleText = "The device's credential changed after the preview. Preview again."
	agentCredentialReasonText       = "reason is required, cannot start or end with spaces, and must be at most 500 characters."
)

// AgentCredentialStatus is what every surface shows about one machine's
// credential. It never carries a credential or a hash.
type AgentCredentialStatus struct {
	MachineID   string `json:"machine_id"`
	DisplayName string `json:"display_name"`
	State       string `json:"state"`
	Retired     bool   `json:"retired"`
	// IssuedAt is when the current credential was handed to the Agent: the
	// enrollment, or the exchange of the latest completed rotation.
	IssuedAt  *time.Time `json:"issued_at"`
	RotatedAt *time.Time `json:"rotated_at"`
	// RotationRequestedAt and RotationIssuedAt describe a rotation in flight.
	RotationRequestedAt *time.Time `json:"rotation_requested_at"`
	RotationIssuedAt    *time.Time `json:"rotation_issued_at"`
	// PreviousValidUntil is set while the replaced credential still works.
	PreviousValidUntil *time.Time `json:"previous_valid_until"`
	RevokedAt          *time.Time `json:"revoked_at"`
	// AgentSupportsRotation reads the latest check-in's capability.
	AgentSupportsRotation bool `json:"agent_supports_rotation"`
}

// Rotating reports whether a rotation is waiting on the Agent.
func (s AgentCredentialStatus) Rotating() bool {
	switch s.State {
	case AgentCredentialRotationWaitingAgent, AgentCredentialRotationRequested, AgentCredentialRotationIssued:
		return true
	}
	return false
}

// HasCredential reports whether some credential works for this machine.
func (s AgentCredentialStatus) HasCredential() bool {
	return s.State != AgentCredentialNone && s.State != AgentCredentialRevoked
}

type agentCredentialRow struct {
	machineID, displayName           string
	currentHash                      sql.NullString
	enrolledAt, retiredAt            sql.NullString
	hasRow                           bool
	issuedAt, rotatedAt, requestedAt sql.NullString
	pendingHash, pendingIssuedAt     sql.NullString
	previousHash, previousValidUntil sql.NullString
	revokedAt                        sql.NullString
	agentSupportsRotation            bool
}

type agentCredentialQuery interface {
	QueryRow(query string, args ...any) *sql.Row
}

func readAgentCredentialRow(q agentCredentialQuery, machineID string) (agentCredentialRow, error) {
	row := agentCredentialRow{}
	var credMachine sql.NullString
	err := q.QueryRow(`
SELECT m.machine_id, m.display_name, m.agent_token_hash, m.enrolled_at, m.retired_at,
       c.machine_id, c.issued_at, c.rotated_at, c.rotation_requested_at,
       c.pending_hash, c.pending_issued_at, c.previous_hash, c.previous_valid_until, c.revoked_at,
       COALESCE((SELECT cap.supported FROM machine_checkins k
                   JOIN machine_job_capabilities cap ON cap.machine_id=k.machine_id AND cap.sent_at=k.sent_at
                  WHERE k.rowid=(SELECT rowid FROM machine_checkins WHERE machine_id=m.machine_id
                                 ORDER BY received_at DESC, rowid DESC LIMIT 1)
                    AND cap.capability=?), 0)
  FROM machine_registry m LEFT JOIN machine_credentials c ON c.machine_id=m.machine_id
 WHERE m.machine_id=?`, model.AgentCredentialRotationCapability, machineID).Scan(
		&row.machineID, &row.displayName, &row.currentHash, &row.enrolledAt, &row.retiredAt,
		&credMachine, &row.issuedAt, &row.rotatedAt, &row.requestedAt,
		&row.pendingHash, &row.pendingIssuedAt, &row.previousHash, &row.previousValidUntil, &row.revokedAt,
		&row.agentSupportsRotation)
	if errors.Is(err, sql.ErrNoRows) {
		return agentCredentialRow{}, ErrNotFound
	}
	if err != nil {
		return agentCredentialRow{}, fmt.Errorf("store: read agent credential: %w", err)
	}
	row.hasRow = credMachine.Valid
	return row, nil
}

func (r agentCredentialRow) status(now time.Time) AgentCredentialStatus {
	st := AgentCredentialStatus{
		MachineID: r.machineID, DisplayName: r.displayName,
		Retired:               r.retiredAt.Valid && r.retiredAt.String != "",
		AgentSupportsRotation: r.agentSupportsRotation,
		RotatedAt:             parseTimePtr(r.rotatedAt),
		RevokedAt:             parseTimePtr(r.revokedAt),
	}
	current := r.currentHash.Valid && r.currentHash.String != ""
	switch {
	case current:
		st.IssuedAt = parseTimePtr(r.issuedAt)
		if st.IssuedAt == nil {
			st.IssuedAt = parseTimePtr(r.enrolledAt)
		}
		st.State = AgentCredentialActive
		if requested := parseTimePtr(r.requestedAt); requested != nil {
			st.RotationRequestedAt = requested
			switch {
			case r.pendingHash.Valid && r.pendingHash.String != "":
				st.State = AgentCredentialRotationIssued
				st.RotationIssuedAt = parseTimePtr(r.pendingIssuedAt)
			case r.agentSupportsRotation:
				st.State = AgentCredentialRotationRequested
			default:
				st.State = AgentCredentialRotationWaitingAgent
			}
		}
		if until := parseTimePtr(r.previousValidUntil); until != nil && now.Before(*until) &&
			r.previousHash.Valid && r.previousHash.String != "" {
			st.PreviousValidUntil = until
		}
		// A revocation followed by a new ticket bound to this row clears the
		// credential row, so a working credential is never shown as revoked.
		st.RevokedAt = nil
	case st.RevokedAt != nil:
		st.State = AgentCredentialRevoked
		st.IssuedAt = parseTimePtr(r.issuedAt)
		if st.IssuedAt == nil {
			st.IssuedAt = parseTimePtr(r.enrolledAt)
		}
	default:
		st.State = AgentCredentialNone
		st.RotatedAt = nil
	}
	return st
}

// AgentCredentialStatus reads one machine's credential state.
func (s *Store) AgentCredentialStatus(machineID string) (AgentCredentialStatus, error) {
	row, err := readAgentCredentialRow(s.rdb, machineID)
	if err != nil {
		return AgentCredentialStatus{}, err
	}
	return row.status(s.now().UTC()), nil
}

// RevokedAgentCredentials is the set of machines whose credential state is
// AgentCredentialRevoked, for lists that show many machines at once. It is
// the same rule as status: a revoked row with a working credential (a new
// enrollment) is not revoked.
func (s *Store) RevokedAgentCredentials() (map[string]bool, error) {
	rows, err := s.rdb.Query(`SELECT c.machine_id FROM machine_credentials c
	 JOIN machine_registry m ON m.machine_id=c.machine_id
	 WHERE c.revoked_at IS NOT NULL AND c.revoked_at<>''
	   AND (m.agent_token_hash IS NULL OR m.agent_token_hash='')`)
	if err != nil {
		return nil, fmt.Errorf("store: list revoked agent credentials: %w", err)
	}
	defer rows.Close()
	revoked := map[string]bool{}
	for rows.Next() {
		var machineID string
		if err := rows.Scan(&machineID); err != nil {
			return nil, fmt.Errorf("store: scan revoked agent credential: %w", err)
		}
		revoked[machineID] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list revoked agent credentials: %w", err)
	}
	return revoked, nil
}

// AgentCredentialRotationRequested tells the check-in handler whether to ask
// the Agent for an exchange. Only a machine with a working credential and a
// rotation that has not been handed out yet, or was handed out and not used,
// gets the flag.
func (s *Store) AgentCredentialRotationRequested(machineID string) (bool, error) {
	var requested sql.NullString
	err := s.rdb.QueryRow(`SELECT c.rotation_requested_at FROM machine_credentials c
	 JOIN machine_registry m ON m.machine_id=c.machine_id
	 WHERE c.machine_id=? AND m.agent_token_hash IS NOT NULL AND m.agent_token_hash<>''
	   AND m.retired_at IS NULL`, machineID).Scan(&requested)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: read credential rotation request: %w", err)
	}
	return requested.Valid && requested.String != "", nil
}

// recordCredentialRotationCapabilityTx stores the capability with the exact
// check-in that advertised it, like the other executor capabilities.
func recordCredentialRotationCapabilityTx(tx dbTx, machineID string, c model.Checkin) error {
	sentAt := fmtTime(c.SentAt)
	if _, err := tx.Exec(`DELETE FROM machine_job_capabilities WHERE machine_id=? AND sent_at=? AND capability=?`,
		machineID, sentAt, model.AgentCredentialRotationCapability); err != nil {
		return fmt.Errorf("store: replace credential rotation capability: %w", err)
	}
	if !c.CredentialRotationV1 {
		return nil
	}
	if _, err := tx.Exec(`INSERT INTO machine_job_capabilities (machine_id,sent_at,capability,supported) VALUES (?,?,?,1)`,
		machineID, sentAt, model.AgentCredentialRotationCapability); err != nil {
		return fmt.Errorf("store: record credential rotation capability: %w", err)
	}
	return nil
}

// clearAgentCredentialTx forgets rotation and revocation state when an
// enrollment ticket fills the row with a fresh credential.
func clearAgentCredentialTx(tx dbTx, machineID string) error {
	if _, err := tx.Exec(`DELETE FROM machine_credentials WHERE machine_id=?`, machineID); err != nil {
		return fmt.Errorf("store: reset machine credential state: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------- machine plane

type agentCredentialCandidate struct {
	machineID              string
	current, pending, prev string
	prevValidUntil         time.Time
}

// authenticateAgentCredential is AuthenticateAgent's body. The scan reads
// every unretired row and compares all three hashes in constant time, so the
// time taken says nothing about which row or which hash matched. A match on
// the pending hash is the Agent's first use of its new credential, and makes
// that credential current.
func (s *Store) authenticateAgentCredential(bearer, sourceAddr string) (string, error) {
	want := []byte(hashToken(bearer))
	now := s.now().UTC()
	rows, err := s.rdb.Query(`
SELECT m.machine_id, m.agent_token_hash, COALESCE(c.pending_hash,''), COALESCE(c.previous_hash,''),
       COALESCE(c.previous_valid_until,'')
  FROM machine_registry m LEFT JOIN machine_credentials c ON c.machine_id=m.machine_id
 WHERE m.agent_token_hash IS NOT NULL AND m.agent_token_hash <> '' AND m.retired_at IS NULL`)
	if err != nil {
		return "", fmt.Errorf("store: auth: %w", err)
	}
	defer rows.Close()

	found, promote := "", false
	for rows.Next() {
		var c agentCredentialCandidate
		var until string
		if err := rows.Scan(&c.machineID, &c.current, &c.pending, &c.prev, &until); err != nil {
			return "", fmt.Errorf("store: auth scan: %w", err)
		}
		c.prevValidUntil = parseTime(until)
		currentMatch := subtle.ConstantTimeCompare([]byte(c.current), want) == 1
		pendingMatch := c.pending != "" && subtle.ConstantTimeCompare([]byte(c.pending), want) == 1
		prevMatch := c.prev != "" && subtle.ConstantTimeCompare([]byte(c.prev), want) == 1 &&
			now.Before(c.prevValidUntil)
		if currentMatch || prevMatch {
			found, promote = c.machineID, false
		}
		if pendingMatch {
			found, promote = c.machineID, true
		}
		// Do not break: leaving early would make an early row faster than a
		// late one.
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("store: auth rows: %w", err)
	}
	if found == "" {
		return "", ErrUnauthorized
	}
	if promote {
		if err := s.promoteAgentCredential(found, string(want), sourceAddr); err != nil {
			return "", err
		}
	}
	return found, nil
}

// promoteAgentCredential makes the pending hash current once, under the
// writer. A second request that raced the first finds the hash already
// current and is accepted; any other change in between refuses the request.
func (s *Store) promoteAgentCredential(machineID, newHash, sourceAddr string) error {
	tx, err := s.beginWrite(context.Background(), "promote_agent_credential")
	if err != nil {
		return fmt.Errorf("store: begin credential promotion: %w", err)
	}
	defer tx.Rollback()
	row, err := readAgentCredentialRow(tx, machineID)
	if errors.Is(err, ErrNotFound) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if row.retiredAt.Valid && row.retiredAt.String != "" {
		return ErrUnauthorized
	}
	current := row.currentHash.String
	if subtle.ConstantTimeCompare([]byte(current), []byte(newHash)) == 1 {
		return nil
	}
	if !row.pendingHash.Valid || subtle.ConstantTimeCompare([]byte(row.pendingHash.String), []byte(newHash)) != 1 || current == "" {
		return ErrUnauthorized
	}
	now := s.now().UTC().Truncate(time.Second)
	until := now.Add(AgentCredentialOverlap)
	issued := row.pendingIssuedAt.String
	if issued == "" {
		issued = fmtTime(now)
	}
	res, err := tx.Exec(`UPDATE machine_registry SET agent_token_hash=?
	 WHERE machine_id=? AND agent_token_hash=? AND retired_at IS NULL`, newHash, machineID, current)
	if err != nil {
		return fmt.Errorf("store: promote agent credential: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrUnauthorized
	}
	if _, err := tx.Exec(`UPDATE machine_credentials SET updated_at=?,
	   issued_at=?, rotated_at=?, rotation_requested_at=NULL, pending_hash=NULL, pending_issued_at=NULL,
	   previous_hash=?, previous_valid_until=?
	 WHERE machine_id=?`, fmtTime(now), issued, fmtTime(now), current, fmtTime(until), machineID); err != nil {
		return fmt.Errorf("store: record agent credential rotation: %w", err)
	}
	if err := s.recordAuditTx(tx, AuditEntry{
		At: now, Action: AuditAgentCredentialSwitch, MachineID: machineID, Subject: row.displayName,
		SourceAddr: sourceAddr, OK: true,
		Detail: "The Agent is using its new credential. The previous credential stops working at " + fmtTime(until) + ".",
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit credential promotion: %w", err)
	}
	return nil
}

// agentCredentialCurrent is AgentTokenCurrent's body: the long-lived
// terminal link stays open while its credential is current, pending, or the
// previous one within the overlap.
func (s *Store) agentCredentialCurrent(machineID, bearer string) (bool, error) {
	if machineID == "" || bearer == "" {
		return false, nil
	}
	row, err := readAgentCredentialRow(s.rdb, machineID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: agent token check: %w", err)
	}
	if (row.retiredAt.Valid && row.retiredAt.String != "") || !row.currentHash.Valid || row.currentHash.String == "" {
		return false, nil
	}
	want := []byte(hashToken(bearer))
	current := subtle.ConstantTimeCompare([]byte(row.currentHash.String), want) == 1
	pending := row.pendingHash.Valid && row.pendingHash.String != "" &&
		subtle.ConstantTimeCompare([]byte(row.pendingHash.String), want) == 1
	previous := row.previousHash.Valid && row.previousHash.String != "" &&
		subtle.ConstantTimeCompare([]byte(row.previousHash.String), want) == 1 &&
		s.now().UTC().Before(parseTimeNull(row.previousValidUntil))
	return current || pending || previous, nil
}

// IssueAgentCredential hands the Agent a new credential when an operator
// asked for a rotation. bearer must be the current credential: a pending or
// previous one is refused, so a credential that was already replaced cannot
// mint another. Asking again before using the new credential replaces it,
// which is how an Agent that crashed before saving it recovers. The
// plaintext is returned once and never stored.
func (s *Store) IssueAgentCredential(machineID, bearer, sourceAddr string) (string, error) {
	tx, err := s.beginWrite(context.Background(), "issue_agent_credential")
	if err != nil {
		return "", fmt.Errorf("store: begin credential issue: %w", err)
	}
	defer tx.Rollback()
	row, err := readAgentCredentialRow(tx, machineID)
	if errors.Is(err, ErrNotFound) {
		return "", ErrCredentialRotationNotRequested
	}
	if err != nil {
		return "", err
	}
	current := row.currentHash.Valid && row.currentHash.String != "" &&
		subtle.ConstantTimeCompare([]byte(row.currentHash.String), []byte(hashToken(bearer))) == 1
	if !current || (row.retiredAt.Valid && row.retiredAt.String != "") ||
		!row.requestedAt.Valid || row.requestedAt.String == "" {
		return "", ErrCredentialRotationNotRequested
	}
	token, err := newToken()
	if err != nil {
		return "", err
	}
	now := s.now().UTC().Truncate(time.Second)
	res, err := tx.Exec(`UPDATE machine_credentials SET updated_at=?, pending_hash=?, pending_issued_at=?
	 WHERE machine_id=? AND rotation_requested_at IS NOT NULL`, fmtTime(now), hashToken(token), fmtTime(now), machineID)
	if err != nil {
		return "", fmt.Errorf("store: record issued credential: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", ErrCredentialRotationNotRequested
	}
	detail := "Issued a new credential to the Agent. Its current credential keeps working until the Agent uses the new one."
	replacement := row.pendingHash.Valid && row.pendingHash.String != ""
	if replacement {
		detail = "Issued a replacement credential to the Agent. The earlier unused one no longer works."
	}
	// An Agent that cannot save what it got asks again with the same current
	// credential, and each answer replaces the unused one. When this
	// rotation's latest issue row already records the same source, the
	// repeat adds nothing to the record, so it writes no row; a request from
	// another address still does.
	repeat := false
	if replacement {
		var lastSource string
		err := tx.QueryRow(`SELECT source_addr FROM audit_log WHERE machine_id=? AND action=? AND at>=?
		 ORDER BY audit_id DESC LIMIT 1`, machineID, string(AuditAgentCredentialIssue), row.requestedAt.String).Scan(&lastSource)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("store: read the last credential issue: %w", err)
		}
		recorded := sourceAddr
		if recorded == "" {
			recorded = AuditMissingSourceAddr // what recordAudit stores for no source
		}
		repeat = err == nil && lastSource == recorded
	}
	if !repeat {
		if err := s.recordAuditTx(tx, AuditEntry{
			At: now, Action: AuditAgentCredentialIssue, MachineID: machineID, Subject: row.displayName,
			SourceAddr: sourceAddr, OK: true, Detail: detail,
		}); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("store: commit credential issue: %w", err)
	}
	return token, nil
}

// ---------------------------------------------------------------- operator plane

// OperatorAgentCredentialPreview is the read an operator confirms before a
// rotation or a revocation.
type OperatorAgentCredentialPreview struct {
	Credential    AgentCredentialStatus `json:"credential"`
	PreviewedAt   time.Time             `json:"previewed_at"`
	PreviewDigest string                `json:"preview_digest"`
}

// OperatorAgentCredentialRequest is one rotation or revocation. Revocation
// also needs ConfirmDisplayName.
type OperatorAgentCredentialRequest struct {
	MachineID          string
	ConfirmDisplayName string
	PreviewDigest      string
	Reason             string
	IdempotencyKey     string
	RequestDigest      string
	Audit              AuditEntry
}

// OperatorAgentCredentialResult is the receipt of a rotation request or a
// revocation. State is the credential state right after the change.
type OperatorAgentCredentialResult struct {
	MachineID     string    `json:"machine_id"`
	DisplayName   string    `json:"display_name"`
	Action        string    `json:"action"`
	State         string    `json:"state"`
	AppliedAt     time.Time `json:"applied_at"`
	PreviewDigest string    `json:"preview_digest"`
	Replayed      bool      `json:"replayed"`
	Audited       bool      `json:"-"`
}

const (
	agentCredentialActionRotate = "rotate"
	agentCredentialActionRevoke = "revoke"
)

func agentCredentialRotationRefusal(st AgentCredentialStatus) *OperatorRequestError {
	switch {
	case st.Retired:
		return operatorError(OperatorCodeMachineRetired, agentCredentialRetiredText)
	case !st.HasCredential():
		return operatorError(OperatorCodeAgentCredentialUnavailable, agentCredentialUnavailableText)
	case st.Rotating():
		return operatorError(OperatorCodeAgentCredentialRotationPending, agentCredentialPendingText)
	}
	return nil
}

// agentCredentialMonitorOnlyRefusal refuses a rotation on a monitor-only
// device: the Agent there takes no work from the Hub, so it would never pick
// up the new credential. Revocation is a Hub-side write and stays available.
func agentCredentialMonitorOnlyRefusal(q operatorRowQuerier, machineID string) (*OperatorRequestError, error) {
	policy, err := readExecutionPolicy(q, machineID)
	if err != nil {
		return nil, fmt.Errorf("store: read execution policy for credential rotation: %w", err)
	}
	if policy.Mode != model.ExecutionManaged {
		return operatorError(OperatorCodeMachineMonitorOnly, agentCredentialMonitorOnlyText), nil
	}
	return nil, nil
}

func agentCredentialRevocationRefusal(st AgentCredentialStatus) *OperatorRequestError {
	if !st.HasCredential() {
		return operatorError(OperatorCodeAgentCredentialUnavailable, agentCredentialUnavailableText)
	}
	return nil
}

// agentCredentialPreviewDigest binds a confirmation to the credential the
// operator saw. A rotation is bound to the current credential's issue time,
// so a rotation that completed in between makes the preview stale. A
// revocation removes every credential whatever the rotation state, so it is
// bound only to the machine and to whether a credential works.
func agentCredentialPreviewDigest(action string, st AgentCredentialStatus) string {
	body := struct {
		Version       string `json:"version"`
		Action        string `json:"action"`
		MachineID     string `json:"machine_id"`
		DisplayName   string `json:"display_name"`
		HasCredential bool   `json:"has_credential"`
		IssuedAt      string `json:"issued_at,omitempty"`
		RotatedAt     string `json:"rotated_at,omitempty"`
	}{Version: agentCredentialVersion, Action: action, MachineID: st.MachineID,
		DisplayName: st.DisplayName, HasCredential: st.HasCredential()}
	if action == agentCredentialActionRotate {
		if st.IssuedAt != nil {
			body.IssuedAt = fmtTime(*st.IssuedAt)
		}
		if st.RotatedAt != nil {
			body.RotatedAt = fmtTime(*st.RotatedAt)
		}
	}
	raw, _ := json.Marshal(body)
	return digestOf(string(raw))
}

// PreviewAgentCredentialRotation reads what a rotation would change.
func (s *Store) PreviewAgentCredentialRotation(machineID string) (OperatorAgentCredentialPreview, error) {
	return s.previewAgentCredential(machineID, agentCredentialActionRotate)
}

// PreviewAgentCredentialRevocation reads what a revocation would change.
func (s *Store) PreviewAgentCredentialRevocation(machineID string) (OperatorAgentCredentialPreview, error) {
	return s.previewAgentCredential(machineID, agentCredentialActionRevoke)
}

func (s *Store) previewAgentCredential(machineID, action string) (OperatorAgentCredentialPreview, error) {
	st, err := s.AgentCredentialStatus(machineID)
	if errors.Is(err, ErrNotFound) {
		return OperatorAgentCredentialPreview{}, operatorError(OperatorCodeMachineNotFound, "Machine not found.")
	}
	if err != nil {
		return OperatorAgentCredentialPreview{}, err
	}
	refusal := agentCredentialRevocationRefusal(st)
	if action == agentCredentialActionRotate {
		if refusal = agentCredentialRotationRefusal(st); refusal == nil {
			if refusal, err = agentCredentialMonitorOnlyRefusal(s.rdb, machineID); err != nil {
				return OperatorAgentCredentialPreview{}, err
			}
		}
	}
	if refusal != nil {
		return OperatorAgentCredentialPreview{}, refusal
	}
	return OperatorAgentCredentialPreview{Credential: st, PreviewedAt: s.now().UTC(),
		PreviewDigest: agentCredentialPreviewDigest(action, st)}, nil
}

// ApplyAgentCredentialRotation records the operator's rotation request. The
// Agent does the rest at its next check-in.
func (s *Store) ApplyAgentCredentialRotation(req OperatorAgentCredentialRequest) (OperatorAgentCredentialResult, error) {
	return s.applyAgentCredential(req, agentCredentialActionRotate)
}

// ApplyAgentCredentialRevocation stops every credential of the machine now.
func (s *Store) ApplyAgentCredentialRevocation(req OperatorAgentCredentialRequest) (OperatorAgentCredentialResult, error) {
	return s.applyAgentCredential(req, agentCredentialActionRevoke)
}

func (s *Store) applyAgentCredential(req OperatorAgentCredentialRequest, action string) (OperatorAgentCredentialResult, error) {
	if strings.TrimSpace(req.Reason) != "" {
		var reasonErr error
		req.Reason, reasonErr = boundedtext.Reason(req.Reason)
		if reasonErr != nil {
			return OperatorAgentCredentialResult{}, operatorError(OperatorCodeReasonRequired, reasonErr.Error())
		}
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 200 {
		return OperatorAgentCredentialResult{}, operatorError(OperatorCodeIdempotencyKeyRequired,
			"Idempotency-Key is required and must be at most 200 bytes.")
	}
	if req.RequestDigest == "" {
		return OperatorAgentCredentialResult{}, operatorError(OperatorCodeRequestDigestRequired,
			"The request body digest is required.")
	}
	operation := "agent-credential-" + action + ":" + agentCredentialVersion + ":" + req.MachineID
	audit := req.Audit
	audit.Action = AuditAgentCredentialRotate
	if action == agentCredentialActionRevoke {
		audit.Action = AuditAgentCredentialRevoke
	}
	audit.MachineID, audit.Reason = req.MachineID, req.Reason
	audit.IdempotencyKey, audit.RequestDigest = req.IdempotencyKey, req.RequestDigest
	if audit.Subject == "" {
		audit.Subject = req.MachineID
	}
	tx, err := s.beginWrite(context.Background(), "apply_agent_credential_"+action)
	if err != nil {
		return OperatorAgentCredentialResult{}, fmt.Errorf("store: begin agent credential %s: %w", action, err)
	}
	defer tx.Rollback()
	now := s.now().UTC().Truncate(time.Second)
	audit.At = now

	replayed, rejection, err := s.policyIdempotency(tx, req.IdempotencyKey, operation, req.RequestDigest, &audit,
		func(raw string) (any, error) {
			var result OperatorAgentCredentialResult
			if err := json.Unmarshal([]byte(raw), &result); err != nil {
				return nil, err
			}
			if result.MachineID != req.MachineID || result.Action != action || result.AppliedAt.IsZero() ||
				result.PreviewDigest != req.PreviewDigest || result.Replayed {
				return nil, errors.New("cached agent credential receipt is invalid")
			}
			return result, nil
		}, map[string]string{agentCredentialActionRotate: agentCredentialRotateReplay,
			agentCredentialActionRevoke: agentCredentialRevokeReplay}[action])
	if err != nil {
		return OperatorAgentCredentialResult{}, err
	}
	if rejection != nil {
		return OperatorAgentCredentialResult{}, rejection
	}
	if replayed != nil {
		result := replayed.(OperatorAgentCredentialResult)
		result.Replayed, result.Audited = true, true
		return result, nil
	}
	reject := func(code, detail string) error {
		return s.policyReject(tx, req.IdempotencyKey, operation, req.RequestDigest, &audit, code, detail)
	}

	row, err := readAgentCredentialRow(tx, req.MachineID)
	if errors.Is(err, ErrNotFound) {
		return OperatorAgentCredentialResult{}, reject(OperatorCodeMachineNotFound, "Machine not found.")
	}
	if err != nil {
		return OperatorAgentCredentialResult{}, err
	}
	st := row.status(now)
	audit.Subject = st.DisplayName
	if strings.TrimSpace(req.Reason) == "" {
		return OperatorAgentCredentialResult{}, reject(OperatorCodeReasonRequired, agentCredentialReasonText)
	}
	refusal := agentCredentialRevocationRefusal(st)
	if action == agentCredentialActionRotate {
		if refusal = agentCredentialRotationRefusal(st); refusal == nil {
			if refusal, err = agentCredentialMonitorOnlyRefusal(tx, req.MachineID); err != nil {
				return OperatorAgentCredentialResult{}, err
			}
		}
	}
	if refusal != nil {
		return OperatorAgentCredentialResult{}, reject(refusal.Code, refusal.Detail)
	}
	if action == agentCredentialActionRevoke && req.ConfirmDisplayName != st.DisplayName {
		return OperatorAgentCredentialResult{}, reject(OperatorCodeAgentCredentialConfirmationMismatch, agentCredentialMismatchText)
	}
	if req.PreviewDigest == "" {
		return OperatorAgentCredentialResult{}, reject(OperatorCodePreviewRequired, agentCredentialPreviewNeedText)
	}
	if req.PreviewDigest != agentCredentialPreviewDigest(action, st) {
		return OperatorAgentCredentialResult{}, reject(OperatorCodePreviewStale, agentCredentialPreviewStaleText)
	}

	issued := row.issuedAt.String
	if issued == "" {
		issued = row.enrolledAt.String
	}
	result := OperatorAgentCredentialResult{MachineID: req.MachineID, DisplayName: st.DisplayName,
		Action: action, AppliedAt: now, PreviewDigest: req.PreviewDigest}
	switch action {
	case agentCredentialActionRotate:
		if _, err := tx.Exec(`INSERT INTO machine_credentials (machine_id, updated_at, issued_at, rotation_requested_at)
		 VALUES (?,?,?,?) ON CONFLICT(machine_id) DO UPDATE SET updated_at=excluded.updated_at,
		   issued_at=COALESCE(machine_credentials.issued_at, excluded.issued_at),
		   rotation_requested_at=excluded.rotation_requested_at,
		   pending_hash=NULL, pending_issued_at=NULL`, req.MachineID, fmtTime(now), nullStr(issued), fmtTime(now)); err != nil {
			return OperatorAgentCredentialResult{}, fmt.Errorf("store: request credential rotation: %w", err)
		}
		result.State = AgentCredentialRotationWaitingAgent
		if st.AgentSupportsRotation {
			result.State = AgentCredentialRotationRequested
		}
		audit.Detail = "Asked the Agent to rotate its credential at its next check-in."
		if !st.AgentSupportsRotation {
			audit.Detail = "Asked the Agent to rotate its credential. The latest check-in came from an Agent that cannot rotate yet."
		}
	case agentCredentialActionRevoke:
		res, err := tx.Exec(`UPDATE machine_registry SET agent_token_hash=NULL WHERE machine_id=?`, req.MachineID)
		if err != nil {
			return OperatorAgentCredentialResult{}, fmt.Errorf("store: revoke agent credential: %w", err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return OperatorAgentCredentialResult{}, fmt.Errorf("store: credential revocation affected %d rows; want 1", n)
		}
		if _, err := tx.Exec(`INSERT INTO machine_credentials (machine_id, updated_at, issued_at, revoked_at)
		 VALUES (?,?,?,?) ON CONFLICT(machine_id) DO UPDATE SET updated_at=excluded.updated_at,
		   issued_at=COALESCE(machine_credentials.issued_at, excluded.issued_at),
		   revoked_at=excluded.revoked_at, rotation_requested_at=NULL,
		   pending_hash=NULL, pending_issued_at=NULL, previous_hash=NULL, previous_valid_until=NULL`,
			req.MachineID, fmtTime(now), nullStr(issued), fmtTime(now)); err != nil {
			return OperatorAgentCredentialResult{}, fmt.Errorf("store: record credential revocation: %w", err)
		}
		result.State = AgentCredentialRevoked
		audit.Detail = "Revoked the Agent credential. The Agent is refused from now on; enrolling with a new ticket manages the device again."
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return OperatorAgentCredentialResult{}, fmt.Errorf("store: encode agent credential receipt: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO operator_idempotency
	 (idempotency_key,operation,request_digest,outcome,response_json,created_at)
	 VALUES (?,?,?,'ok',?,?)`, req.IdempotencyKey, operation, req.RequestDigest, string(raw), fmtTime(now)); err != nil {
		return OperatorAgentCredentialResult{}, fmt.Errorf("store: persist agent credential receipt: %w", err)
	}
	audit.OK = true
	if err := s.recordAuditTx(tx, audit); err != nil {
		return OperatorAgentCredentialResult{}, fmt.Errorf("store: record agent credential audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return OperatorAgentCredentialResult{}, fmt.Errorf("store: commit agent credential %s: %w", action, err)
	}
	result.Audited = true
	return result, nil
}
