package operator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

type DeviceSyncPreviewRequest struct {
	MachineID               string
	ExecutionTimeoutSeconds int
}

type DeviceSyncPreviewResult = store.OperatorDeviceSyncPreviewResult

type DeviceSyncRequest struct {
	MachineID               string
	ExecutionTimeoutSeconds int
	ConfirmDisplayName      string
	PreviewDigest           string
	Reason                  string
	IdempotencyKey          string
	Actor                   Actor
}

type DeviceSyncResult = store.OperatorDeviceSyncResult

func (s *Service) PreviewDeviceSync(req DeviceSyncPreviewRequest) (DeviceSyncPreviewResult, error) {
	return s.store.PreviewOperatorDeviceSync(req.MachineID, req.ExecutionTimeoutSeconds)
}

// CreateDeviceSync is the one service boundary the Web, JSON and
// stopped-service CLI adapters share. The Store owns the preview, the fixed
// spec, the job and the audit; this layer only derives the request digest and
// the creator, and records a transport audit when the Store did not.
func (s *Service) CreateDeviceSync(req DeviceSyncRequest) (DeviceSyncResult, error) {
	digest := DeviceSyncSemanticDigest(req)
	auditBase := auditFromActor(req.Actor)
	auditBase.Reason = req.Reason
	auditBase.IdempotencyKey = req.IdempotencyKey
	auditBase.RequestDigest = digest
	result, err := s.store.ApplyOperatorDeviceSync(store.OperatorDeviceSyncRequest{
		MachineID: req.MachineID, ExecutionTimeout: req.ExecutionTimeoutSeconds,
		ConfirmDisplayName: req.ConfirmDisplayName, PreviewDigest: req.PreviewDigest,
		Reason: req.Reason, IdempotencyKey: req.IdempotencyKey, RequestDigest: digest,
		CreatedBy: diagnosticNoopCreatedBy(req.Actor), Audit: auditBase,
	})

	entry := auditFromActor(req.Actor)
	entry.Action = store.AuditDeviceSync
	entry.MachineID, entry.Subject = req.MachineID, req.MachineID
	entry.Reason, entry.IdempotencyKey, entry.RequestDigest = req.Reason, req.IdempotencyKey, digest
	entry.OK = err == nil
	if result.DisplayName != "" {
		entry.Subject = result.DisplayName
	}
	if err != nil {
		entry.Detail = err.Error()
		var rejection *store.OperatorRequestError
		if errors.As(err, &rejection) && rejection.Replayed {
			entry.Detail = store.OperatorIdempotencyReplayPrefix + replayedDecisionPrefix + entry.Detail
		}
		if errors.Is(err, store.ErrIdempotencyConflict) {
			entry.Detail = idempotencyConflictPrefix + entry.Detail
		}
	} else if result.Replayed {
		entry.Detail = store.OperatorIdempotencyReplayPrefix + "replayed"
	}
	alreadyAudited := result.Audited
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) {
		alreadyAudited = rejection.Audited
	}
	if !alreadyAudited {
		if auditErr := s.store.RecordAudit(entry); auditErr != nil {
			log.Printf("operator device sync audit write failed subject=%s: %v", entry.Subject, auditErr)
		}
	}
	return result, err
}

func DeviceSyncSemanticDigest(req DeviceSyncRequest) string {
	body := struct {
		MachineID               string `json:"machine_id"`
		ExecutionTimeoutSeconds int    `json:"execution_timeout_seconds"`
		ConfirmDisplayName      string `json:"confirm_display_name"`
		PreviewDigest           string `json:"preview_digest"`
		Reason                  string `json:"reason"`
	}{req.MachineID, req.ExecutionTimeoutSeconds, req.ConfirmDisplayName, req.PreviewDigest, req.Reason}
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}
