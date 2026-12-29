package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
)

// fixedDeviceAction describes one fixed, reversible job that an operator
// sends to one device. "Sync device data" and "collect diagnostics" share this
// Store authority, so both get the same preview, apply and replay rules
// (docs/DEVICE-SYNC.md lists them). Only the names, the capability, the fixed
// executor evidence and the event transcript differ.
type fixedDeviceAction struct {
	// noun names the action in internal error text, for example "device sync".
	noun string
	// trace names the write transactions, for example "operator_device_sync".
	trace           string
	version         string
	operationPrefix string
	cacheInvalid    string
	rejectPrefix    string

	jobKind      string
	resourceKind string
	resourceID   string
	specJSON     string
	capability   string
	minTimeout   int
	maxTimeout   int

	verificationRuleID  string
	verificationCommand string
	verificationStdouts [2]string
	// eventPhases is the exact executor event transcript of a succeeded job,
	// in seq order. Every event before the last is received no later than the
	// executor verification; the last is received no earlier.
	eventPhases       []string
	eventPayloadValid func(position int, payload string) bool

	blockerCapability         string
	codeBadTimeout            string
	codePreviewStale          string
	codeCapabilityUnconfirmed string
	refusedDetail             string
	canonicalDetail           func(code string) (string, bool)
	historicalDetail          func(code string) (string, bool)
	successAuditFormat        string
	publicImpact              func(fixedActionImpact) any
	encodeReceipt             func(fixedActionReceipt) ([]byte, error)
	decodeReceipt             func(raw string) (fixedActionReceipt, error)
}

const (
	fixedActionBlockerRetired           = "machine_retired"
	fixedActionBlockerExecutionUnknown  = "agent_execution_unknown"
	fixedActionBlockerExecutionDisabled = "agent_execution_disabled"
	fixedActionBlockerNonterminalJob    = "nonterminal_jobs"
)

// fixedActionSnapshot is the state a preview pins. Capability is the latest
// check-in's report for this action's capability; nil means the check-in did
// not report it.
type fixedActionSnapshot struct {
	MachineID               string
	DisplayName             string
	LifecycleRevision       int64
	Retired                 bool
	JobsEnabled             *bool
	Capability              *bool
	LatestCheckinSentAt     *time.Time
	LatestCheckinReceivedAt *time.Time
	ActiveJobCount          int64
	CurrentResourceRevision deploy.Revision
}

type fixedActionImpact struct {
	Kind                        string
	ResourceKind                string
	ResourceID                  string
	SpecDigest                  string
	ExecutionTimeoutSeconds     int
	ChangesMachineConfiguration bool
	CreatesDesiredState         bool
	CreatesJob                  bool
	DeliveryRequiresJobsEnabled bool
	JobsEnabled                 *bool
	Capability                  *bool
	LatestCheckinSentAt         *time.Time
	LatestCheckinReceivedAt     *time.Time
	ActiveJobCount              int64
	CurrentResourceRevision     deploy.Revision
	PlannedRevision             deploy.Revision
	// Blockers keeps nil apart from empty: a cached receipt must state an
	// explicit empty list, and a rewritten receipt without one cannot replay.
	Blockers []string
}

type fixedActionPreview struct {
	MachineID         string
	DisplayName       string
	LifecycleRevision int64
	PreviewedAt       time.Time
	Impact            fixedActionImpact
	PreviewDigest     string
}

// OperatorFixedActionRequest is one operator's request to create a fixed
// device action job. OperatorDeviceSyncRequest and
// OperatorCollectDiagnosticsRequest name it.
type OperatorFixedActionRequest struct {
	MachineID          string
	ExecutionTimeout   int
	ConfirmDisplayName string
	PreviewDigest      string
	Reason             string
	IdempotencyKey     string
	RequestDigest      string
	CreatedBy          string
	Audit              AuditEntry
}

type fixedActionReceipt struct {
	SchemaVersion     string
	MachineID         string
	DisplayName       string
	CreatedBy         string
	DesiredID         string
	JobID             string
	Revision          deploy.Revision
	CreatedAt         time.Time
	LifecycleRevision int64
	Impact            fixedActionImpact
	PreviewDigest     string
}

type fixedActionResult struct {
	Receipt  fixedActionReceipt
	Replayed bool
	Audited  bool
}

