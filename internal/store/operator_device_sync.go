package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const (
	operatorDeviceSyncVersion         = "v1"
	operatorDeviceSyncOperationPrefix = "device-sync-create:v1:"
	operatorDeviceSyncCacheInvalid    = "operator device sync idempotency cache invalid; nothing was replayed"
	operatorDeviceSyncRejectPrefix    = "operator device sync rejection code="
)

type OperatorDeviceSyncBlocker string

const (
	OperatorDeviceSyncBlockerRetired               OperatorDeviceSyncBlocker = "machine_retired"
	OperatorDeviceSyncBlockerCapabilityUnconfirmed OperatorDeviceSyncBlocker = "device_sync_capability_unconfirmed"
	OperatorDeviceSyncBlockerExecutionUnknown      OperatorDeviceSyncBlocker = "agent_execution_unknown"
	OperatorDeviceSyncBlockerExecutionDisabled     OperatorDeviceSyncBlocker = "agent_execution_disabled"
	OperatorDeviceSyncBlockerNonterminalJob        OperatorDeviceSyncBlocker = "nonterminal_jobs"
)

type OperatorDeviceSyncImpact struct {
	Kind                        string                      `json:"kind"`
	ResourceKind                string                      `json:"resource_kind"`
	ResourceID                  string                      `json:"resource_id"`
	SpecDigest                  string                      `json:"spec_digest"`
	ExecutionTimeoutSeconds     int                         `json:"execution_timeout_seconds"`
	ChangesMachineConfiguration bool                        `json:"changes_machine_configuration"`
	CreatesDesiredState         bool                        `json:"creates_desired_state"`
	CreatesJob                  bool                        `json:"creates_job"`
	DeliveryRequiresJobsEnabled bool                        `json:"delivery_requires_jobs_enabled"`
	JobsEnabled                 *bool                       `json:"jobs_enabled"`
	DeviceSyncV1                *bool                       `json:"device_sync_v1"`
	LatestCheckinSentAt         *time.Time                  `json:"latest_checkin_sent_at"`
	LatestCheckinReceivedAt     *time.Time                  `json:"latest_checkin_received_at"`
	ActiveJobCount              int64                       `json:"active_job_count"`
	CurrentResourceRevision     deploy.Revision             `json:"current_resource_revision"`
	PlannedRevision             deploy.Revision             `json:"planned_revision"`
	Blockers                    []OperatorDeviceSyncBlocker `json:"blockers"`
}

type OperatorDeviceSyncPreviewResult struct {
	MachineID         string    `json:"machine_id"`
	DisplayName       string    `json:"display_name"`
	LifecycleRevision int64     `json:"lifecycle_revision"`
	PreviewedAt       time.Time `json:"previewed_at"`
	OperatorDeviceSyncImpact
	PreviewDigest string `json:"preview_digest"`
}

// OperatorDeviceSyncRequest is one operator's request to create a device sync
// job.
type OperatorDeviceSyncRequest = OperatorFixedActionRequest

type OperatorDeviceSyncResult struct {
	MachineID         string          `json:"machine_id"`
	DisplayName       string          `json:"display_name"`
	CreatedBy         string          `json:"created_by"`
	DesiredID         string          `json:"desired_id"`
	JobID             string          `json:"job_id"`
	Revision          deploy.Revision `json:"revision"`
	CreatedAt         time.Time       `json:"created_at"`
	LifecycleRevision int64           `json:"lifecycle_revision"`
	OperatorDeviceSyncImpact
	PreviewDigest string `json:"preview_digest"`
	Replayed      bool   `json:"replayed"`
	Audited       bool   `json:"-"`
}

type operatorDeviceSyncSnapshot struct {
	MachineID               string
	DisplayName             string
	LifecycleRevision       int64
	Retired                 bool
	JobsEnabled             *bool
	DeviceSyncV1            *bool
	LatestCheckinSentAt     *time.Time
	LatestCheckinReceivedAt *time.Time
	ActiveJobCount          int64
	CurrentResourceRevision deploy.Revision
}

