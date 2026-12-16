package rollout

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPromoteGateNeedsACompleteBusinessCalendarDay(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		finished time.Time
		earliest time.Time
	}{
		{"週五下午", time.Date(2026, 9, 4, 15, 0, 0, 0, loc), time.Date(2026, 9, 8, 0, 0, 0, 0, loc)},
		{"週一上午", time.Date(2026, 9, 7, 10, 0, 0, 0, loc), time.Date(2026, 9, 9, 0, 0, 0, 0, loc)},
		{"週一整點午夜", time.Date(2026, 9, 7, 0, 0, 0, 0, loc), time.Date(2026, 9, 8, 0, 0, 0, 0, loc)},
		{"週六", time.Date(2026, 9, 5, 8, 0, 0, 0, loc), time.Date(2026, 9, 8, 0, 0, 0, 0, loc)},
		// 2026-11-01 回撥一小時；這裡要數本地日曆日，不是 finished+24h。
		{"跨 DST 週末", time.Date(2026, 10, 31, 12, 0, 0, 0, loc), time.Date(2026, 11, 3, 0, 0, 0, 0, loc)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			facts := PromoteFacts{Version: "2026.9.2", Digest: strings.Repeat("a", 64), Canary: &CanaryRun{
				DeploymentID: "1234567890", FinishedAt: tc.finished,
				Targets: []CanaryTarget{{
					MachineID: "cnode", DisplayName: "samplehub1", JobID: "job-cnode", Ran: true, Succeeded: true, Judged: true,
					LastObservation: tc.earliest, WorkloadObserved: true, OpenClawPresent: true, WorkloadReady: true,
					RunningVersion: "2026.9.2", AppliedDigest: strings.Repeat("a", 64), IndependentGate: IndependentGatePassed,
				}},
			}}
			before := PromoteGate(facts, tc.earliest.Add(-time.Nanosecond), loc)
			if before.Allowed || !before.EarliestAt.Equal(tc.earliest) || len(before.Reasons) != 1 {
				t.Fatalf("到界線前 decision=%+v，預期 earliest=%v", before, tc.earliest)
			}
			at := PromoteGate(facts, tc.earliest, loc)
			if !at.Allowed || !at.EarliestAt.IsZero() || len(at.Reasons) != 0 {
				t.Fatalf("界線上仍被擋：%+v", at)
			}
			if got := at.Summary(); !strings.Contains(got, "Promotion is allowed: canary 12345678") ||
				!strings.Contains(got, "a full business day has passed with no silent failure, and the cross-failure-domain verifier passed") {
				t.Fatalf("允許摘要=%q", got)
			}
		})
	}
}

