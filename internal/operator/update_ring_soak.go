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

// ErrInvalidUpdateRingSoak marks a soak change that never reached the
// Store: a ring other than Stable, or a wait outside 1 to 10 business days.
var ErrInvalidUpdateRingSoak = errors.New("operator: invalid update ring soak")

type UpdateRingSoakPreviewRequest struct {
	Ring         string
	BusinessDays int
	Reason       string
}

type UpdateRingSoakPreviewResult = store.UpdateRingSoakPreview

type UpdateRingSoakRequest struct {
	Ring             string
	BusinessDays     int
	Reason           string
	ExpectedRevision *int64
	PreviewDigest    string
	IdempotencyKey   string
	Actor            Actor
}

type UpdateRingSoakResult = store.UpdateRingSoakResult

func validUpdateRingSoakTarget(ring string, days int) error {
	if ring != "canary" && ring != "stable" {
		return ErrUnknownUpdateRing
	}
	if ring != "stable" {
		return fmt.Errorf("%w: only the stable ring waits after another ring", ErrInvalidUpdateRingSoak)
	}
	if days < store.UpdateRingSoakMinDays || days > store.UpdateRingSoakMaxDays {
		return fmt.Errorf("%w: business_days must be %d to %d", ErrInvalidUpdateRingSoak,
			store.UpdateRingSoakMinDays, store.UpdateRingSoakMaxDays)
	}
	return nil
}

func updateRingSoakStoreError(err error) error {
	switch {
	case errors.Is(err, store.ErrUnknownUpdateRing):
		return ErrUnknownUpdateRing
	case errors.Is(err, store.ErrUpdateRingSoakStableOnly), errors.Is(err, store.ErrUpdateRingSoakRange):
		return fmt.Errorf("%w: %v", ErrInvalidUpdateRingSoak, err)
	}
	return err
}

func (s *Service) PreviewUpdateRingSoak(req UpdateRingSoakPreviewRequest) (UpdateRingSoakPreviewResult, error) {
	if err := validUpdateRingSoakTarget(req.Ring, req.BusinessDays); err != nil {
		return UpdateRingSoakPreviewResult{}, err
	}
	preview, err := s.store.PreviewUpdateRingSoak(req.Ring, req.BusinessDays, req.Reason)
	return preview, updateRingSoakStoreError(err)
}

// ApplyUpdateRingSoak changes how many business days Stable waits after
// Canary. The audit row records who changed it and why.
func (s *Service) ApplyUpdateRingSoak(req UpdateRingSoakRequest) (UpdateRingSoakResult, error) {
	if err := validUpdateRingSoakTarget(req.Ring, req.BusinessDays); err != nil {
		return UpdateRingSoakResult{}, err
	}
	digest := UpdateRingSoakSemanticDigest(req)
	result, err := s.store.ApplyUpdateRingSoak(store.UpdateRingSoakRequest{
		Ring: req.Ring, BusinessDays: req.BusinessDays, Reason: req.Reason,
		ExpectedRevision: req.ExpectedRevision, PreviewDigest: req.PreviewDigest,
		IdempotencyKey: req.IdempotencyKey, RequestDigest: digest, Audit: auditFromActor(req.Actor),
	})
	err = updateRingSoakStoreError(err)

	alreadyAudited := result.Audited
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) {
		alreadyAudited = rejection.Audited
	}
	if !alreadyAudited {
		entry := auditFromActor(req.Actor)
		entry.Action, entry.Subject, entry.Reason = store.AuditRingSoak, req.Ring, req.Reason
		entry.IdempotencyKey, entry.RequestDigest, entry.OK = req.IdempotencyKey, digest, err == nil
		if err != nil {
			entry.Detail = err.Error()
		}
		if auditErr := s.store.RecordAudit(entry); auditErr != nil {
			log.Printf("operator update ring soak audit write failed ring=%s: %v", req.Ring, auditErr)
		}
	}
	return result, err
}

// UpdateRingSoakSemanticDigest binds an idempotency key to what was asked:
// the same key with another ring, wait, reason, revision or preview is a
// conflict, never a replay.
func UpdateRingSoakSemanticDigest(req UpdateRingSoakRequest) string {
	revision := int64(0)
	if req.ExpectedRevision != nil {
		revision = *req.ExpectedRevision
	}
	body := struct {
		Ring             string `json:"ring"`
		BusinessDays     int    `json:"business_days"`
		Reason           string `json:"reason"`
		ExpectedRevision int64  `json:"expected_revision"`
		PreviewDigest    string `json:"preview_digest"`
	}{req.Ring, req.BusinessDays, req.Reason, revision, req.PreviewDigest}
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// RecordUpdateRingSoakTransportRejection audits a soak form the Hub could
// not read. A malformed form has no canonical request, so it does not
// occupy its idempotency key.
func (s *Service) RecordUpdateRingSoakTransportRejection(ring string, actor Actor) error {
	entry := auditFromActor(actor)
	entry.Action, entry.Subject = store.AuditRingSoak, ring
	if ring != "canary" && ring != "stable" {
		entry.Subject = "update ring"
	}
	entry.Detail = store.OperatorTransportRejectionPrefix + "invalid update ring soak form"
	return s.store.RecordAudit(entry)
}
