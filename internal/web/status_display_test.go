package web

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/expect"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestAttentionStatusTemplate(t *testing.T) {
	s, _ := newServer(t)
	degraded := state.Degraded
	view := buildMachineIndexPage(operator.MachineListRequest{}, operator.MachineListResult{
		Items: []operator.MachineSummary{{MachineID: "test", DisplayName: "Test machine", State: &degraded}},
	})
	view.AttentionReasons["test"] = attentionReasons(degraded,
		[]state.CredFact{{Provider: "grok", Status: "expired", Note: "secret-token"}},
		[]state.Finding{{Kind: "workload", Advisory: true, Message: "secret-token"}})
	var out bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&out, "machines-index.html", page{MachineList: view}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Needs attention", "grok sign-in expired", `href="/machines/test#attention-next-action"`, `value="Degraded"`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q", want)
		}
	}
	if strings.Contains(out.String(), "secret-token") {
		t.Fatal("credential or diagnostic text leaked")
	}
	if strings.Contains(out.String(), "OpenClaw advisory") {
		t.Fatal("an advisory finding is named beside a reason that affects the status")
	}
}

// TestDeviceTableAttentionFollowsTheRequestLanguage renders a device that
// needs attention, has no name and sits on a channel the catalog does not
// know, in each locale. Reasons and labels follow the request; the unknown
// channel stays data.
func TestDeviceTableAttentionFollowsTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	degraded := state.Degraded
	channel := "edge-ring"
	view := buildMachineIndexPage(operator.MachineListRequest{}, operator.MachineListResult{
		Items: []operator.MachineSummary{{
			MachineID: "test", DisplayName: "(unnamed machine)", State: &degraded, Channel: &channel,
			Issues: []string{"display_name_missing", "display_name_new_rule"},
		}},
	})
	view.AttentionReasons["test"] = attentionReasons(degraded,
		[]state.CredFact{{Provider: "grok", Status: "expired"}},
		[]state.Finding{{Kind: "disk", Severity: 2}})
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		var out bytes.Buffer
		data := page{MachineList: view, Locale: navigationLocaleView{locale: locale, Tag: string(locale), ContentTag: string(navigationLocaleTraditionalChinese)}}
		if err := s.tmpl.ExecuteTemplate(&out, "machines-index.html", data); err != nil {
			t.Fatal(err)
		}
		table := deviceTableRE.FindString(out.String())
		if table == "" {
			t.Fatalf("%s device table missing:\n%s", locale, out.String())
		}
		assertOneLanguage(t, string(locale)+" device table", table, string(locale))
		text := visibleText(table)
		for _, want := range []localizedText{
			localized("devices.state.degraded"), localized("devices.unnamed"),
			localized("devices.issue.name_missing"), localized("devices.review_findings"),
			localized("devices.assigned_user.unavailable"),
		} {
			if got := mustText(t, locale, want.ID, want.Args...); !strings.Contains(text, got) {
				t.Errorf("%s device table is missing %q", locale, got)
			}
		}
		reasons, err := navigationLocaleView{locale: locale}.Join(view.AttentionReasons["test"])
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(text, reasons) {
			t.Errorf("%s device table is missing the reasons %q", locale, reasons)
		}
		for _, data := range []string{`<span class="mono">edge-ring</span>`, `<span class="sub st amber mono">display_name_new_rule</span>`} {
			if !strings.Contains(table, data) {
				t.Errorf("%s device table does not show %s as data", locale, data)
			}
		}
		if strings.Contains(table, "(unnamed machine)") {
			t.Errorf("%s device table shows the operator placeholder name", locale)
		}
	}
}

