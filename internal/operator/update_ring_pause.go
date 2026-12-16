package operator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// ErrInvalidUpdateRingPause marks a pause or resume request that never
// reached the Store: an unknown action, or no verified operator to record
// as the one who paused.
var ErrInvalidUpdateRingPause = errors.New("operator: invalid update ring pause")

type UpdateRingPausePreviewRequest struct {
	Ring   string
	Action string
	Reason string
}

type UpdateRingPausePreviewResult = store.UpdateRingPausePreview

type UpdateRingPauseRequest struct {
	Ring             string
	Action           string
	Reason           string
	ExpectedRevision *int64
	PreviewDigest    string
	IdempotencyKey   string
	Actor            Actor
}

type UpdateRingPauseResult = store.UpdateRingPauseResult

func validUpdateRingPauseTarget(ring, action string) error {
	if ring != "canary" && ring != "stable" {
		return ErrUnknownUpdateRing
	}
	if action != store.UpdateRingActionPause && action != store.UpdateRingActionResume {
		return fmt.Errorf("%w: action must be pause or resume", ErrInvalidUpdateRingPause)
	}
	return nil
}

func (s *Service) PreviewUpdateRingPause(req UpdateRingPausePreviewRequest) (UpdateRingPausePreviewResult, error) {
	if err := validUpdateRingPauseTarget(req.Ring, req.Action); err != nil {
		return UpdateRingPausePreviewResult{}, err
	}
	preview, err := s.store.PreviewUpdateRingPause(req.Ring, req.Action, req.Reason)
	if errors.Is(err, store.ErrUnknownUpdateRing) {
		return UpdateRingPausePreviewResult{}, ErrUnknownUpdateRing
	}
	return preview, err
}

// ApplyUpdateRingPause pauses or resumes a ring. A pause records the
// verified operator as the one who paused it, so the ring page and every
// refusal can say who to ask.
func (s *Service) ApplyUpdateRingPause(req UpdateRingPauseRequest) (UpdateRingPauseResult, error) {
	if err := validUpdateRingPauseTarget(req.Ring, req.Action); err != nil {
		return UpdateRingPauseResult{}, err
	}
	if req.Action == store.UpdateRingActionResume {
		req.Reason = ""
	}
	pausedBy := ""
	if req.Action == store.UpdateRingActionPause {
		by, err := updateRingPausedBy(req.Actor)
		if err != nil {
			return UpdateRingPauseResult{}, fmt.Errorf("%w: pausing a ring requires a verified operator", ErrInvalidUpdateRingPause)
		}
		pausedBy = by
	}
	digest := UpdateRingPauseSemanticDigest(req)
	audit := auditFromActor(req.Actor)
	result, err := s.store.ApplyUpdateRingPause(store.UpdateRingPauseRequest{
		Ring: req.Ring, Action: req.Action, Reason: req.Reason,
		ExpectedRevision: req.ExpectedRevision, PreviewDigest: req.PreviewDigest, PausedBy: pausedBy,
		IdempotencyKey: req.IdempotencyKey, RequestDigest: digest, Audit: audit,
	})
	if errors.Is(err, store.ErrUnknownUpdateRing) {
		err = ErrUnknownUpdateRing
	}

	alreadyAudited := result.Audited
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) {
		alreadyAudited = rejection.Audited
	}
	if !alreadyAudited {
		entry := auditFromActor(req.Actor)
		entry.Action, entry.Subject = store.AuditRingPause, req.Ring
		if req.Action == store.UpdateRingActionResume {
			entry.Action = store.AuditRingResume
		}
		entry.Reason = req.Reason
		entry.IdempotencyKey, entry.RequestDigest, entry.OK = req.IdempotencyKey, digest, err == nil
		if err != nil {
			entry.Detail = err.Error()
		}
		if auditErr := s.store.RecordAudit(entry); auditErr != nil {
			log.Printf("operator update ring %s audit write failed ring=%s: %v", req.Action, req.Ring, auditErr)
		}
	}
	return result, err
}

// UpdateRingPauseSemanticDigest binds an idempotency key to what was asked:
// the same key with another ring, action, reason, revision or preview is a
// conflict, never a replay.
func UpdateRingPauseSemanticDigest(req UpdateRingPauseRequest) string {
	revision := int64(0)
	if req.ExpectedRevision != nil {
		revision = *req.ExpectedRevision
	}
	body := struct {
		Ring             string `json:"ring"`
		Action           string `json:"action"`
		Reason           string `json:"reason"`
		ExpectedRevision int64  `json:"expected_revision"`
		PreviewDigest    string `json:"preview_digest"`
	}{req.Ring, req.Action, req.Reason, revision, req.PreviewDigest}
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// RecordUpdateRingPauseTransportRejection audits a pause or resume form the
// Hub could not read. A malformed form has no canonical request, so it does
// not occupy its idempotency key.
func (s *Service) RecordUpdateRingPauseTransportRejection(action, ring string, actor Actor) error {
	entry := auditFromActor(actor)
	entry.Action = store.AuditRingPause
	if action == store.UpdateRingActionResume {
		entry.Action = store.AuditRingResume
	}
	entry.Subject = ring
	if ring != "canary" && ring != "stable" {
		entry.Subject = "update ring"
	}
	entry.Detail = store.OperatorTransportRejectionPrefix + "invalid update ring " + action + " form"
	return s.store.RecordAudit(entry)
}

// updateRingPausedBy names who paused a ring the way people know them: the
// verified account name or tailnet login, which the ring page and the
// refusals show so others know who to ask. The stable subject stays in the
// audit row; it is the fallback when the verified request carries no name.
func updateRingPausedBy(actor Actor) (string, error) {
	by, err := deploymentCreatedBy(actor)
	if err != nil {
		return "", err
	}
	if actor.SourceKind != SourceKindDirectDBCLI && actor.WhoUser != "" && validDeploymentText(actor.WhoUser, 200, false) {
		return actor.WhoUser, nil
	}
	return by, nil
}
