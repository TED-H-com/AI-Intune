package web

import (
	"fmt"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/rollout"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// promoteSentenceIDs names the catalog text of each promote gate reason. The
// gate and the Store write the English template; the page reads the reason
// back and shows this text in its own language.
var promoteSentenceIDs = map[phrase.Code]string{
	rollout.SayCanaryNeverDeployed:    "promote.canary_never_deployed",
	rollout.SayCanaryNoWitness:        "promote.canary_no_witness",
	rollout.SayCanaryStuck:            "promote.canary_stuck",
	rollout.SayWaitAfterCanary:        "promote.wait_after_canary",
	rollout.SayWaitAfterReapply:       "promote.wait_after_reapply",
	rollout.SayWaitDaysAfterCanary:    "promote.wait_days_after_canary",
	rollout.SayWaitDaysAfterReapply:   "promote.wait_days_after_reapply",
	rollout.SaySilentFailure:          "promote.silent_failure",
	rollout.SaySilentFailureSpan:      "promote.silent_failure_span",
	rollout.SaySilentFailureMore:      "promote.silent_failure_more",
	rollout.SayTargetRetired:          "promote.target_retired",
	rollout.SayTargetExcluded:         "promote.target_excluded",
	rollout.SayTargetNotRan:           "promote.target_not_ran",
	rollout.SayTargetNotSucceeded:     "promote.target_not_succeeded",
	rollout.SayTargetNotJudged:        "promote.target_not_judged",
	rollout.SayTargetIdentity:         "promote.target_identity_conflict",
	rollout.SayTargetClock:            "promote.target_clock_untrusted",
	rollout.SayTargetUnreachable:      "promote.target_unreachable",
	rollout.SayTargetSilentNow:        "promote.target_silent_now",
	rollout.SayTargetStale:            "promote.target_observation_stale",
	rollout.SayTargetOpenClawAbsent:   "promote.target_openclaw_absent",
	rollout.SayTargetNoWitness:        "promote.target_no_witness",
	rollout.SayTargetVersionUnknown:   "promote.target_version_unknown",
	rollout.SayTargetVersionOther:     "promote.target_version_other",
	rollout.SayTargetAppliedDistrust:  "promote.target_applied_untrusted",
	rollout.SayTargetAppliedMissing:   "promote.target_applied_missing",
	rollout.SayTargetAppliedOther:     "promote.target_applied_other",
	rollout.SayWorkloadNoEvidence:     "promote.workload_no_evidence",
	rollout.SayGateCanary:             "promote.gate_canary",
	rollout.SayGateJob:                "promote.gate_job",
	rollout.SayGateUnassigned:         "promote.gate_unassigned",
	rollout.SayGateAwaitingReport:     "promote.gate_awaiting_report",
	rollout.SayGateIncompleteReport:   "promote.gate_incomplete_report",
	rollout.SayGateProducerRevoked:    "promote.gate_producer_revoked",
	rollout.SayGateDigestMismatch:     "promote.gate_digest_mismatch",
	rollout.SayGateReleaseMismatch:    "promote.gate_release_mismatch",
	rollout.SayGateReleaseUnreported:  "promote.gate_release_unreported",
	rollout.SayGateStale:              "promote.gate_stale",
	rollout.SayGateFailed:             "promote.gate_failed",
	rollout.SayHubTimeZone:            "promote.hub_time_zone",
	rollout.SayCanaryUnfinished:       "promote.canary_unfinished",
	rollout.SayCanaryNoBoundary:       "promote.canary_no_boundary",
	rollout.SayCanaryBadBoundary:      "promote.canary_bad_boundary",
	rollout.SayEvidenceEpochMissing:   "promote.evidence_epoch_missing",
	rollout.SayCanaryBeforeEpoch:      "promote.canary_before_epoch",
	rollout.SayCanaryOtherRelease:     "promote.canary_other_release",
	rollout.SayCohortBeforeEpoch:      "promote.cohort_before_epoch",
	rollout.SayAppliedOutsideLineage:  "promote.applied_outside_lineage",
	rollout.SayAppliedUnfinished:      "promote.applied_unfinished",
	rollout.SayAppliedNoTerminal:      "promote.applied_no_terminal",
	rollout.SayAppliedNotSucceeded:    "promote.applied_not_succeeded",
	rollout.SayAppliedMaterial:        "promote.applied_material",
	rollout.SayCoverageWindowInvalid:  "promote.coverage_window_invalid",
	rollout.SayCoveragePolicyInvalid:  "promote.coverage_policy_invalid",
	rollout.SayLedgerReceivedInvalid:  "promote.ledger_received_invalid",
	rollout.SayLedgerReceivedAhead:    "promote.ledger_received_ahead",
	rollout.SayLedgerBeforeFinish:     "promote.ledger_before_finish",
	rollout.SayCoverageGapAfterFinish: "promote.coverage_gap_after_finish",
	rollout.SayLedgerTimeBackwards:    "promote.ledger_time_backwards",
	rollout.SayCoverageGap:            "promote.coverage_gap",
	rollout.SayCanaryBatchFailed:      "promote.canary_batch_failed",
	rollout.SayCanaryBatchIncomplete:  "promote.canary_batch_incomplete",
	rollout.SayCanaryPolicyChanged:    "promote.canary_policy_changed",
	rollout.SayCanaryOpenClawAbsent:   "promote.canary_openclaw_absent",
	rollout.SayCanaryVersionOther:     "promote.canary_version_other",
	rollout.SayCanaryEvidenceDistrust: "promote.canary_evidence_untrusted",
	rollout.SayLedgerEvidenceAhead:    "promote.ledger_evidence_ahead",
	rollout.SayEvidenceAfterReceived:  "promote.evidence_after_received",
	rollout.SayEvidenceLag:            "promote.evidence_lag",
	rollout.SayEvidenceNotForward:     "promote.evidence_not_forward",
	rollout.SayEvidenceGap:            "promote.evidence_gap",
	rollout.SayCoverageNoneAfter:      "promote.coverage_none_after_finish",
	rollout.SayCoverageNoneRecent:     "promote.coverage_none_recent",
	rollout.SayPolicyUnpublished:      "promote.policy_unpublished",
	rollout.SayPolicyGenerationBad:    "promote.policy_generation_invalid",
	rollout.SayPolicyInvalid:          "promote.policy_invalid",
	rollout.SayWitnessNone:            "promote.witness_none",
	rollout.SayWitnessTimeDistrust:    "promote.witness_time_untrusted",
	rollout.SayWitnessPolicyChanged:   "promote.witness_policy_changed",
	rollout.SayWitnessPolicyInvalid:   "promote.witness_policy_invalid",
	rollout.SayWitnessFailed:          "promote.witness_failed",
	rollout.SayWitnessIncomplete:      "promote.witness_incomplete",
	rollout.SayWitnessOpenClawAbsent:  "promote.witness_openclaw_absent",
	rollout.SayWitnessVersionOther:    "promote.witness_version_other",
	rollout.SayWitnessEvidenceAhead:   "promote.witness_evidence_ahead",
	rollout.SayWitnessStale:           "promote.witness_stale",
	rollout.SaySilentUnreachable:      "promote.silent_unreachable",
}

// promoteQuotedArg names, for a reason that quotes another sentence, which
// argument holds that sentence.
var promoteQuotedArg = map[phrase.Code]int{
	rollout.SaySilentFailure:         2,
	rollout.SaySilentFailureSpan:     3,
	rollout.SayTargetNoWitness:       1,
	rollout.SayTargetAppliedDistrust: 1,
}

func readsAsPromoteReason(text string) bool {
	_, ok := rollout.ParseSentence(text)
	return ok
}

// boundaryReasonText is why a deployment stopped at a batch boundary. A
// promote lock reads back into the gate's reasons, which show in the page's
// language. Any other reason shows as the Hub wrote it; one written in
// Chinese before the Hub wrote English stands in by its kind on other pages.
func boundaryReasonText(kind, reason string) displayText {
	summary := strings.TrimPrefix(reason, store.ErrPromoteLocked.Error()+": ")
	if list, ok := strings.CutPrefix(summary, rollout.LockedSummaryPrefix); ok {
		if reasons, ok := rollout.ParseReasons(list, readsAsPromoteReason); ok {
			return localized("promote.locked", promoteReasonsText(reasons))
		}
	}
	if hasHan(reason) {
		return chineseSourceText{reason, localized("dashboard.deployments.boundary_earlier", kind)}
	}
	return verbatimText(reason)
}

// promoteReasonsText is promote gate reasons, each one the gate wrote.
type promoteReasonsText []string

func (r promoteReasonsText) render(locale navigationLocale) (string, error) {
	separator, err := locale.text("promote.separator")
	if err != nil {
		return "", err
	}
	out := make([]string, len(r))
	for i, reason := range r {
		if out[i], err = renderPromoteReason(reason, locale); err != nil {
			return "", err
		}
	}
	return strings.Join(out, separator), nil
}

func renderPromoteReason(reason string, locale navigationLocale) (string, error) {
	parts, ok := rollout.ParseSentence(reason)
	if !ok {
		return "", fmt.Errorf("promote reason %q does not read back", reason)
	}
	var out strings.Builder
	for _, part := range parts {
		id, ok := promoteSentenceIDs[part.Code]
		if !ok {
			return "", fmt.Errorf("no catalog text for promote reason %q", part.Code)
		}
		args := append([]any(nil), part.Args...)
		if at, ok := promoteQuotedArg[part.Code]; ok && at < len(args) {
			if quoted, ok := args[at].(string); ok {
				args[at] = quotedReasonText(part.Code, quoted)
			}
		}
		text, err := locale.text(id, args...)
		if err != nil {
			return "", err
		}
		out.WriteString(text)
	}
	return out.String(), nil
}

// quotedReasonText is a sentence a promote reason quotes: reasons the Store
// gave for a device, or the silent failure the judge saw.
func quotedReasonText(code phrase.Code, text string) displayText {
	if reasons, ok := rollout.ParseReasons(text, readsAsPromoteReason); ok {
		return promoteReasonsText(reasons)
	}
	if code == rollout.SaySilentFailure || code == rollout.SaySilentFailureSpan {
		return judgeText{text, localized(silentFailureReasonID(text))}
	}
	return sourceText(text, localized("promote.reason.other"))
}
