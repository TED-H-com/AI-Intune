package compliance

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAIPolicyFindings(t *testing.T) {
	loaded := func(p AIPolicyFact) Facts {
		return Facts{EverCheckedIn: true, AIPolicyLoaded: true, AIPolicy: p}
	}
	unloaded := Facts{EverCheckedIn: true}
	const (
		delivered = RuleAIPolicyDelivered
		effect    = RuleAIPolicyInEffect
	)
	for _, tc := range []struct {
		name    string
		kind    RuleKind
		facts   Facts
		outcome Outcome
		finding Finding
		detail  string
	}{
		{"delivery unloaded", delivered, unloaded,
			OutcomeUnmeasured, "ai_policy_unmeasured", "The AI policy is not measured"},
		{"delivery none", delivered, loaded(AIPolicyFact{Delivered: "none"}),
			OutcomeUnmeasured, "ai_role_unassigned", "No AI role is assigned"},
		{"delivery unsupported", delivered, loaded(AIPolicyFact{Delivered: "agent_update_required"}),
			OutcomeUnmeasured, "ai_policy_unsupported", "The agent on this device needs an update to receive AI policies"},
		{"delivery monitor", delivered, loaded(AIPolicyFact{Delivered: "monitor_only"}),
			OutcomeUnmeasured, "ai_policy_monitor_only", "The device is monitor-only"},
		{"delivery accepted", delivered, loaded(AIPolicyFact{Delivered: "delivered", Applied: "problem"}),
			OutcomePass, "ai_policy_delivered", "The device holds the assigned AI policy"},
		{"delivery rejected", delivered, loaded(AIPolicyFact{Delivered: "rejected", DeliveredError: "expired"}),
			OutcomeFail, "ai_policy_rejected", "The device rejected the AI policy: expired"},
		{"effect unloaded", effect, unloaded,
			OutcomeUnmeasured, "ai_policy_unmeasured", "The AI policy is not measured"},
		{"effect unassigned", effect, loaded(AIPolicyFact{Delivered: "pending"}),
			OutcomeUnmeasured, "ai_role_unassigned", "No AI role is assigned"},
		{"role before support", effect, loaded(AIPolicyFact{Delivered: "agent_update_required"}),
			OutcomeUnmeasured, "ai_role_unassigned", "No AI role is assigned"},
		{"effect unsupported", effect, loaded(AIPolicyFact{Role: "client", Delivered: "agent_update_required", Applied: "monitor_only"}),
			OutcomeUnmeasured, "ai_policy_unsupported", "The agent on this device needs an update to receive AI policies"},
		{"effect monitor", effect, loaded(AIPolicyFact{Role: "client", Delivered: "monitor_only"}),
			OutcomeUnmeasured, "ai_policy_monitor_only", "The device is monitor-only"},
		{"helper monitor", effect, loaded(AIPolicyFact{Role: "client", Delivered: "delivered", Applied: "monitor_only", InEffect: true}),
			OutcomeUnmeasured, "ai_policy_monitor_only", "The device is monitor-only"},
		{"in effect", effect, loaded(AIPolicyFact{Role: "client", Delivered: "delivered", Applied: "applied", Checked: "matches", InEffect: true}),
			OutcomePass, "ai_policy_in_effect", "The AI policy is in effect"},
		{"effect before problem", effect, loaded(AIPolicyFact{Role: "client", Delivered: "delivered", InEffect: true, Applied: "problem"}),
			OutcomePass, "ai_policy_in_effect", "The AI policy is in effect"},
		{"effect rejected", effect, loaded(AIPolicyFact{Role: "client", Delivered: "rejected", DeliveredError: "expired", Applied: "helper_not_installed"}),
			OutcomeFail, "ai_policy_rejected", "The device rejected the AI policy: expired"},
		{"missing helper", effect, loaded(AIPolicyFact{Role: "client", Applied: "helper_not_installed", Checked: "problem"}),
			OutcomeFail, "ai_helper_missing", "The policy helper is not installed"},
		{"helper rejected", effect, loaded(AIPolicyFact{Role: "client", Applied: "rejected", AppliedError: "config_invalid"}),
			OutcomeFail, "ai_policy_not_applied", "The policy helper reports rejected (config_invalid)"},
		{"disabled", effect, loaded(AIPolicyFact{Role: "client", Applied: "disabled"}),
			OutcomeFail, "ai_policy_not_applied", "The policy helper reports disabled"},
		{"expired", effect, loaded(AIPolicyFact{Role: "client", Applied: "expired"}),
			OutcomeFail, "ai_policy_not_applied", "The policy helper reports expired"},
		{"helper problem", effect, loaded(AIPolicyFact{Role: "client", Delivered: "delivered", Applied: "problem", AppliedError: "partial", Checked: "problem"}),
			OutcomeFail, "ai_policy_not_applied", "The policy helper reports problem (partial)"},
		{"file problem", effect, loaded(AIPolicyFact{Role: "client", Delivered: "delivered", Applied: "applied", Checked: "problem"}),
			OutcomeFail, "ai_file_problem", "A managed file does not match the AI policy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := rule(tc.kind)
			got := Evaluate(policy(r), tc.facts)[0]
			want := RuleResult{Rule: r, Outcome: tc.outcome, Finding: tc.finding, Detail: tc.detail}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestAIPolicyPending(t *testing.T) {
	const (
		delivered = RuleAIPolicyDelivered
		effect    = RuleAIPolicyInEffect
	)
	for _, tc := range []struct {
		kind                 RuleKind
		checkin, observation time.Duration
		issued               bool
		age                  time.Duration
		outcome              Outcome
		finding              Finding
		observed             int64
		detail               string
	}{
		{delivered, 30, 90, false, 360, OutcomeUnmeasured, "ai_policy_unissued", 0, "The AI policy is not issued"},
		{delivered, 0, 90, true, 360, OutcomeUnmeasured, "ai_policy_pending", 360, "Issued 360 sec ago; waiting for the device to report"},
		{delivered, 30, 90, true, 59, OutcomeUnmeasured, "ai_policy_pending", 59, "Issued 59 sec ago; waiting for the device to report"},
		{delivered, 30, 0, true, 60, OutcomeFail, "ai_policy_pending", 60, "Issued 60 sec ago; the device has not reported it within 60 sec"},
		{effect, 30, 90, false, 360, OutcomeUnmeasured, "ai_policy_unissued", 0, "The AI policy is not issued"},
		{effect, 0, 90, true, 360, OutcomeUnmeasured, "ai_policy_pending", 360, "Issued 360 sec ago; waiting for the device to report"},
		{effect, 30, 0, true, 360, OutcomeUnmeasured, "ai_policy_pending", 360, "Issued 360 sec ago; waiting for the device to report"},
		{effect, 30, 90, true, 299, OutcomeUnmeasured, "ai_policy_pending", 299, "Issued 299 sec ago; waiting for the device to report"},
		{effect, 30, 90, true, 300, OutcomeFail, "ai_policy_pending", 300, "Issued 300 sec ago; the device has not reported it within 300 sec"},
	} {
		r := rule(tc.kind)
		f := Facts{EverCheckedIn: true, AIPolicyLoaded: true, AIPolicy: AIPolicyFact{
			Role: "client", Delivered: "pending", Issued: tc.issued, IssueAge: tc.age * time.Second,
			CheckinInterval: tc.checkin * time.Second, ObservationInterval: tc.observation * time.Second,
		}}
		got := r.evaluate(f)
		want := RuleResult{Rule: r, Outcome: tc.outcome, Finding: tc.finding, Observed: tc.observed, Detail: tc.detail}
		if got != want {
			t.Errorf("%+v: got %+v, want %+v", f.AIPolicy, got, want)
		}
	}
}

func TestAIPolicyNeverReportedAndParameters(t *testing.T) {
	for _, kind := range []RuleKind{RuleAIPolicyDelivered, RuleAIPolicyInEffect} {
		f := Facts{AIPolicyLoaded: true, AIPolicy: AIPolicyFact{Role: "client", Delivered: "delivered", InEffect: true}}
		if got := rule(kind).evaluate(f); got.Finding != FindingNeverReported || got.Outcome != OutcomeUnmeasured {
			t.Errorf("never reported: %+v", got)
		}
		for _, r := range []Rule{{Kind: kind, AgentVersion: "1"}, {Kind: kind, MinFreePercent: 5}, {Kind: kind, MaxAgeSeconds: 60}} {
			if err := policy(r).Validate(); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "rule "+string(kind)+" does not use") {
				t.Errorf("parameter on %+v: %v", r, err)
			}
		}
	}
}

func TestAIPolicyAloneCannotBlockJobs(t *testing.T) {
	p := policy(rule(RuleAIPolicyDelivered), rule(RuleAIPolicyInEffect))
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	p.Actions = []Action{{Kind: ActionBlockJobs}}
	const reason = "block_jobs needs at least one of these rules: checkin_max_age, agent_version, settings_applied, disk_free_min_percent, jobs_enabled"
	if err := p.Validate(); !errors.Is(err, ErrInvalid) || err.Error() != ErrInvalid.Error()+": "+reason {
		t.Fatalf("AI-only policy with block_jobs: %v", err)
	}
}
