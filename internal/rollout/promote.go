package rollout

import (
	"fmt"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

type IndependentGateState string

const (
	IndependentGateUnassigned         IndependentGateState = "unassigned"
	IndependentGateAwaitingReport     IndependentGateState = "awaiting_report"
	IndependentGateIncompleteReport   IndependentGateState = "incomplete_report"
	IndependentGateProducerRevoked    IndependentGateState = "producer_revoked"
	IndependentGateDigestMismatch     IndependentGateState = "digest_mismatch"
	IndependentGateReleaseMismatch    IndependentGateState = "release_mismatch"
	IndependentGateReleaseUnreported  IndependentGateState = "release_unreported"
	IndependentGateStale              IndependentGateState = "stale"
	IndependentGateFailed             IndependentGateState = "failed"
	IndependentGateCanaryNotSucceeded IndependentGateState = "canary_not_succeeded"
	IndependentGatePassed             IndependentGateState = "passed"
)

type CanaryTarget struct {
	MachineID        string
	DisplayName      string
	JobID            string
	ExcludedReason   string
	Ran              bool
	Succeeded        bool
	Judged           bool
	Retired          bool
	IdentityConflict bool
	ClockUntrusted   bool
	Unreachable      bool
	SilentNow        bool
	LastObservation  time.Time
	// WorkloadObserved：這台在帳本上有沒有 workload observation witness 列。
	// ⚠ 沒有列的時候 OpenClawPresent 會是 false，而那個 false 的意思是
	// 「這台從來沒回報過」，不是「它回報了，而且說沒裝」。
	WorkloadObserved bool
	OpenClawPresent  bool
	RunningVersion   string
	AppliedDigest    string
	// AppliedReason 是 current explicit OpenClaw attempt 無法作為 applied
	// witness 的具體原因。非空永遠 fail closed，即使 digest 字串剛好相同。
	AppliedReason   string
	WorkloadReady   bool
	WorkloadReason  string
	IndependentGate IndependentGateState
}

type IndependentGateTarget struct {
	MachineID   string
	DisplayName string
	JobID       string
	State       IndependentGateState
}

type SilentFailure struct {
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	DisplayName string
	Reason      string
}

type CanaryRun struct {
	DeploymentID string
	FinishedAt   time.Time
	// WaitFrom 是完整工作天的起點。FinishedAt 永遠保留 canary lineage 的
	// factual completion，因為 silent-failure history 必須從那一刻開始查。
	// lineage 外的套用必須重跑 canary，因此目前 WaitFrom 與 FinishedAt 相同。
	WaitFrom time.Time
	Stuck    int
	Targets  []CanaryTarget
}

type PromoteFacts struct {
	Version     string
	Digest      string
	Canary      *CanaryRun
	CanaryBlock string
	Silent      []SilentFailure
	// SoakBusinessDays is how many full business days Stable waits after
	// the canary (the Stable ring's setting, 1 to 10). Zero reads as 1, the
	// wait before the setting existed.
	SoakBusinessDays int
}

type PromoteDecision struct {
	Allowed            bool
	Reasons            []string
	EarliestAt         time.Time
	IndependentTargets []IndependentGateTarget
	// SoakSkipped is set only by ExpediteGate, when the business-day wait
	// after the canary was still running and the expedite let it pass.
	// SkippedUntil is when that wait would have ended. EarliestAt stays
	// unset: nothing is left to wait for.
	SoakSkipped  bool
	SkippedUntil time.Time
	facts        PromoteFacts
	loc          *time.Location
}

const promoteTimeFormat = "2006-01-02 15:04 MST"

// PromoteGate 是 stable 開單前唯一的純判決；國定假日刻意不認，因為 Hub 沒有假日表。
func PromoteGate(f PromoteFacts, now time.Time, loc *time.Location) PromoteDecision {
	return promoteGate(f, now, loc, false)
}

// ExpediteGate is PromoteGate for one version an admin chose to send to
// Stable before the business-day wait after Canary ends. It skips that wait
// and nothing else: the canary must have finished with every target
// succeeded, the verifier must have passed, no silent failure may have
// appeared since, and each canary machine must have sent healthy evidence
// received after the canary finished (WorkloadReady carries that floor).
func ExpediteGate(f PromoteFacts, now time.Time, loc *time.Location) PromoteDecision {
	return promoteGate(f, now, loc, true)
}

func promoteGate(f PromoteFacts, now time.Time, loc *time.Location, skipSoak bool) PromoteDecision {
	if loc == nil {
		loc = time.Local
	}
	d := PromoteDecision{facts: f, loc: loc}
	if f.Canary == nil {
		if f.CanaryBlock != "" {
			d.Reasons = append(d.Reasons, f.CanaryBlock)
		} else {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayCanaryNeverDeployed, f.Version, shortPromote(f.Digest, 12))))
		}
		d.Allowed = false
		return d
	}
	run := f.Canary
	if len(run.Targets) == 0 {
		d.Reasons = append(d.Reasons, Say(phrase.P(SayCanaryNoWitness, shortPromote(run.DeploymentID, 8))))
	}
	if run.Stuck > 0 {
		d.Reasons = append(d.Reasons, Say(phrase.P(SayCanaryStuck, shortPromote(run.DeploymentID, 8), run.Stuck)))
	}

	waitFrom := run.WaitFrom
	if waitFrom.IsZero() {
		waitFrom = run.FinishedAt
	}
	days := soakDays(f.SoakBusinessDays)
	earliest := EarliestAfterBusinessDays(waitFrom, days, loc)
	if now.Before(earliest) && skipSoak {
		d.SoakSkipped, d.SkippedUntil = true, earliest
	} else if now.Before(earliest) {
		d.EarliestAt = earliest
		finished, at := run.FinishedAt.In(loc).Format(promoteTimeFormat), earliest.Format(promoteTimeFormat)
		wait := phrase.P(SayWaitAfterCanary, finished, at)
		if days > 1 {
			wait = phrase.P(SayWaitDaysAfterCanary, finished, days, at)
		}
		if waitFrom.After(run.FinishedAt) {
			again := waitFrom.In(loc).Format(promoteTimeFormat)
			wait = phrase.P(SayWaitAfterReapply, again, at)
			if days > 1 {
				wait = phrase.P(SayWaitDaysAfterReapply, again, days, at)
			}
		}
		d.Reasons = append(d.Reasons, Say(wait))
	}

	// ⚠ 擋 PHASES 死法 C：「4 小時全綠，第 10 小時沉默失敗」不能被後來的綠燈洗掉。
	// 這個窗口裡只要有一筆，這次 canary 永遠鎖著；要 promote 必須重跑出新的 FinishedAt。
	limit := len(f.Silent)
	if limit > 3 {
		limit = 3
	}
	for _, failure := range f.Silent[:limit] {
		first := failure.FirstSeenAt.In(loc).Format(promoteTimeFormat)
		silent := phrase.P(SaySilentFailure, failure.DisplayName, first, failure.Reason)
		if !failure.LastSeenAt.Equal(failure.FirstSeenAt) {
			silent = phrase.P(SaySilentFailureSpan, failure.DisplayName, first,
				failure.LastSeenAt.In(loc).Format(promoteTimeFormat), failure.Reason)
		}
		d.Reasons = append(d.Reasons, Say(silent))
	}
	if more := len(f.Silent) - limit; more > 0 {
		d.Reasons = append(d.Reasons, Say(phrase.P(SaySilentFailureMore, more)))
	}
	for _, target := range run.Targets {
		name := target.DisplayName
		if name == "" {
			name = target.MachineID
		}
		if target.Ran && target.Succeeded && target.JobID != "" {
			state := target.IndependentGate
			if state == "" {
				state = IndependentGateUnassigned
			}
			d.IndependentTargets = append(d.IndependentTargets, IndependentGateTarget{
				MachineID: target.MachineID, DisplayName: name, JobID: target.JobID, State: state,
			})
		} else {
			d.IndependentTargets = append(d.IndependentTargets, IndependentGateTarget{
				MachineID: target.MachineID, DisplayName: name, JobID: target.JobID,
				State: IndependentGateCanaryNotSucceeded,
			})
		}
		if target.Retired {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetRetired, name)))
			// 退場已經足以擋 promote；Overview 刻意不替退場機器下現在的判決，
			// 再補一句「沒有判決」只是把同一個缺口講兩次。
			continue
		}
		if target.ExcludedReason != "" {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetExcluded, name, target.ExcludedReason)))
			continue
		}
		if !target.Ran {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetNotRan, name)))
			continue
		}
		if !target.Succeeded {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetNotSucceeded, name)))
			continue
		}
		if !target.Judged {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetNotJudged, name)))
			continue
		}
		if target.IdentityConflict {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetIdentity, name)))
			continue
		}
		if target.ClockUntrusted {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetClock, name, state.ClockSkewTolerance.String())))
			continue
		}
		if target.Unreachable {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetUnreachable, name)))
		}
		if target.SilentNow {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetSilentNow, name)))
		}
		if target.LastObservation.IsZero() || now.Sub(target.LastObservation) > state.ObservationStale {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetStale, name, state.ObservationStale.String())))
		}
		// 沒有 witness 的 target 往下交給 !WorkloadReady 說出誠實的原因。
		if target.WorkloadObserved && !target.OpenClawPresent {
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetOpenClawAbsent, name)))
			continue
		}
		if !target.WorkloadReady {
			reason := target.WorkloadReason
			if reason == "" {
				reason = Say(phrase.P(SayWorkloadNoEvidence))
			}
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetNoWitness, name, reason)))
			continue
		}
		switch {
		case target.RunningVersion == "":
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetVersionUnknown, name)))
		case target.RunningVersion != f.Version:
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetVersionOther, name, target.RunningVersion, f.Version)))
		}
		applied := strings.TrimPrefix(target.AppliedDigest, "sha256:")
		want := strings.TrimPrefix(f.Digest, "sha256:")
		switch {
		case target.AppliedReason != "":
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetAppliedDistrust, name, target.AppliedReason)))
		case applied == "":
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetAppliedMissing, name)))
		case !strings.EqualFold(applied, want):
			d.Reasons = append(d.Reasons, Say(phrase.P(SayTargetAppliedOther,
				name, shortPromote(applied, 12), shortPromote(want, 12))))
		}
		state := target.IndependentGate
		if state == "" {
			state = IndependentGateUnassigned
		}
		if state != IndependentGatePassed {
			d.Reasons = append(d.Reasons, independentGateReason(name, target.JobID, state))
		}
	}
	d.Allowed = len(d.Reasons) == 0
	return d
}

