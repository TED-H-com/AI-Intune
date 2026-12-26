package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"io"
	"strings"
	"time"
)

// The canonical operator enrollment API deliberately has a narrower TTL
// policy than the legacy Store helper. The wire format is integer seconds so
// every adapter hashes and validates exactly the same value.
const (
	OperatorEnrollTokenMinTTLSeconds int64 = 60
	OperatorEnrollTokenMaxTTLSeconds int64 = 24 * 60 * 60

	OperatorEnrollTokenInitialStateNeverReported = "never_reported"
	OperatorEnrollTokenSecretDeliveryFirstOnly   = "first-response-only"
	OperatorEnrollTokenRecoveryRevokeAndReissue  = "revoke_and_reissue"
)

const (
	OperatorCodeBadDisplayName  = "BAD_DISPLAY_NAME"
	OperatorCodeBadTTL          = "BAD_TTL"
	OperatorCodePreviewRequired = "PREVIEW_REQUIRED"
	OperatorCodePreviewStale    = "PREVIEW_STALE"
)

var (
	ErrBadDisplayName  = errors.New("store: operator enrollment display name is invalid")
	ErrBadEnrollTTL    = errors.New("store: operator enrollment TTL is invalid")
	ErrPreviewRequired = errors.New("store: operator enrollment preview is required")
	ErrPreviewStale    = errors.New("store: operator enrollment preview is stale")
)

const (
	operatorEnrollTokenOperation = "enrollment-token-create:v1"
	operatorEnrollTokenVersion   = "v1"

	operatorEnrollTokenCacheInvalidDetail      = "operator enrollment idempotency cache invalid; no result or secret was replayed"
	operatorEnrollTokenRejectionEvidencePrefix = "operator enrollment rejection code="
)

// operatorEnrollTokenPolicyIdentity is both the rendered impact and part of
// the preview precondition. Keeping each component structured prevents a new
// policy field from changing the human-visible promise without invalidating
// old previews.
type operatorEnrollTokenPolicyIdentity struct {
	MonitorOnly                bool   `json:"monitor_only,omitempty"`
	MinTTLSeconds              int64  `json:"min_ttl_seconds"`
	MaxTTLSeconds              int64  `json:"max_ttl_seconds"`
	CreatesExpectedMachine     bool   `json:"creates_expected_machine"`
	InitialState               string `json:"initial_state"`
	RevocationKeepsRegistryRow bool   `json:"revocation_keeps_registry_row"`
	SecretDelivery             string `json:"secret_delivery"`
}

func currentOperatorEnrollTokenPolicy() operatorEnrollTokenPolicyIdentity {
	return operatorEnrollTokenPolicyIdentity{
		MinTTLSeconds:              OperatorEnrollTokenMinTTLSeconds,
		MaxTTLSeconds:              OperatorEnrollTokenMaxTTLSeconds,
		CreatesExpectedMachine:     true,
		InitialState:               OperatorEnrollTokenInitialStateNeverReported,
		RevocationKeepsRegistryRow: true,
		SecretDelivery:             OperatorEnrollTokenSecretDeliveryFirstOnly,
	}
}

// OperatorEnrollTokenPreviewResult is safe to render or persist: it contains
// no credential. ExpiresAtIfCreatedNow is explicitly illustrative; the
// authoritative expiry is calculated from the transaction's writer-reserved
// clock when Create commits.
type OperatorEnrollTokenPreviewResult struct {
	MonitorOnly                bool      `json:"monitor_only,omitempty"`
	DisplayName                string    `json:"display_name"`
	TTLSeconds                 int64     `json:"ttl_seconds"`
	PreviewedAt                time.Time `json:"previewed_at"`
	ExpiresAtIfCreatedNow      time.Time `json:"expires_at_if_created_now"`
	CreatesExpectedMachine     bool      `json:"creates_expected_machine"`
	InitialState               string    `json:"initial_state"`
	RevocationKeepsRegistryRow bool      `json:"revocation_keeps_registry_row"`
	SecretDelivery             string    `json:"secret_delivery"`
	PreviewDigest              string    `json:"preview_digest"`

	// 註冊上限現在的樣子。⚠ 這五個欄位**不**進 preview digest：它們是講給人看的，
	// 真正擋人的那一次數發生在開票的同一筆 writer transaction 裡。
	LimitSet         bool `json:"limit_set"`
	LimitMaxMachines int  `json:"limit_max_machines"`
	InDenominator    int  `json:"in_denominator"`
	Headroom         int  `json:"headroom"`
	AtLimit          bool `json:"at_limit"`
}

