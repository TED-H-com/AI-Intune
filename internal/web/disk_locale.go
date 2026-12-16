package web

import (
	"fmt"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/diskpolicy"
)

// The deep disk report, quarantine and policy pages show codes that the
// reviewed disk scripts and the Store write. Each map names the catalog text
// for a known code; an unknown code, such as a report from a newer Agent,
// shows as it was stored.
var (
	diskActionHeadingIDs = map[string]string{
		"quarantine": "disk.action.heading.quarantine", "delete": "disk.action.heading.delete",
		"restore": "disk.action.heading.restore", "reject": "disk.action.heading.reject",
	}
	diskReportCategoryIDs = map[string]string{
		"app-update-backups":        "disk.report.category.app_update_backups",
		"installer-leftovers":       "disk.report.category.installer_leftovers",
		"release-build-directories": "disk.report.category.release_build_directories",
		"unused-docker-images":      "disk.report.category.unused_docker_images",
		"caches-models":             "disk.report.category.caches_models",
		"orphaned-processes":        "disk.report.category.orphaned_processes",
		"agent-session-stores":      "disk.report.category.agent_session_stores",
		"duplicate-archives":        "disk.report.category.duplicate_archives",
	}
	diskReportConfidenceIDs = map[string]string{
		"high": "disk.report.confidence.high", "medium": "disk.report.confidence.medium", "low": "disk.report.confidence.low",
	}
	diskReportActionIDs = map[string]string{
		"quarantine": "disk.report.action.quarantine", "delete": "disk.report.action.delete",
		"keep": "disk.report.action.keep", "investigate": "disk.report.action.investigate",
	}
	diskReportSourceIDs = map[string]string{
		"": "disk.report.source.unknown", "unknown": "disk.report.source.unknown", "atime": "disk.report.source.atime",
		"all-container references": "disk.report.source.containers", "process start ticks": "disk.report.source.process_start",
	}
	diskReportEvidenceIDs = map[string]string{
		"weak": "disk.report.evidence.weak", "strong": "disk.report.evidence.strong", "unknown": "disk.report.evidence.unknown",
	}
	diskReportAgeIDs = map[string]string{
		"0-7 days": "disk.report.age.week", "7-30 days": "disk.report.age.month",
		"30-90 days": "disk.report.age.quarter", "90+ days": "disk.report.age.older",
	}
	diskReportOwnerIDs = map[string]string{
		"unknown": "disk.report.owner.unknown", "sandbox helper": "disk.report.owner.sandbox",
	}
	diskReportExclusionIDs = map[string]string{
		"current/rollback manifests unknown; review required":  "disk.report.exclusion.release",
		"generation references unknown; review required":       "disk.report.exclusion.generation",
		"installer holder visibility unknown; review required": "disk.report.exclusion.installer",
		"active model/service lease unknown; review required":  "disk.report.exclusion.model",
		"shared-layer reclaim and rollback references unknown": "disk.report.exclusion.docker",
	}
	diskReportNoticeIDs = map[string]string{
		"Access times are weak under relatime/noatime.":                                 "disk.report.notice.weak_atime",
		"Root inventory requires a read-only helper; inaccessible entries are unknown.": "disk.report.notice.root_helper",
		"Protection path resolution failed; scan deferred without reading aliases.":     "disk.report.notice.protection_failed",
		"Holder visibility incomplete; installer candidates are excluded.":              "disk.report.notice.holders_incomplete",
		"Protection alias changed; remaining scan deferred.":                            "disk.report.notice.alias_changed",
		"Subtrees skipped: no O_NOATIME permission.":                                    "disk.report.notice.subtrees_noatime",
		"Process-holder inventory inaccessible.":                                        "disk.report.notice.holders_inaccessible",
		"Docker inventory unavailable or incomplete; no clean verdict.":                 "disk.report.notice.docker_incomplete",
	}
	diskReportNoticeLabelIDs = map[string]string{
		"Archive hashing": "disk.report.notice.archive_hashing", "Process-holder inventory": "disk.report.notice.holder_inventory",
	}
	diskReportExcludedIDs = map[string]string{"protected": "disk.report.excluded.protected"}
	// DiskReportDecisions writes "<manifest action>: <approval state>".
	diskReportDecisionIDs = map[string]string{
		"quarantine: consumed": "disk.report.decision.quarantine_used", "delete: consumed": "disk.report.decision.delete_used",
		"quarantine: rejected": "disk.report.decision.quarantine_rejected", "delete: rejected": "disk.report.decision.delete_rejected",
		"reject: rejected": "disk.report.decision.rejected", "reject: consumed": "disk.report.decision.rejected",
	}
	diskQuarantineStateIDs = map[string]string{
		"quarantined": "disk.quarantine.state.quarantined", "restore_pending": "disk.quarantine.state.restore_pending",
		"needs_recovery": "disk.quarantine.state.needs_recovery",
	}
	diskApprovalApplyIDs = map[string]string{
		"approved": "disk.approval_review.apply.approved", "rejected": "disk.approval_review.apply.rejected",
	}
	diskPolicyWarningIDs = map[string]string{
		"Execution requires reviewed disk adapters and deployment-configured canary evidence.": "disk.policy_review.warning.canary",
	}
	diskPolicyFieldIDs = map[string]string{
		"data_mounts": "disk.policy_review.field.data_mounts", "canary_days": "disk.policy_review.field.canary_days",
		"growth": "disk.policy_review.field.growth", "schema_version": "disk.policy_review.field.schema_version",
		"user_tmp_min_days": "disk.policy_review.field.user_tmp", "var_tmp_min_days": "disk.policy_review.field.var_tmp",
		"docker_min_hours": "disk.policy_review.field.docker_hours", "docker_mode": "disk.policy_review.field.docker_mode",
		"journald_max_mib": "disk.policy_review.field.journal", "cargo_min_days": "disk.policy_review.field.cargo",
		"uv_mode": "disk.policy_review.field.uv", "npm_mode": "disk.policy_review.field.npm",
		"tool_cache_mode": "disk.policy_review.field.tool_cache", "protect_paths": "disk.policy_review.field.protect_paths",
		"warn_percent": "disk.policy_review.field.warn", "critical_percent": "disk.policy_review.field.critical",
		"deep_report_above_percent": "disk.policy_review.field.deep", "quarantine_ttl_days": "disk.policy_review.field.quarantine_ttl",
		"max_items": "disk.policy_review.field.max_items", "max_entries": "disk.policy_review.field.max_entries",
		"max_seconds": "disk.policy_review.field.max_seconds",
	}
)

