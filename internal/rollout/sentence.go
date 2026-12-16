package rollout

import (
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
)

// The promote gate writes every reason from the templates below, and so does
// the Store for the facts it hands the gate. The API, the CLI and the Hub log
// read the English sentence; the console reads it back with ParseReasons and
// shows catalog text keyed by the same codes, so a Traditional Chinese page
// still reads in Chinese.
//
// ⚠ A code's wording may change, but the console keeps one catalog entry per
// code: change both together. internal/web tests compare them.
const (
	SayCanaryNeverDeployed phrase.Code = "canary_never_deployed"
	SayCanaryNoWitness     phrase.Code = "canary_no_witness"
	SayCanaryStuck         phrase.Code = "canary_stuck"
	SayWaitAfterCanary     phrase.Code = "wait_after_canary"
	SayWaitAfterReapply    phrase.Code = "wait_after_reapply"
	// The two below are the same waits when Stable waits more than one
	// business day after Canary.
	SayWaitDaysAfterCanary   phrase.Code = "wait_days_after_canary"
	SayWaitDaysAfterReapply  phrase.Code = "wait_days_after_reapply"
	SaySilentFailure         phrase.Code = "silent_failure"
	SaySilentFailureSpan     phrase.Code = "silent_failure_span"
	SaySilentFailureMore     phrase.Code = "silent_failure_more"
	SayTargetRetired         phrase.Code = "target_retired"
	SayTargetExcluded        phrase.Code = "target_excluded"
	SayTargetNotRan          phrase.Code = "target_not_ran"
	SayTargetNotSucceeded    phrase.Code = "target_not_succeeded"
	SayTargetNotJudged       phrase.Code = "target_not_judged"
	SayTargetIdentity        phrase.Code = "target_identity_conflict"
	SayTargetClock           phrase.Code = "target_clock_untrusted"
	SayTargetUnreachable     phrase.Code = "target_unreachable"
	SayTargetSilentNow       phrase.Code = "target_silent_now"
	SayTargetStale           phrase.Code = "target_observation_stale"
	SayTargetOpenClawAbsent  phrase.Code = "target_openclaw_absent"
	SayTargetNoWitness       phrase.Code = "target_no_witness"
	SayTargetVersionUnknown  phrase.Code = "target_version_unknown"
	SayTargetVersionOther    phrase.Code = "target_version_other"
	SayTargetAppliedDistrust phrase.Code = "target_applied_untrusted"
	SayTargetAppliedMissing  phrase.Code = "target_applied_missing"
	SayTargetAppliedOther    phrase.Code = "target_applied_other"
	SayWorkloadNoEvidence    phrase.Code = "workload_no_evidence"

	SayGateCanary            phrase.Code = "gate_canary"
	SayGateJob               phrase.Code = "gate_job"
	SayGateUnassigned        phrase.Code = "gate_unassigned"
	SayGateAwaitingReport    phrase.Code = "gate_awaiting_report"
	SayGateIncompleteReport  phrase.Code = "gate_incomplete_report"
	SayGateProducerRevoked   phrase.Code = "gate_producer_revoked"
	SayGateDigestMismatch    phrase.Code = "gate_digest_mismatch"
	SayGateReleaseMismatch   phrase.Code = "gate_release_mismatch"
	SayGateReleaseUnreported phrase.Code = "gate_release_unreported"
	SayGateStale             phrase.Code = "gate_stale"
	SayGateFailed            phrase.Code = "gate_failed"

	// The Store's facts: why the latest canary cannot be used at all.
	SayHubTimeZone          phrase.Code = "hub_time_zone"
	SayCanaryUnfinished     phrase.Code = "canary_unfinished"
	SayCanaryNoBoundary     phrase.Code = "canary_no_boundary"
	SayCanaryBadBoundary    phrase.Code = "canary_bad_boundary"
	SayEvidenceEpochMissing phrase.Code = "evidence_epoch_missing"
	SayCanaryBeforeEpoch    phrase.Code = "canary_before_epoch"
	SayCanaryOtherRelease   phrase.Code = "canary_other_release"
	SayCohortBeforeEpoch    phrase.Code = "cohort_before_epoch"

	// The Store's facts: why one target's applied job cannot witness.
	SayAppliedOutsideLineage phrase.Code = "applied_outside_lineage"
	SayAppliedUnfinished     phrase.Code = "applied_unfinished"
	SayAppliedNoTerminal     phrase.Code = "applied_no_terminal"
	SayAppliedNotSucceeded   phrase.Code = "applied_not_succeeded"
	SayAppliedMaterial       phrase.Code = "applied_material"

	// The Store's facts: why one target's workload evidence cannot witness.
	SayCoverageWindowInvalid  phrase.Code = "coverage_window_invalid"
	SayCoveragePolicyInvalid  phrase.Code = "coverage_policy_invalid"
	SayLedgerReceivedInvalid  phrase.Code = "ledger_received_invalid"
	SayLedgerReceivedAhead    phrase.Code = "ledger_received_ahead"
	SayLedgerBeforeFinish     phrase.Code = "ledger_before_finish"
	SayCoverageGapAfterFinish phrase.Code = "coverage_gap_after_finish"
	SayLedgerTimeBackwards    phrase.Code = "ledger_time_backwards"
	SayCoverageGap            phrase.Code = "coverage_gap"
	SayCanaryBatchFailed      phrase.Code = "canary_batch_failed"
	SayCanaryBatchIncomplete  phrase.Code = "canary_batch_incomplete"
	SayCanaryPolicyChanged    phrase.Code = "canary_policy_changed"
	SayCanaryOpenClawAbsent   phrase.Code = "canary_openclaw_absent"
	SayCanaryVersionOther     phrase.Code = "canary_version_other"
	SayCanaryEvidenceDistrust phrase.Code = "canary_evidence_untrusted"
	SayLedgerEvidenceAhead    phrase.Code = "ledger_evidence_ahead"
	SayEvidenceAfterReceived  phrase.Code = "evidence_after_received"
	SayEvidenceLag            phrase.Code = "evidence_lag"
	SayEvidenceNotForward     phrase.Code = "evidence_not_forward"
	SayEvidenceGap            phrase.Code = "evidence_gap"
	SayCoverageNoneAfter      phrase.Code = "coverage_none_after_finish"
	SayCoverageNoneRecent     phrase.Code = "coverage_none_recent"
	SayPolicyUnpublished      phrase.Code = "policy_unpublished"
	SayPolicyGenerationBad    phrase.Code = "policy_generation_invalid"
	SayPolicyInvalid          phrase.Code = "policy_invalid"
	SayWitnessNone            phrase.Code = "witness_none"
	SayWitnessTimeDistrust    phrase.Code = "witness_time_untrusted"
	SayWitnessPolicyChanged   phrase.Code = "witness_policy_changed"
	SayWitnessPolicyInvalid   phrase.Code = "witness_policy_invalid"
	SayWitnessFailed          phrase.Code = "witness_failed"
	SayWitnessIncomplete      phrase.Code = "witness_incomplete"
	SayWitnessOpenClawAbsent  phrase.Code = "witness_openclaw_absent"
	SayWitnessVersionOther    phrase.Code = "witness_version_other"
	SayWitnessEvidenceAhead   phrase.Code = "witness_evidence_ahead"
	SayWitnessStale           phrase.Code = "witness_stale"

	// SaySilentUnreachable is the reason the Store records for a canary
	// silent failure while a device is unreachable.
	SaySilentUnreachable phrase.Code = "silent_unreachable"
)

