package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const (
	operatorCollectDiagnosticsVersion         = "v1"
	operatorCollectDiagnosticsOperationPrefix = "collect-diagnostics-create:v1:"
	operatorCollectDiagnosticsCacheInvalid    = "operator collect diagnostics idempotency cache invalid; nothing was replayed"
	operatorCollectDiagnosticsRejectPrefix    = "operator collect diagnostics rejection code="
)

type OperatorCollectDiagnosticsBlocker string

const (
	OperatorCollectDiagnosticsBlockerRetired               OperatorCollectDiagnosticsBlocker = fixedActionBlockerRetired
	OperatorCollectDiagnosticsBlockerCapabilityUnconfirmed OperatorCollectDiagnosticsBlocker = "diagnostics_capability_unconfirmed"
	OperatorCollectDiagnosticsBlockerExecutionUnknown      OperatorCollectDiagnosticsBlocker = fixedActionBlockerExecutionUnknown
	OperatorCollectDiagnosticsBlockerExecutionDisabled     OperatorCollectDiagnosticsBlocker = fixedActionBlockerExecutionDisabled
	OperatorCollectDiagnosticsBlockerNonterminalJob        OperatorCollectDiagnosticsBlocker = fixedActionBlockerNonterminalJob
)

type OperatorCollectDiagnosticsImpact struct {
	Kind                        string                              `json:"kind"`
	ResourceKind                string                              `json:"resource_kind"`
	ResourceID                  string                              `json:"resource_id"`
	SpecDigest                  string                              `json:"spec_digest"`
	ExecutionTimeoutSeconds     int                                 `json:"execution_timeout_seconds"`
	ChangesMachineConfiguration bool                                `json:"changes_machine_configuration"`
	CreatesDesiredState         bool                                `json:"creates_desired_state"`
	CreatesJob                  bool                                `json:"creates_job"`
	DeliveryRequiresJobsEnabled bool                                `json:"delivery_requires_jobs_enabled"`
	JobsEnabled                 *bool                               `json:"jobs_enabled"`
	CollectDiagnosticsV1        *bool                               `json:"collect_diagnostics_v1"`
	LatestCheckinSentAt         *time.Time                          `json:"latest_checkin_sent_at"`
	LatestCheckinReceivedAt     *time.Time                          `json:"latest_checkin_received_at"`
	ActiveJobCount              int64                               `json:"active_job_count"`
	CurrentResourceRevision     deploy.Revision                     `json:"current_resource_revision"`
	PlannedRevision             deploy.Revision                     `json:"planned_revision"`
	Blockers                    []OperatorCollectDiagnosticsBlocker `json:"blockers"`
}

type OperatorCollectDiagnosticsPreviewResult struct {
	MachineID         string    `json:"machine_id"`
	DisplayName       string    `json:"display_name"`
	LifecycleRevision int64     `json:"lifecycle_revision"`
	PreviewedAt       time.Time `json:"previewed_at"`
	OperatorCollectDiagnosticsImpact
	JobWait
	PreviewDigest string `json:"preview_digest"`
}

// OperatorCollectDiagnosticsRequest is one operator's request to create a
// collect-diagnostics job.
type OperatorCollectDiagnosticsRequest = OperatorFixedActionRequest

type OperatorCollectDiagnosticsResult struct {
	MachineID         string          `json:"machine_id"`
	DisplayName       string          `json:"display_name"`
	CreatedBy         string          `json:"created_by"`
	DesiredID         string          `json:"desired_id"`
	JobID             string          `json:"job_id"`
	Revision          deploy.Revision `json:"revision"`
	CreatedAt         time.Time       `json:"created_at"`
	LifecycleRevision int64           `json:"lifecycle_revision"`
	OperatorCollectDiagnosticsImpact
	PreviewDigest string `json:"preview_digest"`
	Replayed      bool   `json:"replayed"`
	Audited       bool   `json:"-"`
}