func TestPromoteGateListsEveryReasonAndCapsSilentFailures(t *testing.T) {
	loc := time.FixedZone("EDT", -4*60*60)
	finished := time.Date(2026, 9, 7, 10, 0, 0, 0, loc)
	facts := PromoteFacts{
		Version: "2026.9.2", Digest: "abcdefghijklmnop", Canary: &CanaryRun{
			DeploymentID: "deployment-long", FinishedAt: finished, Stuck: 2,
			Targets: []CanaryTarget{
				{DisplayName: "retired", Retired: true, Ran: true, Succeeded: true},
				{DisplayName: "offline", Judged: true, Ran: true, Succeeded: true, Unreachable: true, WorkloadObserved: true, OpenClawPresent: true, WorkloadReady: true},
				{DisplayName: "silent-now", Judged: true, Ran: true, Succeeded: true, SilentNow: true, WorkloadObserved: true, OpenClawPresent: true, WorkloadReady: true},
			},
		},
		Silent: []SilentFailure{
			{FirstSeenAt: finished.Add(10 * time.Hour), LastSeenAt: finished.Add(10 * time.Hour), DisplayName: "samplehub1", Reason: "no completion for 8 hours"},
			{FirstSeenAt: finished.Add(11 * time.Hour), LastSeenAt: finished.Add(11 * time.Hour), DisplayName: "samplehub1", Reason: "still none"},
			{FirstSeenAt: finished.Add(12 * time.Hour), LastSeenAt: finished.Add(12 * time.Hour), DisplayName: "sampleagent2", Reason: "Unreachable"},
			{FirstSeenAt: finished.Add(13 * time.Hour), LastSeenAt: finished.Add(13 * time.Hour), DisplayName: "sampleagent4", Reason: "Unreachable"},
		},
	}
	d := PromoteGate(facts, finished.Add(14*time.Hour), loc)
	joined := strings.Join(d.Reasons, "; ")
	for _, want := range []string{
		"Canary deployment deployme has stuck devices: 2", "one full business day ends at 2026-09-09 00:00 EDT at the earliest",
		"samplehub1 at 2026-09-07 20:00 EDT (no completion for 8 hours)", "Silent failures not listed: 1",
		"retired is retired, so nothing witnesses the canary result now",
		"offline is unreachable now", "silent-now has a silent failure now",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("reasons 缺少 %q：%s", want, joined)
		}
	}
	if strings.Contains(joined, "sampleagent4") {
		t.Fatalf("沉默失敗超過三筆仍逐筆列出：%s", joined)
	}
	if strings.Contains(joined, "retired has no current judgement") {
		t.Fatalf("退場機器重複講沒有判決：%s", joined)
	}
	if got := d.Summary(); got != "Promotion is locked: "+joined {
		t.Fatalf("Summary=%q", got)
	}
}

func TestPromoteGateRejectsExcludedAndUnrunCanaryTargets(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	digest := strings.Repeat("c", 64)
	facts := PromoteFacts{Version: "2026.9.2", Digest: digest, Canary: &CanaryRun{
		DeploymentID: "excluded-run", FinishedAt: now.Add(-48 * time.Hour),
		Targets: []CanaryTarget{
			{DisplayName: "node-old", ExcludedReason: "missing_package"},
			{DisplayName: "not-opened"},
		},
	}}
	d := PromoteGate(facts, now, time.UTC)
	joined := strings.Join(d.Reasons, "; ")
	for _, want := range []string{"node-old was excluded from the canary (missing_package)", "not-opened did not run a canary job"} {
		if !strings.Contains(joined, want) {
			t.Errorf("判決缺少 %q：%s", want, joined)
		}
	}
	if d.Allowed {
		t.Fatalf("被排除／沒開單的 canary 竟可 promote：%+v", d)
	}
}