type OperatorEnrollTokenCreateRequest struct {
	MonitorOnly    bool `json:"monitor_only,omitempty"`
	DisplayName    string
	TTLSeconds     int64
	PreviewDigest  string
	Reason         string
	IdempotencyKey string
	RequestDigest  string
	Audit          AuditEntry
}

// OperatorEnrollTokenCreateResult has two deliberately different success
// representations. A fresh result carries EnrollmentToken exactly once. A
// replay carries only the durable, redacted receipt and tells the caller to
// revoke and reissue; persisting or reconstructing the secret would defeat the
// enrollment-token boundary.
type OperatorEnrollTokenCreateResult struct {
	MonitorOnly   bool      `json:"monitor_only,omitempty"`
	MachineID     string    `json:"machine_id"`
	DisplayName   string    `json:"display_name"`
	CreatedAt     time.Time `json:"created_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	TTLSeconds    int64     `json:"ttl_seconds"`
	PreviewDigest string    `json:"preview_digest"`
	// EnrollmentToken is intentionally excluded from generic serialization.
	// Only the HTTP adapter's guarded fresh-response DTO may put it on a wire.
	EnrollmentToken  string `json:"-"`
	SecretAvailable  bool   `json:"secret_available"`
	Replayed         bool   `json:"replayed"`
	RecoveryRequired bool   `json:"recovery_required"`
	RecoveryAction   string `json:"recovery_action,omitempty"`
	Audited          bool   `json:"-"`
}

// operatorEnrollTokenReceipt is the only success representation allowed in
// operator_idempotency.response_json. Keep delivery-state and token fields out
// of this type so a future refactor cannot accidentally cache the first body.
type operatorEnrollTokenReceipt struct {
	MonitorOnly   bool      `json:"monitor_only,omitempty"`
	MachineID     string    `json:"machine_id"`
	DisplayName   string    `json:"display_name"`
	CreatedAt     time.Time `json:"created_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	TTLSeconds    int64     `json:"ttl_seconds"`
	PreviewDigest string    `json:"preview_digest"`
}

// PreviewOperatorEnrollToken validates the same canonical intent used by the
// create transaction. It performs no write and does not consume an
// idempotency key.
func (s *Store) PreviewOperatorEnrollToken(displayName string, ttlSeconds int64, monitorOnly ...bool) (OperatorEnrollTokenPreviewResult, error) {
	if err := validateOperatorEnrollTokenIntent(displayName, ttlSeconds); err != nil {
		return OperatorEnrollTokenPreviewResult{}, err
	}
	now := s.now().UTC()
	preview := operatorEnrollTokenPreview(displayName, ttlSeconds, now)
	if len(monitorOnly) > 0 && monitorOnly[0] {
		preview.MonitorOnly = true
		policy := currentOperatorEnrollTokenPolicy()
		policy.MonitorOnly = true
		preview.PreviewDigest = operatorEnrollTokenPreviewDigestForPolicy(displayName, ttlSeconds, policy)
	}
	// 註冊上限只是講出來給人看，不進 digest。分母每分鐘都在變，把它釘進預覽等於
	// 每一份預覽在按下送出之前就過期了——而把上限「調高」也會作廢一份本來成立的
	// 預覽，那是完全相反的方向。真正擋人的那一次數，發生在開票的同一筆交易裡。
	limit, err := enrollmentLimitState(s.rdb)
	if err != nil {
		return OperatorEnrollTokenPreviewResult{}, err
	}
	preview.LimitSet, preview.LimitMaxMachines = limit.Set, limit.MaxMachines
	preview.InDenominator, preview.Headroom, preview.AtLimit =
		limit.InDenominator, limit.Headroom, limit.Set && limit.AtLimit
	return preview, nil
}