type operatorDeviceSyncReceipt struct {
	SchemaVersion     string          `json:"schema_version"`
	MachineID         string          `json:"machine_id"`
	DisplayName       string          `json:"display_name"`
	CreatedBy         string          `json:"created_by"`
	DesiredID         string          `json:"desired_id"`
	JobID             string          `json:"job_id"`
	Revision          deploy.Revision `json:"revision"`
	CreatedAt         time.Time       `json:"created_at"`
	LifecycleRevision int64           `json:"lifecycle_revision"`
	OperatorDeviceSyncImpact
	PreviewDigest string `json:"preview_digest"`
}

var deviceSyncAction = &fixedDeviceAction{
	noun:            "device sync",
	trace:           "operator_device_sync",
	version:         operatorDeviceSyncVersion,
	operationPrefix: operatorDeviceSyncOperationPrefix,
	cacheInvalid:    operatorDeviceSyncCacheInvalid,
	rejectPrefix:    operatorDeviceSyncRejectPrefix,
	auditAction:     AuditDeviceSync,

	jobKind:      model.DeviceSyncJobKind,
	resourceKind: model.DeviceSyncResourceKind,
	resourceID:   model.DeviceSyncResourceID,
	specJSON:     model.DeviceSyncSpecJSON,
	capability:   model.DeviceSyncJobKind,
	minTimeout:   model.DeviceSyncMinTimeoutSeconds,
	maxTimeout:   model.DeviceSyncMaxTimeoutSeconds,

	verificationRuleID:  model.DeviceSyncVerificationRuleID,
	verificationCommand: model.DeviceSyncVerificationCommand,
	verificationStdouts: model.DeviceSyncVerificationStdouts,
	eventPhases:         []string{"start", "finish"},
	// Every device sync event carries the empty object (docs/DEVICE-SYNC.md).
	eventPayloadValid: func(_ int, payload string) bool { return payload == `{}` },

	blockerCapability:         string(OperatorDeviceSyncBlockerCapabilityUnconfirmed),
	codeBadTimeout:            OperatorCodeBadDeviceSyncTimeout,
	codePreviewStale:          OperatorCodeDeviceSyncPreviewStale,
	codeCapabilityUnconfirmed: OperatorCodeDeviceSyncCapabilityUnconfirmed,
	refusedDetail:             "Device sync request refused.",
	canonicalDetail:           canonicalOperatorDeviceSyncRejectionDetail,
	historicalDetail:          historicalOperatorDeviceSyncRejectionDetail,
	successAuditFormat: "device sync job=%s desired=%s revision=%d timeout=%ds config_changed=false " +
		"capability=device-sync-v1 receipt_sha256=%x",
	publicImpact: func(impact fixedActionImpact) any { return operatorDeviceSyncPublicImpact(impact) },
	encodeReceipt: func(receipt fixedActionReceipt) ([]byte, error) {
		return json.Marshal(operatorDeviceSyncPublicReceipt(receipt))
	},
	decodeReceipt: func(raw string) (fixedActionReceipt, error) {
		receipt, err := decodeOperatorDeviceSyncReceipt(raw)
		return receipt.fixed(), err
	},
}

func operatorDeviceSyncSpecDigest() string {
	return deviceSyncAction.specDigest()
}

func (snapshot operatorDeviceSyncSnapshot) fixed() fixedActionSnapshot {
	return fixedActionSnapshot{
		MachineID: snapshot.MachineID, DisplayName: snapshot.DisplayName,
		LifecycleRevision: snapshot.LifecycleRevision, Retired: snapshot.Retired,
		JobsEnabled: snapshot.JobsEnabled, Capability: snapshot.DeviceSyncV1,
		LatestCheckinSentAt: snapshot.LatestCheckinSentAt, LatestCheckinReceivedAt: snapshot.LatestCheckinReceivedAt,
		ActiveJobCount: snapshot.ActiveJobCount, CurrentResourceRevision: snapshot.CurrentResourceRevision,
	}
}