type operatorCollectDiagnosticsReceipt struct {
	SchemaVersion     string          `json:"schema_version"`
	MachineID         string          `json:"machine_id"`
	DisplayName       string          `json:"display_name"`
	CreatedBy         string          `json:"created_by"`
	DesiredID         string          `json:"desired_id"`
	JobID             string          `json:"job_id"`
	Revision          deploy.Revision `json:"revision"`
	CreatedAt         time.Time       `json:"created_at"`
	LifecycleRevision int64           `json:"lifecycle_revision"`
	OperatorCollectDiagnosticsImpact
	PreviewDigest string `json:"preview_digest"`
}

var collectDiagnosticsAction = &fixedDeviceAction{
	noun:            "collect diagnostics",
	trace:           "operator_collect_diagnostics",
	version:         operatorCollectDiagnosticsVersion,
	operationPrefix: operatorCollectDiagnosticsOperationPrefix,
	cacheInvalid:    operatorCollectDiagnosticsCacheInvalid,
	rejectPrefix:    operatorCollectDiagnosticsRejectPrefix,

	jobKind:      model.CollectDiagnosticsJobKind,
	resourceKind: model.CollectDiagnosticsResourceKind,
	resourceID:   model.CollectDiagnosticsResourceID,
	specJSON:     model.CollectDiagnosticsSpecJSON,
	capability:   model.CollectDiagnosticsCapability,
	minTimeout:   model.CollectDiagnosticsMinTimeoutSeconds,
	maxTimeout:   model.CollectDiagnosticsMaxTimeoutSeconds,

	verificationRuleID:  model.CollectDiagnosticsVerificationRuleID,
	verificationCommand: model.CollectDiagnosticsVerificationCommand,
	verificationStdouts: model.CollectDiagnosticsVerificationStdouts,
	// The transcript is start, the bundle, then finish. Start and finish carry
	// the empty object; the middle event carries one valid bundle.
	eventPhases:       []string{"start", model.CollectDiagnosticsEventPhase, "finish"},
	eventPayloadValid: collectDiagnosticsEventPayloadValid,

	blockerCapability:         string(OperatorCollectDiagnosticsBlockerCapabilityUnconfirmed),
	codeBadTimeout:            OperatorCodeBadCollectDiagnosticsTimeout,
	codePreviewStale:          OperatorCodeCollectDiagnosticsPreviewStale,
	codeCapabilityUnconfirmed: OperatorCodeCollectDiagnosticsCapabilityUnconfirmed,
	refusedDetail:             "Collect diagnostics request refused.",
	canonicalDetail:           canonicalOperatorCollectDiagnosticsRejectionDetail,
	historicalDetail:          historicalOperatorCollectDiagnosticsRejectionDetail,
	successAuditFormat: "collect diagnostics job=%s desired=%s revision=%d timeout=%ds config_changed=false " +
		"capability=collect-diagnostics-v1 receipt_sha256=%x",
	publicImpact: func(impact fixedActionImpact) any { return operatorCollectDiagnosticsPublicImpact(impact) },
	encodeReceipt: func(receipt fixedActionReceipt) ([]byte, error) {
		return json.Marshal(operatorCollectDiagnosticsPublicReceipt(receipt))
	},
	decodeReceipt: func(raw string) (fixedActionReceipt, error) {
		receipt, err := decodeOperatorCollectDiagnosticsReceipt(raw)
		return receipt.fixed(), err
	},
}

func collectDiagnosticsEventPayloadValid(position int, payload string) bool {
	if position == 1 {
		_, err := model.DecodeDiagnosticsBundle([]byte(payload))
		return err == nil
	}
	return payload == `{}`
}

func operatorCollectDiagnosticsSpecDigest() string {
	return collectDiagnosticsAction.specDigest()
}

func (impact OperatorCollectDiagnosticsImpact) fixed() fixedActionImpact {
	return fixedActionImpact{
		Kind: impact.Kind, ResourceKind: impact.ResourceKind, ResourceID: impact.ResourceID,
		SpecDigest: impact.SpecDigest, ExecutionTimeoutSeconds: impact.ExecutionTimeoutSeconds,
		ChangesMachineConfiguration: impact.ChangesMachineConfiguration,
		CreatesDesiredState:         impact.CreatesDesiredState, CreatesJob: impact.CreatesJob,
		DeliveryRequiresJobsEnabled: impact.DeliveryRequiresJobsEnabled, JobsEnabled: impact.JobsEnabled,
		Capability: impact.CollectDiagnosticsV1, LatestCheckinSentAt: impact.LatestCheckinSentAt,
		LatestCheckinReceivedAt: impact.LatestCheckinReceivedAt, ActiveJobCount: impact.ActiveJobCount,
		CurrentResourceRevision: impact.CurrentResourceRevision, PlannedRevision: impact.PlannedRevision,
		Blockers: blockerStrings(impact.Blockers),
	}
}