func TestPromoteGateRequiresFreshMatchingRunningAndAppliedEvidence(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	digest := strings.Repeat("d", 64)
	base := PromoteFacts{Version: "2026.9.2", Digest: digest, Canary: &CanaryRun{
		DeploymentID: "witnesses", FinishedAt: now.Add(-48 * time.Hour),
		Targets: []CanaryTarget{{
			DisplayName: "samplehub1", JobID: "job-cnode", Judged: true, Ran: true, Succeeded: true,
			LastObservation: now, WorkloadObserved: true, OpenClawPresent: true, WorkloadReady: true,
			RunningVersion: "2026.9.2", AppliedDigest: digest, IndependentGate: IndependentGatePassed,
		}},
	}}
	if d := PromoteGate(base, now, time.UTC); !d.Allowed {
		t.Fatalf("完整證據被擋：%+v", d)
	}

	cases := []struct {
		name   string
		mutate func(*CanaryTarget)
		want   string
	}{
		{"觀測過期", func(t *CanaryTarget) { t.LastObservation = now.Add(-21 * time.Minute) }, "has no fresh observation now"},
		{"OpenClaw 不存在", func(t *CanaryTarget) { t.OpenClawPresent = false }, "reports that OpenClaw is not installed"},
		{"時鐘不可信", func(t *CanaryTarget) { t.ClockUntrusted = true }, "clock is more than 2m0s off the Hub's"},
		{"workload 證據不完整", func(t *CanaryTarget) {
			t.WorkloadReady = false
			t.WorkloadReason = "the latest workload observation batch is incomplete"
		}, "cannot witness the canary: the latest workload observation batch is incomplete"},
		{"版本不同", func(t *CanaryTarget) { t.RunningVersion = "2026.9.1" }, "runs 2026.9.1 now, not 2026.9.2"},
		{"版本未知", func(t *CanaryTarget) { t.RunningVersion = "" }, "runs an unknown OpenClaw version now"},
		{"applied 順序不可信", func(t *CanaryTarget) { t.AppliedReason = "job times are out of order" }, "applied witness cannot be trusted: job times are out of order"},
		{"digest 不同", func(t *CanaryTarget) { t.AppliedDigest = strings.Repeat("e", 64) }, "last applied digest eeeeeeeeeeee, not the canary's dddddddddddd"},
		{"digest 未知", func(t *CanaryTarget) { t.AppliedDigest = "" }, "has no job that applied this digest successfully"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			facts := base
			run := *base.Canary
			run.Targets = append([]CanaryTarget(nil), base.Canary.Targets...)
			facts.Canary = &run
			tc.mutate(&facts.Canary.Targets[0])
			d := PromoteGate(facts, now, time.UTC)
			if d.Allowed || !strings.Contains(d.Summary(), tc.want) {
				t.Fatalf("decision=%+v，預期 %q", d, tc.want)
			}
		})
	}
}

func TestPromoteGateReportsMissingWorkloadWitnessHonestly(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	digest := strings.Repeat("d", 64)
	facts := PromoteFacts{Version: "2026.9.2", Digest: digest, Canary: &CanaryRun{
		DeploymentID: "missing-witness", FinishedAt: now.Add(-48 * time.Hour),
		Targets: []CanaryTarget{{
			DisplayName: "samplehub1", JobID: "job-cnode", Judged: true, Ran: true, Succeeded: true,
			LastObservation: now, WorkloadObserved: false, OpenClawPresent: false, WorkloadReady: false,
			WorkloadReason: "no complete workload observation batch yet",
			RunningVersion: "2026.9.2", AppliedDigest: digest, IndependentGate: IndependentGatePassed,
		}},
	}}
	d := PromoteGate(facts, now, time.UTC)
	summary := d.Summary()
	if strings.Contains(summary, "now reports that OpenClaw is not installed") {
		t.Fatalf("沒有 workload witness 卻宣稱機器回報不存在：%s", summary)
	}
	if !strings.Contains(summary, "no complete workload observation batch yet") {
		t.Fatalf("沒有說出 workload witness 缺口：%s", summary)
	}
	if d.Allowed {
		t.Fatalf("缺少 workload witness 竟可 promote：%+v", d)
	}
}