func operatorEnrollTokenPreview(displayName string, ttlSeconds int64, now time.Time) OperatorEnrollTokenPreviewResult {
	policy := currentOperatorEnrollTokenPolicy()
	return OperatorEnrollTokenPreviewResult{
		DisplayName:                displayName,
		TTLSeconds:                 ttlSeconds,
		PreviewedAt:                now,
		ExpiresAtIfCreatedNow:      now.Add(time.Duration(ttlSeconds) * time.Second),
		CreatesExpectedMachine:     policy.CreatesExpectedMachine,
		InitialState:               policy.InitialState,
		RevocationKeepsRegistryRow: policy.RevocationKeepsRegistryRow,
		SecretDelivery:             policy.SecretDelivery,
		PreviewDigest:              operatorEnrollTokenPreviewDigestForPolicy(displayName, ttlSeconds, policy),
	}
}

func operatorEnrollTokenPreviewDigestForPolicy(displayName string, ttlSeconds int64,
	policy operatorEnrollTokenPolicyIdentity,
) string {
	return operatorEnrollTokenPreviewDigestForIdentity(
		operatorEnrollTokenVersion, displayName, ttlSeconds, policy)
}

func operatorEnrollTokenPreviewDigestForIdentity(version, displayName string, ttlSeconds int64,
	policy operatorEnrollTokenPolicyIdentity,
) string {
	body := struct {
		Version     string                            `json:"version"`
		DisplayName string                            `json:"display_name"`
		TTLSeconds  int64                             `json:"ttl_seconds"`
		Policy      operatorEnrollTokenPolicyIdentity `json:"policy"`
	}{
		Version: version, DisplayName: displayName, TTLSeconds: ttlSeconds,
		Policy: policy,
	}
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func validateOperatorEnrollTokenIntent(displayName string, ttlSeconds int64) error {
	if err := ValidateMachineDisplayName(displayName); err != nil {
		return err
	}
	if ttlSeconds < OperatorEnrollTokenMinTTLSeconds || ttlSeconds > OperatorEnrollTokenMaxTTLSeconds {
		return operatorEnrollTokenRejection(OperatorCodeBadTTL)
	}
	return nil
}

func operatorEnrollTokenRejection(code string) *OperatorRequestError {
	detail, ok := canonicalOperatorEnrollTokenRejectionDetail(code)
	if !ok {
		return operatorError(code, "Enrollment request refused.")
	}
	return operatorError(code, detail)
}

func canonicalOperatorEnrollTokenRejectionDetail(code string) (string, bool) {
	switch code {
	case OperatorCodeBadDisplayName:
		return OperatorMachineDisplayNameDetail, true
	case OperatorCodeBadTTL:
		return fmt.Sprintf("ttl_seconds must be between %d and %d.",
			OperatorEnrollTokenMinTTLSeconds, OperatorEnrollTokenMaxTTLSeconds), true
	case OperatorCodePreviewRequired:
		return "preview_digest is required. Preview again.", true
	case OperatorCodePreviewStale:
		return "preview_digest no longer matches the enrollment policy. Preview again.", true
	case OperatorCodeEnrollmentLimitReached:
		return "The registry is at its enrollment limit. Retire a machine you no longer use, or raise the limit.", true
	default:
		return "", false
	}
}

// historicalOperatorEnrollTokenRejectionDetail is deliberately independent
// of today's policy values. A replay says what class of decision was committed
// then; it must not rewrite that history using today's TTL range or preview
// policy, and it must never copy cached free text to the caller.
func historicalOperatorEnrollTokenRejectionDetail(code string) (string, bool) {
	switch code {
	case OperatorCodeBadDisplayName:
		return "The original device name did not meet the name requirements when the ticket was requested.", true
	case OperatorCodeBadTTL:
		return "The original request's ttl_seconds did not meet the enrollment policy of the time.", true
	case OperatorCodePreviewRequired:
		return "The original request had no preview_digest.", true
	case OperatorCodePreviewStale:
		return "The original request's preview_digest did not match the enrollment policy of the time.", true
	case OperatorCodeEnrollmentLimitReached:
		return "The registry was at its enrollment limit when the original request arrived.", true
	default:
		return "", false
	}
}

func operatorEnrollTokenStoredRejectionDetail(code, originalDetail string) string {
	return rejectionEvidence(operatorEnrollTokenRejectionEvidencePrefix, code, originalDetail)
}

func operatorEnrollTokenStoredRejectionMatchesCode(raw, code string) bool {
	return rejectionEvidenceNamesCode(raw, operatorEnrollTokenRejectionEvidencePrefix, code)
}

// ApplyOperatorEnrollToken is the single transactional authority for
// canonical operator token issuance. The registry row, token hash, redacted
// replay receipt, and audit evidence either commit together or not at all.
func (s *Store) ApplyOperatorEnrollToken(req OperatorEnrollTokenCreateRequest) (OperatorEnrollTokenCreateResult, error) {
	if strings.TrimSpace(req.Reason) != "" {
		var reasonErr error
		req.Reason, reasonErr = boundedtext.Reason(req.Reason)
		if reasonErr != nil {
			return OperatorEnrollTokenCreateResult{}, operatorError(OperatorCodeReasonRequired, reasonErr.Error())
		}
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		return OperatorEnrollTokenCreateResult{}, operatorError(
			OperatorCodeIdempotencyKeyRequired, "Idempotency-Key is required.")
	}
	if len(req.IdempotencyKey) > 200 {
		return OperatorEnrollTokenCreateResult{}, operatorError(
			OperatorCodeIdempotencyKeyRequired, "Idempotency-Key must be at most 200 bytes.")
	}
	if req.RequestDigest == "" {
		return OperatorEnrollTokenCreateResult{}, operatorError(
			OperatorCodeRequestDigestRequired, "The request body digest is required.")
	}

	audit := req.Audit
	audit.Action = AuditEnrollToken
	audit.Subject = req.DisplayName
	audit.Reason = req.Reason
	audit.IdempotencyKey = req.IdempotencyKey
	audit.RequestDigest = req.RequestDigest

	tx, err := s.beginWrite(context.Background(), "apply_operator_enroll_token")
	if err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: begin operator enroll token: %w", err)
	}
	defer tx.Rollback()
	// Store timestamps are second-precision RFC3339. Take the clock only after
	// BEGIN IMMEDIATE has reserved the writer, then use this exact instant for
	// the receipt, every authoritative row, and the original success audit.
	writerNow := s.now().UTC().Truncate(time.Second)
	audit.At = writerNow

	var cached operatorCachedRequest
	err = tx.QueryRow(`SELECT operation,request_digest,outcome,response_json,error_code,error_detail,created_at
	 FROM operator_idempotency WHERE idempotency_key=?`, req.IdempotencyKey).Scan(
		&cached.Operation, &cached.Digest, &cached.Outcome, &cached.ResponseJSON,
		&cached.ErrorCode, &cached.ErrorDetail, &cached.CreatedAt)
	switch {
	case err == nil:
		return s.replayOperatorEnrollToken(tx, req, audit, cached)
	case !errors.Is(err, sql.ErrNoRows):
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: inspect operator enrollment idempotency key: %w", err)
	}

	// detail 為空時用這個 code 的固定說法。註冊上限那一種要帶當下的台數，因為
	// 「已納管 5 台、上限 5 台」本身就是那個判決的證據；回放走的是不帶數字的歷史說法，
	// 所以舊的數字永遠不會被當成現在的。
	reject := func(code, detail string) (OperatorEnrollTokenCreateResult, error) {
		canonical, ok := canonicalOperatorEnrollTokenRejectionDetail(code)
		if !ok {
			return OperatorEnrollTokenCreateResult{}, errors.New("store: invalid operator enrollment rejection code")
		}
		if detail == "" {
			detail = canonical
		}
		storedDetail := operatorEnrollTokenStoredRejectionDetail(code, detail)
		audit.OK, audit.Detail = false, storedDetail
		if err := s.recordAuditTx(tx, audit); err != nil {
			return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: record operator enrollment rejection audit: %w", err)
		}
		if _, err := tx.Exec(`INSERT INTO operator_idempotency
		 (idempotency_key,operation,request_digest,outcome,error_code,error_detail,created_at)
		 VALUES (?,?,?,'rejected',?,?,?)`, req.IdempotencyKey, operatorEnrollTokenOperation,
			req.RequestDigest, code, storedDetail, fmtTime(writerNow)); err != nil {
			return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: persist operator enrollment rejection: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: commit operator enrollment rejection: %w", err)
		}
		rejection := operatorError(code, detail)
		rejection.Audited = true
		return OperatorEnrollTokenCreateResult{}, rejection
	}

	if validationErr := validateOperatorEnrollTokenIntent(req.DisplayName, req.TTLSeconds); validationErr != nil {
		var rejection *OperatorRequestError
		if !errors.As(validationErr, &rejection) {
			return OperatorEnrollTokenCreateResult{}, validationErr
		}
		return reject(rejection.Code, "")
	}
	if strings.TrimSpace(req.PreviewDigest) == "" {
		return reject(OperatorCodePreviewRequired, "")
	}
	policy := currentOperatorEnrollTokenPolicy()
	policy.MonitorOnly = req.MonitorOnly
	expectedPreviewDigest := operatorEnrollTokenPreviewDigestForPolicy(req.DisplayName, req.TTLSeconds, policy)
	if req.PreviewDigest != expectedPreviewDigest {
		return reject(OperatorCodePreviewStale, "")
	}

	// 註冊上限在同一個 writer transaction 裡數，因為開票會加一列名冊。分兩次讀寫的話，
	// 兩張同時進來的票會各自看到「還有一個位子」，然後一起用掉它。
	//
	// ⚠ 這一句今天就算改成在交易外面數，測試也抓不到：_txlock=immediate 讓兩個寫入
	// 者互相排隊，排在後面的那一個在另一條連線上讀，看到的仍然是已經 commit 的名冊。
	// 擋住那個 race 的是那把寫鎖，不是這一行——但這一行要留著，因為它是唯一一個不必
	// 先知道 SQLite 鎖語意就看得懂「為什麼這樣是對的」的寫法。
	limit, err := enrollmentLimitState(tx)
	if err != nil {
		return OperatorEnrollTokenCreateResult{}, err
	}
	if limit.Set && limit.AtLimit {
		return reject(OperatorCodeEnrollmentLimitReached,
			enrollmentLimitReachedDetail(limit))
	}

	// Generate only after replay and domain validation. A replay must never
	// create even a transient second credential, and a random-source failure
	// must not hide an already committed receipt.
	token, err := newToken()
	if err != nil {
		return OperatorEnrollTokenCreateResult{}, err
	}
	now := writerNow
	machineID := newID()
	expiresAt := now.Add(time.Duration(req.TTLSeconds) * time.Second)
	if _, err := tx.Exec(`INSERT INTO machine_registry
	 (machine_id,display_name,expected,created_at,execution_policy) VALUES (?,?,1,?,?)`,
		machineID, req.DisplayName, fmtTime(now), enrollmentExecutionMode(req.MonitorOnly)); err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: pre-register operator enrollment machine: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO enrollment_tokens
	 (token_hash,display_name,created_at,expires_at,used_by) VALUES (?,?,?,?,?)`,
		hashToken(token), req.DisplayName, fmtTime(now), fmtTime(expiresAt), machineID); err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: create operator enroll token: %w", err)
	}
	receipt := operatorEnrollTokenReceipt{MonitorOnly: req.MonitorOnly,
		MachineID: machineID, DisplayName: req.DisplayName, CreatedAt: now,
		ExpiresAt: expiresAt, TTLSeconds: req.TTLSeconds, PreviewDigest: req.PreviewDigest,
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: encode operator enrollment receipt: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO operator_idempotency
	 (idempotency_key,operation,request_digest,outcome,response_json,created_at)
	 VALUES (?,?,?,'ok',?,?)`, req.IdempotencyKey, operatorEnrollTokenOperation,
		req.RequestDigest, string(raw), fmtTime(now)); err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: persist operator enrollment receipt: %w", err)
	}
	audit.MachineID = machineID
	audit.OK = true
	audit.Detail = operatorEnrollTokenSuccessDetail(receipt)
	if err := s.recordAuditTx(tx, audit); err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: record operator enrollment success audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		// In particular, do not return token when Commit is ambiguous. A retry
		// can recover the redacted receipt and direct the operator to revoke.
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: commit operator enroll token: %w", err)
	}
	return freshOperatorEnrollTokenResult(receipt, token), nil
}

