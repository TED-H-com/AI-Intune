package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
)

// Ring pause and resume. A paused ring opens no batch: creating a deployment
// in it, Continue, skip failed batch and retry are refused, and a running
// deployment in it stops at its next batch boundary with the ring's reason.
// Jobs already sent are never recalled, because the Agent pulls by machine
// and a recall would race a half-done install. Resume only clears the flag:
// every deployment the pause stopped stays paused until someone continues it,
// because its facts may have changed while it waited.

const (
	UpdateRingActionPause  = "pause"
	UpdateRingActionResume = "resume"

	// DeploymentPauseRing is a boundary pause written because the
	// deployment's ring was paused when its next batch was due. The ring's
	// reason is copied into the boundary row, so the deployment page shows
	// why without reading the ring.
	DeploymentPauseRing = "ring_paused"

	OperatorCodeRingPaused              = "RING_PAUSED"
	OperatorCodeUpdateRingAlreadyPaused = "UPDATE_RING_ALREADY_PAUSED"
	OperatorCodeUpdateRingNotPaused     = "UPDATE_RING_NOT_PAUSED"
	OperatorCodeUpdateRingPreviewStale  = "UPDATE_RING_PREVIEW_STALE"

	updateRingPauseVersion = "v1"
)

var (
	// ErrRingPaused says a deployment step would open a batch in a paused
	// ring. Errors carrying it are *RingPausedError, which names the pause.
	ErrRingPaused                = errors.New("store: update ring is paused")
	ErrUpdateRingAlreadyPaused   = errors.New("store: update ring is already paused")
	ErrUpdateRingNotPaused       = errors.New("store: update ring is not paused")
	ErrUpdateRingPreviewStale    = errors.New("store: update ring preview is stale")
	ErrUnknownUpdateRingAction   = errors.New("store: update ring action must be pause or resume")
	errUpdateRingPauseIncoherent = errors.New("store: update ring pause columns are incoherent")
)

// RingPausedError names the pause that refused a deployment step.
type RingPausedError struct {
	RingID   string
	PausedBy string
	PausedAt time.Time
	Reason   string
}

func (e *RingPausedError) Error() string {
	return fmt.Sprintf("store: the %s ring was paused by %s at %s: %s",
		e.RingID, e.PausedBy, fmtTime(e.PausedAt), e.Reason)
}

func (e *RingPausedError) Unwrap() error { return ErrRingPaused }

type updateRingQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// ringOpenAllowedTx refuses opening a batch in a paused ring. It reads the
// ring row in the caller's writer transaction, so a pause committed before
// the batch opens is always seen.
func ringOpenAllowedTx(q updateRingQuerier, ringID string) error {
	ring, err := updateRingTx(q, ringID)
	if err != nil {
		return err
	}
	if !ring.Paused {
		return nil
	}
	return &RingPausedError{RingID: ring.RingID, PausedBy: ring.PausedBy, PausedAt: *ring.PausedAt, Reason: ring.PauseReason}
}

func updateRingTx(q updateRingQuerier, ringID string) (UpdateRing, error) {
	if ringID != "canary" && ringID != "stable" {
		return UpdateRing{}, ErrUnknownUpdateRing
	}
	ring, err := scanUpdateRing(q.QueryRow(`SELECT ring_id,ordinal,soak_business_days,paused,paused_at,paused_by,pause_reason,revision,updated_at
	 FROM update_rings WHERE ring_id=?`, ringID))
	if errors.Is(err, sql.ErrNoRows) {
		return UpdateRing{}, fmt.Errorf("store: update ring %q has no row", ringID)
	}
	if err != nil {
		return UpdateRing{}, err
	}
	if ring.Paused && (ring.PausedAt == nil || ring.PausedBy == "" || ring.PauseReason == "") {
		return UpdateRing{}, errUpdateRingPauseIncoherent
	}
	return ring, nil
}

