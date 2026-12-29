package web

import (
	"errors"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func init() {
	funcs["restoreDrillStateLabelID"] = func(state store.RestoreDrillState) string { return restoreDrillStateLabelIDs[state] }
	funcs["restoreDrillPhaseLabelID"] = func(phase store.RestoreDrillPhase) string { return restoreDrillPhaseLabelIDs[phase] }
	funcs["retentionTableLabelID"] = func(table string) string { return retentionTableLabelIDs[table] }
	funcs["restoreDrillFailure"] = restoreDrillFailure
}

// The label ID maps below are "" for a value the catalog has no label for;
// the page shows that value as data.
var restoreDrillStateLabelIDs = map[store.RestoreDrillState]string{
	store.RestoreDrillQueued:    "maintenance.drill.state.queued",
	store.RestoreDrillRunning:   "maintenance.drill.state.running",
	store.RestoreDrillSucceeded: "maintenance.drill.state.succeeded",
	store.RestoreDrillFailed:    "maintenance.drill.state.failed",
}

var restoreDrillPhaseLabelIDs = map[store.RestoreDrillPhase]string{
	store.RestoreDrillPhaseQueued:    "maintenance.drill.phase.queued",
	store.RestoreDrillPhaseVerifying: "maintenance.drill.phase.verifying",
	store.RestoreDrillPhaseComplete:  "maintenance.drill.phase.complete",
}

// retentionTableLabelIDs names the evidence tables a cleanup preview counts.
var retentionTableLabelIDs = map[string]string{
	"observed_state":               "maintenance.observations",
	"machine_checkins":             "maintenance.checkins",
	"ticket_occupancy_observation": "maintenance.occupancy",
	"finding_items":                "maintenance.table.finding_items",
	"ai_policy_issues":             "maintenance.table.ai_policy_issues",
	"ai_file_restores":             "maintenance.table.ai_file_restores",
	"ai_usage_alert_episodes":      "maintenance.table.ai_usage_alert_episodes",
	"ai_usage_alert_reservations":  "maintenance.table.ai_usage_alert_reservations",
	"ai_usage_windows":             "maintenance.table.ai_usage_windows",
	"ai_usage_batches":             "maintenance.table.ai_usage_batches",
	"finding_decisions":            "maintenance.table.finding_decisions",
	"canary_silent_failures":       "maintenance.table.canary_silent_failure",
	"notifications":                "maintenance.table.notifications",
}

var restoreDrillFailureIDs = map[string]string{
	operator.RestoreDrillFailureNoBackup:      "maintenance.drill.failure.no_backup",
	operator.RestoreDrillFailureUnsafeBackup:  "maintenance.drill.failure.unsafe_backup",
	operator.RestoreDrillFailureBackupChanged: "maintenance.drill.failure.backup_changed",
	operator.RestoreDrillFailureEmptyRegistry: "maintenance.drill.failure.empty_registry",
	operator.RestoreDrillFailureStamp:         "maintenance.drill.failure.stamp",
	operator.RestoreDrillFailureVerification:  "maintenance.drill.failure.verification",
}

// restoreDrillFailure says why a drill failed: the sentence its failure code
// names, or the detail the Hub recorded when the code is not one of them.
func restoreDrillFailure(o store.RestoreDrillOperation) displayText {
	if o.ErrorDetail == nil {
		return localized("maintenance.drill.no_detail")
	}
	if o.ErrorCode != nil {
		if id, ok := restoreDrillFailureIDs[*o.ErrorCode]; ok {
			return localized(id)
		}
	}
	return sourceText(*o.ErrorDetail, localized("maintenance.drill.failure.other"))
}

// maintenanceRefusalTexts words the refusals of a retention cleanup and a
// restore drill. Their typed confirmation is a phrase, not a name, and a
// retention revision changes only when another cleanup runs.
var maintenanceRefusalTexts = map[string]localizedText{
	store.OperatorCodeRetentionPolicyInvalid:   localized("maintenance.refusal.policy_invalid"),
	store.OperatorCodePreconditionFailed:       localized("maintenance.refusal.revision_changed"),
	store.OperatorCodeRetentionPreviewStale:    localized("maintenance.refusal.scope_changed"),
	store.OperatorCodeRetentionNothingToPrune:  localized("maintenance.refusal.nothing_to_prune"),
	store.OperatorCodeConfirmationMismatch:     localized("maintenance.refusal.confirmation"),
	store.OperatorCodeRestoreDrillInvalid:      localized("maintenance.refusal.drill_invalid"),
	store.OperatorCodeRestoreDrillPreviewStale: localized("maintenance.refusal.backup_changed"),
	store.OperatorCodeRestoreDrillActive:       localized("maintenance.refusal.drill_active"),
}

// maintenanceRefusal is operatorRefusal with the maintenance wording of the
// refusals above.
func maintenanceRefusal(err error) []displayText {
	texts := operatorRefusal(err)
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) {
		if text, ok := maintenanceRefusalTexts[rejection.Code]; ok {
			texts[len(texts)-1] = text
		}
	}
	return texts
}

const maintenanceBack = "/tenant/maintenance"