func (s *Store) replayOperatorEnrollToken(tx dbTx, req OperatorEnrollTokenCreateRequest,
	audit AuditEntry, cached operatorCachedRequest,
) (OperatorEnrollTokenCreateResult, error) {
	if cached.Operation != operatorEnrollTokenOperation || cached.Digest != req.RequestDigest {
		detail := idempotencyConflictDetail
		audit.OK = false
		audit.Detail = idempotencyConflictAudit
		if err := s.recordAuditTx(tx, audit); err != nil {
			return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: record operator enrollment idempotency conflict audit: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: commit operator enrollment idempotency conflict audit: %w", err)
		}
		rejection := operatorError(OperatorCodeIdempotencyConflict, detail)
		rejection.Audited = true
		return OperatorEnrollTokenCreateResult{}, rejection
	}
	if cached.Outcome == "rejected" {
		historicalDetail, allowed := historicalOperatorEnrollTokenRejectionDetail(cached.ErrorCode.String)
		if !cached.ErrorCode.Valid || !cached.ErrorDetail.Valid || cached.ResponseJSON.Valid ||
			!allowed || !operatorEnrollTokenStoredRejectionMatchesCode(
			cached.ErrorDetail.String, cached.ErrorCode.String) ||
			!canonicalOperatorEnrollCacheTime(cached.CreatedAt) {
			return s.rejectInvalidOperatorEnrollTokenCache(tx, audit)
		}
		valid, err := validateOperatorEnrollTokenRejectionEvidence(tx, cached, req)
		if err != nil {
			return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: inspect cached operator enrollment rejection evidence: %w", err)
		}
		if !valid {
			return s.rejectInvalidOperatorEnrollTokenCache(tx, audit)
		}
		// Only repeat the byte limit when it was part of the original refusal.
		if cached.ErrorCode.String == OperatorCodeBadDisplayName &&
			cached.ErrorDetail.String == operatorEnrollTokenStoredRejectionDetail(OperatorCodeBadDisplayName, OperatorMachineDisplayNameDetail) {
			historicalDetail = OperatorMachineDisplayNameDetail
		}
		audit.OK = false
		audit.Detail = OperatorIdempotencyReplayPrefix + replayedDecisionPrefix + historicalDetail
		if err := s.recordAuditTx(tx, audit); err != nil {
			return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: record rejected operator enrollment replay audit: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: commit rejected operator enrollment replay audit: %w", err)
		}
		return OperatorEnrollTokenCreateResult{}, &OperatorRequestError{
			Code: cached.ErrorCode.String, Detail: historicalDetail,
			Replayed: true, Audited: true,
		}
	}
	if cached.Outcome != "ok" || !cached.ResponseJSON.Valid || cached.ErrorCode.Valid || cached.ErrorDetail.Valid ||
		!canonicalOperatorEnrollCacheTime(cached.CreatedAt) {
		return s.rejectInvalidOperatorEnrollTokenCache(tx, audit)
	}
	receipt, err := decodeOperatorEnrollTokenReceipt(cached.ResponseJSON.String)
	if err != nil {
		return s.rejectInvalidOperatorEnrollTokenCache(tx, audit)
	}
	if err := validateOperatorEnrollTokenReceipt(receipt, req, cached.CreatedAt); err != nil {
		return s.rejectInvalidOperatorEnrollTokenCache(tx, audit)
	}
	valid, err := validateOperatorEnrollTokenSuccessEvidence(tx, receipt, req)
	if err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: inspect cached operator enrollment evidence: %w", err)
	}
	if !valid {
		return s.rejectInvalidOperatorEnrollTokenCache(tx, audit)
	}
	audit.MachineID = receipt.MachineID
	audit.Subject = receipt.DisplayName
	audit.OK = true
	audit.Detail = OperatorIdempotencyReplayPrefix + "the original ticket exists and its secret is not shown again; revoke it, retire the registry row that never checked in, then create a new row and ticket with a new key"
	if err := s.recordAuditTx(tx, audit); err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: record successful operator enrollment replay audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: commit successful operator enrollment replay audit: %w", err)
	}
	result := redactedOperatorEnrollTokenResult(receipt)
	result.Audited = true
	return result, nil
}

