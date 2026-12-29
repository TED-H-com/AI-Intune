package operator

import (
	"errors"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// HTTPError is the shared presentation contract for operator adapters. HTML
// and JSON transports must not disagree about a domain rejection, and an
// unexpected storage/runtime error must never be rendered back to the caller.
func HTTPError(err error) (status int, code, detail string) {
	if store.IsBusy(err) {
		return http.StatusServiceUnavailable, model.ErrHubBusy, "the hub is busy; retry shortly"
	}
	var rejection *store.OperatorRequestError
	if !errors.As(err, &rejection) {
		return http.StatusInternalServerError, "INTERNAL", "The Hub could not complete this operation. Check the Hub log."
	}
	status = http.StatusBadRequest
	switch rejection.Code {
	case "target_not_writable", "confirmation_mismatch":
		status = http.StatusBadRequest
	case "jobs_disabled", "agent_update_required", "no_role", "assignment_changed", "helper_not_installed",
		"disabled", "nothing_to_restore", "restore_in_progress", "grant_expired":
		status = http.StatusConflict
	case "grant_unavailable":
		status = http.StatusNotFound
	case "MACHINE_MONITOR_ONLY", "FORBIDDEN", "SCRIPT_SCOPE_REQUIRED", "SERVICE_TOKEN_READ_SCRIPTS_ONLY":
		status = http.StatusForbidden
	case "role_not_found", "scope_not_found", store.OperatorCodeMachineNotFound, store.OperatorCodeDeploymentNotFound,
		store.OperatorCodeMachineProfileNotFound,
		store.OperatorCodeTailnetPeerNotFound, store.OperatorCodeVerifierNotFound,
		store.OperatorCodeVerificationAssignmentJobNotFound,
		store.OperatorCodeSettingPolicyNotFound,
		store.OperatorCodeCompliancePolicyNotFound,
		store.OperatorCodeMaintenanceNotFound,
		store.OperatorCodeScheduleJobNotFound,
		store.OperatorCodeCertificateNotFound, store.OperatorCodePackageNotFound:
		status = http.StatusNotFound
	case "revision_conflict", "signing_key_unavailable", "REVISION_CONFLICT", store.OperatorCodeIdempotencyConflict, store.OperatorCodeNeverObserved,
		store.OperatorCodeMachinePlatformUnknown, store.OperatorCodeMachinePlatformUnsupported, store.OperatorCodeHelperDownloadUnavailable,
		store.OperatorCodeOpenClawLaunchdUnconfirmed, store.OperatorCodeOpenClawScheduledTaskUnconfirmed,
		store.OperatorCodeMachineActiveJob, store.OperatorCodeMachineRetired, store.OperatorCodeIdentityNoConflict,
		store.OperatorCodeAgentExecutionUnknown, store.OperatorCodeAgentExecutionDisabled,
		store.OperatorCodeLifecycleRevisionLimit,
		store.OperatorCodeEnrollTokenNotPending, store.OperatorCodeJoinNotWaiting, store.OperatorCodeJoinInstallerNotWaiting,
		store.OperatorCodeDeploymentNotPaused, store.OperatorCodeDeploymentNotRunning,
		store.OperatorCodeDeploymentActiveJobs, store.OperatorCodeDeploymentNoRetryTargets,
		store.OperatorCodeDeploymentNoIncludedTargets, store.OperatorCodeDeploymentPromotionBlocked,
		store.OperatorCodeDeploymentExpediteNotNeeded,
		store.OperatorCodeDeploymentContinueRefused,
		store.OperatorCodeArtifactFetchActive, store.OperatorCodeDeviceSyncCapabilityUnconfirmed,
		store.OperatorCodeCollectDiagnosticsCapabilityUnconfirmed:
		status = http.StatusConflict
	case store.OperatorCodeMachineRenameUnchanged, store.OperatorCodeMachineRenameNameTaken,
		store.OperatorCodeMachineNotesUnchanged:
		status = http.StatusConflict
	case store.OperatorCodeRestoreDrillActive:
		status = http.StatusConflict
	// A paused ring and a ring already in the asked state are facts about the
	// rings now: the same body works once someone resumes or pauses it.
	case store.OperatorCodeRingPaused, store.OperatorCodeUpdateRingAlreadyPaused,
		store.OperatorCodeUpdateRingNotPaused, store.OperatorCodeUpdateRingSoakUnchanged:
		status = http.StatusConflict
	case store.OperatorCodeUpdateRingPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeVerifierAlreadyRevoked, store.OperatorCodeVerifierNameTaken:
		status = http.StatusConflict
	// The separation rule is a fact about the fleet, not a malformed request:
	// the same body becomes valid the moment that verifier moves domain.
	case store.OperatorCodeVerificationAssignmentDomainConflict:
		status = http.StatusConflict
	case store.OperatorCodeVerificationAssignmentPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeVerifierPreviewStale:
		status = http.StatusPreconditionFailed
	case "stale_preview", store.OperatorCodeSettingPreviewStale, store.OperatorCodeCompliancePreviewStale:
		status = http.StatusPreconditionFailed
	// A revision conflict is a fact about the ledger, not a malformed body:
	// the same request becomes valid once the operator re-reads the policy.
	case store.OperatorCodeSettingPolicyConflict, store.OperatorCodeCompliancePolicyConflict:
		status = http.StatusConflict
	case store.OperatorCodeMaintenanceRevisionConflict, store.OperatorCodeMaintenanceCapabilityUnconfirmed,
		store.OperatorCodeMaintenanceDryRunRequired, store.OperatorCodeMaintenanceRolloutConflict:
		status = http.StatusConflict
	case store.OperatorCodeMaintenancePreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeRetentionNothingToPrune:
		status = http.StatusConflict
	// The monitor limit is a fact about this Hub, not a malformed body: the
	// same request succeeds once another monitor is removed.
	case store.OperatorCodeCertificateLimit:
		status = http.StatusConflict
	// No device in the target can take the removal: a fact about the fleet. The
	// same body works once a device checks in or a refusal clears.
	case store.OperatorCodePackageRemovalNoDevice:
		status = http.StatusConflict
	// 到註冊上限是機隊現在的事實，不是送錯的 request：同一份 body 在退役一台、
	// 或把上限調高之後就會成立。回 400 會叫呼叫端去改一個沒有錯的 body。
	case store.OperatorCodeEnrollmentLimitReached:
		status = http.StatusConflict
	// 一台機器的開啟中 session 已滿是機隊現在的事實，不是送錯的 request：
	// 同一份 body 在關閉一個 session 之後就會成立。回 400 會叫呼叫端去改一個沒有錯的 body。
	case store.OperatorCodeAgentSessionLimitReached:
		status = http.StatusConflict
	case "missing_expected_revision", store.OperatorCodePreconditionRequired:
		status = http.StatusPreconditionRequired
	case store.OperatorCodeMachineRenamePreviewRequired, store.OperatorCodeMachineRenameConfirmationMismatch,
		store.OperatorCodeMachineNotesPreviewRequired, store.OperatorCodeMachineNotesConfirmationMismatch:
		status = http.StatusPreconditionRequired
	case store.OperatorCodeCatalogConfirmationMismatch:
		status = http.StatusPreconditionRequired
	case store.OperatorCodeMachineProfileConfirmationMismatch:
		status = http.StatusPreconditionRequired
	case store.OperatorCodeDiskWritesDisabled, store.OperatorCodePreconditionFailed, store.OperatorCodeDeploymentPreconditionFailed,
		store.OperatorCodeArtifactFetchPreviewStale, store.OperatorCodeDiagnosticPreviewStale,
		store.OperatorCodeDeviceSyncPreviewStale, store.OperatorCodeCollectDiagnosticsPreviewStale,
		store.OperatorCodeProfileAssignmentPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeCatalogPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeMachineProfilePreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeMachineRenamePreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeMachineNotesPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeTailnetPeerPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeRetentionPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeRestoreDrillPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeEnrollmentLimitPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodePreviewRequired:
		status = http.StatusPreconditionRequired
	case store.OperatorCodePreviewStale, store.OperatorCodeDeploymentPreviewStale:
		status = http.StatusPreconditionFailed
	case store.OperatorCodeAgentCredentialUnavailable, store.OperatorCodeAgentCredentialRotationPending:
		status = http.StatusConflict
	case store.OperatorCodeAgentCredentialConfirmationMismatch:
		status = http.StatusPreconditionRequired
	case store.OperatorCodeTailnetSourceUnavailable:
		status = http.StatusServiceUnavailable
	}
	if rejection.Code == "PROFILE_ASSIGNMENT_REPLACEMENT_REQUIRED" {
		status = http.StatusConflict
	}
	return status, rejection.Code, rejection.Detail
}
