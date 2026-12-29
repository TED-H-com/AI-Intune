package store

import (
	"database/sql/driver"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/compliance"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
	"modernc.org/sqlite"
)

func aiComplianceRules() compliance.Policy {
	return rules(compliance.Rule{Kind: compliance.RuleAIPolicyDelivered}, compliance.Rule{Kind: compliance.RuleAIPolicyInEffect})
}

func (f *aiFixture) govern(p compliance.Policy) {
	f.t.Helper()
	publishCompliance(f.t, f.s, "ai", 0, p, "publish-ai")
	assignCompliance(f.t, f.s, compliance.ScopeChannel, "canary", "ai", 1, "assign-ai")
}

var aiComplianceReads atomic.Int64

func init() {
	sqlite.MustRegisterScalarFunction("test_ai_receipt_read", 1, func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
		aiComplianceReads.Add(1)
		return int64(1), nil
	})
}

func TestAIPolicyComplianceLoads(t *testing.T) {
	f := newAIFixture(t)
	jobs := compliance.Rule{Kind: compliance.RuleJobsEnabled}
	p := aiComplianceRules()
	p.Rules = append(p.Rules, jobs)
	f.govern(withAction(p, blockJobs(0)))
	reportJobSwitch(t, f.s, f.id, true, f.now)
	silent := mustEnroll(t, f.s, "silent", f.now)
	f.exec("UPDATE machine_registry SET channel='canary' WHERE machine_id=?", silent)
	f.exec("INSERT INTO ai_policy_machine_state(machine_id) VALUES(?)", silent)

	// Each machine has a receipt row, even the one with no check-in. Count
	// actual reads without adding a hook to the production store.
	f.exec("ALTER TABLE ai_policy_machine_state RENAME TO test_ai_receipts")
	f.exec(`CREATE VIEW ai_policy_machine_state AS
 SELECT * FROM test_ai_receipts WHERE test_ai_receipt_read(machine_id)`)
	check := func(id string, count int, finding compliance.Finding, reads int64) {
		t.Helper()
		aiComplianceReads.Store(0)
		state, err := f.s.ResolveMachineCompliance(id)
		if err != nil || len(state.Results) != count || state.Results[count-1].Finding != finding || aiComplianceReads.Load() != reads {
			t.Fatalf("want %d reads and %s, got %d reads, %+v, %v", reads, finding, aiComplianceReads.Load(), state.Results, err)
		}
	}
	check(silent, 3, compliance.FindingNeverReported, 0)
	check(f.id, 3, compliance.FindingAIRoleUnassigned, 1)

	aiComplianceReads.Store(0)
	if blocked, err := f.s.ComplianceBlocksJobs(f.id); err != nil || blocked {
		t.Fatalf("claim: blocked=%t, %v", blocked, err)
	}
	if blocked, err := f.s.ComplianceBlockedMachines(); err != nil || len(blocked) != 0 {
		t.Fatalf("blocked machines: %v, %v", blocked, err)
	}
	if reads := aiComplianceReads.Load(); reads != 0 {
		t.Fatalf("dispatch read AI receipts %d times", reads)
	}

	for _, kind := range []compliance.RuleKind{compliance.RuleAIPolicyDelivered, compliance.RuleAIPolicyInEffect, compliance.RuleJobsEnabled} {
		id := strings.ReplaceAll(string(kind), "_", "-")
		publishCompliance(t, f.s, id, 0, rules(compliance.Rule{Kind: kind}), "publish-"+id)
		assignCompliance(t, f.s, compliance.ScopeMachine, f.id, id, 1, "assign-"+id)
		if kind == compliance.RuleJobsEnabled {
			check(f.id, 1, compliance.FindingJobsEnabled, 0)
		} else {
			check(f.id, 1, compliance.FindingAIRoleUnassigned, 1)
		}
	}
}