// BusinessDaysPhrase names the wait in English: "1 business day" or
// "3 business days".
func BusinessDaysPhrase(days int) string {
	days = soakDays(days)
	if days == 1 {
		return "1 business day"
	}
	return fmt.Sprintf("%d business days", days)
}

func soakDays(days int) int {
	if days < 1 {
		return 1
	}
	return days
}

func earliestCompleteBusinessDay(finished time.Time, loc *time.Location) time.Time {
	return EarliestAfterBusinessDays(finished, 1, loc)
}

// EarliestAfterBusinessDays is the end of the days-th full business day
// (Monday to Friday, in loc) that starts after finished. A day that has
// already begun when finished happens does not count.
func EarliestAfterBusinessDays(finished time.Time, days int, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	days = soakDays(days)
	local := finished.In(loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	if local.After(day) {
		day = day.AddDate(0, 0, 1)
	}
	weekend := func(t time.Time) bool { return t.Weekday() == time.Saturday || t.Weekday() == time.Sunday }
	for weekend(day) {
		day = day.AddDate(0, 0, 1)
	}
	for counted := 1; counted < days; counted++ {
		day = day.AddDate(0, 0, 1)
		for weekend(day) {
			day = day.AddDate(0, 0, 1)
		}
	}
	return day.AddDate(0, 0, 1)
}

// SoakBusinessDays is the Stable wait the gate applied, 1 to 10.
func (d PromoteDecision) SoakBusinessDays() int {
	return soakDays(d.facts.SoakBusinessDays)
}

// CanaryDeploymentID is the canary run the gate judged, or "" when there
// was none.
func (d PromoteDecision) CanaryDeploymentID() string {
	if d.facts.Canary == nil {
		return ""
	}
	return d.facts.Canary.DeploymentID
}

func (d PromoteDecision) Summary() string {
	if !d.Allowed {
		return LockedSummaryPrefix + JoinReasons(d.Reasons)
	}
	loc := d.loc
	if loc == nil {
		loc = time.Local
	}
	run := d.facts.Canary
	wait := "a full business day has passed"
	if days := soakDays(d.facts.SoakBusinessDays); days > 1 {
		wait = fmt.Sprintf("%d full business days have passed", days)
	}
	if d.SoakSkipped {
		return fmt.Sprintf("Promotion is allowed by an expedite: canary %s finished at %s with no silent failure since, the cross-failure-domain verifier passed, and the %s wait that ends %s was skipped",
			shortPromote(run.DeploymentID, 8), run.FinishedAt.In(loc).Format(promoteTimeFormat),
			BusinessDaysPhrase(d.facts.SoakBusinessDays), d.SkippedUntil.In(loc).Format(promoteTimeFormat))
	}
	return fmt.Sprintf("Promotion is allowed: canary %s finished at %s, %s with no silent failure, and the cross-failure-domain verifier passed",
		shortPromote(run.DeploymentID, 8), run.FinishedAt.In(loc).Format(promoteTimeFormat), wait)
}

func independentGateReason(name, jobID string, state IndependentGateState) string {
	parts := []phrase.Part{phrase.P(SayGateCanary, name)}
	if jobID != "" {
		parts = append(parts, phrase.P(SayGateJob, shortPromote(jobID, 8)))
	}
	return Say(append(parts, phrase.P(independentGateSentence(state)))...)
}

func independentGateSentence(state IndependentGateState) phrase.Code {
	switch state {
	case IndependentGateAwaitingReport:
		return SayGateAwaitingReport
	case IndependentGateIncompleteReport:
		return SayGateIncompleteReport
	case IndependentGateProducerRevoked:
		return SayGateProducerRevoked
	case IndependentGateDigestMismatch:
		return SayGateDigestMismatch
	case IndependentGateReleaseMismatch:
		return SayGateReleaseMismatch
	case IndependentGateReleaseUnreported:
		return SayGateReleaseUnreported
	case IndependentGateStale:
		return SayGateStale
	case IndependentGateFailed:
		return SayGateFailed
	default:
		return SayGateUnassigned
	}
}

func shortPromote(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