func TestPromoteGateRequiresOneCompleteFleetPeerReportPerSuccessfulTarget(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	digest := strings.Repeat("f", 64)
	base := CanaryTarget{
		MachineID: "cnode", DisplayName: "samplehub1", JobID: "1234567890-job",
		Ran: true, Succeeded: true, Judged: true, LastObservation: now,
		WorkloadObserved: true, OpenClawPresent: true, WorkloadReady: true, RunningVersion: "2026.9.2", AppliedDigest: digest,
	}
	for _, test := range []struct {
		state IndependentGateState
		want  string
	}{
		{IndependentGateUnassigned, "(job 12345678) has no cross-failure-domain verifier yet: assign one on the job page"},
		{IndependentGateAwaitingReport, "waits for its complete report"},
		{IndependentGateIncompleteReport, "has reports for only some verifier rules: run the assigned verifier again"},
		{IndependentGateProducerRevoked, "has evidence only from revoked verifiers: assign an active"},
		{IndependentGateDigestMismatch, "conflicting digest: check the artifact, then rerun the canary"},
		{IndependentGateReleaseMismatch, "saw another OpenClaw version: repair it, then rerun the canary"},
		{IndependentGateReleaseUnreported, "reported no structured version: upgrade it, then assign the verifier again"},
		{IndependentGateStale, "older than the job's completion: assign the verifier again"},
		{IndependentGateFailed, "did not pass: repair it, then rerun the canary"},
	} {
		t.Run(string(test.state), func(t *testing.T) {
			target := base
			target.IndependentGate = test.state
			facts := PromoteFacts{Version: "2026.9.2", Digest: digest, Canary: &CanaryRun{
				DeploymentID: "canary-gate", FinishedAt: now.Add(-48 * time.Hour), Targets: []CanaryTarget{target},
			}}
			decision := PromoteGate(facts, now, time.UTC)
			if decision.Allowed || !strings.Contains(decision.Summary(), test.want) {
				t.Fatalf("state=%s decision=%+v", test.state, decision)
			}
			if len(decision.IndependentTargets) != 1 ||
				decision.IndependentTargets[0].State != test.state ||
				decision.IndependentTargets[0].JobID != base.JobID {
				t.Fatalf("state=%s target evidence=%+v", test.state, decision.IndependentTargets)
			}
		})
	}
	passed := base
	passed.IndependentGate = IndependentGatePassed
	decision := PromoteGate(PromoteFacts{Version: "2026.9.2", Digest: digest, Canary: &CanaryRun{
		DeploymentID: "canary-gate", FinishedAt: now.Add(-48 * time.Hour), Targets: []CanaryTarget{passed},
	}}, now, time.UTC)
	if !decision.Allowed || len(decision.IndependentTargets) != 1 ||
		!strings.Contains(decision.Summary(), "the cross-failure-domain verifier passed") {
		t.Fatalf("完整獨立報告仍被擋：%+v", decision)
	}
}

func TestPromotionDoesNotAskForAVerifierOnAFailedCanaryJob(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	facts := PromoteFacts{Version: "2026.9.2", Digest: strings.Repeat("f", 64), Canary: &CanaryRun{
		DeploymentID: "canary-failed", FinishedAt: now.Add(-48 * time.Hour), Targets: []CanaryTarget{{
			MachineID: "cnode", DisplayName: "samplehub1", JobID: "failed-job",
			Ran: true, Succeeded: false,
		}},
	}}
	decision := PromoteGate(facts, now, time.UTC)
	if decision.Allowed || len(decision.IndependentTargets) != 1 ||
		decision.IndependentTargets[0].State != IndependentGateCanaryNotSucceeded ||
		decision.IndependentTargets[0].JobID != "failed-job" ||
		!strings.Contains(decision.Summary(), "canary job did not succeed") {
		t.Fatalf("failed canary got a verifier action: %+v", decision)
	}
}