func (a *fixedDeviceAction) specDigest() string {
	sum := sha256.Sum256([]byte(a.specJSON))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (a *fixedDeviceAction) operation(machineID string) string {
	return a.operationPrefix + machineID
}

func (a *fixedDeviceAction) resourceScope() string {
	return a.resourceKind + ":" + a.resourceID
}

func (a *fixedDeviceAction) validTimeout(seconds int) bool {
	return seconds >= a.minTimeout && seconds <= a.maxTimeout
}

func (a *fixedDeviceAction) rejection(code string) *OperatorRequestError {
	detail, ok := a.canonicalDetail(code)
	if !ok {
		return operatorError(code, a.refusedDetail)
	}
	return operatorError(code, detail)
}

func (a *fixedDeviceAction) rejectionAuditDetail(code, detail string) string {
	return rejectionEvidence(a.rejectPrefix, code, detail)
}

// previewDigest binds the device, its generation, the action, its timeout and
// what blocks it. Check-in times and the fleet-wide revision counter move
// without this device changing, so they stay out of it; a job opened on this
// device still voids the preview through the active job count.
func (a *fixedDeviceAction) previewDigest(snapshot fixedActionSnapshot, impact fixedActionImpact) string {
	return fixedActionPreviewDigest(a.version, snapshot, a.publicImpact(confirmedFixedActionImpact(impact)))
}

// fullFixedActionPreviewDigest is the digest earlier Hubs stored in receipts:
// the same facts plus check-in times and revisions.
func (a *fixedDeviceAction) fullFixedActionPreviewDigest(snapshot fixedActionSnapshot, impact fixedActionImpact) string {
	return fixedActionPreviewDigest(a.version, snapshot, a.publicImpact(impact))
}

func confirmedFixedActionImpact(impact fixedActionImpact) fixedActionImpact {
	impact.LatestCheckinSentAt, impact.LatestCheckinReceivedAt = nil, nil
	impact.CurrentResourceRevision, impact.PlannedRevision = 0, 0
	return impact
}

// fixedActionPreviewDigest hashes the facts an operator confirms. impact is
// the action's public impact value, so its JSON field names are part of the
// digest exactly as the console and API show them.
func fixedActionPreviewDigest(version string, snapshot fixedActionSnapshot, impact any) string {
	body := struct {
		Version           string `json:"version"`
		MachineID         string `json:"machine_id"`
		DisplayName       string `json:"display_name"`
		LifecycleRevision int64  `json:"lifecycle_revision"`
		Retired           bool   `json:"retired"`
		Impact            any    `json:"impact"`
	}{version, snapshot.MachineID, snapshot.DisplayName, snapshot.LifecycleRevision, snapshot.Retired, impact}
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (a *fixedDeviceAction) successAuditDetail(receipt fixedActionReceipt) string {
	raw, _ := a.encodeReceipt(receipt)
	sum := sha256.Sum256(raw)
	return fmt.Sprintf(a.successAuditFormat,
		receipt.JobID, receipt.DesiredID, receipt.Revision, receipt.Impact.ExecutionTimeoutSeconds, sum)
}

func (s *Store) previewFixedAction(a *fixedDeviceAction, machineID string, timeoutSeconds int) (fixedActionPreview, error) {
	if !a.validTimeout(timeoutSeconds) {
		return fixedActionPreview{}, a.rejection(a.codeBadTimeout)
	}
	tx, err := s.beginWrite(context.Background(), "preview_"+a.trace)
	if err != nil {
		return fixedActionPreview{}, fmt.Errorf("store: begin operator %s preview: %w", a.noun, err)
	}
	defer tx.Rollback()
	snapshot, err := loadFixedActionSnapshot(tx, a, machineID)
	if err != nil {
		return fixedActionPreview{}, err
	}
	return a.preview(snapshot, timeoutSeconds, s.now().UTC().Truncate(time.Second)), nil
}

type fixedActionQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

func loadFixedActionSnapshot(q fixedActionQueryer, a *fixedDeviceAction, machineID string) (fixedActionSnapshot, error) {
	if err := checkFixedActionHistory(q, a, machineID); err != nil {
		return fixedActionSnapshot{}, err
	}
	return loadFixedActionTarget(q, a, machineID)
}

func loadFixedActionTarget(q queryRower, a *fixedDeviceAction, machineID string) (fixedActionSnapshot, error) {
	var snapshot fixedActionSnapshot
	invalid := errors.New("store: " + a.noun + " target projection is invalid")
	var retired, sentAt, receivedAt sql.NullString
	var jobsEnabled, capability sql.NullBool
	err := q.QueryRow(`
SELECT m.display_name,m.lifecycle_revision,m.retired_at,c.sent_at,c.received_at,c.jobs_enabled,cap.supported,
       (SELECT COUNT(*) FROM jobs j WHERE j.machine_id=m.machine_id AND j.state NOT IN (?,?,?,?,?)),
       COALESCE((SELECT current_revision FROM revision_counters WHERE resource_scope=?),0)
  FROM machine_registry m
  LEFT JOIN machine_checkins c ON c.rowid=(
    SELECT rowid FROM machine_checkins WHERE machine_id=m.machine_id
     ORDER BY received_at DESC,rowid DESC LIMIT 1)
  LEFT JOIN machine_job_capabilities cap
    ON cap.machine_id=c.machine_id AND cap.sent_at=c.sent_at AND cap.capability=?
 WHERE m.machine_id=?`,
		deploy.Succeeded, deploy.Failed, deploy.Rejected, deploy.LeaseExpired, deploy.ManualIntervention,
		a.resourceScope(), a.capability, machineID).Scan(
		&snapshot.DisplayName, &snapshot.LifecycleRevision, &retired, &sentAt, &receivedAt,
		&jobsEnabled, &capability, &snapshot.ActiveJobCount, &snapshot.CurrentResourceRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return snapshot, operatorError(OperatorCodeMachineNotFound, "Machine not found.")
	}
	if err != nil {
		return snapshot, fmt.Errorf("store: inspect operator %s target: %w", a.noun, err)
	}
	if snapshot.DisplayName == "" || snapshot.LifecycleRevision < 0 || snapshot.ActiveJobCount < 0 ||
		snapshot.CurrentResourceRevision < 0 || snapshot.CurrentResourceRevision >= deploy.Revision(math.MaxInt64) {
		return snapshot, invalid
	}
	snapshot.MachineID = machineID
	snapshot.Retired = retired.Valid && retired.String != ""
	if jobsEnabled.Valid {
		value := jobsEnabled.Bool
		snapshot.JobsEnabled = &value
	}
	if capability.Valid {
		value := capability.Bool
		snapshot.Capability = &value
	}
	if sentAt.Valid {
		value, canonical := parseCanonicalOperatorDeviceSyncStoredTime(sentAt.String)
		if !canonical {
			return snapshot, invalid
		}
		snapshot.LatestCheckinSentAt = &value
	}
	if receivedAt.Valid {
		value, canonical := parseCanonicalOperatorDeviceSyncStoredTime(receivedAt.String)
		if !canonical {
			return snapshot, invalid
		}
		snapshot.LatestCheckinReceivedAt = &value
	}
	return snapshot, nil
}

func (a *fixedDeviceAction) preview(snapshot fixedActionSnapshot, timeoutSeconds int, now time.Time) fixedActionPreview {
	impact := fixedActionImpact{
		Kind: a.jobKind, ResourceKind: a.resourceKind, ResourceID: a.resourceID,
		SpecDigest: a.specDigest(), ExecutionTimeoutSeconds: timeoutSeconds,
		ChangesMachineConfiguration: false, CreatesDesiredState: true, CreatesJob: true,
		DeliveryRequiresJobsEnabled: true, JobsEnabled: snapshot.JobsEnabled, Capability: snapshot.Capability,
		LatestCheckinSentAt: snapshot.LatestCheckinSentAt, LatestCheckinReceivedAt: snapshot.LatestCheckinReceivedAt,
		ActiveJobCount: snapshot.ActiveJobCount, CurrentResourceRevision: snapshot.CurrentResourceRevision,
		PlannedRevision: snapshot.CurrentResourceRevision + 1, Blockers: make([]string, 0, 5),
	}
	if snapshot.Retired {
		impact.Blockers = append(impact.Blockers, fixedActionBlockerRetired)
	}
	if snapshot.Capability == nil || !*snapshot.Capability {
		impact.Blockers = append(impact.Blockers, a.blockerCapability)
	}
	if snapshot.JobsEnabled == nil {
		impact.Blockers = append(impact.Blockers, fixedActionBlockerExecutionUnknown)
	} else if !*snapshot.JobsEnabled {
		impact.Blockers = append(impact.Blockers, fixedActionBlockerExecutionDisabled)
	}
	if snapshot.ActiveJobCount > 0 {
		impact.Blockers = append(impact.Blockers, fixedActionBlockerNonterminalJob)
	}
	result := fixedActionPreview{
		MachineID: snapshot.MachineID, DisplayName: snapshot.DisplayName,
		LifecycleRevision: snapshot.LifecycleRevision, PreviewedAt: now, Impact: impact,
	}
	result.PreviewDigest = a.previewDigest(snapshot, impact)
	return result
}

// applyFixedAction atomically creates the fixed desired state, job, immutable
// idempotency receipt and audit evidence. Callers must first obtain a preview
// from the same Store authority.
// applyFixedAction takes the audit action as its own argument, not from the
// descriptor, so the audit marker guard can see which constant each caller
// writes (audit_marker_registry_test.go).
func (s *Store) applyFixedAction(a *fixedDeviceAction, action AuditAction, req OperatorFixedActionRequest) (fixedActionResult, error) {
	req.Audit.Action = action
	if strings.TrimSpace(req.Reason) != "" {
		var reasonErr error
		req.Reason, reasonErr = boundedtext.Reason(req.Reason)
		if reasonErr != nil {
			return fixedActionResult{}, operatorError(OperatorCodeReasonRequired, reasonErr.Error())
		}
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 200 {
		return fixedActionResult{}, operatorError(OperatorCodeIdempotencyKeyRequired, "Idempotency-Key is required and at most 200 bytes.")
	}
	if !validArtifactFetchDigest(req.RequestDigest) {
		return fixedActionResult{}, operatorError(OperatorCodeRequestDigestRequired, "The request body digest must be a canonical sha256 digest.")
	}
	audit := req.Audit
	audit.MachineID, audit.Subject = req.MachineID, req.MachineID
	audit.Reason, audit.IdempotencyKey, audit.RequestDigest = req.Reason, req.IdempotencyKey, req.RequestDigest
	tx, err := s.beginWrite(context.Background(), "apply_"+a.trace)
	if err != nil {
		return fixedActionResult{}, fmt.Errorf("store: begin operator %s: %w", a.noun, err)
	}
	defer tx.Rollback()
	writerNow := s.now().UTC().Truncate(time.Second)
	audit.At = writerNow

	var cached operatorCachedRequest
	err = tx.QueryRow(`SELECT operation,request_digest,outcome,response_json,error_code,error_detail,created_at
	 FROM operator_idempotency WHERE idempotency_key=?`, req.IdempotencyKey).Scan(
		&cached.Operation, &cached.Digest, &cached.Outcome, &cached.ResponseJSON,
		&cached.ErrorCode, &cached.ErrorDetail, &cached.CreatedAt)
	switch {
	case err == nil:
		return s.replayFixedAction(a, tx, req, audit, cached)
	case !errors.Is(err, sql.ErrNoRows):
		return fixedActionResult{}, fmt.Errorf("store: inspect %s idempotency key: %w", a.noun, err)
	}

	reject := func(code string) (fixedActionResult, error) {
		detail, ok := a.canonicalDetail(code)
		if !ok {
			return fixedActionResult{}, errors.New("store: invalid " + a.noun + " rejection code")
		}
		audit.OK, audit.Detail = false, a.rejectionAuditDetail(code, detail)
		if err := s.recordAuditTx(tx, audit); err != nil {
			return fixedActionResult{}, fmt.Errorf("store: record %s rejection audit: %w", a.noun, err)
		}
		if _, err := tx.Exec(`INSERT INTO operator_idempotency
		 (idempotency_key,operation,request_digest,outcome,error_code,error_detail,created_at)
		 VALUES (?,?,?,'rejected',?,?,?)`, req.IdempotencyKey, a.operation(req.MachineID),
			req.RequestDigest, code, detail, fmtTime(writerNow)); err != nil {
			return fixedActionResult{}, fmt.Errorf("store: persist %s rejection: %w", a.noun, err)
		}
		if err := tx.Commit(); err != nil {
			return fixedActionResult{}, fmt.Errorf("store: commit %s rejection: %w", a.noun, err)
		}
		rejection := operatorError(code, detail)
		rejection.Audited = true
		return fixedActionResult{}, rejection
	}

	if !a.validTimeout(req.ExecutionTimeout) {
		return reject(a.codeBadTimeout)
	}
	if !validAuditReason(req.Reason) {
		return reject(OperatorCodeReasonRequired)
	}
	if strings.TrimSpace(req.PreviewDigest) == "" {
		return reject(OperatorCodePreviewRequired)
	}
	snapshot, err := loadFixedActionSnapshot(tx, a, req.MachineID)
	if err != nil {
		var rejection *OperatorRequestError
		if errors.As(err, &rejection) && rejection.Code == OperatorCodeMachineNotFound {
			return reject(rejection.Code)
		}
		return fixedActionResult{}, err
	}
	audit.Subject = snapshot.DisplayName
	if req.ConfirmDisplayName != snapshot.DisplayName {
		return reject(OperatorCodeConfirmationMismatch)
	}
	preview := a.preview(snapshot, req.ExecutionTimeout, writerNow)
	if req.PreviewDigest != preview.PreviewDigest {
		return reject(a.codePreviewStale)
	}
	for _, blocker := range preview.Impact.Blockers {
		switch blocker {
		case fixedActionBlockerRetired:
			return reject(OperatorCodeMachineRetired)
		case a.blockerCapability:
			return reject(a.codeCapabilityUnconfirmed)
		case fixedActionBlockerExecutionUnknown:
			return reject(OperatorCodeAgentExecutionUnknown)
		case fixedActionBlockerExecutionDisabled:
			return reject(OperatorCodeAgentExecutionDisabled)
		case fixedActionBlockerNonterminalJob:
			return reject(OperatorCodeMachineActiveJob)
		default:
			return fixedActionResult{}, errors.New("store: unrecognized " + a.noun + " blocker")
		}
	}
	if strings.TrimSpace(req.CreatedBy) == "" || len(req.CreatedBy) > auditMaxReason {
		return fixedActionResult{}, errors.New("store: " + a.noun + " creator provenance is invalid")
	}
	desiredID, revision, err := createDesiredStateTx(tx, "machine", snapshot.MachineID,
		a.resourceKind, a.resourceID, a.specJSON, req.CreatedBy, writerNow)
	if err != nil {
		return fixedActionResult{}, err
	}
	if revision != preview.Impact.PlannedRevision {
		return fixedActionResult{}, errors.New("store: " + a.noun + " revision changed during transaction")
	}
	jobID, err := createJobTx(tx, snapshot.MachineID, desiredID, revision, NewJob{
		ArtifactDigest: a.specDigest(), ExecutionTimeout: req.ExecutionTimeout,
	}, writerNow)
	if err != nil {
		return fixedActionResult{}, fmt.Errorf("store: create %s job: %w", a.noun, err)
	}
	receipt := fixedActionReceipt{
		SchemaVersion: a.version, MachineID: snapshot.MachineID, DisplayName: snapshot.DisplayName,
		CreatedBy: req.CreatedBy, DesiredID: desiredID, JobID: jobID, Revision: revision, CreatedAt: writerNow,
		LifecycleRevision: snapshot.LifecycleRevision, Impact: preview.Impact,
		PreviewDigest: req.PreviewDigest,
	}
	raw, err := a.encodeReceipt(receipt)
	if err != nil {
		return fixedActionResult{}, fmt.Errorf("store: encode %s receipt: %w", a.noun, err)
	}
	if _, err := tx.Exec(`INSERT INTO operator_idempotency
	 (idempotency_key,operation,request_digest,outcome,response_json,created_at)
	 VALUES (?,?,?,'ok',?,?)`, req.IdempotencyKey, a.operation(req.MachineID),
		req.RequestDigest, string(raw), fmtTime(writerNow)); err != nil {
		return fixedActionResult{}, fmt.Errorf("store: persist %s receipt: %w", a.noun, err)
	}
	audit.OK, audit.Detail = true, a.successAuditDetail(receipt)
	if err := s.recordAuditTx(tx, audit); err != nil {
		return fixedActionResult{}, fmt.Errorf("store: record %s success audit: %w", a.noun, err)
	}
	if err := tx.Commit(); err != nil {
		return fixedActionResult{}, fmt.Errorf("store: commit operator %s: %w", a.noun, err)
	}
	return fixedActionResult{Receipt: receipt, Audited: true}, nil
}

func (s *Store) replayFixedAction(a *fixedDeviceAction, tx dbTx, req OperatorFixedActionRequest, audit AuditEntry,
	cached operatorCachedRequest,
) (fixedActionResult, error) {
	if cached.Operation != a.operation(req.MachineID) || cached.Digest != req.RequestDigest {
		audit.OK, audit.Detail = false, idempotencyConflictAudit
		if err := s.recordAuditTx(tx, audit); err != nil {
			return fixedActionResult{}, fmt.Errorf("store: record %s idempotency conflict audit: %w", a.noun, err)
		}
		if err := tx.Commit(); err != nil {
			return fixedActionResult{}, fmt.Errorf("store: commit %s idempotency conflict audit: %w", a.noun, err)
		}
		rejection := operatorError(OperatorCodeIdempotencyConflict, idempotencyConflictDetail)
		rejection.Audited = true
		return fixedActionResult{}, rejection
	}
	cacheInvalid := errors.New(a.cacheInvalid)
	if !canonicalOperatorEnrollCacheTime(cached.CreatedAt) {
		return fixedActionResult{}, cacheInvalid
	}
	if cached.Outcome == "rejected" {
		if cached.ResponseJSON.Valid || !cached.ErrorCode.Valid || !cached.ErrorDetail.Valid {
			return fixedActionResult{}, cacheInvalid
		}
		canonical, ok := a.canonicalDetail(cached.ErrorCode.String)
		historical, historicalOK := a.historicalDetail(cached.ErrorCode.String)
		evidence, stored := storedRejectionEvidence(cached.ErrorDetail.String, a.rejectPrefix,
			cached.ErrorCode.String, canonical)
		if !ok || !historicalOK || !stored {
			return fixedActionResult{}, cacheInvalid
		}
		valid, err := validateFixedActionAudit(tx, a, req, cached.CreatedAt, "", false, evidence)
		if err != nil || !valid {
			return fixedActionResult{}, cacheInvalid
		}
		audit.OK, audit.Detail = false, OperatorIdempotencyReplayPrefix+replayedDecisionPrefix+historical
		if err := s.recordAuditTx(tx, audit); err != nil {
			return fixedActionResult{}, fmt.Errorf("store: record rejected %s replay audit: %w", a.noun, err)
		}
		if err := tx.Commit(); err != nil {
			return fixedActionResult{}, fmt.Errorf("store: commit rejected %s replay audit: %w", a.noun, err)
		}
		return fixedActionResult{}, &OperatorRequestError{
			Code: cached.ErrorCode.String, Detail: historical, Replayed: true, Audited: true,
		}
	}
	if cached.Outcome != "ok" || !cached.ResponseJSON.Valid || cached.ErrorCode.Valid || cached.ErrorDetail.Valid {
		return fixedActionResult{}, cacheInvalid
	}
	receipt, err := a.decodeReceipt(cached.ResponseJSON.String)
	if err != nil || a.validateReceipt(receipt, req, cached.CreatedAt) != nil {
		return fixedActionResult{}, cacheInvalid
	}
	valid, err := validateFixedActionSuccessEvidence(tx, a, receipt, req)
	if err != nil || !valid {
		return fixedActionResult{}, cacheInvalid
	}
	audit.Subject, audit.OK = receipt.DisplayName, true
	audit.Detail = OperatorIdempotencyReplayPrefix + "no desired state, job or revision was created again"
	if err := s.recordAuditTx(tx, audit); err != nil {
		return fixedActionResult{}, fmt.Errorf("store: record successful %s replay audit: %w", a.noun, err)
	}
	if err := tx.Commit(); err != nil {
		return fixedActionResult{}, fmt.Errorf("store: commit successful %s replay audit: %w", a.noun, err)
	}
	return fixedActionResult{Receipt: receipt, Replayed: true, Audited: true}, nil
}

// decodeCanonicalFixedActionReceipt accepts only the exact byte-canonical
// single JSON object that encoding/json writes for target. Whitespace,
// reordered fields, equivalent escapes, duplicate or unknown fields and a
// trailing document all fail, so a rewritten receipt cannot replay through the
// decoder's normalization or last-key-wins behavior.
func decodeCanonicalFixedActionReceipt(noun, raw string, target any) error {
	if err := rejectDuplicateFixedActionReceiptFields(noun, raw); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewBufferString(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("cached " + noun + " receipt has trailing JSON")
	}
	canonical, err := json.Marshal(target)
	if err != nil {
		return fmt.Errorf("encode canonical %s receipt: %w", noun, err)
	}
	if string(canonical) != raw {
		return errors.New("cached " + noun + " receipt is not canonical JSON")
	}
	return nil
}

func rejectDuplicateFixedActionReceiptFields(noun, raw string) error {
	dec := json.NewDecoder(bytes.NewBufferString(raw))
	opening, err := dec.Token()
	if err != nil {
		return err
	}
	if delimiter, ok := opening.(json.Delim); !ok || delimiter != '{' {
		return errors.New("cached " + noun + " receipt is not an object")
	}
	seen := make(map[string]struct{}, 32)
	for dec.More() {
		nameToken, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := nameToken.(string)
		if !ok {
			return errors.New("cached " + noun + " receipt has an invalid field name")
		}
		if _, duplicate := seen[name]; duplicate {
			return fmt.Errorf("cached %s receipt has duplicate field %q", noun, name)
		}
		seen[name] = struct{}{}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
	}
	if closing, err := dec.Token(); err != nil || closing != json.Delim('}') {
		return errors.New("cached " + noun + " receipt has invalid closing token")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("cached " + noun + " receipt has trailing JSON")
	}
	return nil
}

func (a *fixedDeviceAction) validateReceipt(receipt fixedActionReceipt, req OperatorFixedActionRequest,
	cachedCreatedAt string,
) error {
	impact := receipt.Impact
	if receipt.SchemaVersion != a.version || receipt.MachineID != req.MachineID ||
		receipt.MachineID == "" || receipt.DisplayName == "" || receipt.DisplayName != req.ConfirmDisplayName ||
		strings.TrimSpace(receipt.CreatedBy) == "" || receipt.CreatedBy != req.CreatedBy ||
		len(receipt.CreatedBy) > auditMaxReason || receipt.DesiredID == "" || receipt.JobID == "" ||
		receipt.Revision <= 0 || receipt.LifecycleRevision < 0 || receipt.PreviewDigest != req.PreviewDigest ||
		!canonicalOperatorTime(receipt.CreatedAt) || fmtTime(receipt.CreatedAt) != cachedCreatedAt ||
		impact.Kind != a.jobKind || impact.ResourceKind != a.resourceKind ||
		impact.ResourceID != a.resourceID || impact.SpecDigest != a.specDigest() ||
		impact.ExecutionTimeoutSeconds != req.ExecutionTimeout || impact.ChangesMachineConfiguration ||
		!impact.CreatesDesiredState || !impact.CreatesJob || !impact.DeliveryRequiresJobsEnabled ||
		impact.JobsEnabled == nil || !*impact.JobsEnabled || impact.Capability == nil || !*impact.Capability ||
		impact.LatestCheckinSentAt == nil || !canonicalOperatorTime(*impact.LatestCheckinSentAt) ||
		impact.LatestCheckinReceivedAt == nil || !canonicalOperatorTime(*impact.LatestCheckinReceivedAt) ||
		impact.LatestCheckinReceivedAt.After(receipt.CreatedAt) ||
		impact.ActiveJobCount != 0 || impact.CurrentResourceRevision+1 != impact.PlannedRevision ||
		impact.PlannedRevision != receipt.Revision || impact.Blockers == nil || len(impact.Blockers) != 0 {
		return errors.New("cached " + a.noun + " receipt fields are invalid")
	}
	previewSnapshot := fixedActionSnapshot{
		MachineID: receipt.MachineID, DisplayName: receipt.DisplayName,
		LifecycleRevision: receipt.LifecycleRevision, JobsEnabled: impact.JobsEnabled,
		Capability: impact.Capability, LatestCheckinSentAt: impact.LatestCheckinSentAt,
		LatestCheckinReceivedAt: impact.LatestCheckinReceivedAt, ActiveJobCount: impact.ActiveJobCount,
		CurrentResourceRevision: impact.CurrentResourceRevision,
	}
	if a.previewDigest(previewSnapshot, impact) != receipt.PreviewDigest &&
		a.fullFixedActionPreviewDigest(previewSnapshot, impact) != receipt.PreviewDigest {
		return errors.New("cached " + a.noun + " receipt preview facts are invalid")
	}
	return nil
}

func validateFixedActionSuccessEvidence(tx dbTx, a *fixedDeviceAction, receipt fixedActionReceipt,
	req OperatorFixedActionRequest,
) (bool, error) {
	var rows int
	err := tx.QueryRow(`SELECT COUNT(*)
	 FROM jobs j JOIN desired_state d ON d.desired_id=j.desired_id
	 WHERE j.job_id=? AND j.machine_id=? AND j.desired_id=? AND j.revision=?
	   AND j.created_at=? AND j.artifact_digest=? AND j.irreversible=0 AND j.execution_timeout=?
	   AND ((j.state=? AND j.lease_token IS NULL AND j.lease_expires_at IS NULL AND j.terminal_at IS NULL)
	     OR (j.state IN (?,?,?) AND j.lease_token IS NOT NULL AND j.lease_token<>''
	         AND j.lease_expires_at IS NOT NULL AND j.lease_expires_at<>'' AND j.terminal_at IS NULL)
	     OR (j.state IN (?,?,?,?) AND j.lease_token IS NULL AND j.lease_expires_at IS NULL
	         AND j.terminal_at IS NOT NULL AND j.terminal_at<>''))
	   AND d.scope_type='machine' AND d.scope_id=? AND d.resource_kind=? AND d.resource_id=?
	   AND d.revision=? AND d.spec=? AND d.created_at=? AND d.created_by=?
	   AND EXISTS (SELECT 1 FROM machine_registry machine
	                WHERE machine.machine_id=? AND machine.lifecycle_revision>=?)
	   AND EXISTS (SELECT 1 FROM revision_counters counter
	                WHERE counter.resource_scope=? AND counter.current_revision>=?)
	   AND NOT EXISTS (SELECT 1 FROM desired_state other_desired
	                    WHERE other_desired.resource_kind=d.resource_kind
	                      AND other_desired.resource_id=d.resource_id
	                      AND other_desired.revision=d.revision
	                      AND other_desired.desired_id<>d.desired_id)
	   AND NOT EXISTS (SELECT 1 FROM jobs other_job
	                    WHERE other_job.desired_id=d.desired_id AND other_job.job_id<>j.job_id)
	   AND NOT EXISTS (SELECT 1 FROM job_dependencies dependency
	                   WHERE dependency.job_id=j.job_id OR dependency.prerequisite_job_id=j.job_id)`,
		receipt.JobID, receipt.MachineID, receipt.DesiredID, receipt.Revision, fmtTime(receipt.CreatedAt),
		receipt.Impact.SpecDigest, receipt.Impact.ExecutionTimeoutSeconds,
		deploy.NotStarted, deploy.Claimed, deploy.Running, deploy.Verifying, deploy.Succeeded,
		deploy.Failed, deploy.Rejected, deploy.LeaseExpired,
		receipt.MachineID, receipt.Impact.ResourceKind,
		receipt.Impact.ResourceID, receipt.Revision, a.specJSON, fmtTime(receipt.CreatedAt), receipt.CreatedBy,
		receipt.MachineID, receipt.LifecycleRevision,
		receipt.Impact.ResourceKind+":"+receipt.Impact.ResourceID, receipt.Revision).Scan(&rows)
	if err != nil || rows != 1 {
		return false, err
	}
	validLifecycle, err := validateFixedActionJobLifecycle(tx, a, receipt.JobID, receipt.CreatedAt)
	if err != nil || !validLifecycle {
		return false, err
	}
	return validateFixedActionAudit(tx, a, req, fmtTime(receipt.CreatedAt), receipt.DisplayName, true,
		a.successAuditDetail(receipt))
}

func validateFixedActionJobLifecycle(tx dbTx, a *fixedDeviceAction, jobID string, createdAt time.Time) (bool, error) {
	var state deploy.JobState
	var leaseToken, leaseExpiresAt, terminalAt sql.NullString
	if err := tx.QueryRow(`SELECT state,lease_token,lease_expires_at,terminal_at FROM jobs WHERE job_id=?`, jobID).
		Scan(&state, &leaseToken, &leaseExpiresAt, &terminalAt); err != nil {
		return false, err
	}
	switch state {
	case deploy.NotStarted:
		if leaseToken.Valid || leaseExpiresAt.Valid || terminalAt.Valid {
			return false, nil
		}
		// A job that has not started must carry no executor evidence; a
		// contradictory ledger must not be taken as the original decision.
		var count int
		err := tx.QueryRow(`SELECT COUNT(*) FROM jobs job
		 WHERE job.job_id=?
		   AND NOT EXISTS (SELECT 1 FROM job_events event WHERE event.job_id=job.job_id)
		   AND NOT EXISTS (SELECT 1 FROM verification_results verification
		                   WHERE verification.job_id=job.job_id
		                     AND verification.evidence_role=?)`, jobID,
			JobVerificationRoleExecutor).Scan(&count)
		if err != nil || count != 1 {
			return false, err
		}
		return true, nil
	case deploy.Claimed, deploy.Running, deploy.Verifying:
		if !leaseToken.Valid || !canonicalOperatorDeviceSyncLeaseToken(leaseToken.String) ||
			!leaseExpiresAt.Valid || terminalAt.Valid {
			return false, nil
		}
		leaseExpiry, canonical := parseCanonicalOperatorDeviceSyncStoredTime(leaseExpiresAt.String)
		return canonical && leaseExpiry.After(createdAt), nil
	// A fixed device action is irreversible=false, so its failure verdict is
	// Failed; ManualIntervention would claim an irreversible effect it cannot make.
	case deploy.Succeeded, deploy.Failed, deploy.Rejected, deploy.LeaseExpired:
		if leaseToken.Valid || leaseExpiresAt.Valid || !terminalAt.Valid {
			return false, nil
		}
		terminalTime, canonical := parseCanonicalOperatorDeviceSyncStoredTime(terminalAt.String)
		if !canonical || terminalTime.Before(createdAt) {
			return false, nil
		}
		if state == deploy.Succeeded {
			return validateFixedActionSucceededVerification(tx, a, jobID, createdAt, terminalTime)
		}
		return true, nil
	default:
		return false, nil
	}
}

func validateFixedActionSucceededVerification(tx dbTx, a *fixedDeviceAction, jobID string,
	createdAt, terminalAt time.Time,
) (bool, error) {
	var count int
	err := tx.QueryRow(`SELECT COUNT(*) FROM jobs job
	 WHERE job.job_id=?
	   AND EXISTS (SELECT 1 FROM verification_results verification
	               WHERE verification.job_id=job.job_id
	                 AND verification.machine_id=job.machine_id
	                 AND verification.producer_kind=?
	                 AND verification.evidence_role=?
	                 AND verification.authority=?
	                 AND verification.producer_id=job.machine_id
	                 AND verification.provenance_recorded=1
	                 AND verification.received_at<>''
	                 AND verification.rule_id=?
	                 AND verification.command=?
	                 AND verification.exit_code=0
	                 AND verification.stdout_excerpt IN (?,?)
	                 AND verification.stderr_excerpt=''
	                 AND verification.passed=1
	                 AND verification.observed_digest=''
	                 AND verification.observed_version=''
	                 AND verification.verifier_id='')
	   AND NOT EXISTS (SELECT 1 FROM verification_results verification
	                   WHERE verification.job_id=job.job_id
	                     AND verification.evidence_role=?
	                     AND (verification.machine_id<>job.machine_id
	                       OR verification.producer_kind<>?
	                       OR verification.authority<>?
	                       OR verification.producer_id<>job.machine_id
	                       OR verification.provenance_recorded<>1
	                       OR verification.received_at=''
	                       OR verification.rule_id<>?
	                       OR verification.command<>?
	                       OR verification.exit_code IS NULL OR verification.exit_code<>0
	                       OR verification.stdout_excerpt IS NULL OR verification.stdout_excerpt NOT IN (?,?)
	                       OR verification.stderr_excerpt IS NULL OR verification.stderr_excerpt<>''
	                       OR verification.passed<>1
	                       OR verification.observed_digest<>''
	                       OR verification.observed_version<>''
	                       OR verification.verifier_id<>''))`, jobID,
		JobVerificationProducerExecutorAgent, JobVerificationRoleExecutor,
		JobVerificationAuthorityMachineLease, a.verificationRuleID,
		a.verificationCommand,
		a.verificationStdouts[0], a.verificationStdouts[1],
		JobVerificationRoleExecutor, JobVerificationProducerExecutorAgent,
		JobVerificationAuthorityMachineLease, a.verificationRuleID,
		a.verificationCommand,
		a.verificationStdouts[0], a.verificationStdouts[1]).Scan(&count)
	if err != nil || count != 1 {
		return false, err
	}
	rows, err := tx.Query(`SELECT verification_id,verified_at,received_at FROM verification_results
	 WHERE job_id=? AND evidence_role=?`, jobID, JobVerificationRoleExecutor)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	executorEvidenceCount := 0
	var verificationReceivedAt time.Time
	for rows.Next() {
		var verificationID, verifiedAtRaw, receivedAtRaw string
		if err := rows.Scan(&verificationID, &verifiedAtRaw, &receivedAtRaw); err != nil {
			return false, err
		}
		_, verifiedCanonical := parseCanonicalOperatorDeviceSyncStoredTime(verifiedAtRaw)
		receivedAt, receivedCanonical := parseCanonicalOperatorDeviceSyncStoredTime(receivedAtRaw)
		if !validJobReadStoredIdentifier(verificationID, 256) || !verifiedCanonical || !receivedCanonical ||
			receivedAt.Before(createdAt) || receivedAt.After(terminalAt) {
			return false, nil
		}
		verificationReceivedAt = receivedAt
		executorEvidenceCount++
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if executorEvidenceCount != 1 {
		return false, nil
	}
	return validateFixedActionSucceededEvents(tx, a, jobID, createdAt, terminalAt, verificationReceivedAt)
}

func validateFixedActionSucceededEvents(tx dbTx, a *fixedDeviceAction, jobID string,
	createdAt, terminalAt, verificationReceivedAt time.Time,
) (bool, error) {
	rows, err := tx.Query(`SELECT event.event_id,event.seq,event.phase,event.payload,event.occurred_at,event.received_at,
	 event.producer_kind,event.producer_id,event.evidence_role,event.authority,event.provenance_recorded,
	 job.machine_id
	 FROM job_events event JOIN jobs job ON job.job_id=event.job_id
	 WHERE event.job_id=? ORDER BY event.seq`, jobID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	last := len(a.eventPhases) - 1
	position := 0
	for rows.Next() {
		if position > last {
			return false, nil
		}
		var seq int
		var eventID, phase, payload, occurredAtRaw, receivedAtRaw string
		var producerKind, producerID, evidenceRole, authority, machineID string
		var provenanceRecorded bool
		if err := rows.Scan(&eventID, &seq, &phase, &payload, &occurredAtRaw, &receivedAtRaw,
			&producerKind, &producerID, &evidenceRole, &authority, &provenanceRecorded, &machineID); err != nil {
			return false, err
		}
		_, occurredCanonical := parseCanonicalOperatorDeviceSyncStoredTime(occurredAtRaw)
		receivedAt, receivedCanonical := parseCanonicalOperatorDeviceSyncStoredTime(receivedAtRaw)
		if !validJobReadStoredIdentifier(eventID, 256) || seq != position+1 ||
			phase != a.eventPhases[position] || !a.eventPayloadValid(position, payload) ||
			producerKind != JobEventProducerExecutorAgent || evidenceRole != JobEventRoleExecutor ||
			authority != JobEventAuthorityMachineLease || producerID != machineID || !provenanceRecorded ||
			!occurredCanonical || !receivedCanonical || receivedAt.Before(createdAt) || receivedAt.After(terminalAt) ||
			position < last && receivedAt.After(verificationReceivedAt) ||
			position == last && receivedAt.Before(verificationReceivedAt) {
			return false, nil
		}
		position++
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	return position == len(a.eventPhases), nil
}

func canonicalOperatorDeviceSyncLeaseToken(raw string) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	return err == nil && len(decoded) == 32 && base64.RawURLEncoding.EncodeToString(decoded) == raw
}

func parseCanonicalOperatorDeviceSyncStoredTime(raw string) (time.Time, bool) {
	value, err := time.Parse(time.RFC3339, raw)
	return value, err == nil && raw == fmtTime(value) && canonicalOperatorTime(value)
}

func validateFixedActionAudit(tx dbTx, a *fixedDeviceAction, req OperatorFixedActionRequest, createdAt, subject string,
	ok bool, detail string,
) (bool, error) {
	sourceAddr, legacySourceAddr := req.Audit.SourceAddr, req.Audit.SourceAddr
	if sourceAddr == "" {
		sourceAddr, legacySourceAddr = AuditMissingSourceAddr, legacyAuditMissingSourceAddr
	}
	var count int
	err := tx.QueryRow(`SELECT COUNT(*) FROM audit_log
	 WHERE action=? AND machine_id=? AND COALESCE(reason,'')=? AND idempotency_key=? AND request_digest=?
	   AND at=? AND (?='' OR subject=?) AND outcome=? AND COALESCE(detail,'')=?
	   AND source_addr IN (?,?) AND COALESCE(who_node,'')=? AND COALESCE(who_user,'')=?
	   AND COALESCE(who_unavailable,'')=? AND COALESCE(user_agent,'') IN (?,?)
	   AND COALESCE(auth_subject,'')=? AND COALESCE(auth_node_id,'')=?
	   AND COALESCE(auth_capability,'')=? AND COALESCE(auth_method,'')=?
	   AND COALESCE(auth_decision,'')=? AND COALESCE(boundary_decision,'')=?
	   AND COALESCE(source_kind,'')=?`,
		string(req.Audit.Action), req.MachineID, truncReason(req.Reason), req.IdempotencyKey,
		req.RequestDigest, createdAt, subject, truncAudit(subject, auditMaxReason), outcomeOf(ok),
		truncAudit(detail, auditMaxReason), sourceAddr, legacySourceAddr, req.Audit.WhoNode, req.Audit.WhoUser,
		req.Audit.WhoUnavailable, truncAudit(req.Audit.UserAgent, 200), legacyTruncAudit(req.Audit.UserAgent, 200),
		req.Audit.AuthSubject,
		req.Audit.AuthNodeID, req.Audit.AuthCapability, req.Audit.AuthMethod, req.Audit.AuthDecision,
		req.Audit.BoundaryDecision, req.Audit.SourceKind).Scan(&count)
	return count == 1, err
}

// blockerStrings and the typed conversions keep nil apart from empty, because
// a receipt's explicit empty blocker list is part of what replay checks.
func blockerStrings[T ~string](blockers []T) []string {
	if blockers == nil {
		return nil
	}
	out := make([]string, len(blockers))
	for i, blocker := range blockers {
		out[i] = string(blocker)
	}
	return out
}

func typedBlockers[T ~string](blockers []string) []T {
	if blockers == nil {
		return nil
	}
	out := make([]T, len(blockers))
	for i, blocker := range blockers {
		out[i] = T(blocker)
	}
	return out
}
