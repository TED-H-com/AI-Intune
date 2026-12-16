package operator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type CollectDiagnosticsPreviewRequest struct {
	MachineID               string
	ExecutionTimeoutSeconds int
}

type CollectDiagnosticsPreviewResult = store.OperatorCollectDiagnosticsPreviewResult

type CollectDiagnosticsRequest struct {
	MachineID               string
	ExecutionTimeoutSeconds int
	ConfirmDisplayName      string
	PreviewDigest           string
	Reason                  string
	IdempotencyKey          string
	Actor                   Actor
}

type CollectDiagnosticsResult = store.OperatorCollectDiagnosticsResult

func (s *Service) PreviewCollectDiagnostics(req CollectDiagnosticsPreviewRequest) (CollectDiagnosticsPreviewResult, error) {
	return s.store.PreviewOperatorCollectDiagnostics(req.MachineID, req.ExecutionTimeoutSeconds)
}

// CreateCollectDiagnostics is the one service boundary the Web, JSON and
// stopped-service CLI adapters share. The Store owns the preview, the fixed
// spec, the job and the audit; this layer only derives the request digest and
// the creator, and records a transport audit when the Store did not.
func (s *Service) CreateCollectDiagnostics(req CollectDiagnosticsRequest) (CollectDiagnosticsResult, error) {
	digest := CollectDiagnosticsSemanticDigest(req)
	auditBase := auditFromActor(req.Actor)
	auditBase.Reason = req.Reason
	auditBase.IdempotencyKey = req.IdempotencyKey
	auditBase.RequestDigest = digest
	result, err := s.store.ApplyOperatorCollectDiagnostics(store.OperatorCollectDiagnosticsRequest{
		MachineID: req.MachineID, ExecutionTimeout: req.ExecutionTimeoutSeconds,
		ConfirmDisplayName: req.ConfirmDisplayName, PreviewDigest: req.PreviewDigest,
		Reason: req.Reason, IdempotencyKey: req.IdempotencyKey, RequestDigest: digest,
		CreatedBy: diagnosticNoopCreatedBy(req.Actor), Audit: auditBase,
	})

	entry := auditFromActor(req.Actor)
	entry.Action = store.AuditCollectDiagnostics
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
			log.Printf("operator collect diagnostics audit write failed subject=%s: %v", entry.Subject, auditErr)
		}
	}
	return result, err
}

func CollectDiagnosticsSemanticDigest(req CollectDiagnosticsRequest) string {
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

// JobDiagnosticsResult is one collect-diagnostics job's bundle as the JSON API,
// the console and the CLI show it. Bundle and ReceivedAt are null until the
// Agent has sent the bundle.
type JobDiagnosticsResult struct {
	JobID       string                   `json:"job_id"`
	MachineID   string                   `json:"machine_id"`
	DisplayName string                   `json:"display_name"`
	State       string                   `json:"state"`
	Received    bool                     `json:"received"`
	ReceivedAt  *time.Time               `json:"received_at"`
	Bundle      *model.DiagnosticsBundle `json:"bundle"`
}

// JobDiagnostics reads the bundle of one collect-diagnostics job through the
// Store reader, which trusts only the job's own Agent under its lease.
func (s *Service) JobDiagnostics(jobID string) (JobDiagnosticsResult, error) {
	read, err := s.store.JobDiagnosticsBundle(jobID)
	if err != nil {
		return JobDiagnosticsResult{}, err
	}
	machine, err := s.store.GetMachine(read.MachineID)
	if err != nil {
		return JobDiagnosticsResult{}, fmt.Errorf("operator: read collect diagnostics machine: %w", err)
	}
	out := JobDiagnosticsResult{
		JobID: read.JobID, MachineID: read.MachineID, DisplayName: machine.DisplayName,
		State: string(read.State), Received: read.Received,
	}
	if read.Received {
		receivedAt, bundle := read.ReceivedAt.UTC(), read.Bundle
		out.ReceivedAt, out.Bundle = &receivedAt, &bundle
	}
	return out, nil
}