func TestUnknownAgentRestartsOnDeviceAndAttention(t *testing.T) {
	s, st := newServer(t)
	now := st.Now().UTC().Truncate(time.Second)
	id := enroll(t, st, "sample-device", now.Add(-time.Hour))
	first := now.Add(-6 * time.Minute)
	// The device reports other services but no observation of the agent unit.
	if err := st.RecordObservation(id, batch(first), first); err != nil {
		t.Fatal(err)
	}
	for i := range 6 {
		at := now.Add(time.Duration(i-5) * 2 * time.Minute)
		c := checkin(at)
		c.AgentStartedAt = at
		c.AgentSeq = int64(i + 1)
		if err := st.RecordCheckin(id, c, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, at := range []time.Time{first, now} {
		if err := st.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct{ lang, title, reason string }{
		{"en", "Agent restarting repeatedly", "The agent restarted 6 times in an hour; restart cause unknown"},
		{"zh-Hant", "代理程式反覆重新啟動", "Agent 一小時內重啟 6 次；重啟原因不明"},
	} {
		t.Run(tt.lang, func(t *testing.T) {
			for _, path := range []string{"/machines/" + id, "/attention"} {
				body := getInLanguage(t, s, path, tt.lang)
				if !strings.Contains(body, tt.reason) || strings.Contains(body, "crash-loop") {
					t.Errorf("%s should show %q without a crash-loop claim", path, tt.reason)
				}
				if path != "/attention" && !strings.Contains(body, tt.title) {
					t.Errorf("%s should show %q", path, tt.title)
				}
			}
		})
	}
}

func TestSystemdRestartCountOnDevice(t *testing.T) {
	s, st := newServer(t)
	now := st.Now().UTC().Truncate(time.Second)
	id := enroll(t, st, "sample-device", now.Add(-time.Hour))
	for i := range 3 {
		at := now.Add(time.Duration(i-2) * time.Minute)
		c := checkin(at)
		c.AgentStartedAt = at
		if err := st.RecordCheckin(id, c, at); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		count  int
		en, zh string
	}{
		{1, "The agent restarted 3 times in an hour; crash-loop (systemd restarted it once)", "Agent 一小時內重啟 3 次；crash-loop（systemd 已經替它重新拉起來 1 次）"},
		{2, "The agent restarted 3 times in an hour; crash-loop (systemd restarted it 2 times)", "Agent 一小時內重啟 3 次；crash-loop（systemd 已經替它重新拉起來 2 次）"},
	} {
		at := now.Add(time.Duration(tt.count-2) * time.Minute)
		b := batch(at)
		b.Systemd = append(b.Systemd, model.Unit{Name: "clawctl-agent.service", Present: true, Measured: true, NRestarts: tt.count})
		if err := st.RecordObservation(id, b, at); err != nil {
			t.Fatal(err)
		}
		for lang, want := range map[string]string{"en": tt.en, "zh-Hant": tt.zh} {
			if body := getInLanguage(t, s, "/machines/"+id, lang); !strings.Contains(body, want) {
				t.Errorf("%s device page missing %q", lang, want)
			}
		}
	}
}

func TestAttentionReasonsBoundAndDeduplicate(t *testing.T) {
	findings := []state.Finding{{Kind: "workload", Advisory: true}, {Kind: "workload", Advisory: true}, {Kind: "disk", Severity: 2}, {Kind: "agent", Severity: 3}}
	credentials := []state.CredFact{{Provider: "grok", Status: "expired"}}
	findings = append(findings, state.Finding{Kind: "memory", Severity: 2})
	if got := englishReasons(t, attentionReasons(state.Degraded, credentials, findings)); got != "grok sign-in expired, Disk space low, Agent needs attention, +1 more" {
		t.Fatalf("reasons = %q", got)
	}
	// An advisory finding does not affect the status, so it is named only when
	// nothing that does explains why the machine needs attention.
	advisory := []state.Finding{{Kind: "workload", Advisory: true}, {Kind: "workload", Advisory: true}}
	if got := englishReasons(t, attentionReasons(state.Degraded, nil, advisory)); got != "OpenClaw advisory" {
		t.Fatalf("advisory-only reasons = %q", got)
	}
	if got := attentionReasons(state.Online, credentials, findings); got != nil {
		t.Fatalf("online reasons = %+v", got)
	}
	if got := englishReasons(t, attentionReasons(state.Degraded, []state.CredFact{{Provider: "unlisted", Status: "expires_soon"}}, nil)); got != "Provider login expires soon" {
		t.Fatalf("unknown provider reason = %q", got)
	}
}

func TestDashboardAttentionStatusTemplate(t *testing.T) {
	s, _ := newServer(t)
	ov := store.Overview{Machines: []store.MachineRow{{Machine: store.Machine{DisplayName: "Test"}, State: state.Degraded, Facts: state.Facts{Credentials: []state.CredFact{{Provider: "grok", Status: "expired"}}}, Findings: []state.Finding{{Kind: "workload", Advisory: true}}}}}
	var out bytes.Buffer
	english := navigationLocaleView{locale: navigationLocaleEnglish, Tag: "en", ContentTag: "en"}
	if err := s.tmpl.ExecuteTemplate(&out, "dashboard.html", page{Locale: english, Overview: ov, MachineTable: buildDashboardMachineTable(ov, ""), Dashboard: buildDashboardStats(ov, nil, true)}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Review findings and next steps") || !strings.Contains(out.String(), "Needs attention") || !strings.Contains(out.String(), "grok sign-in expired") || strings.Contains(out.String(), "OpenClaw advisory") {
		t.Fatal("missing inline attention status and reasons")
	}
}

func TestAttentionJudgeReasonsStayShortAndSafe(t *testing.T) {
	if got := englishReasons(t, attentionReasons(state.Degraded, nil, nil, "節點剛回報，但 OpenClaw process 不存在 secret-token")); got != "Review the status reason" {
		t.Fatalf("judge summary = %q", got)
	}
	j := operator.MachineJudgement{State: state.Degraded, Findings: operator.MachineFindingPage{Items: []operator.MachineFinding{{Kind: "workload", Advisory: true}}}}
	e := &operator.MachineEvidenceResult{Credentials: operator.MachineCredentialPage{Items: []operator.MachineCredential{{Provider: operator.EvidenceText{Text: "grok"}, Status: "expired"}}}}
	if got := englishReasons(t, detailAttentionReasons(j, e)); got != "grok sign-in expired" {
		t.Fatalf("detail summary = %q", got)
	}
}

func englishReasons(t *testing.T, reasons []localizedText) string {
	t.Helper()
	text, err := navigationLocaleView{locale: navigationLocaleEnglish}.Join(reasons)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestDegradedDetailHasNextActionGuidance(t *testing.T) {
	s, _ := newServer(t)
	source, err := templateFS.ReadFile("templates/machine.html")
	if err != nil {
		t.Fatal(err)
	}
	// Render the actual conditional fragment with both states, without unrelated detail DTOs.
	start := strings.Index(string(source), `{{if eq $md.Judgement.State "Degraded"}}`)
	end := start + templateBlockEnd(t, string(source)[start:])
	tmpl, err := s.tmpl.Clone()
	if err != nil {
		t.Fatal(err)
	}
	_, err = tmpl.New("next-action-test").Parse(`{{$md := .}}` + string(source)[start:end])
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []state.State{state.Degraded, state.Online} {
		for _, cleanup := range []bool{true, false} {
			var out bytes.Buffer
			err := tmpl.ExecuteTemplate(&out, "next-action-test", struct {
				Judgement   operator.MachineJudgement
				MachineDisk machineDiskStep
				Locale      navigationLocaleView
			}{Judgement: operator.MachineJudgement{State: status}, MachineDisk: machineDiskStep{Cleanup: cleanup}})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), "wait for a fresh observation") != (status == state.Degraded) {
				t.Fatalf("guidance visibility for %s (cleanup %v)", status, cleanup)
			}
		}
	}
}

// templateBlockEnd returns the length of the action block that source starts
// with, through the {{end}} that closes it.
func templateBlockEnd(t *testing.T, source string) int {
	t.Helper()
	depth := 0
	for at := 0; ; {
		open := strings.Index(source[at:], "{{")
		if open < 0 {
			t.Fatal("template block has no matching {{end}}")
		}
		open += at
		closing := strings.Index(source[open:], "}}")
		if closing < 0 {
			t.Fatal("template action is not closed")
		}
		closing += open + len("}}")
		action := strings.TrimSpace(strings.Trim(source[open+len("{{"):closing-len("}}")], "-"))
		switch {
		case action == "end":
			depth--
		case strings.HasPrefix(action, "if "), strings.HasPrefix(action, "with "), strings.HasPrefix(action, "range "), strings.HasPrefix(action, "block "), strings.HasPrefix(action, "define "):
			depth++
		}
		if depth == 0 {
			return closing
		}
		at = closing
	}
}

func TestMissingOutputHeadings(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	const name, unit, path = "sample-host-1", "sample.service", "/var/lib/sample/output"
	id := enroll(t, st, name, now)
	if err := st.RecordCheckin(id, checkin(now), now); err != nil {
		t.Fatal(err)
	}
	st.SetExpectations(&expect.Set{Configured: true, Rules: []model.Expectation{{
		Machine: name, Unit: unit, Artifact: path, MaxAgeSeconds: 900, Why: "Check output",
	}}})
	b := batch(now)
	b.OpenClaw = model.OpenClaw{}
	b.CLITools = nil
	b.Systemd = []model.Unit{{Name: unit, Present: true, ActiveState: "active", SubState: "running"}}
	b.Artifacts = []model.ArtifactCheck{{Unit: unit, Artifact: path}}
	if err := st.RecordObservation(id, b, now); err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string]string{"en": "Expected output is missing", "zh-Hant": "預期的產出物不存在"} {
		for _, route := range []string{"/machines/" + id, "/machines", "/"} {
			body := getInLanguage(t, s, route, lang)
			if !strings.Contains(body, `attention-reasons">— `+want+"</span>") {
				t.Errorf("%s %s: missing heading %q", lang, route, want)
			}
		}
	}
}

func TestWorkloadSummaries(t *testing.T) {
	for _, tc := range []struct {
		part     phrase.Part
		advisory bool
		en, zh   string
	}{
		{phrase.P("artifact_missing", "sample", "out", "check"), false, "Expected output is missing", "預期的產出物不存在"},
		{phrase.P("artifact_stale", "sample", "out", time.Hour, time.Minute, "check"), false, "Expected output is out of date", "預期的產出物沒有更新"},
		{phrase.P("artifact_unreadable", "sample", "out", "denied"), false, "Expected output cannot be read", "無法讀取預期的產出物"},
		{phrase.P("artifact_no_time", "sample", "out"), false, "Expected output has no readable time", "讀不到預期產出物的時間"},
		{phrase.P("artifact_ahead", "sample", "out", time.Minute), true, "Expected output is dated in the future", "預期產出物的時間在未來"},
		{phrase.P("artifact_unmeasured", "sample", "out"), true, "Expected output not measured so far", "預期的產出物還沒有量測"},
		{phrase.P("events_reported", "sample", time.Hour, "failed ×1", "check"), false, "Workload reported a failure event", "工作負載回報了失敗事件"},
		{phrase.P("events_unreadable", "sample", "out", "denied"), false, "Event stream cannot be read", "事件流無法讀取"},
		{phrase.P("events_quiet", "sample", time.Hour, "failed"), true, "No declared failure events reported", "沒有回報已宣告的失敗事件"},
		{phrase.P("events_undeclared", "sample", "other ×1"), true, "Undeclared events reported", "回報了未宣告的事件"},
		{phrase.P("events_malformed", "sample", 2), true, "Event stream has unreadable lines", "事件流有無法解析的行"},
		{phrase.P("events_malformed_one", "sample"), true, "Event stream has unreadable lines", "事件流有無法解析的行"},
	} {
		f := state.Finding{Kind: "workload", Advisory: tc.advisory, Message: state.Sentences().Format(tc.part)}
		id := findingSummaryID(f)
		if got := messages[id]; got != (message{tc.en, tc.zh}) {
			t.Errorf("%s: got %v, want %s / %s", tc.part.Code, got, tc.en, tc.zh)
		}
	}
}

func TestWorkloadFallback(t *testing.T) {
	for _, tc := range []struct {
		code     string
		advisory bool
		en, zh   string
	}{
		{"workload.artifact", false, "Workload needs attention", "工作負載需要注意"},
		{"workload.events", false, "Workload needs attention", "工作負載需要注意"},
		{"workload.artifact-fresh", true, "Workload advisory", "工作負載有提醒"},
		{"workload.events-other", true, "Workload advisory", "工作負載有提醒"},
		{"workload.task-recent", true, "OpenClaw advisory", "OpenClaw 有提醒"},
		{"workload.openclaw", false, "OpenClaw needs attention", "OpenClaw 需要注意"},
		{"", false, "OpenClaw needs attention", "OpenClaw 需要注意"},
	} {
		f := state.Finding{Kind: "workload", Code: tc.code, Advisory: tc.advisory, Subject: "sample|out"}
		detail := machineFinding(operator.MachineFinding{Kind: f.Kind, Advisory: f.Advisory, FindingKey: f.Key()})
		for _, finding := range []state.Finding{f, detail} {
			if got := messages[findingSummaryID(finding)]; got != (message{tc.en, tc.zh}) {
				t.Errorf("code %q carried as %q: got %v, want %s / %s", tc.code, finding.Code, got, tc.en, tc.zh)
			}
		}
	}
}