var sentenceTemplates = map[phrase.Code]string{
	SayCanaryNeverDeployed:   "No canary has deployed %s (digest %s)",
	SayCanaryNoWitness:       "Canary deployment %s has no successful witness",
	SayCanaryStuck:           "Canary deployment %s has stuck devices: %d",
	SayWaitAfterCanary:       "The canary finished at %s, and one full business day ends at %s at the earliest",
	SayWaitAfterReapply:      "The same artifact was applied again at %s, and one full business day ends at %s at the earliest",
	SayWaitDaysAfterCanary:   "The canary finished at %s, and %d full business days end at %s at the earliest",
	SayWaitDaysAfterReapply:  "The same artifact was applied again at %s, and %d full business days end at %s at the earliest",
	SaySilentFailure:         "Silent failure during the canary: %s at %s (%s)",
	SaySilentFailureSpan:     "Silent failure during the canary: %s from %s to %s (%s)",
	SaySilentFailureMore:     "Silent failures not listed: %d",
	SayTargetRetired:         "%s is retired, so nothing witnesses the canary result now",
	SayTargetExcluded:        "%s was excluded from the canary (%s)",
	SayTargetNotRan:          "%s did not run a canary job",
	SayTargetNotSucceeded:    "%s's canary job did not succeed",
	SayTargetNotJudged:       "%s has no current judgement",
	SayTargetIdentity:        "%s has an identity conflict now, so it cannot witness the canary",
	SayTargetClock:           "%s's clock is more than %s off the Hub's, so it cannot witness the canary",
	SayTargetUnreachable:     "%s is unreachable now",
	SayTargetSilentNow:       "%s has a silent failure now",
	SayTargetStale:           "%s has no fresh observation now (limit %s)",
	SayTargetOpenClawAbsent:  "%s now reports that OpenClaw is not installed",
	SayTargetNoWitness:       "%s cannot witness the canary: %s",
	SayTargetVersionUnknown:  "%s runs an unknown OpenClaw version now",
	SayTargetVersionOther:    "%s runs %s now, not %s",
	SayTargetAppliedDistrust: "%s's applied witness cannot be trusted: %s",
	SayTargetAppliedMissing:  "%s has no job that applied this digest successfully",
	SayTargetAppliedOther:    "%s last applied digest %s, not the canary's %s",
	SayWorkloadNoEvidence:    "No complete workload evidence from one batch",

	SayGateCanary:            "The canary on %s",
	SayGateJob:               " (job %s)",
	SayGateUnassigned:        " has no cross-failure-domain verifier yet: assign one on the job page",
	SayGateAwaitingReport:    " has a cross-failure-domain verifier assigned and waits for its complete report",
	SayGateIncompleteReport:  " has reports for only some verifier rules: run the assigned verifier again",
	SayGateProducerRevoked:   " has evidence only from revoked verifiers: assign an active cross-failure-domain verifier",
	SayGateDigestMismatch:    " has independent evidence with a conflicting digest: check the artifact, then rerun the canary",
	SayGateReleaseMismatch:   " has a cross-failure-domain verifier that saw another OpenClaw version: repair it, then rerun the canary",
	SayGateReleaseUnreported: " has a cross-failure-domain verifier that reported no structured version: upgrade it, then assign the verifier again",
	SayGateStale:             " has independent evidence older than the job's completion: assign the verifier again",
	SayGateFailed:            " has independent evidence that did not pass: repair it, then rerun the canary",

	SayHubTimeZone:          "The Hub host time zone is unavailable, so complete business days cannot be counted: %s",
	SayCanaryUnfinished:     "The latest canary deployment %s is still %s, so an older result cannot be used",
	SayCanaryNoBoundary:     "The latest canary deployment %s has no observation sequence boundary: rerun the canary",
	SayCanaryBadBoundary:    "The latest canary deployment %s has an invalid observation sequence boundary: rerun the canary",
	SayEvidenceEpochMissing: "The Hub has no start boundary for canary evidence history yet: rerun the canary after the recorder starts",
	SayCanaryBeforeEpoch:    "The latest canary deployment %s finished before the evidence history boundary %s: rerun the canary",
	SayCanaryOtherRelease:   "The latest canary deployment %s is %s (digest %s), so the older %s (digest %s) result cannot be used",
	SayCohortBeforeEpoch:    "The cohort of canary %s did not finish strictly after the evidence history boundary %s: rerun the canary",

	SayAppliedOutsideLineage: "The latest OpenClaw job that applied the digest, %s, ran outside the canary retry lineage: rerun the canary",
	SayAppliedUnfinished:     "OpenClaw job %s is still %s",
	SayAppliedNoTerminal:     "OpenClaw job %s has no valid finish time, so its time order cannot be trusted",
	SayAppliedNotSucceeded:   "The latest explicit OpenClaw job %s is %s, not succeeded",
	SayAppliedMaterial:       "The latest explicit OpenClaw job %s has incomplete or inconsistent material",

	SayCoverageWindowInvalid:  "The canary workload observation window has an invalid time",
	SayCoveragePolicyInvalid:  "The active workload policy is invalid, so continuous observation cannot be checked",
	SayLedgerReceivedInvalid:  "The workload observation ledger has an invalid Hub receive time, so its time coverage cannot be trusted",
	SayLedgerReceivedAhead:    "The workload observation ledger has a Hub receive time later than the time of this check",
	SayLedgerBeforeFinish:     "A workload observation appended after the canary finished is dated before it finished, so the Hub clock order cannot be trusted",
	SayCoverageGapAfterFinish: "No workload observation arrived for more than %s after the canary finished",
	SayLedgerTimeBackwards:    "The Hub time in the workload observation ledger went backwards, so continuous coverage cannot be trusted",
	SayCoverageGap:            "Workload observations have a gap longer than %s",
	SayCanaryBatchFailed:      "A batch of workload observations failed during the canary",
	SayCanaryBatchIncomplete:  "A batch of workload observations had incomplete evidence during the canary",
	SayCanaryPolicyChanged:    "The workload policy generation or token changed during the canary",
	SayCanaryOpenClawAbsent:   "A batch of observations reported that OpenClaw was not installed during the canary",
	SayCanaryVersionOther:     "The workload version was %q during the canary, not %s",
	SayCanaryEvidenceDistrust: "A batch of workload observations had no trustworthy evidence time during the canary",
	SayLedgerEvidenceAhead:    "The workload observation ledger has an evidence time later than the time of this check",
	SayEvidenceAfterReceived:  "A workload observation has an evidence time later than the time the Hub received it",
	SayEvidenceLag:            "Workload measurements lag the Hub's receipt by more than %s",
	SayEvidenceNotForward:     "Workload observation evidence times did not move strictly forward, so continuous coverage cannot be trusted",
	SayEvidenceGap:            "Workload measurements have a gap longer than %s",
	SayCoverageNoneAfter:      "No workload observation covers the time after the canary finished",
	SayCoverageNoneRecent:     "No workload observation covers the last %s",
	SayPolicyUnpublished:      "The Hub has not published an active workload expectations policy",
	SayPolicyGenerationBad:    "The generation of the Hub's active workload expectations policy is invalid",
	SayPolicyInvalid:          "The Hub's active workload expectations policy is invalid",
	SayWitnessNone:            "No workload observation has complete evidence from one batch yet",
	SayWitnessTimeDistrust:    "The latest workload observation has no trustworthy measurement time",
	SayWitnessPolicyChanged:   "The workload expectations changed, and no batch has completed under the new rules yet",
	SayWitnessPolicyInvalid:   "The latest workload observation was measured under an invalid expectations policy",
	SayWitnessFailed:          "The latest batch of workload observations failed",
	SayWitnessIncomplete:      "The latest batch of workload observations has incomplete evidence",
	SayWitnessOpenClawAbsent:  "The OpenClaw observation behind the workload witness says OpenClaw is not installed",
	SayWitnessVersionOther:    "The OpenClaw version of the workload witness is %q, not %s",
	SayWitnessEvidenceAhead:   "The evidence time of the workload witness is later than the time of this check",
	SayWitnessStale:           "The workload witness is not fresh (limit %s)",

	SaySilentUnreachable: "Unreachable",
}

