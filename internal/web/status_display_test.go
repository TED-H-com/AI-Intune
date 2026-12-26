package web

import (
	"bytes"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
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
	for _, want := range []string{"Needs attention", "grok login expired", `href="/machines/test#attention-next-action"`, `value="Degraded"`} {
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

func TestAttentionReasonsBoundAndDeduplicate(t *testing.T) {
	findings := []state.Finding{{Kind: "workload", Advisory: true}, {Kind: "workload", Advisory: true}, {Kind: "disk", Severity: 2}, {Kind: "agent", Severity: 3}}
	credentials := []state.CredFact{{Provider: "grok", Status: "expired"}}
	findings = append(findings, state.Finding{Kind: "memory", Severity: 2})
	if got := englishReasons(t, attentionReasons(state.Degraded, credentials, findings)); got != "grok login expired, Disk space low, Agent needs attention, +1 more" {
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
	if !strings.Contains(out.String(), "Review findings and next steps") || !strings.Contains(out.String(), "Needs attention") || !strings.Contains(out.String(), "grok login expired") || strings.Contains(out.String(), "OpenClaw advisory") {
		t.Fatal("missing inline attention status and reasons")
	}
}

func TestAttentionJudgeReasonsStayShortAndSafe(t *testing.T) {
	if got := englishReasons(t, attentionReasons(state.Degraded, nil, nil, "節點剛回報，但 OpenClaw process 不存在 secret-token")); got != "Review the status reason" {
		t.Fatalf("judge summary = %q", got)
	}
	j := operator.MachineJudgement{State: state.Degraded, Findings: operator.MachineFindingPage{Items: []operator.MachineFinding{{Kind: "workload", Advisory: true}}}}
	e := &operator.MachineEvidenceResult{Credentials: operator.MachineCredentialPage{Items: []operator.MachineCredential{{Provider: operator.EvidenceText{Text: "grok"}, Status: "expired"}}}}
	if got := englishReasons(t, detailAttentionReasons(j, e)); got != "grok login expired" {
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
	end := strings.Index(string(source)[start:], "{{end}}") + start + len("{{end}}")
	tmpl, err := s.tmpl.Clone()
	if err != nil {
		t.Fatal(err)
	}
	_, err = tmpl.New("next-action-test").Parse(`{{$md := .}}` + string(source)[start:end])
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []state.State{state.Degraded, state.Online} {
		var out bytes.Buffer
		err := tmpl.ExecuteTemplate(&out, "next-action-test", struct {
			Judgement operator.MachineJudgement
			Locale    navigationLocaleView
		}{Judgement: operator.MachineJudgement{State: status}})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "wait for a fresh observation") != (status == state.Degraded) {
			t.Fatalf("guidance visibility for %s", status)
		}
	}
}