func (s *Store) rejectInvalidOperatorEnrollTokenCache(tx dbTx,
	audit AuditEntry,
) (OperatorEnrollTokenCreateResult, error) {
	// Never copy a corrupt cached value into either the returned error or audit.
	// In particular, a forged error_detail or JSON field could itself contain a
	// credential. This row records only the fixed fact that no replay occurred.
	audit.MachineID = ""
	audit.Reason = ""
	audit.OK = false
	audit.Detail = operatorEnrollTokenCacheInvalidDetail
	if err := s.recordAuditTx(tx, audit); err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: record invalid operator enrollment cache audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return OperatorEnrollTokenCreateResult{}, fmt.Errorf("store: commit invalid operator enrollment cache audit: %w", err)
	}
	return OperatorEnrollTokenCreateResult{Audited: true},
		errors.New("store: operator enrollment idempotency cache is invalid")
}

func canonicalOperatorEnrollCacheTime(raw string) bool {
	parsed := parseTime(raw)
	return !parsed.IsZero() && fmtTime(parsed) == raw && parsed.Equal(parsed.UTC().Truncate(time.Second))
}

func validateOperatorEnrollTokenRejectionEvidence(tx dbTx, cached operatorCachedRequest,
	req OperatorEnrollTokenCreateRequest,
) (bool, error) {
	var originalRejectionAudits int
	err := tx.QueryRow(`SELECT COUNT(*) FROM audit_log
	 WHERE action=? AND machine_id IS NULL AND subject=? AND COALESCE(reason,'')=?
	   AND idempotency_key=? AND request_digest=? AND at=? AND outcome='failed'
	   AND COALESCE(detail,'')=?`,
		string(AuditEnrollToken), truncAudit(req.DisplayName, auditMaxReason),
		truncReason(req.Reason), req.IdempotencyKey, req.RequestDigest,
		cached.CreatedAt, cached.ErrorDetail.String).Scan(&originalRejectionAudits)
	if err != nil {
		return false, err
	}
	return originalRejectionAudits == 1, nil
}