func (impact OperatorDeviceSyncImpact) fixed() fixedActionImpact {
	return fixedActionImpact{
		Kind: impact.Kind, ResourceKind: impact.ResourceKind, ResourceID: impact.ResourceID,
		SpecDigest: impact.SpecDigest, ExecutionTimeoutSeconds: impact.ExecutionTimeoutSeconds,
		ChangesMachineConfiguration: impact.ChangesMachineConfiguration,
		CreatesDesiredState:         impact.CreatesDesiredState, CreatesJob: impact.CreatesJob,
		DeliveryRequiresJobsEnabled: impact.DeliveryRequiresJobsEnabled, JobsEnabled: impact.JobsEnabled,
		Capability: impact.DeviceSyncV1, LatestCheckinSentAt: impact.LatestCheckinSentAt,
		LatestCheckinReceivedAt: impact.LatestCheckinReceivedAt, ActiveJobCount: impact.ActiveJobCount,
		CurrentResourceRevision: impact.CurrentResourceRevision, PlannedRevision: impact.PlannedRevision,
		Blockers: blockerStrings(impact.Blockers),
	}
}

func operatorDeviceSyncPublicImpact(impact fixedActionImpact) OperatorDeviceSyncImpact {
	return OperatorDeviceSyncImpact{
		Kind: impact.Kind, ResourceKind: impact.ResourceKind, ResourceID: impact.ResourceID,
		SpecDigest: impact.SpecDigest, ExecutionTimeoutSeconds: impact.ExecutionTimeoutSeconds,
		ChangesMachineConfiguration: impact.ChangesMachineConfiguration,
		CreatesDesiredState:         impact.CreatesDesiredState, CreatesJob: impact.CreatesJob,
		DeliveryRequiresJobsEnabled: impact.DeliveryRequiresJobsEnabled, JobsEnabled: impact.JobsEnabled,
		DeviceSyncV1: impact.Capability, LatestCheckinSentAt: impact.LatestCheckinSentAt,
		LatestCheckinReceivedAt: impact.LatestCheckinReceivedAt, ActiveJobCount: impact.ActiveJobCount,
		CurrentResourceRevision: impact.CurrentResourceRevision, PlannedRevision: impact.PlannedRevision,
		Blockers: typedBlockers[OperatorDeviceSyncBlocker](impact.Blockers),
	}
}

func (receipt operatorDeviceSyncReceipt) fixed() fixedActionReceipt {
	return fixedActionReceipt{
		SchemaVersion: receipt.SchemaVersion, MachineID: receipt.MachineID, DisplayName: receipt.DisplayName,
		CreatedBy: receipt.CreatedBy, DesiredID: receipt.DesiredID, JobID: receipt.JobID,
		Revision: receipt.Revision, CreatedAt: receipt.CreatedAt, LifecycleRevision: receipt.LifecycleRevision,
		Impact: receipt.OperatorDeviceSyncImpact.fixed(), PreviewDigest: receipt.PreviewDigest,
	}
}

func operatorDeviceSyncPublicReceipt(receipt fixedActionReceipt) operatorDeviceSyncReceipt {
	return operatorDeviceSyncReceipt{
		SchemaVersion: receipt.SchemaVersion, MachineID: receipt.MachineID, DisplayName: receipt.DisplayName,
		CreatedBy: receipt.CreatedBy, DesiredID: receipt.DesiredID, JobID: receipt.JobID,
		Revision: receipt.Revision, CreatedAt: receipt.CreatedAt, LifecycleRevision: receipt.LifecycleRevision,
		OperatorDeviceSyncImpact: operatorDeviceSyncPublicImpact(receipt.Impact), PreviewDigest: receipt.PreviewDigest,
	}
}

// PreviewOperatorDeviceSync reads the facts an operator confirms before a
// device sync job is created.
func (s *Store) PreviewOperatorDeviceSync(machineID string, timeoutSeconds int) (OperatorDeviceSyncPreviewResult, error) {
	preview, err := s.previewFixedAction(deviceSyncAction, machineID, timeoutSeconds)
	if err != nil {
		return OperatorDeviceSyncPreviewResult{}, err
	}
	return OperatorDeviceSyncPreviewResult{
		MachineID: preview.MachineID, DisplayName: preview.DisplayName,
		LifecycleRevision: preview.LifecycleRevision, PreviewedAt: preview.PreviewedAt,
		OperatorDeviceSyncImpact: operatorDeviceSyncPublicImpact(preview.Impact), PreviewDigest: preview.PreviewDigest,
	}, nil
}