func operatorCollectDiagnosticsPublicImpact(impact fixedActionImpact) OperatorCollectDiagnosticsImpact {
	return OperatorCollectDiagnosticsImpact{
		Kind: impact.Kind, ResourceKind: impact.ResourceKind, ResourceID: impact.ResourceID,
		SpecDigest: impact.SpecDigest, ExecutionTimeoutSeconds: impact.ExecutionTimeoutSeconds,
		ChangesMachineConfiguration: impact.ChangesMachineConfiguration,
		CreatesDesiredState:         impact.CreatesDesiredState, CreatesJob: impact.CreatesJob,
		DeliveryRequiresJobsEnabled: impact.DeliveryRequiresJobsEnabled, JobsEnabled: impact.JobsEnabled,
		CollectDiagnosticsV1: impact.Capability, LatestCheckinSentAt: impact.LatestCheckinSentAt,
		LatestCheckinReceivedAt: impact.LatestCheckinReceivedAt, ActiveJobCount: impact.ActiveJobCount,
		CurrentResourceRevision: impact.CurrentResourceRevision, PlannedRevision: impact.PlannedRevision,
		Blockers: typedBlockers[OperatorCollectDiagnosticsBlocker](impact.Blockers),
	}
}

func (receipt operatorCollectDiagnosticsReceipt) fixed() fixedActionReceipt {
	return fixedActionReceipt{
		SchemaVersion: receipt.SchemaVersion, MachineID: receipt.MachineID, DisplayName: receipt.DisplayName,
		CreatedBy: receipt.CreatedBy, DesiredID: receipt.DesiredID, JobID: receipt.JobID,
		Revision: receipt.Revision, CreatedAt: receipt.CreatedAt, LifecycleRevision: receipt.LifecycleRevision,
		Impact: receipt.OperatorCollectDiagnosticsImpact.fixed(), PreviewDigest: receipt.PreviewDigest,
	}
}

func operatorCollectDiagnosticsPublicReceipt(receipt fixedActionReceipt) operatorCollectDiagnosticsReceipt {
	return operatorCollectDiagnosticsReceipt{
		SchemaVersion: receipt.SchemaVersion, MachineID: receipt.MachineID, DisplayName: receipt.DisplayName,
		CreatedBy: receipt.CreatedBy, DesiredID: receipt.DesiredID, JobID: receipt.JobID,
		Revision: receipt.Revision, CreatedAt: receipt.CreatedAt, LifecycleRevision: receipt.LifecycleRevision,
		OperatorCollectDiagnosticsImpact: operatorCollectDiagnosticsPublicImpact(receipt.Impact),
		PreviewDigest:                    receipt.PreviewDigest,
	}
}

func decodeOperatorCollectDiagnosticsReceipt(raw string) (operatorCollectDiagnosticsReceipt, error) {
	var receipt operatorCollectDiagnosticsReceipt
	err := decodeCanonicalFixedActionReceipt("collect diagnostics", raw, &receipt)
	return receipt, err
}

// PreviewOperatorCollectDiagnostics reads the facts an operator confirms
// before a collect-diagnostics job is created.
func (s *Store) PreviewOperatorCollectDiagnostics(machineID string, timeoutSeconds int) (OperatorCollectDiagnosticsPreviewResult, error) {
	preview, err := s.previewFixedAction(collectDiagnosticsAction, machineID, timeoutSeconds)
	if err != nil {
		return OperatorCollectDiagnosticsPreviewResult{}, err
	}
	wait, err := s.jobWait(machineID, preview.PreviewedAt)
	if err != nil {
		return OperatorCollectDiagnosticsPreviewResult{}, err
	}
	return OperatorCollectDiagnosticsPreviewResult{
		MachineID: preview.MachineID, DisplayName: preview.DisplayName,
		LifecycleRevision: preview.LifecycleRevision, PreviewedAt: preview.PreviewedAt,
		OperatorCollectDiagnosticsImpact: operatorCollectDiagnosticsPublicImpact(preview.Impact),
		JobWait:                          wait,
		PreviewDigest:                    preview.PreviewDigest,
	}, nil
}