func validateOperatorEnrollTokenSuccessEvidence(tx dbTx, receipt operatorEnrollTokenReceipt,
	req OperatorEnrollTokenCreateRequest,
) (bool, error) {
	var registryCreatedAt string
	err := tx.QueryRow(`SELECT created_at FROM machine_registry WHERE machine_id=?`,
		receipt.MachineID).Scan(&registryCreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if registryCreatedAt != fmtTime(receipt.CreatedAt) {
		return false, nil
	}

	var originalSuccessAudits int
	err = tx.QueryRow(`SELECT COUNT(*) FROM audit_log
	 WHERE action=? AND machine_id=? AND subject=? AND COALESCE(reason,'')=?
	   AND idempotency_key=? AND request_digest=? AND at=? AND outcome='ok'
	   AND COALESCE(detail,'') IN (?,?)`,
		string(AuditEnrollToken), receipt.MachineID, truncAudit(receipt.DisplayName, auditMaxReason),
		truncReason(req.Reason), req.IdempotencyKey, req.RequestDigest, fmtTime(receipt.CreatedAt),
		operatorEnrollTokenSuccessDetail(receipt), legacyEnrollTokenSuccessDetail(receipt)).Scan(&originalSuccessAudits)
	if err != nil {
		return false, err
	}
	return originalSuccessAudits == 1, nil
}

func decodeOperatorEnrollTokenReceipt(raw string) (operatorEnrollTokenReceipt, error) {
	var receipt operatorEnrollTokenReceipt
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	opening, err := dec.Token()
	if err != nil {
		return operatorEnrollTokenReceipt{}, err
	}
	if delim, ok := opening.(json.Delim); !ok || delim != '{' {
		return operatorEnrollTokenReceipt{}, errors.New("cached receipt is not a JSON object")
	}
	seen := make(map[string]bool, 6)
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return operatorEnrollTokenReceipt{}, err
		}
		name, ok := token.(string)
		if !ok {
			return operatorEnrollTokenReceipt{}, errors.New("cached receipt field name is not a string")
		}
		if seen[name] {
			return operatorEnrollTokenReceipt{}, fmt.Errorf("cached receipt has duplicate field %q", name)
		}
		seen[name] = true
		var dst any
		switch name {
		case "monitor_only":
			dst = &receipt.MonitorOnly
		case "machine_id":
			dst = &receipt.MachineID
		case "display_name":
			dst = &receipt.DisplayName
		case "created_at":
			dst = &receipt.CreatedAt
		case "expires_at":
			dst = &receipt.ExpiresAt
		case "ttl_seconds":
			dst = &receipt.TTLSeconds
		case "preview_digest":
			dst = &receipt.PreviewDigest
		default:
			return operatorEnrollTokenReceipt{}, fmt.Errorf("cached receipt has unknown field %q", name)
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return operatorEnrollTokenReceipt{}, fmt.Errorf("decode cached receipt field %q: %w", name, err)
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return operatorEnrollTokenReceipt{}, fmt.Errorf("cached receipt field %q cannot be null", name)
		}
		if err := json.Unmarshal(value, dst); err != nil {
			return operatorEnrollTokenReceipt{}, fmt.Errorf("decode cached receipt field %q: %w", name, err)
		}
	}
	closing, err := dec.Token()
	if err != nil {
		return operatorEnrollTokenReceipt{}, err
	}
	if delim, ok := closing.(json.Delim); !ok || delim != '}' {
		return operatorEnrollTokenReceipt{}, errors.New("cached receipt object did not close")
	}
	for _, required := range []string{
		"machine_id", "display_name", "created_at", "expires_at", "ttl_seconds", "preview_digest",
	} {
		if !seen[required] {
			return operatorEnrollTokenReceipt{}, fmt.Errorf("cached receipt is missing field %q", required)
		}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return operatorEnrollTokenReceipt{}, errors.New("cached receipt contains trailing JSON")
		}
		return operatorEnrollTokenReceipt{}, err
	}
	return receipt, nil
}

