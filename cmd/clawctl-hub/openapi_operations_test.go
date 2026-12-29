package main

// The operation table behind docs/openapi/operator-v1.json. A route added to
// operatorRoutes, or an operator JSON route added to operatorRoutePolicies,
// needs a row here; TestOperatorOpenAPIDocumentMatchesRouter names any route
// that is missing. Body and Response hold zero values of the Go types the
// handler decodes and encodes, so the schemas follow the code.

import (
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/certificates"
	"github.com/TED-H-com/AI-Intune/internal/chat"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// certificateWriteBody is the body every certificate monitor write decodes.
type certificateWriteBody struct {
	Revision int64    `json:"revision"`
	Endpoint string   `json:"endpoint"`
	Expected []string `json:"expected"`
	Owner    string   `json:"owner"`
	Notes    string   `json:"notes"`
	Days     []int    `json:"days"`
}

type openAPIItems[T any] struct {
	Items []T `json:"items"`
}

func operatorOpenAPIOperations() []openAPIOperation {
	window := queryEnum("window", "Summary window.", "24h", "7d")
	errorSince := queryEnum("since", "Hub receipt window. Defaults to 24h.", "24h", "7d", "30d")
	errorMachine := queryString("machine", "Exact device ID.", operator.ErrorLabelBytes)
	errorComponent := queryString("component", "Exact component.", 0)
	errorFingerprint := queryString("fingerprint", fmt.Sprintf("Exact stored fingerprint, up to %d bytes. Include at least one non-whitespace character.", errlog.MaxFingerprintBytes), errlog.MaxFingerprintBytes)
	errorFingerprint.Required = true
	helperMachine := queryString("machine", "Active machine ID.", 64)
	helperMachine.Required = true
	certificateBody := "JSON object of at most 64 KiB. Unknown fields, repeated fields and top-level null values are rejected."
	certificateWrites := "Needs an Idempotency-Key. A change to an existing monitor needs the revision read from GET /v1/operator/certificates/{id}: without it the Hub answers 428 PRECONDITION_REQUIRED, with an older one 409 REVISION_CONFLICT. An unknown monitor is 404 CERTIFICATE_NOT_FOUND, invalid fields 400 CERTIFICATE_INVALID and a Hub at 200 monitors 409 CERTIFICATE_LIMIT. Every outcome is audited, and a retried key repeats its first answer."
	return []openAPIOperation{
		// Machines.
		{Pattern: "GET /v1/operator/machines", Summary: "List machines", Response: operator.MachineListResult{}, Full: true,
			Query: []openAPIParam{
				queryMachineID(),
				queryString("display_name", "Only include machines with this display name.", 256),
				repeated(queryEnum("state", "Only include machines in these connection states.", state.AllStates...)),
				queryEnum("lifecycle", "Lifecycle filter. The default lists active and retired machines.", "any", "active", "retired"),
				queryEnum("reporting", "Filter on whether the machine reports evidence.", "any", "true", "false", "unknown"),
				queryEnum("channel", "Filter on the update channel.", "any", "none", "canary", "stable"),
				queryLimit(operator.MaxMachineReadLimit),
				queryCursor(),
			}},
		{Pattern: "GET /v1/operator/machines/{id}", Summary: "Get a machine", Response: operator.MachineDetailResult{}, Full: true},
		{Pattern: "GET /v1/operator/machines/{id}/evidence", Summary: "Get machine evidence", Response: operator.MachineEvidenceResult{}, Full: true,
			Query: []openAPIParam{queryInt("limit", "Largest number of evidence items to return.", 1, 0)}},
		{Pattern: "GET /v1/operator/jobs/{id}/diagnostics", Summary: "Get the diagnostics bundle a job collected", Response: operator.JobDiagnosticsResult{}, Full: true},
		{Pattern: "GET /v1/operator/machines/{id}/actions", Summary: "List actions available on a machine", Response: operator.MachineActionCatalogue{}},
		{Pattern: "GET /v1/operator/machines/{id}/assigned-user", Summary: "Get the assigned user of a machine", Response: operator.MachineAssignedUserResult{}, ETag: true},
		{Pattern: "PUT /v1/operator/machines/{id}/assigned-user", Summary: "Set the assigned user of a machine", Body: machineAssignedUserOperatorRequest{}, Response: operator.MachineAssignedUserResult{}, Success: successApply200, ETag: true},
		{Pattern: "GET /v1/operator/machines/{id}/channel", Summary: "Get the update channel of a machine", Response: operator.MachineChannelResult{}, ETag: true},
		{Pattern: "PUT /v1/operator/machines/{id}/channel", Summary: "Set the update channel of a machine", Body: machineChannelOperatorRequest{}, Response: operator.MachineChannelResult{}, Success: successApply200, ETag: true},
		{Pattern: "GET /v1/operator/machines/{id}/data", Summary: "Get the data a machine reports", Response: operator.MachineDataResult{}},
		{Pattern: "GET /v1/operator/machines/{id}/enrollment-token", Summary: "Get the pending enrollment token of a machine", Response: operator.EnrollTokenStatusResult{}},
		{Pattern: "POST /v1/operator/machines/{id}/enrollment-token/revocation-preview", Summary: "Preview revoking the pending enrollment token", Body: enrollTokenRevocationPreviewOperatorRequest{}, Response: operator.EnrollTokenRevocationPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/machines/{id}/enrollment-token/revocations", Summary: "Revoke the pending enrollment token", Body: enrollTokenRevocationOperatorRequest{}, Response: operator.EnrollTokenRevocationResult{}, Success: successApply201},
		{Pattern: "GET /v1/operator/machines/{id}/credential", Summary: "Get the Agent credential state of a machine", Response: operator.AgentCredentialStatus{}, Full: true,
			Description: "Never carries a credential or a hash."},
		{Pattern: "POST /v1/operator/machines/{id}/credential-rotation-preview", Summary: "Preview rotating the Agent credential", Body: agentCredentialPreviewOperatorRequest{}, Response: operator.AgentCredentialPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/machines/{id}/credential-rotations", Summary: "Ask the Agent to rotate its credential", Body: agentCredentialRotationOperatorRequest{}, Response: operator.AgentCredentialResult{}, Success: successApply201,
			Description: "The Agent exchanges its credential at its next check-in. The replaced credential keeps working for 10 minutes after the Agent first uses the new one."},
		{Pattern: "POST /v1/operator/machines/{id}/credential-revocation-preview", Summary: "Preview revoking the Agent credential", Body: agentCredentialPreviewOperatorRequest{}, Response: operator.AgentCredentialPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/machines/{id}/credential-revocations", Summary: "Revoke the Agent credential", Body: agentCredentialRevocationOperatorRequest{}, Response: operator.AgentCredentialResult{}, Success: successApply201,
			Description: "confirm_display_name must match the machine's display name (428 otherwise). The Agent is refused at once; the registry entry and its history stay."},
		{Pattern: "POST /v1/operator/packages/{id}/removal-preview", Summary: "Preview removing AI-Intune's copy of an app", Body: packageRemovalPreviewOperatorRequest{}, Response: operator.PackageRemovalPreview{}, Success: successPreview,
			Description: "scope_type is machine or channel. Each device shows remove, already_absent or refused, with the reason. Only the copy under AI-Intune's own install root is ever removed."},
		{Pattern: "POST /v1/operator/packages/{id}/removals", Summary: "Remove AI-Intune's copy of an app", Body: packageRemovalOperatorRequest{}, Response: operator.PackageRemovalResult{}, Success: successApply201,
			Description: "Each device that has AI-Intune's copy gets a removal job. The removal is done only when the device's later measurement no longer finds the copy; the install report shows it as removal_pending until then."},
		{Pattern: "POST /v1/operator/machines/{id}/identity-preview", Summary: "Preview acceptance of a device identity", Body: operator.MachineIdentityPreviewInput{}, Response: operator.MachineIdentityPreviewResult{}, Success: successPreview},
		{Pattern: "PUT /v1/operator/machines/{id}/identity", Summary: "Accept a device identity", Body: operator.MachineIdentityInput{}, Response: operator.MachineIdentityResult{}, Success: successApply200},
		{Pattern: "GET /v1/operator/machines/{id}/lifecycle", Summary: "Get the lifecycle of a machine", Response: operator.MachineLifecycleReadResult{}, ETag: true},
		{Pattern: "POST /v1/operator/machines/{id}/lifecycle-preview", Summary: "Preview a lifecycle change", Body: machineLifecyclePreviewOperatorRequest{}, Response: operator.MachineLifecyclePreviewResult{}, Success: successPreview},
		{Pattern: "PUT /v1/operator/machines/{id}/lifecycle", Summary: "Change the lifecycle of a machine", Body: machineLifecycleOperatorRequest{}, Response: operator.MachineLifecycleResult{}, Success: successApply200, ETag: true},
		{Pattern: "POST /v1/operator/machines/{id}/display-name-preview", Summary: "Preview renaming a machine", Body: machineRenamePreviewOperatorRequest{}, Response: operator.MachineRenamePreviewResult{}, Success: successPreview},
		{Pattern: "PUT /v1/operator/machines/{id}/display-name", Summary: "Rename a machine", Body: machineRenameOperatorRequest{}, Response: operator.MachineRenameResult{}, Success: successApply200},
		{Pattern: "POST /v1/operator/machines/{id}/notes-preview", Summary: "Preview machine notes", Body: machineNotesPreviewOperatorRequest{}, Response: operator.MachineNotesPreviewResult{}, Success: successPreview},
		{Pattern: "PUT /v1/operator/machines/{id}/notes", Summary: "Save machine notes", Body: machineNotesOperatorRequest{}, Response: operator.MachineNotesResult{}, Success: successApply200},
		{Pattern: "POST /v1/operator/machines/{id}/profile-assignment-preview", Summary: "Preview a machine profile assignment", Body: machineProfileAssignmentPreviewOperatorRequest{}, Response: operator.MachineProfileAssignmentPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/machines/{id}/profile-assignments", Summary: "Assign a machine profile", Body: machineProfileAssignmentOperatorRequest{}, Response: operator.MachineProfileAssignmentResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/machines/{id}/diagnostic-noop-preview", Summary: "Preview a diagnostic no-op job", Body: diagnosticNoopPreviewOperatorRequest{}, Response: operator.DiagnosticNoopPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/machines/{id}/diagnostic-noop-jobs", Summary: "Create a diagnostic no-op job", Body: diagnosticNoopOperatorRequest{}, Response: operator.DiagnosticNoopResult{}, Success: successApply201, ETag: true, Location: true},
		{Pattern: "POST /v1/operator/machines/{id}/device-sync-preview", Summary: "Preview a device sync job", Body: deviceSyncPreviewOperatorRequest{}, Response: operator.DeviceSyncPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/machines/{id}/device-sync-jobs", Summary: "Ask a device to send a full report now", Body: deviceSyncOperatorRequest{}, Response: operator.DeviceSyncResult{}, Success: successApply201, ETag: true, Location: true},
		{Pattern: "POST /v1/operator/machines/{id}/collect-diagnostics-preview", Summary: "Preview a collect diagnostics job", Body: collectDiagnosticsPreviewOperatorRequest{}, Response: operator.CollectDiagnosticsPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/machines/{id}/collect-diagnostics-jobs", Summary: "Ask a device for a redacted diagnostics bundle", Body: collectDiagnosticsOperatorRequest{}, Response: operator.CollectDiagnosticsResult{}, Success: successApply201, ETag: true, Location: true},
		{Pattern: "GET /v1/operator/machines/{id}/oom-kills", Summary: "List out-of-memory kills on a machine", Response: operator.OOMKillResult{}},
		{Pattern: "GET /v1/operator/machines/{id}/safe", Summary: "Get the safe-mode state of a machine", Response: operator.MachineSafeResult{}},
		{Pattern: "GET /v1/operator/machines/{id}/timeline", Summary: "Get the timeline of a machine", Response: operator.MachineTimelineResult{},
			Query: []openAPIParam{queryInt("days", "Number of days to include.", 1, 0)}},
		{Pattern: "GET /v1/operator/machines/{id}/disks", Summary: "Get the disk inventory of a machine", Tag: "machines", Response: store.MachineDisks{}, WebErrors: true},
		{Pattern: "GET /v1/operator/machines/{id}/readiness", Summary: "Get the readiness checklist of a machine", Tag: "machines", Response: store.HostChecklist{}, WebErrors: true},
		{Pattern: "GET /v1/operator/stale-machines", Summary: "Review stale machines", Response: operator.StaleMachineReview{}, Full: true,
			Query: []openAPIParam{queryCursor()}},
		{Pattern: "GET /v1/operator/host-profile", Summary: "Get the fleet host setup profile", Response: store.FleetHostProfile{}, WebErrors: true},
		{Pattern: "GET /v1/operator/joins", Summary: "List machines waiting to join", Response: operator.JoinRequestsResult{}, Full: true, WebErrors: true,
			Description: "installer_waiting indicates contact within 30 seconds. last_contact_at is omitted until the installer contacts this Hub after startup. Neither field changes preview_digest."},
		{Pattern: "GET /v1/operator/signins", Summary: "List AI CLI sign-in state by machine group", Response: []store.SigninGroup{}, WebErrors: true},

		// Enrollment.
		{Pattern: "GET /v1/operator/enrollment-limit", Summary: "Get the enrollment limit", Response: operator.EnrollmentLimitResult{}},
		{Pattern: "POST /v1/operator/enrollment-limit/preview", Summary: "Preview an enrollment limit change", Body: enrollmentLimitPreviewBody{}, Response: operator.EnrollmentLimitPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/enrollment-limit", Summary: "Set the enrollment limit", Body: enrollmentLimitApplyBody{}, Response: operator.EnrollmentLimitApplyResult{}, Success: successApply200},
		{Pattern: "POST /v1/operator/enrollment-tokens/preview", Summary: "Preview an enrollment token", Body: enrollTokenPreviewOperatorRequest{}, Response: operator.EnrollTokenPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/enrollment-tokens", Summary: "Create an enrollment token", Body: enrollTokenCreateOperatorRequest{}, Response: enrollTokenOperatorResponse{}, Success: successApply201},

		// Jobs and supervision.
		{Pattern: "GET /v1/operator/jobs", Summary: "List jobs", Response: operator.JobListResult{}, Full: true,
			Query: []openAPIParam{
				queryMachineID(),
				repeated(queryEnum("state", "Only include jobs in these states.", deploy.AllJobStates...)),
				queryString("deployment_id", "Only include jobs of this deployment.", 256),
				queryString("resource_kind", "Only include jobs for this resource kind.", 128),
				queryString("resource_id", "Only include jobs for this resource. Needs resource_kind.", 256),
				queryLimit(store.MaxJobReadPageSize),
				queryCursor(),
			}},
		{Pattern: "GET /v1/operator/jobs/{id}", Summary: "Get a job", Response: operator.JobDetailResult{}, Full: true},
		{Pattern: "GET /v1/operator/jobs/{id}/evidence", Summary: "Get job evidence", Response: operator.JobEvidenceResult{},
			Query: []openAPIParam{queryInt("limit", "Largest number of evidence items to return.", 1, 0)}},
		{Pattern: "GET /v1/operator/jobs-summary", Summary: "Summarize jobs", Tag: "supervision", Response: operator.JobsSummary{},
			Query: []openAPIParam{
				window,
				queryString("kind", "Only include jobs of this kind.", 0),
				queryMachineID(),
				queryEnum("per_machine", "Break the summary down by machine.", "true", "false"),
			}},
		{Pattern: "GET /v1/operator/approvals-summary", Summary: "Summarize approvals", Tag: "supervision", Response: operator.ApprovalsSummary{},
			Query: []openAPIParam{window}},
		{Pattern: "GET /v1/operator/hub-status", Summary: "Get Hub status", Tag: "supervision", Response: operator.HubStatus{}},
		{Pattern: "GET /v1/operator/fleet-health", Summary: "Get fleet health", Tag: "supervision", Response: operator.FleetHealthResult{}, Full: true,
			Description: "Evidence that stopped arriving, machines where more than one Agent reports, and the newest 200 events of the Hub's own log for the last 24 hours. Each section has its own available flag; a section that could not be read has available false and no items. The first two sections list problems only, so an empty list means none was found, not that the evidence is healthy."},
		{Pattern: "GET /v1/operator/findings", Summary: "List tracked health findings", Full: true, Response: operator.FindingPage{},
			Description: "Returns open items and items resolved within 14 days, newest item first. The counts field covers the machine and code filters across statuses and pages. The fleet_counts field covers the whole fleet. Both include confirming for findings awaiting their first item without a covering decision. When positive, confirming_at is the earliest time one can join the list if still present. Open items report current, clearing, not-reporting or not-evaluated evidence when known. Clearing items remain counted and can offer only device_sync. When next steps are unavailable for one device, its open items carry actions_unavailable=true and an empty action_kinds list. Other devices keep their actions. On open items last_contact_at is the last check-in receipt time, when known. For an open item, sync_job shows the device's latest sync if it was requested at or after first_seen_at, is still unfinished, or ended at or after first_seen_at. Resolved items omit device_state and last_contact_at and have no actions. Their display_name is current. The last decision and latest device sync are limited to first_seen_at through changed_at, inclusive. For cleared items resolved_at is the first observed absence and changed_at is the time the item left the queue. Retirement closes items immediately and sets both times. A decision leaves the device verdict unchanged and ends at its deadline, on retirement or when the finding worsens.",
			Query: []openAPIParam{
				queryEnum("status", "Item status.", "needs-action", "quiet", "resolved"),
				queryString("machine", "Exact device ID or current display name, including retired registrations. No matching registration returns 404 MACHINE_NOT_FOUND.", 256),
				queryString("code", "Finding code.", 128),
				queryLimit(100), queryCursor(),
			}},
		{Pattern: "POST /v1/operator/findings/decision-preview", Summary: "Preview acknowledging or deferring findings",
			BodySchema: findingBodySchema(false, false), Response: store.FindingReceipt{}, Full: true, Success: successPreview},
		{Pattern: "POST /v1/operator/findings/decisions", Summary: "Acknowledge or defer findings",
			BodySchema: findingBodySchema(false, true), Response: store.FindingReceipt{}, Full: true, Success: successApply200},
		{Pattern: "POST /v1/operator/findings/reopen-preview", Summary: "Preview reopening quiet findings",
			BodySchema: findingBodySchema(true, false), Response: store.FindingReceipt{}, Full: true, Success: successPreview},
		{Pattern: "POST /v1/operator/findings/reopens", Summary: "Reopen quiet findings",
			BodySchema: findingBodySchema(true, true), Response: store.FindingReceipt{}, Full: true, Success: successApply200},

		{Pattern: "GET /v1/operator/loops", Summary: "List agent loop episodes", Response: struct {
			SchemaVersion int                 `json:"schema_version"`
			Policy        store.LoopPolicy    `json:"policy"`
			Items         []store.LoopEpisode `json:"items"`
			Limit         int                 `json:"limit"`
			Coverage      string              `json:"coverage"`
		}{}, Query: []openAPIParam{queryMachineID()}},

		// Deployments.
		{Pattern: "GET /v1/operator/deployments", Summary: "List deployments", Response: operator.DeploymentListResult{}, Full: true,
			Query: []openAPIParam{
				queryString("channel", "Only include deployments on this channel.", 16),
				repeated(queryString("state", "Only include deployments in these states.", 0)),
				queryEnum("stuck", "Only include deployments that are, or are not, stuck.", "true", "false"),
				queryLimit(operator.MaxDeploymentReadLimit),
				queryCursor(),
			}},
		{Pattern: "GET /v1/operator/deployments/{id}", Summary: "Get a deployment", Response: operator.DeploymentDetailResult{}, Full: true},
		{Pattern: "POST /v1/operator/deployments/preview", Summary: "Preview a deployment", Body: deploymentCreatePreviewOperatorRequest{}, Response: operator.DeploymentCreatePreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/deployments", Summary: "Create a deployment", Body: deploymentCreateOperatorRequest{}, Response: operator.DeploymentMutationResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/deployments/expedite-preview", Summary: "Preview a Stable deployment that skips the wait after Canary", Body: deploymentCreatePreviewOperatorRequest{}, Response: operator.DeploymentCreatePreviewResult{}, Success: successPreview,
			Description: "The create preview for a Stable deployment that skips the business-day wait after Canary, read now. The promotion block is the Stable gate with only the wait skipped, so every other check still applies; the expedite block names the Canary deployment, the business days the wait would skip and when it would end. When the wait is already over the preview has the blocker stable_wait_over and expedite.wait_already_over true: create the deployment the usual way. Only stable can skip the wait. Admin only, with fresh MFA; no service token may call it."},
		{Pattern: "POST /v1/operator/deployments/expedites", Summary: "Create a Stable deployment that skips the wait after Canary", Body: deploymentCreateOperatorRequest{}, Response: operator.DeploymentMutationResult{}, Success: successApply201,
			Description: "Creates the Stable deployment as the expedite preview showed and records that it skipped the wait: who approved it, the reason, the Canary deployment and the business days skipped. The deployment page, its audit row and a retry of it say so. The body is the create body; reason is required. A wait that is already over answers 409 DEPLOYMENT_EXPEDITE_NOT_NEEDED, and any other Stable gate check that fails answers as a create would. Admin only, with fresh MFA; no service token may call it."},
		{Pattern: "POST /v1/operator/deployments/{id}/continuation-preview", Summary: "Preview continuing a deployment", Body: deploymentActionPreviewOperatorRequest{}, Response: operator.DeploymentActionPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/deployments/{id}/continuations", Summary: "Continue a deployment", Body: deploymentContinueOperatorRequest{}, Response: operator.DeploymentMutationResult{}, Success: successApply200},
		{Pattern: "POST /v1/operator/deployments/{id}/retry-preview", Summary: "Preview retrying a deployment", Body: deploymentActionPreviewOperatorRequest{}, Response: operator.DeploymentActionPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/deployments/{id}/retries", Summary: "Retry a deployment", Body: deploymentRetryOperatorRequest{}, Response: operator.DeploymentMutationResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/deployments/{id}/skip-failed-batch-preview", Summary: "Preview skipping a failed deployment batch", Body: deploymentActionPreviewOperatorRequest{}, Response: operator.DeploymentActionPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/deployments/{id}/skip-failed-batches", Summary: "Skip a failed deployment batch", Body: deploymentContinueOperatorRequest{}, Response: operator.DeploymentMutationResult{}, Success: successApply200},
		{Pattern: "POST /v1/operator/deployments/{id}/pause-preview", Summary: "Preview pausing a running deployment", Body: deploymentActionPreviewOperatorRequest{}, Response: operator.DeploymentActionPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/deployments/{id}/pauses", Summary: "Pause a running deployment before its next batch", Body: deploymentPauseOperatorRequest{}, Response: operator.DeploymentMutationResult{}, Success: successApply200},
		{Pattern: "POST /v1/operator/deployments/{id}/abandonment-preview", Summary: "Preview abandoning a deployment", Body: deploymentActionPreviewOperatorRequest{}, Response: operator.DeploymentActionPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/deployments/{id}/abandonments", Summary: "Abandon a deployment", Body: deploymentAbandonOperatorRequest{}, Response: operator.DeploymentMutationResult{}, Success: successApply200},

		// Artifacts and catalog.
		{Pattern: "GET /v1/operator/artifacts", Summary: "List artifacts", Response: operator.ArtifactListResult{},
			Query: []openAPIParam{
				queryString("status", "Only include artifacts with this status.", 0),
				queryString("version", "Only include artifacts of this version.", 0),
				queryLimit(operator.MaxArtifactReadLimit),
				queryCursor(),
			}},
		{Pattern: "GET /v1/operator/artifacts/{sha256}", Summary: "Get an artifact", Response: operator.ArtifactDetailResult{}},
		{Pattern: "GET /v1/operator/artifact-fetches", Summary: "List artifact fetches", Response: store.ArtifactFetchListResult{},
			Query: []openAPIParam{
				queryString("state", "Only include fetches in this state.", 32),
				queryString("name", "Only include fetches of this artifact name.", 0),
				queryString("version", "Only include fetches of this version.", 0),
				queryInt("limit", "Largest number of items to return.", 1, 0),
			}},
		{Pattern: "GET /v1/operator/artifact-fetches/{id}", Summary: "Get an artifact fetch", Response: store.ArtifactFetchOperation{}},
		{Pattern: "POST /v1/operator/artifact-fetches/preview", Summary: "Preview an artifact fetch", Body: artifactFetchPreviewOperatorRequest{}, Response: operator.ArtifactFetchPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/artifact-fetches", Summary: "Start an artifact fetch", Body: artifactFetchCreateOperatorRequest{}, Response: operator.ArtifactFetchApplyResult{}, Success: successApply202Always},
		{Pattern: "GET /v1/operator/catalog-manifests", Summary: "List catalog manifests", Response: operator.CatalogManifestListResult{},
			Query: []openAPIParam{
				queryString("kind", "Only include manifests of this kind.", 0),
				queryString("package_id", "Only include manifests of this package.", 0),
				queryLimit(operator.MaxCatalogReadLimit),
				queryCursor(),
			}},
		{Pattern: "POST /v1/operator/catalog-manifests/standard-preview", Summary: "Preview a standard catalog manifest", Body: standardCatalogManifestPreviewOperatorRequest{}, Response: operator.StandardCatalogManifestPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/catalog-manifests", Summary: "Publish a catalog manifest", Body: catalogManifestPublishOperatorRequest{}, Response: operator.CatalogManifestPublishResult{}, Success: successApply201},
		{Pattern: "GET /v1/operator/machine-profiles", Summary: "List machine profiles", Response: operator.MachineProfileListResult{},
			Query: []openAPIParam{
				queryString("profile_id", "Only include this profile.", 0),
				queryLimit(operator.MaxCatalogReadLimit),
				queryCursor(),
			}},
		{Pattern: "POST /v1/operator/machine-profiles/preview", Summary: "Preview a machine profile", Body: machineProfilePreviewOperatorRequest{}, Response: operator.MachineProfilePreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/machine-profiles", Summary: "Publish a machine profile", Body: machineProfilePublishOperatorRequest{}, Response: operator.MachineProfilePublishResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/machine-profiles/default-preview", Summary: "Preview the default machine profiles", Body: defaultProfilePreviewOperatorRequest{}, Response: operator.DefaultProfilePreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/machine-profiles/defaults", Summary: "Publish the default machine profiles", Body: defaultProfileApplyOperatorRequest{}, Response: operator.DefaultProfileApplyResult{}, Success: successApply201},

		// Compliance and settings.
		{Pattern: "GET /v1/operator/ai-roles", Summary: "List AI roles and assignments", Full: true, Response: store.AIRoleList{}, Success: successRead},
		{Pattern: "GET /v1/operator/ai-roles/{role}", Summary: "Read an AI role revision", Full: true, Response: store.AIRoleDetail{}, Success: successRead, Query: []openAPIParam{queryInt("revision", "Published revision. Defaults to the latest.", 1, 0)}},
		{Pattern: "POST /v1/operator/ai-roles/preview", Summary: "Preview an AI role", Full: true, Response: store.AIRolePreview{}, Success: successPreview, Body: store.AIRoleRequest{}, BodyDescription: "JSON object up to 260 KiB. The ai-role/v1 draft may use up to 256 KiB and the canonical document up to 32 KiB."},
		{Pattern: "POST /v1/operator/ai-roles", Summary: "Publish an AI role", Full: true, Response: store.AIRoleResult{}, Success: successApply201, Body: store.AIRoleRequest{}, BodyDescription: "JSON object up to 260 KiB. The ai-role/v1 draft may use up to 256 KiB and the canonical document up to 32 KiB."},
		{Pattern: "POST /v1/operator/ai-role-assignments/preview", Summary: "Preview an AI role assignment", Full: true, Response: store.AIAssignmentPreview{}, Success: successPreview, Body: store.AIAssignmentRequest{}},
		{Pattern: "POST /v1/operator/ai-role-assignments", Summary: "Assign an AI role", Full: true, Response: store.AIAssignmentResult{}, Success: successApply201, Body: store.AIAssignmentRequest{}},
		{Pattern: "POST /v1/operator/ai-file-restores/preview", Summary: "Preview an AI file restore", Full: true, Response: store.AIFileRestorePlan{}, Success: successPreview, Body: store.AIFileRestoreRequest{}},
		{Pattern: "POST /v1/operator/ai-file-restores", Summary: "Approve an AI file restore", Full: true, Response: store.AIFileRestoreResult{}, Success: successApply201, Body: store.AIFileRestoreRequest{}},
		{Pattern: "GET /v1/operator/ai-file-restores", Summary: "List the latest AI file restores", Full: true, Response: store.AIFileRestoreList{}, Success: successRead, Query: []openAPIParam{{Name: "machine", Description: "Machine ID.", Required: true, Schema: map[string]any{"type": "string", "minLength": 1, "maxLength": 64}}}},
		{Pattern: "GET /v1/operator/ai-policy", Summary: "Read AI policy delivery receipts", Full: true, Response: store.AIPolicyReport{}, Success: successRead, Query: []openAPIParam{queryString("machine", "Machine ID. Includes the latest issue.", 64)}},
		{Pattern: "GET /v1/operator/usage", Summary: "Read Claude Code and OpenClaw usage by machine", Full: true, Response: store.UsageReport{}, Success: successRead,
			Query: []openAPIParam{queryInt("days", "Calendar days in the usage day zone including today. Defaults to 7.", 1, operator.MaxUsageReportDays), queryString("machine", "Active machine ID. Includes daily counts.", 256)}},
		{Pattern: "GET /v1/operator/usage-alerts", Summary: "Get usage alert settings", Full: true, Response: store.UsageAlertSettings{}},
		{Pattern: "POST /v1/operator/usage-alerts/preview", Summary: "Preview usage alert settings", Full: true, Body: store.UsageAlertValues{}, Response: store.UsageAlertSettingsPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/usage-alerts", Summary: "Save usage alert settings", Full: true, Body: store.UsageAlertSettingsRequest{}, Response: store.UsageAlertSettingsResult{}, Success: successApply200},
		{Pattern: "GET /v1/operator/ai-policy/helper-install", Summary: "Get the policy helper install command", Full: true, Response: operator.AIHelperInstall{}, Success: successRead, Query: []openAPIParam{helperMachine}},
		{Pattern: "GET /v1/operator/compliance", Summary: "Get the compliance board", Response: operator.ComplianceBoardResult{}, Full: true},
		{Pattern: "POST /v1/operator/compliance-policies/preview", Summary: "Preview a compliance policy", Body: compliancePolicyPreviewOperatorRequest{}, Response: operator.CompliancePolicyPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/compliance-policies", Summary: "Publish a compliance policy", Body: compliancePolicyPublishOperatorRequest{}, Response: operator.CompliancePolicyPublishResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/compliance-assignments/preview", Summary: "Preview a compliance assignment", Body: complianceAssignmentPreviewOperatorRequest{}, Response: operator.ComplianceAssignmentPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/compliance-assignments", Summary: "Assign a compliance policy", Body: complianceAssignmentOperatorRequest{}, Response: operator.ComplianceAssignmentResult{}, Success: successApply201},
		{Pattern: "GET /v1/operator/settings", Summary: "Get the settings board", Response: operator.SettingBoardResult{}},
		{Pattern: "POST /v1/operator/setting-policies/preview", Summary: "Preview a setting policy", Body: settingPolicyPreviewOperatorRequest{}, Response: operator.SettingPolicyPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/setting-policies", Summary: "Publish a setting policy", Body: settingPolicyPublishOperatorRequest{}, Response: operator.SettingPolicyPublishResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/setting-assignments/preview", Summary: "Preview a setting assignment", Body: settingAssignmentPreviewOperatorRequest{}, Response: operator.SettingAssignmentPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/setting-assignments", Summary: "Assign a setting policy", Body: settingAssignmentOperatorRequest{}, Response: operator.SettingAssignmentResult{}, Success: successApply201},

		// Reports.
		{Pattern: "GET /v1/operator/error-records/summary", Tag: "reports", Summary: "List the most frequent error fingerprints", Response: operator.ErrorSummary{}, Full: true, Query: []openAPIParam{errorSince, errorMachine, errorComponent}},
		{Pattern: "GET /v1/operator/error-records/devices", Tag: "reports", Summary: "Count stored errors by device and component", Response: operator.ErrorDevices{}, Full: true, Query: []openAPIParam{errorSince, errorMachine, errorComponent}},
		{Pattern: "GET /v1/operator/error-records/limits", Tag: "reports", Summary: "Count records and occurrences not stored by device", Response: operator.ErrorLimits{}, Full: true, Query: []openAPIParam{errorSince, errorMachine}},
		{Pattern: "GET /v1/operator/error-records/records", Tag: "reports", Summary: "Read one page of error records for a fingerprint", Response: operator.ErrorRecords{}, Full: true, Query: []openAPIParam{errorFingerprint, errorSince, errorMachine, errorComponent, queryString("cursor", "Use next_cursor from the preceding page with the same filters within 30 days of the first page. Omit cursor to start again.", operator.ErrorCursorBytes)}},
		{Pattern: "GET /v1/operator/reports", Summary: "List reports", Response: operator.ReportIndex{}},
		{Pattern: "GET /v1/operator/software-report", Summary: "Get the software report", Response: operator.SoftwareReport{}, Full: true},
		{Pattern: "GET /v1/operator/install-report", Summary: "Get the install report", Response: operator.InstallReport{}},
		{Pattern: "GET /v1/operator/update-report", Summary: "Get the update report: each device's ring, desired and running OpenClaw version, last deployment and what holds it", Response: operator.UpdateReport{},
			Query: []openAPIParam{
				queryEnum("ring", "Only include devices in this ring; none means devices in no ring.", "canary", "stable", "none"),
				queryEnum("held", "Only include devices that something holds back.", "1"),
			}},
		{Pattern: "GET /v1/operator/enrollment-report", Summary: "Get the enrollment report", Response: operator.EnrollmentReport{}},
		{Pattern: "GET /v1/operator/profile-report", Summary: "Get the profile report", Response: operator.ProfileReport{}},
		{Pattern: "GET /v1/operator/daily-report", Summary: "Get the daily report", Response: operator.DailyReportResult{},
			Query: []openAPIParam{queryInt("since_seconds", "Report on the last this many seconds.", 1, 0)}},
		{Pattern: "GET /v1/operator/data-disclosure", Summary: "Get the data disclosure", Response: operator.DataDisclosure{}},
		{Pattern: "GET /v1/operator/tickets", Summary: "List tickets", Response: operator.TicketReadResult{},
			Query: []openAPIParam{
				queryInt("days", "Number of days to include.", 1, 0),
				queryString("provider_ref", "Only include tickets with this provider reference.", 0),
			}},

		// Audit and changes.
		{Pattern: "GET /v1/operator/audit-events", Summary: "List audit events", Tag: "audit", Response: operator.AuditListResult{}, Full: true,
			Query: []openAPIParam{
				{Name: "audit_id", Description: "Only include the entry with this audit ID.", Schema: map[string]any{"type": "integer", "format": "int64", "minimum": 1}},
				repeated(queryEnum("action", "Only include these canonical audit actions.", store.AuditActions()...)),
				queryEnum("outcome", "Only include events with this outcome.", "ok", "failed"),
				queryEnum("denials", "How to include boundary denials.", "sampled", "all"),
				queryMachineID(),
				queryString("principal", "Only include events by this principal.", 512),
				queryString("capability", "Only include events authorized by this capability.", 512),
				queryString("source_kind", "Only include events from this source kind.", 128),
				queryString("correlation", "Only include events with this correlation ID.", 256),
				{Name: "from", Description: "Earliest event time, RFC 3339 with second precision.", Schema: map[string]any{"type": "string", "format": "date-time"}},
				{Name: "to", Description: "Latest event time, RFC 3339 with second precision.", Schema: map[string]any{"type": "string", "format": "date-time"}},
				queryLimit(operator.MaxAuditReadLimit),
				queryCursor(),
			}},
		{Pattern: "GET /v1/operator/changes", Summary: "List changes", Response: operator.ChangeListResult{},
			Query: []openAPIParam{
				queryString("kind", "Only include changes of this kind.", 0),
				queryString("subject", "Only include changes to this subject.", 0),
				queryMachineID(),
				{Name: "from", Description: "Earliest change time, RFC 3339.", Schema: map[string]any{"type": "string", "format": "date-time"}},
				{Name: "to", Description: "Latest change time, RFC 3339.", Schema: map[string]any{"type": "string", "format": "date-time"}},
				queryLimit(operator.MaxChangeReadLimit),
				queryCursor(),
			}},

		// Updates, tailnet and verifiers.
		{Pattern: "GET /v1/operator/updates", Summary: "List Agent updates", Response: operator.UpdateReadResult{},
			Query: []openAPIParam{
				queryString("channel", "Only include this update channel.", 0),
				queryString("status", "Only include updates with this status.", 0),
				queryString("version", "Only include this version.", 0),
				queryInt("limit", "Largest number of items to return.", 1, 0),
				queryCursor(),
			}},
		{Pattern: "GET /v1/operator/openclaw-installs", Summary: "List the OpenClaw install of each machine", Response: operator.OpenClawInstallsResult{}, Full: true,
			Description: "The latest OpenClaw observation of every machine that is not retired, the same read as the console's Apps > OpenClaw page: the version, whether the gateway runs a release AI-Intune installed (release ai_intune, other or unknown), the Node version, the channel and the newest OpenClaw job that succeeded, plus how many machines run each version. state is reported, not_measured (the Agent sent an observation without the OpenClaw install) or no_report. Text the Agent reported that is empty, too long or holds control characters comes back as null."},
		{Pattern: "GET /v1/operator/update-rings", Summary: "List the update rings", Response: operator.UpdateRingsResult{}, Full: true,
			Description: "Both update rings in the order a version reaches them, the same read as the console's Updates > Rings page: each ring's settings (soak_business_days is set on Stable only, the business days Stable waits after the Canary deployment of the same version finished), whether it is paused and by whom, how many active machines it holds and how many report, its running and paused deployments and its latest deployment. no_ring lists the active machines whose channel is not a ring; no deployment reaches them."},
		{Pattern: "GET /v1/operator/update-rings/{ring}", Summary: "Get an update ring", Response: operator.UpdateRingResult{}, Full: true,
			Description: "One update ring with its active machines (state, last check-in and the OpenClaw version each last reported), its running and paused deployments and its ten newest deployments. A ring other than canary or stable answers 404 UPDATE_RING_NOT_FOUND."},
		{Pattern: "POST /v1/operator/update-rings/{ring}/pause-preview", Summary: "Preview pausing an update ring", Body: updateRingPausePreviewOperatorRequest{}, Response: operator.UpdateRingPausePreviewResult{}, Success: successPreview,
			Description: "What pausing the ring would do, read now: the ring's current pause, the reason the pause would record, the ring's running deployments (each stops before its next batch; jobs already sent finish) and the revision and preview_digest the pause must send back. reason is required, at most 500 characters, with no leading or trailing spaces. A ring that is already paused previews with allowed false and the blocker ring_already_paused."},
		{Pattern: "POST /v1/operator/update-rings/{ring}/pause", Summary: "Pause an update ring", Body: updateRingPauseOperatorRequest{}, Response: operator.UpdateRingPauseResult{}, Success: successApply200,
			Description: "Pauses the ring as previewed. While a ring is paused no deployment in it opens a new batch, and creating a deployment to it is refused with 409 RING_PAUSED. Moving machines in or out of the ring stays allowed. The request carries the reason, the expected_revision and the preview_digest of the preview, and an Idempotency-Key; a ring that changed since the preview answers 412 UPDATE_RING_PREVIEW_STALE, and one already paused 409 UPDATE_RING_ALREADY_PAUSED."},
		{Pattern: "POST /v1/operator/update-rings/{ring}/resume-preview", Summary: "Preview resuming an update ring", Body: updateRingResumePreviewOperatorRequest{}, Response: operator.UpdateRingPausePreviewResult{}, Success: successPreview,
			Description: "What resuming the ring would do, read now: the pause it would clear and the deployments that pause stopped. Those deployments stay paused after the resume until someone continues each one. A ring that is not paused previews with allowed false and the blocker ring_not_paused."},
		{Pattern: "POST /v1/operator/update-rings/{ring}/resume", Summary: "Resume an update ring", Body: updateRingResumeOperatorRequest{}, Response: operator.UpdateRingPauseResult{}, Success: successApply200,
			Description: "Clears the ring's pause as previewed, so new deployments to the ring can start again. Deployments the pause stopped are listed in the receipt and stay paused until each is continued, because their facts may have changed while paused. The request carries the expected_revision and preview_digest of the preview and an Idempotency-Key; a ring that is not paused answers 409 UPDATE_RING_NOT_PAUSED."},
		{Pattern: "POST /v1/operator/update-rings/{ring}/soak-preview", Summary: "Preview changing how long Stable waits after Canary", Body: updateRingSoakPreviewOperatorRequest{}, Response: operator.UpdateRingSoakPreviewResult{}, Success: successPreview,
			Description: "What changing the stable ring's soak would do, read now: the full business days Stable waits after Canary finishes today and after the change, and, when a Canary release has finished, that version with the earliest promotion time under each wait and the gate's reasons after the change. Raising the wait can hold a version back that is ready now; lowering it can let one through. Only stable has a soak; business_days is 1 to 10 and reason is required. A wait equal to today's previews with allowed false and the blocker soak_unchanged. Admin only, with fresh MFA."},
		{Pattern: "POST /v1/operator/update-rings/{ring}/soak", Summary: "Change how long Stable waits after Canary", Body: updateRingSoakOperatorRequest{}, Response: operator.UpdateRingSoakResult{}, Success: successApply200,
			Description: "Sets the stable ring's soak as previewed. The promotion gate reads it the next time a Stable deployment is previewed or created. The request carries business_days, the reason, the expected_revision and the preview_digest of the preview, and an Idempotency-Key; a ring that changed since the preview answers 412 UPDATE_RING_PREVIEW_STALE, and a wait equal to today's 409 UPDATE_RING_SOAK_UNCHANGED. Admin only, with fresh MFA."},
		{Pattern: "GET /v1/operator/tailnet", Summary: "Get the tailnet overview", Response: operator.TailnetOverview{}},
		{Pattern: "POST /v1/operator/tailnet/peer-ignore-preview", Summary: "Preview ignoring a tailnet peer", Body: tailnetPeerIgnorePreviewBody{}, Response: operator.TailnetPeerIgnorePreview{}, Success: successPreview},
		{Pattern: "PUT /v1/operator/tailnet/peer-ignores/{id}", Summary: "Ignore a tailnet peer", Body: tailnetPeerIgnoreApplyBody{}, Response: operator.TailnetPeerIgnoreResult{}, Success: successApply200},
		{Pattern: "GET /v1/operator/verifiers", Summary: "List verifiers", Response: operator.VerifierListResult{}},
		{Pattern: "GET /v1/operator/verifiers/{id}", Summary: "Get a verifier", Response: operator.VerifierDetailResult{}, ETag: true},
		{Pattern: "POST /v1/operator/verifiers/preview", Summary: "Preview registering a verifier", Body: verifierPreviewOperatorRequest{}, Response: operator.VerifierPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/verifiers", Summary: "Register a verifier", Body: verifierCreateOperatorRequest{}, Response: verifierOperatorResponse{}, Success: successApply201},
		{Pattern: "POST /v1/operator/verifiers/{id}/assignment-preview", Summary: "Preview a verification assignment", Body: verificationAssignmentPreviewOperatorRequest{}, Response: operator.VerificationAssignmentPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/verifiers/{id}/assignments", Summary: "Assign a verifier", Body: verificationAssignmentOperatorRequest{}, Response: operator.VerificationAssignmentResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/verifiers/{id}/revocation-preview", Summary: "Preview revoking a verifier", Body: verifierRevocationPreviewOperatorRequest{}, Response: operator.VerifierRevocationPreviewResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/verifiers/{id}/revocations", Summary: "Revoke a verifier", Body: verifierRevocationOperatorRequest{}, Response: operator.VerifierRevocationResult{}, Success: successApply201},

		// Maintenance.
		{Pattern: "GET /v1/operator/maintenance/retention", Summary: "Get retention status", Response: operator.RetentionStatus{}},
		{Pattern: "POST /v1/operator/maintenance/retention/prune-preview", Summary: "Preview a retention prune", Body: retentionPrunePreviewBody{}, Response: operator.RetentionPrunePreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/maintenance/retention/prunes", Summary: "Run a retention prune", Body: retentionPruneApplyBody{}, Response: operator.RetentionPruneResult{}, Success: successApply200},
		{Pattern: "GET /v1/operator/maintenance/restore-drills", Summary: "List restore drills", Response: store.RestoreDrillListResult{},
			Query: []openAPIParam{queryInt("limit", "Largest number of items to return.", 1, 0)}},
		{Pattern: "GET /v1/operator/maintenance/restore-drills/{id}", Summary: "Get a restore drill", Response: store.RestoreDrillOperation{}},
		{Pattern: "POST /v1/operator/maintenance/restore-drill-preview", Summary: "Preview a restore drill", Body: restoreDrillPreviewBody{}, Response: operator.RestoreDrillPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/maintenance/restore-drills", Summary: "Start a restore drill", Body: restoreDrillApplyBody{}, Response: store.OperatorRestoreDrillResult{}, Success: successApply202},
		{Pattern: "GET /v1/operator/offline-alert-settings", Summary: "Get offline alert settings", Response: store.OfflineAlertSettings{}},
		{Pattern: "POST /v1/operator/offline-alert-settings/preview", Summary: "Preview offline alert settings", Body: struct {
			Minutes int `json:"minutes"`
		}{}, Response: store.OfflineAlertSettingsPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/offline-alert-settings", Summary: "Save offline alert settings", Body: store.OfflineAlertSettingsRequest{}, Response: store.OfflineAlertSettingsResult{}, Success: successApply200},

		// Disk clean rollouts.
		{Pattern: "GET /v1/operator/disk-clean/summaries", Summary: "List disk clean summaries", Response: diskCleanSummaryList{}},
		{Pattern: "GET /v1/operator/disk-clean/summaries/{id}", Summary: "Get a disk clean summary", Response: store.DiskCleanSummaryView{}},
		{Pattern: "POST /v1/operator/disk-clean/profile-preview", Summary: "Preview a disk clean profile", Body: diskCleanProfilePreviewBody{}, Response: store.DiskCleanProfilePreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-clean/profiles", Summary: "Publish a disk clean profile", Body: diskCleanProfilePublishBody{}, Response: store.DiskCleanProfileResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/disk-clean/dry-run-preview", Summary: "Preview a disk clean dry run", Body: diskCleanTargetPreviewBody{}, Response: store.DiskCleanDryRunPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-clean/dry-runs", Summary: "Start a disk clean dry run", Body: diskCleanTargetApplyBody{}, Response: store.DiskCleanDryRunResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/disk-clean/canary-preview", Summary: "Preview a disk clean canary", Body: diskCleanCanaryPreviewBody{}, Response: store.DiskCleanCanaryPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-clean/canaries", Summary: "Start a disk clean canary", Body: diskCleanCanaryApplyBody{}, Response: store.DiskCleanCanaryResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/disk-clean/continuation-preview", Summary: "Preview continuing a disk clean rollout", Body: diskCleanControlPreviewBody{}, Response: store.DiskCleanControlPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-clean/continuations", Summary: "Continue a disk clean rollout", Body: diskCleanControlApplyBody{}, Response: store.DiskCleanRolloutResult{}, Success: successApply201},
		{Pattern: "POST /v1/operator/disk-clean/abandonment-preview", Summary: "Preview abandoning a disk clean rollout", Body: diskCleanControlPreviewBody{}, Response: store.DiskCleanControlPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-clean/abandonments", Summary: "Abandon a disk clean rollout", Body: diskCleanControlApplyBody{}, Response: store.DiskCleanRolloutResult{}, Success: successApply201},

		// Disk operations.
		{Pattern: "GET /v1/operator/disk-ops/policies", Summary: "List disk policies", Response: openAPIItems[store.OpsPolicy]{}},
		{Pattern: "GET /v1/operator/disk-ops/policies/{id}", Summary: "Get a disk policy", Response: store.OpsPolicy{}},
		{Pattern: "POST /v1/operator/disk-ops/policies/preview", Summary: "Preview a disk policy", Body: store.DiskPolicyRequest{}, Response: store.DiskPolicyResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-ops/policies", Summary: "Save a disk policy", Body: store.DiskPolicyRequest{}, Response: store.DiskPolicyResult{}, Success: successApply201},
		{Pattern: "GET /v1/operator/disk-ops/approvals", Summary: "List disk approvals", Response: openAPIItems[store.OpsApproval]{},
			Query: []openAPIParam{
				queryString("state", "Only include approvals in this state.", 0),
				queryMachineID(),
				queryString("operation", "Only include approvals for this operation.", 0),
			}},
		{Pattern: "POST /v1/operator/disk-ops/approvals/{id}/decision/preview", Summary: "Preview a disk approval decision", Body: store.OpsApprovalDecisionRequest{}, Response: store.OpsApprovalDecisionResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-ops/approvals/{id}/decision", Summary: "Decide a disk approval", Body: store.OpsApprovalDecisionRequest{}, Response: store.OpsApprovalDecisionResult{}, Success: successApply201},
		{Pattern: "GET /v1/operator/disk-ops/status/{machine_id}", Summary: "Get the disk operations status of a machine", Response: store.DiskOpsStatus{}},
		{Pattern: "GET /v1/operator/disk-ops/reports", Summary: "List disk reports", Response: openAPIItems[store.DiskReportSummary]{},
			Query: []openAPIParam{queryMachineID()}},
		{Pattern: "GET /v1/operator/disk-ops/reports/{id}", Summary: "Get a disk report page", Response: store.DiskReportPage{},
			Query: []openAPIParam{queryCursor(), queryInt("limit", "Largest number of entries to return.", 1, 0)}},
		{Pattern: "POST /v1/operator/disk-ops/actions/preview", Summary: "Preview a disk action", Body: store.DiskActionRequest{}, Response: store.DiskActionPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-ops/actions/decide", Summary: "Decide a disk action",
			Description: "Without preview_digest the request previews the decision and returns 200. With preview_digest it applies the decision.",
			Body:        store.OpsApprovalDecisionRequest{}, Response: store.OpsApprovalDecisionResult{}, Success: successApply201, IdempotencyOptional: true},
		{Pattern: "GET /v1/operator/disk-ops/quarantine/{machine_id}", Summary: "List quarantined disk items on a machine", Response: openAPIItems[store.DiskQuarantineItem]{}},
		{Pattern: "POST /v1/operator/disk-ops/restores/preview", Summary: "Preview a disk restore", Body: store.DiskRestoreRequest{}, Response: store.DiskActionPreview{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-ops/restores", Summary: "Restore quarantined disk items", Body: store.OpsApprovalDecisionRequest{}, Response: store.OpsApprovalDecisionResult{}, Success: successApply201},
		{Pattern: "GET /v1/operator/disk-ops/ownership/{machine_id}/{scope}", Summary: "Get disk ownership", Response: store.DiskOwnership{}},
		{Pattern: "POST /v1/operator/disk-ops/ownership/preview", Summary: "Preview a disk ownership change", Body: store.DiskOwnershipRequest{}, Response: store.DiskOwnershipResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-ops/ownership", Summary: "Change disk ownership", Body: store.DiskOwnershipRequest{}, Response: store.DiskOwnershipResult{}, Success: successApply201},
		{Pattern: "GET /v1/operator/disk-ops/alerts", Summary: "List disk alerts", Response: openAPIItems[store.DiskAlert]{}},
		{Pattern: "POST /v1/operator/disk-ops/alerts/ack/preview", Summary: "Preview acknowledging disk alerts", Body: store.DiskAlertAckRequest{}, Response: store.DiskAlertAckResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/disk-ops/alerts/ack", Summary: "Acknowledge disk alerts", Body: store.DiskAlertAckRequest{}, Response: store.DiskAlertAckResult{}, Success: successApply201},

		// Schedules and scripts.
		{Pattern: "GET /v1/operator/schedules", Summary: "List schedules", Response: store.ScheduleListResponse{}},
		{Pattern: "GET /v1/operator/schedules/{id}", Summary: "Get a schedule", Response: store.Schedule{}},
		{Pattern: "POST /v1/operator/schedules/{operation}/{phase}", Summary: "Preview or apply a schedule change",
			Description: "The preview phase returns 200 and changes nothing. The apply phase needs the preview digest and an Idempotency-Key.",
			Body:        store.ScheduleRequest{}, Response: store.ScheduleResult{}, Success: successApply201, IdempotencyOptional: true},
		{Pattern: "POST /v1/operator/schedules/{id}/run-now", Summary: "Run a schedule now", Body: store.ScheduleRunNowRequest{}, Response: store.ScheduleRunNowResponse{}, Success: successApply200,
			Description:     "expected_revision must be the revision read from GET /v1/operator/schedules/{id}. Without it the run returns 428 PRECONDITION_REQUIRED; if the schedule changed since, 412 PRECONDITION_FAILED. Neither queues a job, both are audited, and a refused key can be retried with the current revision.",
			BodyDescription: "The schedule revision the caller reviewed."},
		{Pattern: "POST /v1/operator/schedule-jobs/{id}/cancel", Summary: "Cancel a scheduled job", Tag: "schedules", Body: store.ScheduleJobCancelRequest{}, Response: store.ScheduleJobCancelResponse{}, Success: successApply200},
		{Pattern: "GET /v1/operator/script-catalog", Summary: "List catalog scripts", Tag: "scripts", Response: scriptcatalog.CatalogResponse{}},
		{Pattern: "POST /v1/operator/script-runs/preview", Summary: "Preview a script run", Tag: "scripts", Body: store.ScriptRunRequest{}, Response: store.ScriptRunResult{}, Success: successPreview},
		{Pattern: "POST /v1/operator/script-runs", Summary: "Run a catalog script", Tag: "scripts", Body: store.ScriptRunRequest{}, Response: store.ScriptRunResult{}, Success: successApply201},

		// Certificate monitors.
		{Pattern: "GET /v1/operator/certificates", Summary: "List certificate monitors", Response: openAPIItems[certificates.Status]{}},
		{Pattern: "GET /v1/operator/certificates/{id}", Summary: "Get a certificate monitor", Response: certificates.Status{}},
		{Pattern: "POST /v1/operator/certificates", Summary: "Create a certificate monitor", Body: certificateWriteBody{}, BodyDescription: certificateBody + " revision is ignored.",
			Description: certificateWrites, Response: store.CertificateWriteResult{}, Success: successApply200},
		{Pattern: "PUT /v1/operator/certificates/{id}", Summary: "Update a certificate monitor", Body: certificateWriteBody{},
			BodyDescription: certificateBody + " revision must match the stored monitor.", Description: certificateWrites, Response: store.CertificateWriteResult{}, Success: successApply200},
		{Pattern: "DELETE /v1/operator/certificates/{id}", Summary: "Delete a certificate monitor", Body: certificateWriteBody{},
			BodyDescription: certificateBody + " Only revision is read; it must match the stored monitor.", Description: certificateWrites, Response: store.CertificateWriteResult{}, Success: successApply200},
		{Pattern: "POST /v1/operator/certificates/{id}/probe", Summary: "Probe a certificate monitor now", Body: certificateWriteBody{},
			BodyDescription: certificateBody + " Only revision is read; it must match the stored monitor.", Description: certificateWrites, Response: store.CertificateWriteResult{}, Success: successApply200},

		// Channels and secrets.
		{Pattern: "GET /v1/operator/channels", Summary: "List notification channels", Response: struct {
			Inbound   []chat.Status          `json:"inbound"`
			Allowlist []store.ChatUser       `json:"allowlist,omitempty"`
			Approvals []store.ChatApproval   `json:"approvals"`
			Bots      []store.ChannelBot     `json:"bots"`
			Rows      []openAPIChannelRow    `json:"channels"`
			Bindings  []store.ChannelBinding `json:"bindings"`
			Revision  int64                  `json:"revision"`
		}{}, WebErrors: true, Description: "allowlist is present only for admins. revision is the channel settings revision that console changes send back as expected_revision."},
		{Pattern: "GET /v1/operator/secrets", Summary: "List secret references", Response: []openAPISecretStatus{}, WebErrors: true},

		// Service tokens.
		{Pattern: "GET /v1/operator/service-tokens/self", Summary: "Describe the calling service token", Tag: "service-tokens", Response: struct {
			ID        string    `json:"id"`
			Name      string    `json:"name"`
			Scope     string    `json:"scope"`
			ExpiresAt time.Time `json:"expires_at"`
			MaxExpiry time.Time `json:"max_expiry"`
			Allowlist []string  `json:"allowlist"`
		}{}, Full: true},
		{Pattern: "POST /v1/operator/service-tokens/rotate", Summary: "Rotate the calling service token", Tag: "service-tokens",
			Description:     "Returns the replacement token once. The old token keeps working for a short overlap. Errors: 409 ALREADY_ROTATED, 403 MAX_LIFETIME, 429 RATE_LIMITED.",
			BodySchema:      map[string]any{"type": "object", "maxProperties": 0, "additionalProperties": false},
			BodyDescription: "An empty JSON object of at most 1 KiB.",
			Response: struct {
				ID        string    `json:"id"`
				Token     string    `json:"token"`
				ExpiresAt time.Time `json:"expires_at"`
				MaxExpiry time.Time `json:"max_expiry"`
			}{}, Full: true},

		// This document.
		{Pattern: "GET /v1/operator/openapi.json", Summary: "Get this OpenAPI document", Tag: "openapi",
			ResponseSchema: map[string]any{"type": "object", "description": "The OpenAPI 3.1 document of the operator API, generated from the routes of the running build.", "additionalProperties": true}},

		// Metrics.
		{Pattern: "GET /metrics", Summary: "Scrape Prometheus metrics", Tag: "metrics", Success: successPlain},
	}
}

type openAPIChannelRow struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
}

type openAPISecretStatus struct {
	Name   string `json:"name"`
	Ref    string `json:"ref"`
	Status string `json:"status"`
}

func findingBodySchema(reopen, apply bool) map[string]any {
	required := []string{"item_ids", "reason"}
	properties := map[string]any{
		"item_ids": map[string]any{
			"type": "array", "minItems": 1, "maxItems": store.AttentionLimit, "uniqueItems": true,
			"items":       map[string]any{"type": "integer", "minimum": 1},
			"description": "IDs of open findings on active devices.",
		},
		"reason": map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
	}
	if !reopen {
		required = append(required, "decision")
		properties["decision"] = map[string]any{"type": "string", "enum": []string{"acknowledged", "deferred"}}
		properties["until"] = map[string]any{"type": "string", "format": "date-time",
			"description": "Future Hub deadline within 7 days for acknowledgement or 30 days for deferral. Fractions are truncated to seconds. Apply with the deadline returned by preview."}
	}
	if apply {
		required = append(required, "preview_digest")
		properties["preview_digest"] = map[string]any{"type": "string", "pattern": "^sha256:[0-9a-f]{64}$"}
	}
	schema := map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	if !reopen {
		if apply {
			schema["required"] = append(required, "until")
		} else {
			properties["for_seconds"] = map[string]any{"type": "integer", "minimum": 3600, "maximum": 2592000, "description": "Whole seconds from Hub time. Maximum 604800 for acknowledgement or 2592000 for deferral."}
			schema["oneOf"] = []any{map[string]any{"required": []string{"until"}}, map[string]any{"required": []string{"for_seconds"}}}
			schema["if"] = map[string]any{"properties": map[string]any{"decision": map[string]any{"const": "acknowledged"}}}
			schema["then"] = map[string]any{"properties": map[string]any{"for_seconds": map[string]any{"maximum": 604800}}}
		}
	}
	return schema
}