func operatorDeviceSyncPreviewDigest(snapshot operatorDeviceSyncSnapshot, impact OperatorDeviceSyncImpact) string {
	return fixedActionPreviewDigest(operatorDeviceSyncVersion, snapshot.fixed(), impact)
}

func canonicalOperatorDeviceSyncRejectionDetail(code string) (string, bool) {
	switch code {
	case OperatorCodeBadDeviceSyncTimeout:
		return fmt.Sprintf("execution_timeout_seconds must be between %d and %d.", model.DeviceSyncMinTimeoutSeconds, model.DeviceSyncMaxTimeoutSeconds), true
	case OperatorCodeMachineNotFound:
		return "Machine not found.", true
	case OperatorCodeConfirmationMismatch:
		return "confirm_display_name must match the current display name exactly.", true
	case OperatorCodePreviewRequired:
		return "preview_digest is required. Preview again.", true
	case OperatorCodeDeviceSyncPreviewStale:
		return "The machine, its latest check-in, its job occupancy or its device:sync revision changed. Preview again.", true
	case OperatorCodeMachineRetired:
		return "The machine is retired, so no sync job was created.", true
	case OperatorCodeDeviceSyncCapabilityUnconfirmed:
		return "The latest check-in does not confirm device-sync v1. Preview again after an agent that supports it checks in.", true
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

func historicalOperatorDeviceSyncRejectionDetail(code string) (string, bool) {
	switch code {
	case OperatorCodeBadDeviceSyncTimeout:
		return "The original request's execution_timeout_seconds did not meet the device-sync policy.", true
	case OperatorCodeMachineNotFound:
		return "The original request's machine was not found.", true
	case OperatorCodeConfirmationMismatch:
		return "The original request's typed confirmation did not match.", true
	case OperatorCodePreviewRequired:
		return "The original request had no preview_digest.", true
	case OperatorCodeDeviceSyncPreviewStale:
		return "The original request's preview_digest was stale.", true
	case OperatorCodeMachineRetired:
		return "The original request's machine was retired.", true
	case OperatorCodeDeviceSyncCapabilityUnconfirmed:
		return "The original request's latest check-in did not confirm device-sync v1.", true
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

// ApplyOperatorDeviceSync atomically creates the fixed desired state, job,
// immutable idempotency receipt and audit evidence. Callers must first obtain
// a preview from the same Store authority.
func (s *Store) ApplyOperatorDeviceSync(req OperatorDeviceSyncRequest) (OperatorDeviceSyncResult, error) {
	result, err := s.applyFixedAction(deviceSyncAction, req)
	if err != nil {
		return OperatorDeviceSyncResult{}, err
	}
	out := operatorDeviceSyncResult(operatorDeviceSyncPublicReceipt(result.Receipt))
	out.Replayed, out.Audited = result.Replayed, result.Audited
	return out, nil
}

func operatorDeviceSyncSuccessAuditDetail(receipt operatorDeviceSyncReceipt) string {
	return deviceSyncAction.successAuditDetail(receipt.fixed())
}

func operatorDeviceSyncResult(receipt operatorDeviceSyncReceipt) OperatorDeviceSyncResult {
	return OperatorDeviceSyncResult{
		MachineID: receipt.MachineID, DisplayName: receipt.DisplayName, CreatedBy: receipt.CreatedBy, DesiredID: receipt.DesiredID,
		JobID: receipt.JobID, Revision: receipt.Revision, CreatedAt: receipt.CreatedAt,
		LifecycleRevision: receipt.LifecycleRevision, OperatorDeviceSyncImpact: receipt.OperatorDeviceSyncImpact,
		PreviewDigest: receipt.PreviewDigest,
	}
}

func decodeOperatorDeviceSyncReceipt(raw string) (operatorDeviceSyncReceipt, error) {
	var receipt operatorDeviceSyncReceipt
	err := decodeCanonicalFixedActionReceipt("device sync", raw, &receipt)
	return receipt, err
}