func validateOperatorEnrollTokenReceipt(receipt operatorEnrollTokenReceipt, req OperatorEnrollTokenCreateRequest,
	cachedCreatedAt string,
) error {
	if receipt.MonitorOnly != req.MonitorOnly || receipt.MachineID == "" || receipt.DisplayName != req.DisplayName ||
		receipt.TTLSeconds != req.TTLSeconds || receipt.PreviewDigest != req.PreviewDigest ||
		!canonicalOperatorTime(receipt.CreatedAt) ||
		!canonicalOperatorTime(receipt.ExpiresAt) ||
		fmtTime(receipt.CreatedAt) != cachedCreatedAt ||
		!receipt.ExpiresAt.Equal(receipt.CreatedAt.Add(time.Duration(receipt.TTLSeconds)*time.Second)) {
		return errors.New("store: cached operator enrollment receipt is inconsistent")
	}
	return nil
}

func operatorEnrollTokenSuccessDetail(receipt operatorEnrollTokenReceipt) string {
	return enrollTokenSuccessLine(receipt, ", ")
}

func enrollTokenSuccessLine(receipt operatorEnrollTokenReceipt, separator string) string {
	prefix := ""
	if receipt.MonitorOnly {
		prefix = "monitor_only=true; "
	}
	return prefix + fmt.Sprintf("machine_id=%s%sttl=%ds%sexpires_at=%s",
		receipt.MachineID, separator, receipt.TTLSeconds, separator, fmtTime(receipt.ExpiresAt))
}