var gateStates = []phrase.Code{
	SayGateUnassigned, SayGateAwaitingReport, SayGateIncompleteReport, SayGateProducerRevoked,
	SayGateDigestMismatch, SayGateReleaseMismatch, SayGateReleaseUnreported, SayGateStale, SayGateFailed,
}

var sentenceShapes = []phrase.Shape{
	{{Codes: []phrase.Code{SayGateCanary}}, {Optional: true, Codes: []phrase.Code{SayGateJob}}, {Codes: gateStates}},
}

var sentences = phrase.NewBook(sentenceTemplates, sentenceShapes, phrase.Durations{})

// Sentences is the promote gate's template book: its codes and English wording.
func Sentences() *phrase.Book { return sentences }

// Say writes one reason from its parts.
func Say(parts ...phrase.Part) string { return sentences.Format(parts...) }

// ParseSentence reads one reason back into its parts. It reports false for a
// reason the gate did not write in this form, such as one stored in Chinese
// before the gate wrote English.
func ParseSentence(text string) ([]phrase.Part, bool) { return sentences.Parse(text) }

// reasonSeparator joins the reasons of one decision, and of one fact the
// Store gives for a target.
const reasonSeparator = "; "

// LockedSummaryPrefix starts the summary of a decision that locks promotion.
const LockedSummaryPrefix = "Promotion is locked: "

// JoinReasons joins reasons the way ParseReasons reads them back.
func JoinReasons(reasons []string) string { return strings.Join(reasons, reasonSeparator) }

// ParseReasons reads reasons joined by the gate back into one list of parts
// per reason. A reason may itself hold the separator, and a reason that
// starts or ends with an argument reads back from almost any text, so the
// text is cut at the first separator where every piece reads back as a
// reason; read reports whether a piece does. The whole text is one reason
// only when no cut works. It reports false when nothing reads back.
func ParseReasons(text string, read func(string) bool) ([]string, bool) {
	if text == "" {
		return nil, false
	}
	for at := 0; ; {
		cut := strings.Index(text[at:], reasonSeparator)
		if cut < 0 {
			break
		}
		at += cut
		if head := text[:at]; read(head) {
			if rest, ok := ParseReasons(text[at+len(reasonSeparator):], read); ok {
				return append([]string{head}, rest...), true
			}
		}
		at += len(reasonSeparator)
	}
	if read(text) {
		return []string{text}, true
	}
	return nil, false
}
