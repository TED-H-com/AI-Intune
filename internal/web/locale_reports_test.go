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
		{"updates", "/reports/updates", func(t *testing.T, st *store.Store) { updatePageFleet(t, st) }},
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
	const profileSummary = `<p>唯讀報告：核對設定檔發佈、機器指派與實際觀測。要變更設定，請<a href="/apps?view=profiles">發布設定檔</a> 或<a href="/apps?view=assignments">指派到機器</a>。</p>`
	if !strings.Contains(markup["profile-empty"], profileSummary) {
		t.Errorf("Traditional Chinese profile report lost its summary %s", profileSummary)
	}
	for page, wants := range map[string][]string{
		"reports":          {"每一份報告算的是什麼、看得回去多遠、能不能把列帶走。", "匯出檔的欄位、時間寫法與試算表防護在每一份報告之間是同一套。"},
		"enrollment-empty": {"分母裡的每一台都報到過。", "名冊中的裝置共 0 台"},
		"enrollment":       {"註冊票過期或撤銷後，即使裝置從未報到，仍會計入裝置總數。將裝置退役後才會從總數中扣除。", "已退役 1 台，不算分母"},
		"install-empty":    {"這份報告比的是 Hub 指派過什麼與 Hub 看到什麼；機器上的東西可以從指派以外的路徑裝上去。", "名冊上沒有機器，沒有東西可以對。"},
		"install":          {"「A → B」讀作「指派的是 A、看到的是 B」，不是「從 A 升到 B」。其中 2 格看到的版號量的是沒在跑的那一份。"},
		"software-empty":   {"「最新」指的是這個機隊裡看到的最新版，不是上游發布的最新版。", "名冊上沒有機器，沒有東西可以清查。"},
		"software":         {"「沒回報過」跟「這台上沒有」是兩件事：前者要去看那台的 Agent，後者要去裝東西。"},
		"profile-empty":    {"還沒有發佈任何設定檔。"},
		"profile":          {"這份報告比的是 Hub 發佈過什麼、指派過什麼與看到什麼；它沒有上游版本來源，也看不到指派以外的安裝路徑。", "「指派過沒有」跟「看到過沒有」是兩個分開的問題：一個講工作單那一側，一個講指派以外的安裝路徑。"},
	} {
		for _, want := range wants {
			if !strings.Contains(bodies[page], want) {
				t.Errorf("Traditional Chinese %s lost %q", page, want)
			}
		}
	}
}

// catalogID is the catalog entry a report page shows for an operator
// sentence.
func catalogID(t *testing.T, text displayText) string {
	t.Helper()
	entry, ok := text.(localizedText)
	if !ok {
		t.Fatalf("%#v is not a catalog entry", text)
	}
	return entry.ID
}

// zhText is what a Traditional Chinese page shows for text: the page tests
// that look for an operator sentence on a Chinese page look for this.
func zhText(t *testing.T, text displayText) string {
	t.Helper()
	return mustTextOf(t, text, navigationLocaleTraditionalChinese)
}

// assertOperatorSentence checks that text reads, in English, exactly the
// sentence the operator writes for its JSON, terminal and CSV readers, and
// that Traditional Chinese has its own wording of it.
func assertOperatorSentence(t *testing.T, name string, text displayText, operatorSentence string) {
	t.Helper()
	if got := mustTextOf(t, text, navigationLocaleEnglish); got != operatorSentence {
		t.Errorf("English %s = %q, want the operator's %q", name, got, operatorSentence)
	}
	chinese := mustTextOf(t, text, navigationLocaleTraditionalChinese)
	if strings.IndexFunc(chinese, func(r rune) bool { return unicode.Is(unicode.Han, r) }) < 0 {
		t.Errorf("Traditional Chinese %s has no Chinese: %q", name, chinese)
	}
}

// TestReportStandInsCoverEveryOperatorState checks every state the operator
// can put on a report page: English is the operator's sentence, Traditional
// Chinese has its own wording, and a next step appears exactly when the
// operator writes one.
func TestReportStandInsCoverEveryOperatorState(t *testing.T) {
	check := func(name string, text stateText, title, meaning, next string) {
		t.Helper()
		assertOperatorSentence(t, name+" title", text.Title, title)
		assertOperatorSentence(t, name+" meaning", text.Meaning, meaning)
		switch {
		case text.NextStep == nil && next != "":
			t.Errorf("%s has no next step, but the operator writes %q", name, next)
		case text.NextStep != nil && next == "":
			t.Errorf("%s has a next step the operator does not write", name)
		case text.NextStep != nil:
			assertOperatorSentence(t, name+" next step", text.NextStep, next)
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
		assertOperatorSentence(t, "profile package "+string(state)+" next step when misattributed",
			profilePackageNextStep(misattributed), misattributed.NextStep)
	}
	for _, kind := range operator.ReportKinds(true) {
		if _, ok := reportKindTextIDs[kind]; !ok {
			t.Errorf("report %s has no catalog title", kind)
		}
	}
}

// TestReportIndexStandInsMatchTheOperator renders every row of the Reports
// list through the catalog and compares the English with the sentences the
// operator writes for the CLI and JSON readers.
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
			assertOperatorSentence(t, string(entry.Kind)+" "+name, pair.text, pair.want)
		}
	}
}