// UpdateRingDeployment is one deployment a ring pause or resume touches.
type UpdateRingDeployment struct {
	DeploymentID string `json:"deployment_id"`
	State        string `json:"state"`
	OpenedBatch  int    `json:"opened_batch"`
	TotalBatches int    `json:"total_batches"`
	// JobsRunning counts jobs already sent that have not ended. A pause does
	// not recall them; they finish as they are.
	JobsRunning int `json:"jobs_running"`
}

// UpdateRingPausePreview is what a pause or resume would do, read now.
type UpdateRingPausePreview struct {
	Ring     string     `json:"ring"`
	Action   string     `json:"action"`
	Paused   bool       `json:"paused"`
	PausedAt *time.Time `json:"paused_at,omitempty"`
	PausedBy string     `json:"paused_by,omitempty"`
	// PauseReason is the current pause's reason; Reason is the new one a
	// pause would record.
	PauseReason string `json:"pause_reason,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Revision    int64  `json:"revision"`
	// Deployments are, for a pause, the ring's running deployments, which stop
	// before their next batch; for a resume, the deployments the pause
	// stopped, which stay paused until each is continued.
	Deployments   []UpdateRingDeployment `json:"deployments"`
	Allowed       bool                   `json:"allowed"`
	Blockers      []string               `json:"blockers"`
	PreviewedAt   time.Time              `json:"previewed_at"`
	PreviewDigest string                 `json:"preview_digest"`
}

// UpdateRingPauseRequest applies a previewed pause or resume.
type UpdateRingPauseRequest struct {
	Ring             string
	Action           string
	Reason           string
	ExpectedRevision *int64
	PreviewDigest    string
	// PausedBy is the verified operator, recorded on the ring for a pause.
	PausedBy       string
	IdempotencyKey string
	RequestDigest  string
	Audit          AuditEntry
}

// UpdateRingPauseResult is the receipt of a pause or resume.
type UpdateRingPauseResult struct {
	Ring        string                 `json:"ring"`
	Action      string                 `json:"action"`
	Paused      bool                   `json:"paused"`
	PausedAt    *time.Time             `json:"paused_at,omitempty"`
	PausedBy    string                 `json:"paused_by,omitempty"`
	Reason      string                 `json:"reason,omitempty"`
	Revision    int64                  `json:"revision"`
	AppliedAt   time.Time              `json:"applied_at"`
	Deployments []UpdateRingDeployment `json:"deployments"`
	// PreviewDigest is the preview this write applied.
	PreviewDigest string `json:"preview_digest"`
	Replayed      bool   `json:"replayed"`
	Audited       bool   `json:"-"`
}

func validUpdateRingAction(action string) bool {
	return action == UpdateRingActionPause || action == UpdateRingActionResume
}

// PreviewUpdateRingPause reads what pausing or resuming a ring would do.
// A pause needs a reason; the preview checks it so the review page never
// offers a write that would be refused for it.
func (s *Store) PreviewUpdateRingPause(ringID, action, reason string) (UpdateRingPausePreview, error) {
	if !validUpdateRingAction(action) {
		return UpdateRingPausePreview{}, ErrUnknownUpdateRingAction
	}
	if action == UpdateRingActionPause {
		var err error
		if reason, err = boundedtext.Reason(reason); err != nil || reason == "" {
			return UpdateRingPausePreview{}, operatorError(OperatorCodeReasonRequired, updateRingReasonDetail)
		}
	} else {
		reason = ""
	}
	ring, err := updateRingTx(s.rdb, ringID)
	if err != nil {
		return UpdateRingPausePreview{}, err
	}
	deployments, err := updateRingDeploymentsFor(s.rdb, ringID, action)
	if err != nil {
		return UpdateRingPausePreview{}, err
	}
	preview := UpdateRingPausePreview{
		Ring: ring.RingID, Action: action, Paused: ring.Paused, PausedBy: ring.PausedBy,
		PauseReason: ring.PauseReason, Reason: reason, Revision: ring.Revision,
		Deployments: deployments, Blockers: []string{}, PreviewedAt: s.now().UTC().Truncate(time.Second),
	}
	if ring.PausedAt != nil {
		at := ring.PausedAt.UTC()
		preview.PausedAt = &at
	}
	if action == UpdateRingActionPause && ring.Paused {
		preview.Blockers = append(preview.Blockers, "ring_already_paused")
	}
	if action == UpdateRingActionResume && !ring.Paused {
		preview.Blockers = append(preview.Blockers, "ring_not_paused")
	}
	preview.Allowed = len(preview.Blockers) == 0
	preview.PreviewDigest = updateRingPauseDigest(ring, action, reason)
	return preview, nil
}

const updateRingReasonDetail = "reason is required to pause a ring, cannot start or end with spaces, and must be at most 500 characters."

// ApplyUpdateRingPause pauses or resumes a ring. It is guarded by the ring's
// revision and the preview digest, keyed for replay, and audited in the
// same transaction as the change.
func (s *Store) ApplyUpdateRingPause(req UpdateRingPauseRequest) (UpdateRingPauseResult, error) {
	if !validUpdateRingAction(req.Action) {
		return UpdateRingPauseResult{}, ErrUnknownUpdateRingAction
	}
	if req.Ring != "canary" && req.Ring != "stable" {
		return UpdateRingPauseResult{}, ErrUnknownUpdateRing
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 200 {
		return UpdateRingPauseResult{}, operatorError(OperatorCodeIdempotencyKeyRequired,
			"Idempotency-Key is required and must be at most 200 bytes.")
	}
	if req.RequestDigest == "" {
		return UpdateRingPauseResult{}, operatorError(OperatorCodeRequestDigestRequired,
			"The request body digest is required.")
	}
	operation := "update-ring-" + req.Action + ":" + updateRingPauseVersion + ":" + req.Ring
	audit := req.Audit
	audit.Action, audit.Subject = AuditRingPause, req.Ring
	if req.Action == UpdateRingActionResume {
		audit.Action = AuditRingResume
	}
	if req.Action == UpdateRingActionPause {
		audit.Reason = req.Reason
	}
	audit.IdempotencyKey, audit.RequestDigest = req.IdempotencyKey, req.RequestDigest
	tx, err := s.beginWrite(context.Background(), "apply_update_ring_"+req.Action)
	if err != nil {
		return UpdateRingPauseResult{}, fmt.Errorf("store: begin update ring %s: %w", req.Action, err)
	}
	defer tx.Rollback()
	writerNow := s.now().UTC().Truncate(time.Second)
	audit.At = writerNow

	replayed, rejection, err := s.policyIdempotency(tx, req.IdempotencyKey, operation,
		req.RequestDigest, &audit, func(raw string) (any, error) {
			var result UpdateRingPauseResult
			if err := json.Unmarshal([]byte(raw), &result); err != nil {
				return nil, err
			}
			if result.Ring != req.Ring || result.Action != req.Action ||
				result.Paused != (req.Action == UpdateRingActionPause) ||
				result.PreviewDigest != req.PreviewDigest || result.AppliedAt.IsZero() ||
				result.Revision < 2 || result.Deployments == nil || result.Replayed {
				return nil, errors.New("cached update ring receipt is invalid")
			}
			return result, nil
		}, updateRingReplayDetail(req.Action))
	if err != nil {
		return UpdateRingPauseResult{}, err
	}
	if rejection != nil {
		return UpdateRingPauseResult{}, rejection
	}
	if replayed != nil {
		result := replayed.(UpdateRingPauseResult)
		result.Replayed, result.Audited = true, true
		return result, nil
	}

	reject := func(code, detail string) error {
		return s.policyReject(tx, req.IdempotencyKey, operation, req.RequestDigest, &audit, code, detail)
	}
	reason := ""
	if req.Action == UpdateRingActionPause {
		trimmed, reasonErr := boundedtext.Reason(req.Reason)
		if reasonErr != nil || trimmed == "" || trimmed != req.Reason {
			return UpdateRingPauseResult{}, reject(OperatorCodeReasonRequired, updateRingReasonDetail)
		}
		reason = trimmed
		if strings.TrimSpace(req.PausedBy) == "" || len(req.PausedBy) > 256 {
			return UpdateRingPauseResult{}, errors.New("store: ring pause needs the verified operator who paused it")
		}
	}
	ring, err := updateRingTx(tx, req.Ring)
	if err != nil {
		return UpdateRingPauseResult{}, err
	}
	if req.Action == UpdateRingActionPause && ring.Paused {
		return UpdateRingPauseResult{}, reject(OperatorCodeUpdateRingAlreadyPaused, updateRingAlreadyPausedDetail)
	}
	if req.Action == UpdateRingActionResume && !ring.Paused {
		return UpdateRingPauseResult{}, reject(OperatorCodeUpdateRingNotPaused, updateRingNotPausedDetail)
	}
	if req.ExpectedRevision == nil {
		return UpdateRingPauseResult{}, reject(OperatorCodePreconditionRequired,
			"expected_revision is required. Preview again.")
	}
	if req.PreviewDigest == "" || *req.ExpectedRevision != ring.Revision ||
		req.PreviewDigest != updateRingPauseDigest(ring, req.Action, reason) {
		return UpdateRingPauseResult{}, reject(OperatorCodeUpdateRingPreviewStale, updateRingPreviewStaleDetail)
	}

	var update sql.Result
	if req.Action == UpdateRingActionPause {
		update, err = tx.Exec(`UPDATE update_rings
	 SET paused=1,paused_at=?,paused_by=?,pause_reason=?,revision=revision+1,updated_at=?
	 WHERE ring_id=? AND revision=? AND paused=0`,
			fmtTime(writerNow), req.PausedBy, reason, fmtTime(writerNow), ring.RingID, ring.Revision)
	} else {
		update, err = tx.Exec(`UPDATE update_rings
	 SET paused=0,paused_at=NULL,paused_by=NULL,pause_reason=NULL,revision=revision+1,updated_at=?
	 WHERE ring_id=? AND revision=? AND paused=1`, fmtTime(writerNow), ring.RingID, ring.Revision)
	}
	if err != nil {
		return UpdateRingPauseResult{}, fmt.Errorf("store: %s update ring: %w", req.Action, err)
	}
	if changed, err := update.RowsAffected(); err != nil || changed != 1 {
		return UpdateRingPauseResult{}, fmt.Errorf("store: %s update ring changed %d rows; want 1 (%v)", req.Action, changed, err)
	}
	deployments, err := updateRingDeploymentsFor(tx, ring.RingID, req.Action)
	if err != nil {
		return UpdateRingPauseResult{}, err
	}
	result := UpdateRingPauseResult{
		Ring: ring.RingID, Action: req.Action, Paused: req.Action == UpdateRingActionPause,
		Revision: ring.Revision + 1, AppliedAt: writerNow, Deployments: deployments,
		PreviewDigest: req.PreviewDigest,
	}
	kind, detail := HubUpdateRingResumed, fmt.Sprintf("ring=%s revision=%d still_paused_deployments=%d",
		ring.RingID, result.Revision, len(deployments))
	if result.Paused {
		at := writerNow
		result.PausedAt, result.PausedBy, result.Reason = &at, req.PausedBy, reason
		kind, detail = HubUpdateRingPaused, fmt.Sprintf("ring=%s revision=%d running_deployments=%d reason=%s",
			ring.RingID, result.Revision, len(deployments), reason)
	}
	if _, err := tx.Exec(`INSERT INTO hub_events (at,kind,detail) VALUES (?,?,?)`,
		fmtTime(writerNow), kind, detail); err != nil {
		return UpdateRingPauseResult{}, fmt.Errorf("store: record update ring %s event: %w", req.Action, err)
	}
	if err := s.policyCommitDetail(tx, req.IdempotencyKey, operation, req.RequestDigest, &audit, result,
		updateRingAuditDetail(result)); err != nil {
		return UpdateRingPauseResult{}, err
	}
	result.Audited = true
	return result, nil
}

const (
	updateRingAlreadyPausedDetail = "The ring is already paused. Resume it first to pause it again with another reason."
	updateRingNotPausedDetail     = "The ring is not paused, so there is nothing to resume."
	updateRingPreviewStaleDetail  = "The ring changed after the preview. Preview again."
)

func updateRingReplayDetail(action string) string {
	if action == UpdateRingActionPause {
		return "the ring was not paused again"
	}
	return "the ring was not resumed again"
}

func updateRingAuditDetail(result UpdateRingPauseResult) string {
	if result.Paused {
		return fmt.Sprintf("Ring %s paused. Running deployments stop before their next batch: %d. Jobs already sent keep running.",
			result.Ring, len(result.Deployments))
	}
	return fmt.Sprintf("Ring %s resumed. Deployments the pause stopped stay paused until each is continued: %d.",
		result.Ring, len(result.Deployments))
}

// updateRingPauseDigest binds a preview to the ring as it was read: its
// revision moves on every pause and resume, so any write in between makes
// the preview stale.
func updateRingPauseDigest(ring UpdateRing, action, reason string) string {
	body := struct {
		Version  string `json:"version"`
		Ring     string `json:"ring"`
		Action   string `json:"action"`
		Revision int64  `json:"revision"`
		Paused   bool   `json:"paused"`
		Reason   string `json:"reason"`
	}{updateRingPauseVersion, ring.RingID, action, ring.Revision, ring.Paused, reason}
	raw, _ := json.Marshal(body)
	return digestOf(string(raw))
}

// updateRingDeploymentsFor lists what a pause or resume touches. A pause
// touches the ring's running deployments; a resume lists the deployments
// the ring pause stopped, which stay paused.
func updateRingDeploymentsFor(q deploymentQueryRower, ringID, action string) ([]UpdateRingDeployment, error) {
	query := `SELECT p.deployment_id,p.state FROM deployments p
	 WHERE p.channel=? AND p.state=? ORDER BY p.created_at DESC, p.deployment_id`
	args := []any{ringID, DeploymentRunning}
	if action == UpdateRingActionResume {
		query = `SELECT p.deployment_id,p.state FROM deployments p
	 JOIN deployment_boundary_pauses b ON b.deployment_id=p.deployment_id
	 WHERE p.channel=? AND p.state=? AND b.kind=? ORDER BY p.created_at DESC, p.deployment_id`
		args = []any{ringID, DeploymentPaused, DeploymentPauseRing}
	}
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list update ring deployments: %w", err)
	}
	out := []UpdateRingDeployment{}
	for rows.Next() {
		var item UpdateRingDeployment
		if err := rows.Scan(&item.DeploymentID, &item.State); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: scan update ring deployment: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list update ring deployments: %w", err)
	}
	for i := range out {
		if err := q.QueryRow(`SELECT
	 COALESCE(MAX(CASE WHEN t.job_id IS NOT NULL THEN t.batch_no ELSE 0 END),0),
	 COALESCE(MAX(t.batch_no),0),
	 COUNT(CASE WHEN j.job_id IS NOT NULL AND j.state NOT IN (?,?,?,?,?) THEN 1 END)
	 FROM deployment_targets t LEFT JOIN jobs j ON j.job_id=t.job_id
	 WHERE t.deployment_id=?`,
			deploy.Succeeded, deploy.Failed, deploy.Rejected, deploy.LeaseExpired, deploy.ManualIntervention,
			out[i].DeploymentID).Scan(&out[i].OpenedBatch, &out[i].TotalBatches, &out[i].JobsRunning); err != nil {
			return nil, fmt.Errorf("store: count update ring deployment batches: %w", err)
		}
	}
	return out, nil
}