func TestPromoteGateCountsEveryCanaryMachineInTheIndependentDenominator(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.UTC)
	digest := strings.Repeat("f", 64)
	passed := CanaryTarget{
		MachineID: "passed", DisplayName: "passed-host", JobID: "passed-job",
		Ran: true, Succeeded: true, Judged: true, LastObservation: now,
		WorkloadObserved: true, OpenClawPresent: true, WorkloadReady: true,
		RunningVersion: "2026.9.2", AppliedDigest: digest, IndependentGate: IndependentGatePassed,
	}
	targets := []CanaryTarget{
		passed,
		{MachineID: "excluded", DisplayName: "excluded-host", ExcludedReason: "missing_package", JobID: ""},
		{MachineID: "unopened", DisplayName: "unopened-host", Ran: false, JobID: ""},
		{MachineID: "failed", DisplayName: "failed-host", Ran: true, Succeeded: false, JobID: "failed-job"},
		{MachineID: "retired", DisplayName: "retired-host", Retired: true, Ran: true, Succeeded: false, JobID: "retired-job"},
	}
	decision := PromoteGate(PromoteFacts{Version: "2026.9.2", Digest: digest, Canary: &CanaryRun{
		DeploymentID: "canary-denominator", FinishedAt: now.Add(-48 * time.Hour), Targets: targets,
	}}, now, time.UTC)
	want := []IndependentGateTarget{
		{MachineID: "passed", DisplayName: "passed-host", JobID: "passed-job", State: IndependentGatePassed},
		{MachineID: "excluded", DisplayName: "excluded-host", JobID: "", State: IndependentGateCanaryNotSucceeded},
		{MachineID: "unopened", DisplayName: "unopened-host", JobID: "", State: IndependentGateCanaryNotSucceeded},
		{MachineID: "failed", DisplayName: "failed-host", JobID: "failed-job", State: IndependentGateCanaryNotSucceeded},
		{MachineID: "retired", DisplayName: "retired-host", JobID: "retired-job", State: IndependentGateCanaryNotSucceeded},
	}
	if decision.Allowed || len(decision.IndependentTargets) != len(want) {
		t.Fatalf("decision=%+v", decision)
	}
	for i, target := range decision.IndependentTargets {
		if target != want[i] {
			t.Errorf("target[%d]=%+v want=%+v", i, target, want[i])
		}
	}

	failed := CanaryTarget{MachineID: "failed", DisplayName: "failed-host", Ran: true, Succeeded: false, JobID: "failed-job"}
	pair := PromoteGate(PromoteFacts{Version: "2026.9.2", Digest: digest, Canary: &CanaryRun{
		DeploymentID: "canary-pair", FinishedAt: now.Add(-48 * time.Hour), Targets: []CanaryTarget{passed, failed},
	}}, now, time.UTC)
	passedCount := 0
	for _, target := range pair.IndependentTargets {
		if target.State == IndependentGatePassed {
			passedCount++
		}
	}
	if len(pair.IndependentTargets) != 2 || passedCount != 1 ||
		pair.IndependentTargets[0].State != IndependentGatePassed || pair.IndependentTargets[0].JobID != "passed-job" ||
		pair.IndependentTargets[1].State != IndependentGateCanaryNotSucceeded || pair.IndependentTargets[1].JobID != "failed-job" {
		t.Fatalf("pair=%+v passed=%d", pair.IndependentTargets, passedCount)
	}
}

func TestPromoteGateSilentFailureAtHourTenPermanentlyLocksThatRun(t *testing.T) {
	loc := time.UTC
	finished := time.Date(2026, 9, 7, 0, 0, 0, 0, loc)
	facts := PromoteFacts{Version: "2026.9.2", Digest: strings.Repeat("b", 64), Canary: &CanaryRun{
		DeploymentID: "abcdefghi", FinishedAt: finished,
	}, Silent: []SilentFailure{{FirstSeenAt: finished.Add(10 * time.Hour), LastSeenAt: finished.Add(10 * time.Hour), DisplayName: "samplehub1", Reason: "no qualifying completion event for 8 hours"}}}
	d := PromoteGate(facts, finished.Add(30*24*time.Hour), loc)
	if d.Allowed || !strings.Contains(d.Summary(), "Silent failure during the canary") {
		t.Fatalf("第 10 小時的沉默失敗被時間洗掉：%+v", d)
	}
}

func TestPromoteGateWithoutCanary(t *testing.T) {
	d := PromoteGate(PromoteFacts{Version: "2026.9.2", Digest: "1234567890abcdef"}, time.Now(), time.UTC)
	if d.Allowed || len(d.Reasons) != 1 || d.Reasons[0] != "No canary has deployed 2026.9.2 (digest 1234567890ab)" {
		t.Fatalf("decision=%+v", d)
	}
}