// diskReportNotice names a deep report notice in the page language. The
// script writes "<what> skipped: no O_NOATIME permission" for a part it
// could not read; a reviewed root keeps its own name.
func diskReportNotice(notice string) displayText {
	if id, ok := diskReportNoticeIDs[notice]; ok {
		return localized(id)
	}
	if what, ok := strings.CutSuffix(notice, " skipped: no O_NOATIME permission"); ok && what != "" {
		return localized("disk.report.notice.noatime_skipped", codeText(diskReportNoticeLabelIDs, what))
	}
	return verbatimText(notice)
}

// diskReportDecision says what became of a report item that already has a
// decision.
func diskReportDecision(decision string) displayText {
	return codeText(diskReportDecisionIDs, decision)
}

// diskExpiryText presents the remaining TTL alongside the separately rendered
// absolute UTC deadline. It does not promise that safety-deferred expiry ran.
func diskExpiryText(seconds int64) localizedText {
	switch {
	case seconds <= 0:
		return localized("disk.quarantine.expiry.due")
	case seconds >= 2*86400:
		return localized("disk.quarantine.expiry.days", seconds/86400)
	case seconds >= 86400:
		return localized("disk.quarantine.expiry.day")
	case seconds >= 3600:
		return localized("disk.quarantine.expiry.hours", (seconds+3599)/3600)
	case seconds >= 60:
		return localized("disk.quarantine.expiry.minutes", (seconds+59)/60)
	}
	return localized("disk.quarantine.expiry.under_minute")
}

// diskPolicyValue shows one setting of a policy revision. An empty list and
// a missing growth override read as words; numbers, modes and paths are the
// policy's own values.
func diskPolicyValue(value any) displayText {
	switch v := value.(type) {
	case []string:
		if len(v) == 0 {
			return localized("disk.policy_review.not_set")
		}
		return verbatimText(strings.Join(v, ", "))
	case *diskpolicy.DiskGrowthPolicy:
		if v == nil {
			return localized("disk.policy_review.hub_default")
		}
		return localized("disk.policy_review.growth", v.GBPerHour, v.WindowMinutes)
	case nil:
		return localized("disk.policy_review.not_set")
	}
	return verbatimText(strings.TrimSpace(fmt.Sprint(value)))
}

// diskActionTitle is the confirm page's title for an action this Hub knows;
// for any other action the page keeps its plain English title.
func diskActionTitle(action string) localizedText {
	if id, ok := diskActionHeadingIDs[action]; ok {
		return localized(id)
	}
	return localizedText{}
}

func init() {
	code := func(ids map[string]string) func(string) displayText {
		return func(c string) displayText { return codeText(ids, c) }
	}
	funcs["diskActionHeading"] = code(diskActionHeadingIDs)
	funcs["diskCategory"] = code(diskReportCategoryIDs)
	funcs["diskConfidence"] = code(diskReportConfidenceIDs)
	funcs["diskSuggestedAction"] = code(diskReportActionIDs)
	funcs["diskLastUsedSource"] = code(diskReportSourceIDs)
	funcs["diskEvidence"] = code(diskReportEvidenceIDs)
	funcs["diskAgeBucket"] = code(diskReportAgeIDs)
	funcs["diskOwnerApp"] = code(diskReportOwnerIDs)
	funcs["diskExclusion"] = code(diskReportExclusionIDs)
	funcs["diskExcludedName"] = code(diskReportExcludedIDs)
	funcs["diskQuarantineState"] = code(diskQuarantineStateIDs)
	funcs["diskApprovalApply"] = code(diskApprovalApplyIDs)
	funcs["diskPolicyWarning"] = code(diskPolicyWarningIDs)
	funcs["diskPolicyField"] = code(diskPolicyFieldIDs)
	funcs["diskPolicyValue"] = diskPolicyValue
	funcs["diskReportNotice"] = diskReportNotice
	funcs["diskReportDecision"] = diskReportDecision
	funcs["diskExpiry"] = diskExpiryText
	funcs["diskReportConfidences"] = func() []string { return []string{"high", "medium", "low"} }
	funcs["approvalStateText"] = func(state string) displayText { return localized(approvalStateLabelID(state)) }
}
