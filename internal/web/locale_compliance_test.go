package web

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/compliance"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
)

// TestComplianceAndConfigurationRenderInTheRequestLanguage walks Devices >
// Compliance and Devices > Configuration and every review page they lead to,
// in each locale, with verdicts, findings and assignments on screen. Each page
// must say which language it is in and show nothing from the other one.
func TestComplianceAndConfigurationRenderInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			for _, page := range complianceLanguagePages(t, test.acceptLanguage) {
				body := page.response.Body.String()
				if page.response.Code != http.StatusOK || !strings.Contains(body, "</html>") {
					t.Fatalf("%s = %d:\n%s", page.name, page.response.Code, tail(body, 400))
				}
				for label, got := range map[string]string{
					"Content-Language": page.response.Header().Get("Content-Language"),
					"<html lang>":      submatch(htmlLangRE, body),
					"<main lang>":      submatch(mainLangRE, body),
				} {
					if got != test.tag {
						t.Errorf("%s declares %s %q, want %q", page.name, label, got, test.tag)
					}
				}
				assertOneLanguage(t, page.name, body, test.tag)
				text := html.UnescapeString(body)
				for _, want := range page.says {
					if want := mustText(t, locale, want.ID, want.Args...); !strings.Contains(text, want) {
						t.Errorf("%s does not say %q", page.name, want)
					}
				}
			}
		})
	}
}

type complianceLanguagePage struct {
	name     string
	response *httptest.ResponseRecorder
	says     []localizedText
}