// ApplyOperatorCollectDiagnostics atomically creates the fixed desired state,
// job, immutable idempotency receipt and audit evidence. Callers must first
// obtain a preview from the same Store authority.
func (s *Store) ApplyOperatorCollectDiagnostics(req OperatorCollectDiagnosticsRequest) (OperatorCollectDiagnosticsResult, error) {
	result, err := s.applyFixedAction(collectDiagnosticsAction, AuditCollectDiagnostics, req)
	if err != nil {
		return OperatorCollectDiagnosticsResult{}, err
	}
	receipt := operatorCollectDiagnosticsPublicReceipt(result.Receipt)
	return OperatorCollectDiagnosticsResult{
		MachineID: receipt.MachineID, DisplayName: receipt.DisplayName, CreatedBy: receipt.CreatedBy,
		DesiredID: receipt.DesiredID, JobID: receipt.JobID, Revision: receipt.Revision, CreatedAt: receipt.CreatedAt,
		LifecycleRevision:                receipt.LifecycleRevision,
		OperatorCollectDiagnosticsImpact: receipt.OperatorCollectDiagnosticsImpact,
		PreviewDigest:                    receipt.PreviewDigest, Replayed: result.Replayed, Audited: result.Audited,
	}, nil
}

func canonicalOperatorCollectDiagnosticsRejectionDetail(code string) (string, bool) {
	switch code {
	case OperatorCodeBadCollectDiagnosticsTimeout:
		return fmt.Sprintf("execution_timeout_seconds for collect diagnostics must be between %d and %d.",
			model.CollectDiagnosticsMinTimeoutSeconds, model.CollectDiagnosticsMaxTimeoutSeconds), true
	case OperatorCodeMachineNotFound:
		return "Machine not found.", true
	case OperatorCodeConfirmationMismatch:
		return "confirm_display_name must match the current display name exactly.", true
	case OperatorCodePreviewRequired:
		return "preview_digest is required. Preview again.", true
	case OperatorCodeCollectDiagnosticsPreviewStale:
		return "The machine, its latest check-in, its job occupancy or its device:diagnostics revision changed. Preview again.", true
	case OperatorCodeMachineRetired:
		return "The machine is retired, so no diagnostics job was created.", true
	case OperatorCodeCollectDiagnosticsCapabilityUnconfirmed:
		return "The latest check-in does not confirm collect-diagnostics v1. Preview again after an agent that supports it checks in.", true
	case OperatorCodeAgentExecutionUnknown:
		return "The agent has not reported whether it runs jobs. Preview again after its next check-in.", true
	case OperatorCodeAgentExecutionDisabled:
		return "The agent does not run jobs. Set jobs_enabled to true and restart clawctl-agent.", true
	case OperatorCodeMachineActiveJob:
		return "The machine has a job that has not finished. Preview again once it finishes.", true
	case OperatorCodeReasonRequired:
		return "reason is required and cannot be blank.", true
	default:
		return "", false
	}
}

func historicalOperatorCollectDiagnosticsRejectionDetail(code string) (string, bool) {
	switch code {
	case OperatorCodeBadCollectDiagnosticsTimeout:
		return "The original request's execution_timeout_seconds did not meet the collect-diagnostics policy.", true
	case OperatorCodeMachineNotFound:
		return "The original request's machine was not found.", true
	case OperatorCodeConfirmationMismatch:
		return "The original request's typed confirmation did not match.", true
	case OperatorCodePreviewRequired:
		return "The original request had no preview_digest.", true
	case OperatorCodeCollectDiagnosticsPreviewStale:
		return "The original request's preview_digest was stale.", true
	case OperatorCodeMachineRetired:
		return "The original request's machine was retired.", true
	case OperatorCodeCollectDiagnosticsCapabilityUnconfirmed:
		return "The original request's latest check-in did not confirm collect-diagnostics v1.", true
	case OperatorCodeAgentExecutionUnknown:
		return "The original request's agent had not reported whether it runs jobs.", true
	case OperatorCodeAgentExecutionDisabled:
		return "The original request's agent did not run jobs.", true
	case OperatorCodeMachineActiveJob:
		return "The original request's machine had a job that had not finished.", true
	case OperatorCodeReasonRequired:
		return "The original request had no reason.", true
	default:
		return "", false
	}
}