// The Stable ring's setting moves the wait to the end of the Nth full
// business day after the canary, skipping weekends; one day reads as before.
func TestPromoteGateWaitsTheStableRingsBusinessDays(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		days     int
		finished time.Time
		earliest time.Time
	}{
		{"unset reads as one day", 0, time.Date(2026, 9, 7, 10, 0, 0, 0, loc), time.Date(2026, 9, 9, 0, 0, 0, 0, loc)},
		{"one day", 1, time.Date(2026, 9, 4, 15, 0, 0, 0, loc), time.Date(2026, 9, 8, 0, 0, 0, 0, loc)},
		{"two days over a weekend", 2, time.Date(2026, 9, 4, 15, 0, 0, 0, loc), time.Date(2026, 9, 9, 0, 0, 0, 0, loc)},
		{"three days from Wednesday", 3, time.Date(2026, 9, 9, 9, 0, 0, 0, loc), time.Date(2026, 9, 15, 0, 0, 0, 0, loc)},
		{"ten days", 10, time.Date(2026, 9, 7, 0, 0, 0, 0, loc), time.Date(2026, 9, 19, 0, 0, 0, 0, loc)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EarliestAfterBusinessDays(tc.finished, tc.days, loc); !got.Equal(tc.earliest) {
				t.Fatalf("EarliestAfterBusinessDays(%v, %d) = %v, want %v", tc.finished, tc.days, got, tc.earliest)
			}
			facts := PromoteFacts{Version: "2026.9.2", Digest: strings.Repeat("a", 64), SoakBusinessDays: tc.days, Canary: &CanaryRun{
				DeploymentID: "1234567890", FinishedAt: tc.finished,
				Targets: []CanaryTarget{{
					MachineID: "cnode", DisplayName: "samplehub1", JobID: "job-cnode", Ran: true, Succeeded: true, Judged: true,
					LastObservation: tc.earliest, WorkloadObserved: true, OpenClawPresent: true, WorkloadReady: true,
					RunningVersion: "2026.9.2", AppliedDigest: strings.Repeat("a", 64), IndependentGate: IndependentGatePassed,
				}},
			}}
			before := PromoteGate(facts, tc.earliest.Add(-time.Nanosecond), loc)
			if before.Allowed || !before.EarliestAt.Equal(tc.earliest) || len(before.Reasons) != 1 {
				t.Fatalf("before the boundary decision=%+v, want earliest=%v", before, tc.earliest)
			}
			wantWait := "one full business day ends at"
			wantSummary := "a full business day has passed with no silent failure"
			if tc.days > 1 {
				wantWait = fmt.Sprintf("%d full business days end at", tc.days)
				wantSummary = fmt.Sprintf("%d full business days have passed with no silent failure", tc.days)
			}
			if !strings.Contains(before.Reasons[0], wantWait) {
				t.Fatalf("wait reason=%q, want %q", before.Reasons[0], wantWait)
			}
			if parts, ok := ParseSentence(before.Reasons[0]); !ok || len(parts) != 1 {
				t.Fatalf("wait reason %q does not read back: %#v %v", before.Reasons[0], parts, ok)
			}
			at := PromoteGate(facts, tc.earliest, loc)
			if !at.Allowed || !at.EarliestAt.IsZero() || len(at.Reasons) != 0 {
				t.Fatalf("still locked at the boundary: %+v", at)
			}
			if got := at.Summary(); !strings.Contains(got, wantSummary) {
				t.Fatalf("summary=%q, want %q", got, wantSummary)
			}
		})
	}
}