// complianceLanguagePages returns both boards and their review pages for a
// fleet with a device that reports a malformed version and no disk or job
// state, one on the canary channel, and one that never checked in.
func complianceLanguagePages(t *testing.T, acceptLanguage string) []complianceLanguagePage {
	t.Helper()
	s, st := newServer(t)
	now := time.Now().UTC()
	healthy := onlineMachine(t, st, "locale-healthy")
	never := enroll(t, st, "locale-never", now.Add(-time.Hour))
	canary := onlineMachine(t, st, "locale-canary")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET channel='canary' WHERE machine_id=?`, canary); err != nil {
		t.Fatal(err)
	}
	odd := enroll(t, st, "locale-odd", now.Add(-time.Hour))
	oddCheckin := checkin(now.Add(-time.Minute))
	oddCheckin.AgentVersion = "not a version!"
	oddCheckin.JobsEnabled = nil
	oddCheckin.DiskTotalBytes = 0
	if err := st.RecordCheckin(odd, oddCheckin, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	rules := url.Values{
		"rule_checkin_max_age": {"on"}, "max_age_seconds": {"300"},
		"rule_agent_version": {"on"}, "agent_version": {"0.1.0"},
		"rule_disk_free_min_percent": {"on"}, "min_free_percent": {"10"},
		"rule_settings_applied": {"on"}, "rule_jobs_enabled": {"on"},
		"rule_ai_policy_delivered": {"on"}, "rule_ai_policy_in_effect": {"on"},
		"rule_software_assignment": {"on"},
		"action_block_jobs":        {"on"}, "grace_block_jobs": {"3600"},
	}
	publishCompliancePolicyWeb(t, s, "job-floor", rules, "locale")
	assignCompliancePolicyWeb(t, s, "machine", odd, "job-floor", 1, "locale")
	assignCompliancePolicyWeb(t, s, "machine", never, "job-floor", 1, "locale")
	assignCompliancePolicyWeb(t, s, "channel", "canary", "job-floor", 1, "locale")
	publishConfigurationPolicy(t, s, "fast-fleet", 60, 300, "locale")
	assignConfigurationPolicy(t, s, "channel", "canary", "fast-fleet", 1, "locale")

	get := func(path string) *httptest.ResponseRecorder {
		return getWithLanguage(t, s, path, nil, acceptLanguage)
	}
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		return postFormInLanguage(t, s, path, form, acceptLanguage)
	}
	widened := url.Values{"policy_id": {"job-floor"}, "reason": {"locale"}}
	for key, value := range rules {
		widened[key] = value
	}
	widened.Set("max_age_seconds", "600")
	return []complianceLanguagePage{
		{"compliance board", get("/machines/compliance"), []localizedText{
			localized("compliance.heading"),
			localized("compliance.verdict.noncompliant"),
			localized("compliance.verdict.never_reported"),
			localized("compliance.verdict.not_evaluated"),
			localized("compliance.finding.version_malformed", "0.1.0"),
			localized("compliance.finding.disk_missing"),
			localized("compliance.finding.jobs_missing"),
			localized("compliance.finding.software_unassigned"),
			localized("compliance.rule.software_assignment"),
			localized("compliance.rule.software_assignment.help"),
			localized("compliance.rule.ai_policy_delivered"),
			localized("compliance.rule.ai_policy_delivered.help"),
			localized("compliance.rule.ai_policy_in_effect"),
			localized("compliance.rule.ai_policy_in_effect.help"),
			localized("compliance.finding.ai_role_unassigned"),
			localized("compliance.source.channel"),
			localized("compliance.rule.checkin_max_age"),
			localized("compliance.action.block_jobs"),
		}},
		{"compliance policy review", post("/machines/compliance/policy-preview", widened), []localizedText{
			localized("compliance.policy_review.heading", "job-floor"),
			localized("compliance.policy_review.changes", 1, 2, localized("compliance.devices.other", 3)),
			localized("compliance.rule.checkin_max_age.bound", 600),
			localized("compliance.review.grace.after", localized("compliance.length.hour")),
		}},
		{"compliance assignment review", post("/machines/compliance/assignment-preview", url.Values{
			"scope": {"machine"}, "scope_id": {healthy}, "policy_id": {"job-floor"},
			"policy_revision": {"1"}, "reason": {"locale"},
		}), []localizedText{
			localized("compliance.assignment_review.heading", localized("compliance.scope.machine"), "locale-healthy"),
			localized("compliance.assignment_review.changes", localized("compliance.devices.one"), "job-floor", 1),
			localized("compliance.not_assigned"),
		}},
		{"configuration board", get("/machines/configuration"), []localizedText{
			localized("configuration.heading"),
			localized("configuration.host_profile"),
			localized("configuration.policies.revision_count", 1),
			localized("configuration.source.channel"),
			localized("configuration.defaults"),
			localized("configuration.verdict.unknown"),
			localized("time.seconds", 60),
		}},
		{"configuration policy review", post("/machines/configuration/policy-preview", url.Values{
			"policy_id": {"fast-fleet"}, "checkin_interval_seconds": {"90"},
			"observation_interval_seconds": {"300"}, "reason": {"locale"},
		}), []localizedText{
			localized("configuration.policy_review.heading", "fast-fleet"),
			localized("configuration.policy_review.changes", 1, 2, localized("configuration.devices.one")),
			localized("time.seconds", 90),
		}},
		{"configuration assignment review", post("/machines/configuration/assignment-preview", url.Values{
			"scope": {"channel"}, "scope_id": {"stable"}, "policy_id": {"fast-fleet"},
			"policy_revision": {"1"}, "reason": {"locale"},
		}), []localizedText{
			localized("configuration.assignment_review.heading", localized("configuration.scope.channel"), "stable"),
			localized("configuration.assignment_review.changes", localized("configuration.devices.other", 0), "fast-fleet", 1),
			localized("configuration.defaults"),
		}},
	}
}

// TestComplianceFindingsSayWhatTheRuleDetailSays keeps the console's finding
// wording and the domain's own sentence in step: every finding the rules can
// reach renders, in English, exactly the Detail the rule wrote for the API,
// and in Traditional Chinese as a Chinese sentence.
func TestComplianceFindingsSayWhatTheRuleDetailSays(t *testing.T) {
	yes, no := true, false
	reported := func(f compliance.Facts) compliance.Facts {
		f.EverCheckedIn = true
		return f
	}
	software := compliance.Rule{Kind: compliance.RuleSoftwareAssignment}
	observed := func(states ...string) compliance.Facts {
		facts := compliance.Facts{EverCheckedIn: true, SoftwareLoaded: true}
		for i, state := range states {
			facts.Software = append(facts.Software, compliance.SoftwareFact{Resource: fmt.Sprint(i), State: state})
		}
		return facts
	}
	cases := []struct {
		rule  compliance.Rule
		facts compliance.Facts
	}{
		{compliance.Rule{Kind: compliance.RuleJobsEnabled}, compliance.Facts{}},
		{compliance.Rule{Kind: compliance.RuleCheckinMaxAge, MaxAgeSeconds: 300}, reported(compliance.Facts{CheckinAge: time.Minute})},
		{compliance.Rule{Kind: compliance.RuleCheckinMaxAge, MaxAgeSeconds: 300}, reported(compliance.Facts{CheckinAge: 8 * time.Minute})},
		{compliance.Rule{Kind: compliance.RuleAgentVersion, AgentVersion: "1.2.3"}, reported(compliance.Facts{AgentVersion: "1.2.3"})},
		{compliance.Rule{Kind: compliance.RuleAgentVersion, AgentVersion: "1.2.3"}, reported(compliance.Facts{})},
		{compliance.Rule{Kind: compliance.RuleAgentVersion, AgentVersion: "1.2.3"}, reported(compliance.Facts{AgentVersion: "not a version!"})},
		{compliance.Rule{Kind: compliance.RuleAgentVersion, AgentVersion: "1.2.3"}, reported(compliance.Facts{AgentVersion: "0.9.0"})},
		{compliance.Rule{Kind: compliance.RuleDiskFreeMinPercent, MinFreePercent: 10}, reported(compliance.Facts{})},
		{compliance.Rule{Kind: compliance.RuleDiskFreeMinPercent, MinFreePercent: 10}, reported(compliance.Facts{DiskFreeBytes: 80, DiskTotalBytes: 100})},
		{compliance.Rule{Kind: compliance.RuleDiskFreeMinPercent, MinFreePercent: 10}, reported(compliance.Facts{DiskFreeBytes: 5, DiskTotalBytes: 100})},
		{compliance.Rule{Kind: compliance.RuleSettingsApplied}, reported(compliance.Facts{})},
		{compliance.Rule{Kind: compliance.RuleSettingsApplied}, reported(compliance.Facts{SettingsApplied: &yes})},
		{compliance.Rule{Kind: compliance.RuleSettingsApplied}, reported(compliance.Facts{SettingsApplied: &no})},
		{compliance.Rule{Kind: compliance.RuleJobsEnabled}, reported(compliance.Facts{})},
		{compliance.Rule{Kind: compliance.RuleJobsEnabled}, reported(compliance.Facts{JobsEnabled: &yes})},
		{compliance.Rule{Kind: compliance.RuleJobsEnabled}, reported(compliance.Facts{JobsEnabled: &no})},
		{software, reported(compliance.Facts{})},
		{software, observed()},
		{software, observed("removed")},
		{software, observed("matches", "assigned_no_version")},
		{software, observed("absent")},
		{software, observed("matches", "incomparable")},
		{software, observed("absent", "assigned_older", "matches")},
		{software, observed("unobserved")},
		{software, observed("unreported", "observed_no_version")},
		{compliance.Rule{Kind: "rule_from_a_newer_hub"}, reported(compliance.Facts{})},
	}
	seen := map[compliance.Finding]bool{}
	for _, test := range cases {
		policy := compliance.Policy{SchemaVersion: compliance.SchemaVersion, Rules: []compliance.Rule{test.rule}}
		for _, result := range compliance.Evaluate(policy, test.facts) {
			seen[result.Finding] = true
			shown := operator.ComplianceRuleResult{
				Finding: result.Finding, Rule: result.Rule, Observed: result.Observed,
				SoftwareTotal: result.SoftwareTotal, ReportedVersion: result.ReportedVersion, Detail: result.Detail,
			}
			text := complianceFindingText(shown)
			if got, err := text.render(navigationLocaleEnglish); err != nil || got != result.Detail {
				t.Errorf("%s in English = %q (%v), want the rule's own %q", result.Finding, got, err, result.Detail)
			}
			chinese, err := text.render(navigationLocaleTraditionalChinese)
			if err != nil || strings.IndexFunc(chinese, func(r rune) bool { return unicode.Is(unicode.Han, r) }) < 0 {
				t.Errorf("%s in Traditional Chinese = %q (%v)", result.Finding, chinese, err)
			}
		}
	}
	checkAIPolicyFindings(t, seen)
	for finding := range complianceFindingTextIDs {
		if !seen[finding] {
			t.Errorf("no case reaches finding %s", finding)
		}
	}
	for finding := range seen {
		if _, ok := complianceFindingTextIDs[finding]; !ok {
			t.Errorf("finding %s has no catalog text", finding)
		}
	}
}

// AI findings use short board text even when the API includes an error or age.
func checkAIPolicyFindings(t *testing.T, seen map[compliance.Finding]bool) {
	t.Helper()
	const (
		delivered = compliance.RuleAIPolicyDelivered
		effect    = compliance.RuleAIPolicyInEffect
	)
	for _, tc := range []struct {
		kind    compliance.RuleKind
		fact    compliance.AIPolicyFact
		id      string
		english string
	}{
		{delivered, compliance.AIPolicyFact{}, "ai_policy_unmeasured", "The AI policy is not measured"},
		{delivered, compliance.AIPolicyFact{Delivered: "none"}, "ai_role_unassigned", "No AI role is assigned"},
		{delivered, compliance.AIPolicyFact{Delivered: "agent_update_required"}, "ai_policy_unsupported", "The agent on this device needs an update"},
		{delivered, compliance.AIPolicyFact{Delivered: "monitor_only"}, "ai_policy_monitor_only", "The device is monitor-only"},
		{delivered, compliance.AIPolicyFact{Delivered: "pending"}, "ai_policy_unissued", "The AI policy is not issued"},
		{delivered, compliance.AIPolicyFact{Issued: true, CheckinInterval: time.Minute}, "ai_policy_pending", "Waiting for the device to report"},
		{delivered, compliance.AIPolicyFact{Issued: true, CheckinInterval: time.Minute, IssueAge: 2 * time.Minute},
			"ai_policy_pending.late", "The device has not reported it in time"},
		{delivered, compliance.AIPolicyFact{Delivered: "delivered"}, "ai_policy_delivered", "The device holds the assigned AI policy"},
		{delivered, compliance.AIPolicyFact{Delivered: "rejected", DeliveredError: "expired"}, "ai_policy_rejected", "The device rejected the AI policy"},
		{effect, compliance.AIPolicyFact{Role: "client", InEffect: true}, "ai_policy_in_effect", "The AI policy is in effect"},
		{effect, compliance.AIPolicyFact{Role: "client", Applied: "helper_not_installed"}, "ai_helper_missing", "The policy helper is not installed"},
		{effect, compliance.AIPolicyFact{Role: "client", Applied: "problem", AppliedError: "partial"},
			"ai_policy_not_applied", "The policy helper has not applied the AI policy"},
		{effect, compliance.AIPolicyFact{Role: "client", Checked: "problem"}, "ai_file_problem", "A managed file does not match the AI policy"},
	} {
		p := compliance.Policy{SchemaVersion: compliance.SchemaVersion, Rules: []compliance.Rule{{Kind: tc.kind}}}
		f := compliance.Facts{EverCheckedIn: true, AIPolicyLoaded: tc.id != "ai_policy_unmeasured", AIPolicy: tc.fact}
		r := compliance.Evaluate(p, f)[0]
		seen[r.Finding] = true
		text := complianceFindingText(operator.ComplianceRuleResult{Rule: r.Rule, Finding: r.Finding, Outcome: r.Outcome, Observed: r.Observed})
		id := "compliance.finding." + tc.id
		if text.ID != id || mustTextOf(t, text, navigationLocaleEnglish) != tc.english {
			t.Errorf("%s: got %+v, want %q", id, text, tc.english)
		}
		zh := mustTextOf(t, text, navigationLocaleTraditionalChinese)
		if zh != mustText(t, navigationLocaleTraditionalChinese, id) || strings.IndexFunc(zh, func(r rune) bool { return unicode.Is(unicode.Han, r) }) < 0 {
			t.Errorf("%s in Traditional Chinese = %q", id, zh)
		}
	}
}

// TestComplianceAndConfigurationLabelsKeepTheDomainWords holds the catalog's
// English names to the words internal/compliance and internal/settingpolicy
// give the CLI and the API, so a renamed rule, action or verdict cannot drift
// apart on the two surfaces.
func TestComplianceAndConfigurationLabelsKeepTheDomainWords(t *testing.T) {
	en := navigationLocaleEnglish
	for _, kind := range compliance.RuleKinds() {
		ids, ok := complianceRuleTextIDs[kind]
		if !ok {
			t.Errorf("rule %s has no catalog text", kind)
			continue
		}
		if got := mustText(t, en, ids.label); got != compliance.RuleLabel(kind) {
			t.Errorf("rule %s is %q in the catalog and %q in the domain", kind, got, compliance.RuleLabel(kind))
		}
		mustText(t, en, ids.help)
	}
	for _, rule := range []compliance.Rule{
		{Kind: compliance.RuleCheckinMaxAge, MaxAgeSeconds: 300},
		{Kind: compliance.RuleAgentVersion, AgentVersion: "1.2.3"},
		{Kind: compliance.RuleDiskFreeMinPercent, MinFreePercent: 15},
		{Kind: compliance.RuleSettingsApplied},
		{Kind: compliance.RuleJobsEnabled},
		{Kind: compliance.RuleSoftwareAssignment},
		{Kind: compliance.RuleAIPolicyDelivered},
		{Kind: compliance.RuleAIPolicyInEffect},
	} {
		want := compliance.RuleBound(rule)
		bound := complianceRuleBound(rule)
		if bound == nil {
			if want != "" {
				t.Errorf("rule %s shows no bound; the domain says %q", rule.Kind, want)
			}
			continue
		}
		if got, err := bound.render(en); err != nil || got != want {
			t.Errorf("rule %s bound = %q (%v), want %q", rule.Kind, got, err, want)
		}
	}
	for _, kind := range compliance.ActionKinds() {
		ids, ok := complianceActionTextIDs[kind]
		if !ok {
			t.Errorf("action %s has no catalog text", kind)
			continue
		}
		if got := mustText(t, en, ids.label); got != compliance.ActionLabel(kind) {
			t.Errorf("action %s is %q in the catalog and %q in the domain", kind, got, compliance.ActionLabel(kind))
		}
		if got := mustText(t, en, ids.effect); got != compliance.ActionEffect(kind) {
			t.Errorf("action %s effect is %q in the catalog and %q in the domain", kind, got, compliance.ActionEffect(kind))
		}
		mustText(t, en, ids.help)
	}
	for state, id := range complianceActionStateTextIDs {
		if got := mustText(t, en, id); got != compliance.ActionStateLabel(state) {
			t.Errorf("action state %s is %q in the catalog and %q in the domain", state, got, compliance.ActionStateLabel(state))
		}
	}
	for verdict, id := range complianceVerdictTextIDs {
		if got := mustText(t, en, id); got != compliance.Label(verdict) {
			t.Errorf("compliance verdict %s is %q in the catalog and %q in the domain", verdict, got, compliance.Label(verdict))
		}
	}
	for _, verdict := range []settingpolicy.Verdict{
		settingpolicy.VerdictApplied, settingpolicy.VerdictPending, settingpolicy.VerdictMismatch,
		settingpolicy.VerdictUnknown, settingpolicy.VerdictNeverReported,
	} {
		id, ok := configurationVerdictTextIDs[verdict]
		if !ok {
			t.Errorf("configuration verdict %s has no catalog text", verdict)
			continue
		}
		if got := mustText(t, en, id); got != settingpolicy.Label(verdict) {
			t.Errorf("configuration verdict %s is %q in the catalog and %q in the domain", verdict, got, settingpolicy.Label(verdict))
		}
	}
}

// TestComplianceReviewGraceMatchesTheOperatorPreview checks the review page's
// English grace wording against the sentence the operator preview returns to
// the CLI, for every unit the wording switches between, and that Traditional
// Chinese has its own.
func TestComplianceReviewGraceMatchesTheOperatorPreview(t *testing.T) {
	s, _ := newServer(t)
	for _, seconds := range []int{0, 1, 59, 60, 90, 3599, 3600, 5400, 7200, 82800, compliance.MaxGraceSeconds} {
		preview, err := s.operator.PreviewCompliancePolicy(operator.CompliancePolicyPreviewRequest{
			PolicyID: "grace-words",
			Policy: compliance.Policy{
				SchemaVersion: compliance.SchemaVersion,
				Rules:         []compliance.Rule{{Kind: compliance.RuleJobsEnabled}},
				Actions:       []compliance.Action{{Kind: compliance.ActionBlockJobs, GraceSeconds: seconds}},
			},
		})
		if err != nil || len(preview.Actions) != 1 {
			t.Fatalf("preview with %d s grace = %+v, %v", seconds, preview.Actions, err)
		}
		assertOperatorSentence(t, fmt.Sprintf("%d s grace", seconds), complianceReviewGraceText(seconds), preview.Actions[0].Grace)
	}
}
