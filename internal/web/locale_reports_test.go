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
		name, path string
		fleet      func(*testing.T, *store.Store)
	}{
		{"enrollment", "/reports/enrollment", func(t *testing.T, st *store.Store) { enrollmentPageFleet(t, st) }},
		{"install", "/reports/install", func(t *testing.T, st *store.Store) { installPageFleet(t, st) }},
		{"software", "/reports/software", func(t *testing.T, st *store.Store) { softwarePageFleet(t, st) }},
		{"software-running", "/reports/software", func(t *testing.T, st *store.Store) { softwarePageRunning(t, st) }},
		{"profile", "/reports/profile", func(t *testing.T, st *store.Store) { profilePageFleet(t, st) }},
	} {
		if !strings.Contains(report.name, "-") {
			add(report.name+"-empty", empty, report.path)
		}
		s, st := newServer(t)
		report.fleet(t, st)
		add(report.name, s, report.path)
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
				"software-empty":   "reports.software.headline.no_machines",
				"software":         "reports.software.missing.heading",
				"software-running": "reports.software.next.misattributed",
				"profile-empty":    "reports.profile.headline.none",
				"profile":          "reports.profile.misattributed.heading",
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
	bodies, markup := map[string]string{}, map[string]string{}
	for _, page := range reportPages(t, "zh-Hant") {
		markup[page.name] = page.response.Body.String()
		bodies[page.name] = html.UnescapeString(visibleText(markup[page.name]))
	}
	const profileSummary = `<p>唯讀報告：核對 Profile 發佈、機器指派與實際觀測。要變更設定，請<a href="/apps?view=profiles">發布 Profile</a> 或<a href="/apps?view=assignments">指派到機器</a>。</p>`
	if !strings.Contains(markup["profile-empty"], profileSummary) {
		t.Errorf("Traditional Chinese profile report lost its summary %s", profileSummary)
	}
	for page, wants := range map[string][]string{
		"reports":          {"每一份報告算的是什麼、看得回去多遠、能不能把列帶走。", "匯出檔的欄位、時間寫法與試算表防護在每一份報告之間是同一套。"},
		"enrollment-empty": {"分母裡的每一台都報到過。", "名冊全部 0 列"},
		"enrollment":       {"離開分母只有一條路：退役。", "已退役 1 台，不算分母"},
		"install-empty":    {operator.InstallReportCaveat, "名冊上沒有機器，沒有東西可以對。"},
		"install":          {"「A → B」讀作「指派的是 A、看到的是 B」，不是「從 A 升到 B」。其中 2 格看到的版號量的是沒在跑的那一份。"},
		"software-empty":   {operator.SoftwareReportCaveat, "名冊上沒有機器，沒有東西可以清查。"},
		"software":         {"「沒回報過」跟「這台上沒有」是兩件事：前者要去看那台的 agent，後者要去裝東西。"},
		"profile-empty":    {"還沒有發佈任何 profile。"},
		"profile":          {operator.ProfileReportCaveat, "「指派過沒有」跟「看到過沒有」是兩個分開的問題：一個講工作單那一側，一個講指派以外的安裝路徑。"},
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
	for _, state := range operator.SoftwareStates() {
		check("software state "+string(state), softwareStateText(state), operator.SoftwareStateTitle(state),
			operator.SoftwareStateMeaning(state), operator.SoftwareStateNextStep(state))
	}
	for _, state := range operator.ProfileStates() {
		check("profile state "+string(state), profileStateText(state), operator.ProfileStateTitle(state),
			operator.ProfileStateMeaning(state), operator.ProfileStateNextStep(state))
	}
	for _, state := range operator.ProfilePackageStates() {
		check("profile package state "+string(state), profilePackageStateText(state), operator.ProfilePackageStateTitle(state),
			operator.ProfilePackageStateMeaning(state), operator.ProfilePackageStateNextStep(state))
		misattributed := operator.ProfilePackage{State: state, SeenMisattributedOn: 1,
			NextStep: operator.ProfilePackageNextStep(state, 1)}
		assertStandIn(t, "profile package "+string(state)+" next step when misattributed",
			profilePackageNextStep(misattributed), misattributed.NextStep)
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

// TestSoftwareAndProfileHeadlinesFollowTheOperatorClauseByClause does for the
// software and profile reports what the install test does: each stand-in reads,
// in Traditional Chinese, exactly what the operator wrote.
func TestSoftwareAndProfileHeadlinesFollowTheOperatorClauseByClause(t *testing.T) {
	for _, tool := range []operator.SoftwareTool{
		{Name: "claude", UnreportedOn: 3},
		{Name: "claude", AbsentOn: 2, UnreportedOn: 1},
		{Name: "claude", AbsentOn: 1},
		{Name: "claude", InstalledOn: 3, Spread: 2, Newest: "2.1.0", UnreportedOn: 1},
		{Name: "claude", InstalledOn: 1, Spread: 1, Newest: "2.1.0"},
		{Name: "claude", InstalledOn: 2, AbsentOn: 1},
	} {
		tool.Headline = operator.SoftwareToolHeadline(tool)
		assertStandIn(t, "tool headline "+tool.Headline, softwareToolHeadline(tool), tool.Headline)
		if (tool.Spread > 1 && tool.Newest != "") || tool.UnreportedOn > 0 {
			tool.NextStep = "operator next step"
			if english := mustTextOf(t, softwareToolNextStep(tool), navigationLocaleEnglish); english == "" {
				t.Errorf("%s has no English next step", tool.Headline)
			}
		} else if softwareToolNextStep(tool) != nil {
			t.Errorf("%s has a next step the operator does not write", tool.Headline)
		}
	}
	for _, report := range []operator.SoftwareReport{
		{},
		{Machines: 1},
		{Machines: 3, Reporting: 3, Tools: make([]operator.SoftwareTool, 1)},
		{Machines: 3, Reporting: 2, Drifted: 1, Misattributed: 2, Tools: make([]operator.SoftwareTool, 4)},
	} {
		report.Headline = operator.SoftwareReportHeadline(report)
		assertStandIn(t, "software headline "+report.Headline, softwareReportHeadline(report), report.Headline)
	}
	for _, test := range []struct {
		report operator.SoftwareReport
		next   string
	}{
		{operator.SoftwareReport{Machines: 3, Reporting: 1}, "reports.software.next.unreported"},
		{operator.SoftwareReport{Machines: 3, Reporting: 3, Misattributed: 1, Drifted: 1}, "reports.software.next.misattributed"},
		{operator.SoftwareReport{Machines: 3, Reporting: 3, Drifted: 1}, "reports.software.next.drifted"},
	} {
		test.report.NextStep = "operator next step"
		if got := standIn(t, softwareReportNextStep(test.report)).ID; got != test.next {
			t.Errorf("software next step for %+v = %s, want %s", test.report, got, test.next)
		}
	}
	// The rows and sentences of the operator's own headline test, which pins
	// the words this stand-in follows.
	for _, test := range []struct {
		row  operator.ProfileRow
		want string
	}{
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 1, AssignedOn: 2, RetiredOn: 3},
			"openclaw-standard rev 1：機隊上 2 台穿著它，另有 3 台已退役的還是它；它一個套件都沒點名。"},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 2, AssignedOn: 4, Packages: []operator.ProfilePackage{
			{State: operator.ProfilePackageAssignedAndSeen}, {State: operator.ProfilePackageAssignedNotSeen}}},
			"openclaw-standard rev 2：機隊上 4 台穿著它；它點名 2 個套件版本。"},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 3, RetiredOn: 2, Packages: []operator.ProfilePackage{
			{State: operator.ProfilePackageNeither}, {State: operator.ProfilePackageAssignedAndSeen}, {State: operator.ProfilePackageSeenNotAssigned}}},
			"openclaw-standard rev 3：機隊上沒有機器穿著它，2 台已退役的還是它；它點名 3 個套件版本，其中 1 個這個 Hub 沒有指派過也沒有看到過。"},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 4, Packages: []operator.ProfilePackage{
			{State: operator.ProfilePackageAssignedAndSeen, SeenMisattributedOn: 1}, {State: operator.ProfilePackageAssignedNotSeen}}},
			"openclaw-standard rev 4：沒有機器穿著它；它點名 2 個套件版本；另有 1 個看得到的版號量的是沒在跑的那一份。"},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 5, AssignedOn: 1, Packages: []operator.ProfilePackage{
			{State: operator.ProfilePackageNeither, SeenMisattributedOn: 2}, {State: operator.ProfilePackageNeither},
			{State: operator.ProfilePackageAssignedAndSeen}, {State: operator.ProfilePackageSeenNotAssigned}}},
			"openclaw-standard rev 5：機隊上 1 台穿著它；它點名 4 個套件版本，其中 2 個這個 Hub 沒有指派過也沒有看到過；另有 1 個看得到的版號量的是沒在跑的那一份。"},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 6},
			"openclaw-standard rev 6：沒有機器穿著它；它一個套件都沒點名。"},
	} {
		test.row.Headline = test.want
		assertStandIn(t, "profile row "+test.want, profileRowHeadline(test.row), test.want)
	}
	for _, report := range []operator.ProfileReport{
		{},
		{Published: 1, Machines: 1, Wearing: 1},
		{Published: 3, Machines: 3, Wearing: 1, Bare: 2, Unassigned: 1, SeenMisattributed: 2},
	} {
		report.Headline = operator.ProfileReportHeadline(report)
		assertStandIn(t, "profile headline "+report.Headline, profileReportHeadline(report), report.Headline)
	}
}
