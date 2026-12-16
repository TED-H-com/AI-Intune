package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/rollout"
)

// The soak is how many full business days Stable waits after the Canary
// deployment for the same version finished. Only the Stable row's setting
// is read. It cannot go below one day; the only way under it is an expedite
// for one version. Raising it never unlocks a promotion; lowering it can,
// and the preview says which version becomes eligible right away.

const (
	UpdateRingSoakMinDays = 1
	UpdateRingSoakMaxDays = 10

	OperatorCodeUpdateRingSoakUnchanged = "UPDATE_RING_SOAK_UNCHANGED"

	updateRingSoakVersion = "v1"
)

var (
	// ErrUpdateRingSoakStableOnly is a soak change for a ring other than
	// Stable. Canary has no ring before it to wait for.
	ErrUpdateRingSoakStableOnly = errors.New("store: only the stable ring has a soak")
	// ErrUpdateRingSoakRange is a soak outside 1 to 10 business days.
	ErrUpdateRingSoakRange = errors.New("store: soak must be 1 to 10 business days")
)

// UpdateRingSoakCandidate is the newest finished Canary OpenClaw version,
// judged by the promotion gate under the current and the new soak. The gate
// judges only this deployment, so it is the only version a soak change can
// unlock or hold back.
type UpdateRingSoakCandidate struct {
	DeploymentID     string    `json:"deployment_id"`
	Version          string    `json:"version"`
	ArtifactSHA256   string    `json:"artifact_sha256"`
	CanaryFinishedAt time.Time `json:"canary_finished_at"`
	// EarliestNow and EarliestNew are when the wait ends under each setting.
	EarliestNow time.Time `json:"earliest_now"`
	EarliestNew time.Time `json:"earliest_new"`
	AllowedNow  bool      `json:"allowed_now"`
	AllowedNew  bool      `json:"allowed_new"`
	// ReasonsNew are the gate's reasons under the new setting; empty when
	// the promotion would be allowed.
	ReasonsNew []string `json:"reasons_new"`
}

// UpdateRingSoakPreview is what a soak change would do, read now.
type UpdateRingSoakPreview struct {
	Ring            string                   `json:"ring"`
	BusinessDays    int                      `json:"business_days"`
	NewBusinessDays int                      `json:"new_business_days"`
	Reason          string                   `json:"reason"`
	Revision        int64                    `json:"revision"`
	Candidate       *UpdateRingSoakCandidate `json:"candidate,omitempty"`
	Allowed         bool                     `json:"allowed"`
	Blockers        []string                 `json:"blockers"`
	PreviewedAt     time.Time                `json:"previewed_at"`
	PreviewDigest   string                   `json:"preview_digest"`
}

// UpdateRingSoakRequest applies a previewed soak change.
type UpdateRingSoakRequest struct {
	Ring             string
	BusinessDays     int
	Reason           string
	ExpectedRevision *int64
	PreviewDigest    string
	IdempotencyKey   string
	RequestDigest    string
	Audit            AuditEntry
}

// UpdateRingSoakResult is the receipt of a soak change.
type UpdateRingSoakResult struct {
	Ring                 string    `json:"ring"`
	PreviousBusinessDays int       `json:"previous_business_days"`
	BusinessDays         int       `json:"business_days"`
	Reason               string    `json:"reason"`
	Revision             int64     `json:"revision"`
	AppliedAt            time.Time `json:"applied_at"`
	PreviewDigest        string    `json:"preview_digest"`
	Replayed             bool      `json:"replayed"`
	Audited              bool      `json:"-"`
}

const updateRingSoakReasonDetail = "reason is required to change how long Stable waits, cannot start or end with spaces, and must be at most 500 characters."

func validUpdateRingSoak(ringID string, days int) error {
	if ringID != "canary" && ringID != "stable" {
		return ErrUnknownUpdateRing
	}
	if ringID != "stable" {
		return ErrUpdateRingSoakStableOnly
	}
	if days < UpdateRingSoakMinDays || days > UpdateRingSoakMaxDays {
		return ErrUpdateRingSoakRange
	}
	return nil
}

// PreviewUpdateRingSoak reads what changing Stable's soak would do, and
// judges the newest finished Canary version under both settings.
func (s *Store) PreviewUpdateRingSoak(ringID string, days int, reason string) (UpdateRingSoakPreview, error) {
	return s.previewUpdateRingSoak(ringID, days, reason, hubCalendarLocation)
}