// ErrDiagnosticsJobNotFound means the job does not exist or is not a
// collect-diagnostics job, so it has no bundle to read.
var ErrDiagnosticsJobNotFound = errors.New("store: collect diagnostics job not found")

// JobDiagnosticsBundle is the bundle one collect-diagnostics job sent back.
type JobDiagnosticsBundle struct {
	JobID     string
	MachineID string
	State     deploy.JobState
	// Received is false while the Agent has not sent the bundle yet. A job
	// that ends without it, for example after its lease ran out, never has one.
	Received   bool
	ReceivedAt time.Time
	Bundle     model.DiagnosticsBundle
}

// JobDiagnosticsBundle reads the bundle of one collect-diagnostics job. It
// trusts only the event that the job's own Agent wrote under its lease, and it
// decodes that event through the same closed shape the Agent built it with.
func (s *Store) JobDiagnosticsBundle(jobID string) (JobDiagnosticsBundle, error) {
	var out JobDiagnosticsBundle
	err := s.rdb.QueryRow(`SELECT j.job_id,j.machine_id,j.state
	  FROM jobs j JOIN desired_state d ON d.desired_id=j.desired_id
	 WHERE j.job_id=? AND j.artifact_digest=? AND j.irreversible=0
	   AND d.scope_type='machine' AND d.scope_id=j.machine_id
	   AND d.resource_kind=? AND d.resource_id=? AND d.spec=?`,
		jobID, operatorCollectDiagnosticsSpecDigest(), model.CollectDiagnosticsResourceKind,
		model.CollectDiagnosticsResourceID, model.CollectDiagnosticsSpecJSON).Scan(&out.JobID, &out.MachineID, &out.State)
	if errors.Is(err, sql.ErrNoRows) {
		return JobDiagnosticsBundle{}, ErrDiagnosticsJobNotFound
	}
	if err != nil {
		return JobDiagnosticsBundle{}, fmt.Errorf("store: read collect diagnostics job: %w", err)
	}
	rows, err := s.rdb.Query(`SELECT payload,received_at,producer_kind,producer_id,evidence_role,authority,
	 provenance_recorded FROM job_events WHERE job_id=? AND phase=? ORDER BY seq`,
		jobID, model.CollectDiagnosticsEventPhase)
	if err != nil {
		return JobDiagnosticsBundle{}, fmt.Errorf("store: read diagnostics bundle event: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var payload, receivedAt, producerKind, producerID, evidenceRole, authority string
		var provenanceRecorded bool
		if err := rows.Scan(&payload, &receivedAt, &producerKind, &producerID, &evidenceRole, &authority,
			&provenanceRecorded); err != nil {
			return JobDiagnosticsBundle{}, fmt.Errorf("store: scan diagnostics bundle event: %w", err)
		}
		if out.Received {
			return JobDiagnosticsBundle{}, errors.New("store: collect diagnostics job has more than one bundle event")
		}
		received, canonical := parseCanonicalOperatorDeviceSyncStoredTime(receivedAt)
		if producerKind != JobEventProducerExecutorAgent || producerID != out.MachineID ||
			evidenceRole != JobEventRoleExecutor || authority != JobEventAuthorityMachineLease ||
			!provenanceRecorded || !canonical {
			return JobDiagnosticsBundle{}, errors.New("store: diagnostics bundle event provenance is invalid")
		}
		bundle, err := model.DecodeDiagnosticsBundle([]byte(payload))
		if err != nil {
			return JobDiagnosticsBundle{}, fmt.Errorf("store: stored diagnostics bundle is invalid: %w", err)
		}
		out.Received, out.ReceivedAt, out.Bundle = true, received, bundle
	}
	if err := rows.Err(); err != nil {
		return JobDiagnosticsBundle{}, fmt.Errorf("store: read diagnostics bundle event: %w", err)
	}
	return out, nil
}