func TestAIPolicyComplianceReceipts(t *testing.T) {
	f := newAIFixture(t)
	f.sign()
	f.govern(aiComplianceRules())
	board := func(verdict compliance.Verdict, delivery, effect compliance.Finding, first, second compliance.Outcome) {
		t.Helper()
		rows, err := f.s.MachineComplianceStates()
		if err != nil || len(rows) != 1 || rows[0].Verdict != verdict || len(rows[0].Results) != 2 {
			t.Fatalf("want %s, got %+v, %v", verdict, rows, err)
		}
		got := rows[0].Results
		if got[0].Rule.Kind != compliance.RuleAIPolicyDelivered || got[0].Finding != delivery || got[0].Outcome != first ||
			got[1].Rule.Kind != compliance.RuleAIPolicyInEffect || got[1].Finding != effect || got[1].Outcome != second {
			t.Fatalf("want %s and %s, got %+v", delivery, effect, got)
		}
	}
	unmeasured := func(finding compliance.Finding) {
		t.Helper()
		board(compliance.VerdictUnmeasured, finding, finding, compliance.OutcomeUnmeasured, compliance.OutcomeUnmeasured)
	}
	passing := func() {
		t.Helper()
		board(compliance.VerdictCompliant, compliance.FindingAIPolicyDelivered, compliance.FindingAIPolicyInEffect,
			compliance.OutcomePass, compliance.OutcomePass)
	}
	f.check(true, nil)
	unmeasured(compliance.FindingAIRoleUnassigned)
	f.publish(aiTestDraft)
	f.assign(f.id, "role", 1)
	unmeasured(compliance.FindingAIPolicyUnissued)
	f.now = f.now.Add(time.Minute)
	issue := f.issue("client", "managed", "machine", nil)
	f.now = f.now.Add(time.Minute)
	f.check(true, acceptedAI(issue))
	check := aiTestFileCheck(issue.Envelope.IssueRevision, issue.Digest)
	f.observe(aiTestApply(issue.Envelope.IssueRevision, issue.Digest), check)
	passing()

	f.now = f.now.Add(time.Minute)
	check.Files[0].Content = "drifted"
	check.Files[0].Drift = &model.AIFileDrift{Categories: []string{"key_missing"}, Count: 1}
	f.observe(nil, check)
	board(compliance.VerdictNoncompliant, compliance.FindingAIPolicyDelivered, compliance.FindingAIFileProblem,
		compliance.OutcomePass, compliance.OutcomeFail)

	f.now = f.now.Add(time.Minute)
	f.observe(nil, aiTestFileCheck(issue.Envelope.IssueRevision, issue.Digest))
	f.publish(`{"schema":"ai-role/v1","role":"client","tools":["claude"]}`)
	passing()
	f.assign(f.id, "role", 2)
	unmeasured(compliance.FindingAIPolicyUnissued)
	f.now = f.now.Add(time.Hour)
	unmeasured(compliance.FindingAIPolicyUnissued)
	f.issue("client", "managed", "machine", acceptedAI(issue))
	unmeasured(compliance.FindingAIPolicyPending)
}

func TestAIPolicyComplianceIntervals(t *testing.T) {
	f := newAIFixture(t)
	f.sign()
	f.publish(aiTestDraft)
	f.assign(f.id, "role", 1)
	f.govern(aiComplianceRules())
	reported := publishSetting(t, f.s, "reported", 0, settingsAt(90, 180), "publish-reported")
	publishSetting(t, f.s, "answered", 0, settingsAt(60, 300), "publish-answered")
	assignSetting(t, f.s, settingpolicy.ScopeMachine, f.id, "answered", 1, "assign-answered")
	if err := f.s.RecordCheckin(f.id, model.Checkin{SentAt: f.now, AIPolicyV1: true, SettingsDigest: reported.Digest}, f.now); err != nil {
		t.Fatal(err)
	}
	assignSetting(t, f.s, settingpolicy.ScopeMachine, f.id, "reported", 1, "assign-reported")
	issued := f.now
	fact, err := f.s.machineAIPolicyFact(f.id, issued.Add(-time.Second))
	if err != nil || !fact.Issued || fact.IssueAge != 0 {
		t.Fatalf("clock before issue: %+v, %v", fact, err)
	}
	// The larger check-in interval was reported, the larger observation
	// interval was answered. The later assignment changes neither deadline.
	for _, tc := range []struct {
		seconds          int64
		delivery, effect compliance.Outcome
	}{
		{179, compliance.OutcomeUnmeasured, compliance.OutcomeUnmeasured},
		{180, compliance.OutcomeFail, compliance.OutcomeUnmeasured},
		{839, compliance.OutcomeFail, compliance.OutcomeUnmeasured},
		{840, compliance.OutcomeFail, compliance.OutcomeFail},
	} {
		f.now = issued.Add(time.Duration(tc.seconds)*time.Second + time.Millisecond)
		state, err := f.s.ResolveMachineCompliance(f.id)
		if err != nil || len(state.Results) != 2 || state.Results[0].Outcome != tc.delivery || state.Results[1].Outcome != tc.effect {
			t.Fatalf("%d seconds: %+v, %v", tc.seconds, state.Results, err)
		}
		for _, result := range state.Results {
			if result.Finding != compliance.FindingAIPolicyPending || result.Observed != tc.seconds {
				t.Fatalf("%d seconds: %+v", tc.seconds, result)
			}
		}
	}
}