func (s *Store) previewUpdateRingSoak(ringID string, days int, reason string,
	loadLocation hubCalendarLocationLoader,
) (UpdateRingSoakPreview, error) {
	if err := validUpdateRingSoak(ringID, days); err != nil {
		return UpdateRingSoakPreview{}, err
	}
	reason, err := boundedtext.Reason(reason)
	if err != nil || reason == "" {
		return UpdateRingSoakPreview{}, operatorError(OperatorCodeReasonRequired, updateRingSoakReasonDetail)
	}
	ring, err := updateRingTx(s.rdb, ringID)
	if err != nil {
		return UpdateRingSoakPreview{}, err
	}
	now := s.now().UTC().Truncate(time.Second)
	preview := UpdateRingSoakPreview{
		Ring: ring.RingID, BusinessDays: ring.SoakBusinessDays, NewBusinessDays: days, Reason: reason,
		Revision: ring.Revision, Blockers: []string{}, PreviewedAt: now,
	}
	if days == ring.SoakBusinessDays {
		preview.Blockers = append(preview.Blockers, "soak_unchanged")
	}
	candidate, err := s.updateRingSoakCandidate(ring.SoakBusinessDays, days, now, loadLocation)
	if err != nil {
		return UpdateRingSoakPreview{}, err
	}
	preview.Candidate = candidate
	preview.Allowed = len(preview.Blockers) == 0
	preview.PreviewDigest = updateRingSoakDigest(ring, days, reason)
	return preview, nil
}

// updateRingSoakCandidate judges the newest finished Canary OpenClaw
// deployment under both settings. It is nil when there is none, when that
// deployment has not finished or cannot be judged, or when the Hub's
// calendar time zone cannot be read; the promotion page says why then.
func (s *Store) updateRingSoakCandidate(current, next int, now time.Time,
	loadLocation hubCalendarLocationLoader,
) (*UpdateRingSoakCandidate, error) {
	latest, found, err := latestCanaryOpenClawDeployment(s.rdb)
	if err != nil || !found || latest.State != DeploymentFinished || latest.FinishedAt == nil {
		return nil, err
	}
	var spec model.OpenClawSpec
	if json.Unmarshal([]byte(latest.Spec), &spec) != nil || spec.Kind != "openclaw" || spec.Artifact == nil ||
		!artifact.ValidSHA256Hex(spec.Artifact.SHA256) {
		return nil, nil
	}
	loc, err := loadLocation()
	if err != nil {
		return nil, nil
	}
	facts, err := s.PromoteFacts(spec.Version, spec.Artifact.SHA256, now)
	if err != nil {
		return nil, fmt.Errorf("store: read promote facts for the soak preview: %w", err)
	}
	if facts.Canary == nil {
		return nil, nil
	}
	waitFrom := facts.Canary.WaitFrom
	if waitFrom.IsZero() {
		waitFrom = facts.Canary.FinishedAt
	}
	facts.SoakBusinessDays = current
	before := rollout.PromoteGate(facts, now, loc)
	facts.SoakBusinessDays = next
	after := rollout.PromoteGate(facts, now, loc)
	reasons := after.Reasons
	if reasons == nil {
		reasons = []string{}
	}
	return &UpdateRingSoakCandidate{
		DeploymentID: latest.DeploymentID, Version: spec.Version, ArtifactSHA256: spec.Artifact.SHA256,
		CanaryFinishedAt: facts.Canary.FinishedAt.UTC(),
		EarliestNow:      rollout.EarliestAfterBusinessDays(waitFrom, current, loc).UTC(),
		EarliestNew:      rollout.EarliestAfterBusinessDays(waitFrom, next, loc).UTC(),
		AllowedNow:       before.Allowed, AllowedNew: after.Allowed, ReasonsNew: reasons,
	}, nil
}