// An expedite skips the business-day wait and nothing else: the same facts
// that the plain gate locks only for the wait pass, and every other reason
// still locks, the healthy evidence after the canary included.
func TestExpediteGateSkipsOnlyTheWait(t *testing.T) {
	loc := time.UTC
	finished := time.Date(2026, 9, 7, 10, 0, 0, 0, loc)
	now := finished.Add(2 * time.Hour)
	healthy := func() PromoteFacts {
		return PromoteFacts{Version: "2026.9.2", Digest: strings.Repeat("a", 64), SoakBusinessDays: 3, Canary: &CanaryRun{
			DeploymentID: "1234567890", FinishedAt: finished,
			Targets: []CanaryTarget{{
				MachineID: "cnode", DisplayName: "samplehub1", JobID: "job-cnode", Ran: true, Succeeded: true, Judged: true,
				LastObservation: now.Add(-time.Minute), WorkloadObserved: true, OpenClawPresent: true, WorkloadReady: true,
				RunningVersion: "2026.9.2", AppliedDigest: strings.Repeat("a", 64), IndependentGate: IndependentGatePassed,
			}},
		}}
	}
	plain := PromoteGate(healthy(), now, loc)
	if plain.Allowed || plain.EarliestAt.IsZero() || plain.SoakSkipped {
		t.Fatalf("plain gate before the wait ends: %+v", plain)
	}
	fast := ExpediteGate(healthy(), now, loc)
	want := EarliestAfterBusinessDays(finished, 3, loc)
	if !fast.Allowed || len(fast.Reasons) != 0 || !fast.SoakSkipped || !fast.SkippedUntil.Equal(want) ||
		!fast.EarliestAt.IsZero() || fast.SoakBusinessDays() != 3 || fast.CanaryDeploymentID() != "1234567890" {
		t.Fatalf("expedite gate = %+v, want allowed with the wait to %v skipped", fast, want)
	}
	if got := fast.Summary(); !strings.Contains(got, "allowed by an expedite") ||
		!strings.Contains(got, "the 3 business days wait that ends 2026-09-11 00:00 UTC was skipped") {
		t.Fatalf("summary=%q", got)
	}

	// After the wait the expedite has nothing to skip.
	after := healthy()
	after.Canary.Targets[0].LastObservation = want
	late := ExpediteGate(after, want, loc)
	if !late.Allowed || late.SoakSkipped || !late.SkippedUntil.IsZero() {
		t.Fatalf("expedite after the wait = %+v", late)
	}

	for _, tc := range []struct {
		name   string
		mutate func(*PromoteFacts)
		reason string
	}{
		{"no healthy evidence after the canary", func(f *PromoteFacts) {
			f.Canary.Targets[0].WorkloadReady = false
			f.Canary.Targets[0].WorkloadReason = "no workload observation reached the Hub after the canary finished"
		}, "no workload observation reached the Hub after the canary finished"},
		{"a silent failure since the canary", func(f *PromoteFacts) {
			f.Silent = []SilentFailure{{FirstSeenAt: finished.Add(time.Hour), LastSeenAt: finished.Add(time.Hour),
				DisplayName: "samplehub1", Reason: "no qualifying completion event"}}
		}, "Silent failure during the canary"},
		{"the verifier has not passed", func(f *PromoteFacts) {
			f.Canary.Targets[0].IndependentGate = IndependentGateAwaitingReport
		}, "samplehub1"},
		{"a canary target did not succeed", func(f *PromoteFacts) {
			f.Canary.Targets[0].Succeeded = false
		}, "samplehub1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts := healthy()
			tc.mutate(&facts)
			d := ExpediteGate(facts, now, loc)
			if d.Allowed || !strings.Contains(d.Summary(), tc.reason) {
				t.Fatalf("expedite passed or lost the reason %q: %+v", tc.reason, d)
			}
			for _, reason := range d.Reasons {
				if strings.Contains(reason, "business day") {
					t.Fatalf("expedite still lists the wait: %q", reason)
				}
			}
		})
	}
	if d := ExpediteGate(PromoteFacts{Version: "2026.9.2", Digest: strings.Repeat("a", 64)}, now, loc); d.Allowed {
		t.Fatalf("expedite without a canary passed: %+v", d)
	}
}
