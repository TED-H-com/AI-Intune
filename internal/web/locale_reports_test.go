package web

import (
	"html"
	"net/http"
	"strings"
	"testing"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// reportPages renders the Reports hub and every report page in one language,
// each report once on an empty Hub and once on a fleet that reaches its
// sections.
func reportPages(t *testing.T, acceptLanguage string) []languagePage {
	t.Helper()
	var pages []languagePage
	add := func(name string, s *Server, path string) {
		rec := getWithLanguage(t, s, path, nil, acceptLanguage)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d:\n%s", name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "</html>") {
			t.Fatalf("%s stopped rendering:\n%s", name, tail(rec.Body.String(), 400))
		}
		pages = append(pages, languagePage{name: name, response: rec})
	}
	empty, _ := newServer(t)
	add("reports", empty, "/reports")
	for _, report := range []struct {
		name  string
		fleet func(*testing.T, *store.Store)
	}{
		{"enrollment", func(t *testing.T, st *store.Store) { enrollmentPageFleet(t, st) }},
		{"install", func(t *testing.T, st *store.Store) { installPageFleet(t, st) }},
	} {
		add(report.name+"-empty", empty, "/reports/"+report.name)
		s, st := newServer(t)
		report.fleet(t, st)
		add(report.name, s, "/reports/"+report.name)
	}
	return pages
}

// TestReportPagesRenderInTheRequestLanguage walks the report pages in each
// locale. Every page must say which language it is in and show only that
// language, apart from data such as device names.
func TestReportPagesRenderInTheRequestLanguage(t *testing.T) {
	index := reportIndexNow(t)
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			bodies := map[string]string{}
			for _, page := range reportPages(t, test.acceptLanguage) {
				body := page.response.Body.String()
				bodies[page.name] = visibleText(body)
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
			}
			for _, entry := range index.Entries {
				row := reportIndexRowFor(entry)
				for _, text := range []displayText{row.Title, row.Question, row.Scope, row.Range, row.Horizon, row.Export} {
					if want := mustTextOf(t, text, locale); !strings.Contains(bodies["reports"], want) {
						t.Errorf("Reports does not show %q for %s", want, entry.Kind)
					}
				}
			}
			for page, id := range map[string]string{
				"install-empty":    "reports.install.headline.no_machines",
				"enrollment-empty": "reports.enrollment.owed.empty",
				"install":          "reports.install.next.misattributed",
			} {
				if want := mustText(t, locale, id); !strings.Contains(bodies[page], want) {
					t.Errorf("%s does not say %q", page, want)
				}
			}
		})
	}
}

// TestReportPagesKeepTheirTraditionalChineseWording pins sentences the
// Traditional Chinese report pages showed before they read the catalog.
func TestReportPagesKeepTheirTraditionalChineseWording(t *testing.T) {
	bodies := map[string]string{}
	for _, page := range reportPages(t, "zh-Hant") {
		bodies[page.name] = html.UnescapeString(visibleText(page.response.Body.String()))
	}
	for page, wants := range map[string][]string{
		"reports":          {"每一份報告算的是什麼、看得回去多遠、能不能把列帶走。", "匯出檔的欄位、時間寫法與試算表防護在每一份報告之間是同一套。"},
		"enrollment-empty": {"分母裡的每一台都報到過。", "名冊全部 0 列"},
		"enrollment":       {"離開分母只有一條路：退役。", "已退役 1 台，不算分母"},
		"install-empty":    {operator.InstallReportCaveat, "名冊上沒有機器，沒有東西可以對。"},
		"install":          {"「A → B」讀作「指派的是 A、看到的是 B」，不是「從 A 升到 B」。其中 2 格看到的版號量的是沒在跑的那一份。"},
	} {
		for _, want := range wants {
			if !strings.Contains(bodies[page], want) {
				t.Errorf("Traditional Chinese %s lost %q", page, want)
			}
		}
	}
}

// standIn is the catalog text a report page shows for an operator sentence
// outside Traditional Chinese.
func standIn(t *testing.T, text displayText) localizedText {
	t.Helper()
	source, ok := text.(chineseSourceText)
	if !ok {
		t.Fatalf("%#v is not an operator sentence with a stand-in", text)
	}
	return source.standIn
}

// assertStandIn checks that text shows the operator's sentence in Traditional
// Chinese, that its stand-in says the same thing there word for word, and that
// the stand-in has English.
func assertStandIn(t *testing.T, name string, text displayText, operatorSentence string) {
	t.Helper()
	if got := mustTextOf(t, text, navigationLocaleTraditionalChinese); got != operatorSentence {
		t.Errorf("Traditional Chinese %s = %q, want the operator's %q", name, got, operatorSentence)
	}
	stand := standIn(t, text)
	if got := mustTextOf(t, stand, navigationLocaleTraditionalChinese); got != operatorSentence {
		t.Errorf("%s stand-in reads %q in Traditional Chinese, but the operator writes %q", name, got, operatorSentence)
	}
	english := mustTextOf(t, text, navigationLocaleEnglish)
	if strings.TrimSpace(english) == "" {
		t.Errorf("%s has no English text", name)
	}
	if strings.IndexFunc(english, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
		t.Errorf("English %s shows Chinese: %q", name, english)
	}
}