// ApplyUpdateRingSoak changes how many business days Stable waits after
// Canary. It is guarded by the ring's revision and the preview digest, keyed
// for replay, and audited in the same transaction as the change.
func (s *Store) ApplyUpdateRingSoak(req UpdateRingSoakRequest) (UpdateRingSoakResult, error) {
	if err := validUpdateRingSoak(req.Ring, req.BusinessDays); err != nil {
		return UpdateRingSoakResult{}, err
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 200 {
		return UpdateRingSoakResult{}, operatorError(OperatorCodeIdempotencyKeyRequired,
			"Idempotency-Key is required and must be at most 200 bytes.")
	}
	if req.RequestDigest == "" {
		return UpdateRingSoakResult{}, operatorError(OperatorCodeRequestDigestRequired,
			"The request body digest is required.")
	}
	operation := "update-ring-soak:" + updateRingSoakVersion + ":" + req.Ring
	audit := req.Audit
	audit.Action, audit.Subject, audit.Reason = AuditRingSoak, req.Ring, req.Reason
	audit.IdempotencyKey, audit.RequestDigest = req.IdempotencyKey, req.RequestDigest
	tx, err := s.beginWrite(context.Background(), "apply_update_ring_soak")
	if err != nil {
		return UpdateRingSoakResult{}, fmt.Errorf("store: begin update ring soak: %w", err)
	}
	defer tx.Rollback()
	writerNow := s.now().UTC().Truncate(time.Second)
	audit.At = writerNow

	replayed, rejection, err := s.policyIdempotency(tx, req.IdempotencyKey, operation,
		req.RequestDigest, &audit, func(raw string) (any, error) {
			var result UpdateRingSoakResult
			if err := json.Unmarshal([]byte(raw), &result); err != nil {
				return nil, err
			}
			if result.Ring != req.Ring || result.BusinessDays != req.BusinessDays ||
				result.PreviewDigest != req.PreviewDigest || result.AppliedAt.IsZero() ||
				result.Revision < 2 || result.Replayed {
				return nil, errors.New("cached update ring soak receipt is invalid")
			}
			return result, nil
		}, "the soak was not changed again")
	if err != nil {
		return UpdateRingSoakResult{}, err
	}
	if rejection != nil {
		return UpdateRingSoakResult{}, rejection
	}
	if replayed != nil {
		result := replayed.(UpdateRingSoakResult)
		result.Replayed, result.Audited = true, true
		return result, nil
	}

	reject := func(code, detail string) error {
		return s.policyReject(tx, req.IdempotencyKey, operation, req.RequestDigest, &audit, code, detail)
	}
	reason, reasonErr := boundedtext.Reason(req.Reason)
	if reasonErr != nil || reason == "" || reason != req.Reason {
		return UpdateRingSoakResult{}, reject(OperatorCodeReasonRequired, updateRingSoakReasonDetail)
	}
	ring, err := updateRingTx(tx, req.Ring)
	if err != nil {
		return UpdateRingSoakResult{}, err
	}
	if ring.SoakBusinessDays == req.BusinessDays {
		return UpdateRingSoakResult{}, reject(OperatorCodeUpdateRingSoakUnchanged, updateRingSoakUnchangedDetail)
	}
	if req.ExpectedRevision == nil {
		return UpdateRingSoakResult{}, reject(OperatorCodePreconditionRequired,
			"expected_revision is required. Preview again.")
	}
	if req.PreviewDigest == "" || *req.ExpectedRevision != ring.Revision ||
		req.PreviewDigest != updateRingSoakDigest(ring, req.BusinessDays, reason) {
		return UpdateRingSoakResult{}, reject(OperatorCodeUpdateRingPreviewStale, updateRingPreviewStaleDetail)
	}
	update, err := tx.Exec(`UPDATE update_rings
	 SET soak_business_days=?,revision=revision+1,updated_at=?
	 WHERE ring_id=? AND revision=? AND soak_business_days=?`,
		req.BusinessDays, fmtTime(writerNow), ring.RingID, ring.Revision, ring.SoakBusinessDays)
	if err != nil {
		return UpdateRingSoakResult{}, fmt.Errorf("store: change update ring soak: %w", err)
	}
	if changed, err := update.RowsAffected(); err != nil || changed != 1 {
		return UpdateRingSoakResult{}, fmt.Errorf("store: change update ring soak changed %d rows; want 1 (%v)", changed, err)
	}
	result := UpdateRingSoakResult{
		Ring: ring.RingID, PreviousBusinessDays: ring.SoakBusinessDays, BusinessDays: req.BusinessDays,
		Reason: reason, Revision: ring.Revision + 1, AppliedAt: writerNow, PreviewDigest: req.PreviewDigest,
	}
	if _, err := tx.Exec(`INSERT INTO hub_events (at,kind,detail) VALUES (?,?,?)`, fmtTime(writerNow),
		HubUpdateRingSoakChanged, fmt.Sprintf("ring=%s revision=%d soak_business_days=%d previous=%d reason=%s",
			ring.RingID, result.Revision, result.BusinessDays, result.PreviousBusinessDays, reason)); err != nil {
		return UpdateRingSoakResult{}, fmt.Errorf("store: record update ring soak event: %w", err)
	}
	if err := s.policyCommitDetail(tx, req.IdempotencyKey, operation, req.RequestDigest, &audit, result,
		fmt.Sprintf("Stable now waits %d full business days after Canary before a promotion; it waited %d.",
			result.BusinessDays, result.PreviousBusinessDays)); err != nil {
		return UpdateRingSoakResult{}, err
	}
	result.Audited = true
	return result, nil
}

const updateRingSoakUnchangedDetail = "Stable already waits that many business days, so there is nothing to change."

// updateRingSoakDigest binds a preview to the ring as it was read: its
// revision moves on every pause, resume and soak change.
func updateRingSoakDigest(ring UpdateRing, days int, reason string) string {
	body := struct {
		Version  string `json:"version"`
		Ring     string `json:"ring"`
		Action   string `json:"action"`
		Revision int64  `json:"revision"`
		Current  int    `json:"current"`
		Days     int    `json:"days"`
		Reason   string `json:"reason"`
	}{updateRingSoakVersion, ring.RingID, "soak", ring.Revision, ring.SoakBusinessDays, days, reason}
	raw, _ := json.Marshal(body)
	return digestOf(string(raw))
}