func freshOperatorEnrollTokenResult(receipt operatorEnrollTokenReceipt, token string) OperatorEnrollTokenCreateResult {
	return OperatorEnrollTokenCreateResult{MonitorOnly: receipt.MonitorOnly,
		MachineID: receipt.MachineID, DisplayName: receipt.DisplayName,
		CreatedAt: receipt.CreatedAt, ExpiresAt: receipt.ExpiresAt, TTLSeconds: receipt.TTLSeconds,
		PreviewDigest:   receipt.PreviewDigest,
		EnrollmentToken: token, SecretAvailable: true, Audited: true,
	}
}

func redactedOperatorEnrollTokenResult(receipt operatorEnrollTokenReceipt) OperatorEnrollTokenCreateResult {
	return OperatorEnrollTokenCreateResult{MonitorOnly: receipt.MonitorOnly,
		MachineID: receipt.MachineID, DisplayName: receipt.DisplayName,
		CreatedAt: receipt.CreatedAt, ExpiresAt: receipt.ExpiresAt, TTLSeconds: receipt.TTLSeconds,
		PreviewDigest: receipt.PreviewDigest,
		Replayed:      true, RecoveryRequired: true,
		RecoveryAction: OperatorEnrollTokenRecoveryRevokeAndReissue,
	}
}

func enrollmentExecutionMode(monitor bool) string {
	if monitor {
		return "monitor_only"
	}
	return "managed"
}