// TestReportStandInsCoverEveryOperatorState checks every state the operator
// can put on a report page: Traditional Chinese shows the operator's sentence,
// English has a stand-in that matches it, and a next step appears exactly when
// the operator writes one.
func TestReportStandInsCoverEveryOperatorState(t *testing.T) {
	check := func(name string, text stateText, title, meaning, next string) {
		t.Helper()
		assertStandIn(t, name+" title", text.Title, title)
		assertStandIn(t, name+" meaning", text.Meaning, meaning)
		switch {
		case text.NextStep == nil && next != "":
			t.Errorf("%s has no next step, but the operator writes %q", name, next)
		case text.NextStep != nil && next == "":
			t.Errorf("%s has a next step the operator does not write", name)
		case text.NextStep != nil:
			assertStandIn(t, name+" next step", text.NextStep, next)
		}
	}
	for _, state := range operator.InstallStates() {
		check("install state "+string(state), installStateText(state), operator.InstallStateTitle(state),
			operator.InstallStateMeaning(state), operator.InstallStateNextStep(state))
	}
	for _, state := range operator.ToolRuntimes() {
		check("runtime "+string(state), toolRuntimeText(state), operator.ToolRuntimeTitle(state),
			operator.ToolRuntimeMeaning(state), operator.ToolRuntimeNextStep(state))
	}
	for _, stage := range operator.EnrollmentStages() {
		check("enrollment stage "+string(stage), enrollmentStageText(stage), operator.EnrollmentStageTitle(stage),
			operator.EnrollmentStageMeaning(stage), operator.EnrollmentStageNextStep(stage))
	}
	for _, kind := range operator.ReportKinds() {
		if _, ok := reportKindTextIDs[kind]; !ok {
			t.Errorf("report %s has no catalog title", kind)
		}
	}
}

// TestReportIndexStandInsMatchTheOperator renders every row of the Reports
// list through its stand-ins and compares them with the sentences the operator
// writes for the CLI and JSON readers.
func TestReportIndexStandInsMatchTheOperator(t *testing.T) {
	for _, entry := range reportIndexNow(t).Entries {
		row := reportIndexRowFor(entry)
		for name, pair := range map[string]struct {
			text displayText
			want string
		}{
			"title":    {row.Title, entry.Title},
			"question": {row.Question, entry.Question},
			"evidence": {row.Evidence, entry.Evidence},
			"scope":    {row.Scope, entry.ScopeSentence},
			"range":    {row.Range, entry.RangeSentence},
			"horizon":  {row.Horizon, entry.HorizonSentence},
			"export":   {row.Export, entry.ExportSentence},
		} {
			assertStandIn(t, string(entry.Kind)+" "+name, pair.text, pair.want)
		}
	}
}

// TestInstallHeadlinesFollowTheOperatorClauseByClause renders the per-resource
// and per-report lines for each shape the operator words differently. Each
// stand-in must read, in Traditional Chinese, exactly what the operator wrote,
// so the English line names the same counts in the same order.
func TestInstallHeadlinesFollowTheOperatorClauseByClause(t *testing.T) {
	for _, test := range []struct {
		resource operator.InstallResource
		next     bool
	}{
		{operator.InstallResource{Name: "openclaw", UnassignedOn: 3}, true},
		{operator.InstallResource{Name: "openclaw", AssignedOn: 3, MatchingOn: 3}, false},
		{operator.InstallResource{Name: "openclaw", AssignedOn: 4, MatchingOn: 1, DifferingOn: 2, MisattributedOn: 1, UnassignedOn: 5}, true},
		{operator.InstallResource{Name: "openclaw", AssignedOn: 3, MatchingOn: 1, DifferingOn: 1}, true},
		{operator.InstallResource{Name: "openclaw", AssignedOn: 2, MatchingOn: 1, UnassignedOn: 1}, true},
		{operator.InstallResource{Name: "openclaw", AssignedOn: 2, MatchingOn: 2, MisattributedOn: 2}, true},
	} {
		resource := test.resource
		resource.Headline = operator.InstallResourceHeadline(resource)
		assertStandIn(t, "headline "+resource.Headline, installResourceHeadline(resource), resource.Headline)
		if test.next {
			resource.NextStep = "operator next step"
		}
		next := installResourceNextStep(resource)
		if (next != nil) != test.next {
			t.Errorf("%s: next step %v, want one: %v", resource.Headline, next, test.next)
		}
		if next != nil {
			if english := mustTextOf(t, next, navigationLocaleEnglish); english == "" {
				t.Errorf("%s has no English next step", resource.Headline)
			}
		}
	}
	for _, test := range []struct {
		report operator.InstallReport
		next   bool
	}{
		{operator.InstallReport{}, false},
		{operator.InstallReport{Machines: 3}, true},
		{operator.InstallReport{Machines: 2, Assigned: 2, Resources: make([]operator.InstallResource, 1)}, false},
		{operator.InstallReport{Machines: 3, Assigned: 2, Differing: 1, Resources: make([]operator.InstallResource, 2)}, true},
		{operator.InstallReport{Machines: 3, Assigned: 2, Differing: 1, Misattributed: 2, Resources: make([]operator.InstallResource, 2)}, true},
	} {
		report := test.report
		report.Headline = operator.InstallReportHeadline(report)
		assertStandIn(t, "report headline "+report.Headline, installReportHeadline(report), report.Headline)
		if !test.next {
			continue
		}
		report.NextStep = "operator next step"
		if report.Machines == 0 {
			continue
		}
		if english := mustTextOf(t, installReportNextStep(report), navigationLocaleEnglish); english == "" {
			t.Errorf("%s has no English next step", report.Headline)
		}
	}
	for _, row := range []operator.InstallRow{
		{Scope: "machine", ScopeLabel: "指派給這台"},
		{Scope: "channel", ScopeID: "stable", ScopeLabel: "指派給 stable channel"},
	} {
		assertStandIn(t, row.Scope+" scope", installScopeText(row), row.ScopeLabel)
	}
}