// TestInstallHeadlinesFollowTheOperatorClauseByClause renders the per-resource
// and per-report lines for each shape the operator words differently. Each
// must read, in English, exactly what the operator wrote, so the Traditional
// Chinese line names the same counts in the same order.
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
		assertOperatorSentence(t, "headline "+resource.Headline, installResourceHeadline(resource), resource.Headline)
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
		assertOperatorSentence(t, "report headline "+report.Headline, installReportHeadline(report), report.Headline)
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
		{Scope: "machine", ScopeLabel: "Assigned to this device"},
		{Scope: "channel", ScopeID: "stable", ScopeLabel: "Assigned to the stable channel"},
	} {
		assertOperatorSentence(t, row.Scope+" scope", installScopeText(row), row.ScopeLabel)
	}
}

// TestSoftwareAndProfileHeadlinesFollowTheOperatorClauseByClause does for the
// software and profile reports what the install test does: each line reads,
// in English, exactly what the operator wrote.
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
		assertOperatorSentence(t, "tool headline "+tool.Headline, softwareToolHeadline(tool), tool.Headline)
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
		{Machines: 3, Reporting: 3, Tools: []operator.SoftwareTool{{Spread: 1}}},
		{Machines: 3, Reporting: 2, Drifted: 1, Misattributed: 2, Tools: []operator.SoftwareTool{{Spread: 2}, {Spread: 1}}},
		{Machines: 3, Reporting: 2, Tools: []operator.SoftwareTool{{Spread: 0}}},
		{Machines: 3, Reporting: 2, Tools: []operator.SoftwareTool{{Spread: 1}, {Spread: 0}}},
		{Machines: 3, Reporting: 2, Drifted: 1, Misattributed: 1, Tools: []operator.SoftwareTool{{Spread: 2}, {Spread: 0}}},
	} {
		report.Headline = operator.SoftwareReportHeadline(report)
		assertOperatorSentence(t, "software headline "+report.Headline, softwareReportHeadline(report), report.Headline)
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
		if got := catalogID(t, softwareReportNextStep(test.report)); got != test.next {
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
			"openclaw-standard rev 1: worn by 2 devices on the fleet, plus 3 devices retired; it names no packages."},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 2, AssignedOn: 4, Packages: []operator.ProfilePackage{
			{State: operator.ProfilePackageAssignedAndSeen}, {State: operator.ProfilePackageAssignedNotSeen}}},
			"openclaw-standard rev 2: worn by 4 devices on the fleet; it names 2 package versions."},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 3, RetiredOn: 2, Packages: []operator.ProfilePackage{
			{State: operator.ProfilePackageNeither}, {State: operator.ProfilePackageAssignedAndSeen}, {State: operator.ProfilePackageSeenNotAssigned}}},
			"openclaw-standard rev 3: no device on the fleet wears it; retired devices still wearing it: 2; it names 3 package versions, 1 of them neither assigned nor seen by this Hub."},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 4, Packages: []operator.ProfilePackage{
			{State: operator.ProfilePackageAssignedAndSeen, SeenMisattributedOn: 1}, {State: operator.ProfilePackageAssignedNotSeen}}},
			"openclaw-standard rev 4: no device wears it; it names 2 package versions; for 1, the seen version was measured on a copy that is not running."},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 5, AssignedOn: 1, Packages: []operator.ProfilePackage{
			{State: operator.ProfilePackageNeither, SeenMisattributedOn: 2}, {State: operator.ProfilePackageNeither},
			{State: operator.ProfilePackageAssignedAndSeen}, {State: operator.ProfilePackageSeenNotAssigned}}},
			"openclaw-standard rev 5: worn by 1 device on the fleet; it names 4 package versions, 2 of them neither assigned nor seen by this Hub; for 1, the seen version was measured on a copy that is not running."},
		{operator.ProfileRow{ProfileID: "openclaw-standard", Revision: 6},
			"openclaw-standard rev 6: no device wears it; it names no packages."},
	} {
		test.row.Headline = test.want
		assertOperatorSentence(t, "profile row "+test.want, profileRowHeadline(test.row), test.want)
	}
	for _, report := range []operator.ProfileReport{
		{},
		{Published: 1, Machines: 1, Wearing: 1},
		{Published: 3, Machines: 3, Wearing: 1, Bare: 2, Unassigned: 1, SeenMisattributed: 2},
	} {
		report.Headline = operator.ProfileReportHeadline(report)
		assertOperatorSentence(t, "profile headline "+report.Headline, profileReportHeadline(report), report.Headline)
	}
}

func TestNewHubReportHorizons(t *testing.T) {
	s, _ := newServer(t)
	for lang, wants := range map[string][]string{
		"en":      {"Covers up to the last 30 days.", "Reads each device's newest row. Retention always keeps that row."},
		"zh-Hant": {"最多涵蓋最近 30 天。", "讀的是每一台最新的那一筆；保留期永遠留著那一筆。"},
	} {
		body := html.UnescapeString(getInLanguage(t, s, "/reports", lang))
		for _, want := range wants {
			if !strings.Contains(body, want) {
				t.Errorf("%s reports missing %q", lang, want)
			}
		}
	}
}
