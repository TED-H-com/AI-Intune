package web

import (
	"html"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// timelinePages walks a device's event timeline and data pages and the data
// disclosure page in one language: a populated timeline, one whose state
// history was not read to the start of the period, a period with no events,
// a retired device, and both data pages.
func timelinePages(t *testing.T, acceptLanguage string) map[string]string {
	t.Helper()
	s, st, id := timelineFixture(t)
	now := time.Now().UTC().Truncate(time.Second)

	quiet := enroll(t, st, "quiet-device", now.Add(-72*time.Hour))
	retired := onlineMachine(t, st, "retired-device")
	if err := st.RetireMachine(retired, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	short, shortStore, shortID := timelineFixture(t)
	for index := 0; index < store.DetailHistoryLimit+1; index++ {
		machineState := state.Online
		if index%2 == 1 {
			machineState = state.Degraded
		}
		at := now.Add(-time.Duration(store.DetailHistoryLimit-index) * time.Minute)
		if err := shortStore.RecordStateTransition(shortID, machineState, "截斷測試", at); err != nil {
			t.Fatal(err)
		}
	}

	pages := map[string]string{}
	add := func(name string, server *Server, path string) {
		rec := getWithLanguage(t, server, path, nil, acceptLanguage)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "</html>") {
			t.Fatalf("%s = %d:\n%s", name, rec.Code, tail(rec.Body.String(), 400))
		}
		for label, got := range map[string]string{
			"Content-Language": rec.Header().Get("Content-Language"),
			"<html lang>":      submatch(htmlLangRE, rec.Body.String()),
			"<main lang>":      submatch(mainLangRE, rec.Body.String()),
		} {
			if want := string(acceptLanguageLocale([]string{acceptLanguage})); got != want {
				t.Errorf("%s declares %s %q, want %q", name, label, got, want)
			}
		}
		pages[name] = rec.Body.String()
	}
	add("timeline", s, "/machines/"+id+"/timeline")
	add("timeline-day", s, "/machines/"+id+"/timeline?days=1")
	add("timeline-short", short, "/machines/"+shortID+"/timeline")
	add("timeline-quiet", s, "/machines/"+quiet+"/timeline?days=1")
	add("timeline-retired", s, "/machines/"+retired+"/timeline")
	add("data", s, "/machines/"+id+"/data")
	add("data-retired", s, "/machines/"+retired+"/data")
	add("disclosure", s, "/tenant/data")
	return pages
}

// TestTimelineAndDataPagesRenderInTheRequestLanguage walks the event timeline,
// the device data page and the data disclosure page in each locale. Every page
// declares the request language and the English pages show no Chinese; device
// names, job resources and action codes are data. The Traditional Chinese
// pages say the operator's English sentences in the catalog's Chinese.
func TestTimelineAndDataPagesRenderInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			pages := timelinePages(t, test.acceptLanguage)
			if test.tag == "en" {
				for name, body := range pages {
					assertOneLanguage(t, name, body, test.tag)
				}
			}
			wantLead := map[string]string{"en": "Last day:", "zh-Hant": "1 天內共"}[test.tag]
			if body := pages["timeline-day"]; strings.Contains(body, "Last 1 days") || !strings.Contains(body, wantLead+" <strong>") {
				t.Errorf("one-day total should start with %q", wantLead)
			}
			for name, texts := range map[string][]displayText{
				"timeline": {
					localized("timeline.page", "samplehub1"), localized("timeline.summary"),
					localized("timeline.range.day"), localized("timeline.range.days", 7),
					localized("timeline.sources.heading"), localized("timeline.complete"),
					localized("timeline.total.lead", 7), localized("timeline.events.heading"),
					timelineEntry(operator.MachineTimelineEntry{Kind: operator.MachineTimelineEnrolled, Summary: "Enrolled"}).Summary,
					timelineEntry(operator.MachineTimelineEntry{
						Kind: operator.MachineTimelineStateEntered, Summary: "State: " + string(state.Degraded),
						StateSpan: &operator.MachineStateSpan{State: state.Degraded},
					}).Summary,
					timelineEntry(operator.MachineTimelineEntry{
						Kind: operator.MachineTimelineJobOpened, Summary: "Job opened",
						Job: &operator.JobSummary{State: deploy.NotStarted},
					}).Summary,
				},
				"timeline-day":     {localized("timeline.total.lead_day")},
				"timeline-short":   {localized("timeline.sources.incomplete"), localized("timeline.incomplete")},
				"timeline-quiet":   {localized("timeline.events.empty")},
				"timeline-retired": {localized("timeline.entry.retired")},
				"data": {
					localized("timeline.data.page", "samplehub1"), localized("timeline.data.holdings"),
					localized("timeline.data.reporting"), localized("timeline.data.free_text.heading"),
					localized("timeline.export"), localized("timeline.back"),
				},
				"data-retired": {localized("timeline.data.retired")},
				"disclosure": {
					localized("timeline.disclosure.page"), localized("timeline.disclosure.heading"),
					localized("timeline.disclosure.retention_note"), localized("timeline.disclosure.device_link"),
				},
			} {
				text := html.UnescapeString(pages[name])
				for _, want := range texts {
					if got := strings.TrimSpace(mustTextOf(t, want, locale)); !strings.Contains(text, got) {
						t.Errorf("%s is missing the %s text %q", name, test.tag, got)
					}
				}
			}

			s, _ := newServer(t)
			disclosure, err := s.operator.DataDisclosure(store.DefaultRetention(), time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			text := html.UnescapeString(pages["disclosure"])
			for _, category := range disclosure.Categories {
				row := dataCategoryTextOf(category)
				for _, part := range []displayText{row.Title, row.Holds, row.Source, row.Retention, row.Retirement, row.FreeTextSentence} {
					if got := mustTextOf(t, part, locale); !strings.Contains(text, got) {
						t.Errorf("the %s disclosure page is missing %s's %q", test.tag, category.Key, got)
					}
				}
			}
		})
	}
}

// TestTimelineWordsMatchTheOperator holds the event timeline's English page to
// the words the operator API and the CSV export carry: every source's label,
// evidence and next step, and the summary and detail of the registry and job
// rows. State and action rows name the state and the outcome in the page's
// words; the export keeps the state and outcome codes.
func TestTimelineWordsMatchTheOperator(t *testing.T) {
	for _, source := range operator.MachineTimelineSources() {
		name := "timeline source " + string(source)
		assertOperatorSentence(t, name+" label", codeSentence(timelineSourceLabelIDs, source), operator.MachineTimelineSourceLabel(source))
		assertOperatorSentence(t, name+" evidence", codeSentence(timelineSourceEvidenceIDs, source), operator.MachineTimelineSourceEvidence(source))
		read := operator.MachineTimelineSourceRead{Source: source, Count: 123}
		for _, days := range []int{1, 7} {
			assertOperatorSentence(t, name+" next step", timelineNextStep(read, days), read.IncompleteNextStep(days))
		}
	}
	s, st, id := timelineFixture(t)
	if err := st.RetireMachine(id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	result, err := s.operator.MachineTimeline(operator.MachineTimelineRequest{MachineID: id, Days: 7}, time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	checked := map[operator.MachineTimelineKind]bool{}
	for _, entry := range result.Entries {
		if entry.StateSpan != nil || entry.Action != nil {
			continue
		}
		view := timelineEntry(entry)
		if got := mustTextOf(t, view.Summary, navigationLocaleEnglish); got != entry.Summary {
			t.Errorf("English %s summary = %q, want the operator's %q", entry.Kind, got, entry.Summary)
		}
		if view.Detail != nil {
			if got := mustTextOf(t, view.Detail, navigationLocaleEnglish); got != entry.Detail {
				t.Errorf("English %s detail = %q, want the operator's %q", entry.Kind, got, entry.Detail)
			}
		}
		checked[entry.Kind] = true
	}
	for _, kind := range []operator.MachineTimelineKind{operator.MachineTimelineEnrolled, operator.MachineTimelineRetired, operator.MachineTimelineJobOpened} {
		if !checked[kind] {
			t.Errorf("the fixture timeline has no %s row to compare: %+v", kind, result.Entries)
		}
	}
}

func TestTimelineAndDataRefusalsAnswerInTheRequestLanguage(t *testing.T) {
	s, _, id := timelineFixture(t)
	missing := strings.Repeat("0", 32)
	for _, test := range []struct {
		path string
		code int
		id   string
	}{
		{"/machines/" + id + "/timeline?days=31", http.StatusBadRequest, "link.timeline.period"},
		{"/machines/" + id + "/timeline.csv?days=week", http.StatusBadRequest, "timeline.refusal.range"},
		{"/machines/" + missing + "/timeline", http.StatusNotFound, "action.refusal.machine_not_found"},
		{"/machines/" + missing + "/timeline.csv", http.StatusNotFound, "action.refusal.machine_not_found"},
		{"/machines/" + id + "/data?days=7", http.StatusBadRequest, "timeline.data.refusal.query"},
		{"/machines/" + id + "/data.csv?days=7", http.StatusBadRequest, "timeline.data.refusal.query"},
		{"/machines/" + missing + "/data", http.StatusNotFound, "action.refusal.machine_not_found"},
		{"/tenant/data?days=7", http.StatusBadRequest, "timeline.disclosure.refusal.query"},
	} {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			rec := getWithLanguage(t, s, test.path, nil, string(locale))
			if want := mustText(t, locale, test.id); rec.Code != test.code || !refusalMatches(rec, test.path, want) {
				t.Errorf("%s in %s = %d %q, want %d %q", test.path, locale, rec.Code, rec.Body.String(), test.code, want)
			}
		}
	}
}

// TestEveryTimelineSourceAndDataCategoryHasCatalogText makes a new timeline
// source, job outcome, data category, data source or retention kind fail
// here, where the catalog text is missing, instead of on an English page that
// shows a bare code.
func TestEveryTimelineSourceAndDataCategoryHasCatalogText(t *testing.T) {
	for _, source := range operator.MachineTimelineSources() {
		for name, ids := range map[string]map[operator.MachineTimelineSource]string{
			"label": timelineSourceLabelIDs, "evidence": timelineSourceEvidenceIDs, "next step": timelineSourceNextStepIDs,
		} {
			if _, ok := ids[source]; !ok {
				t.Errorf("timeline source %s has no catalog %s", source, name)
			}
		}
	}
	for _, jobState := range []deploy.JobState{deploy.Succeeded, deploy.Failed, deploy.Rejected, deploy.LeaseExpired, deploy.ManualIntervention} {
		if _, ok := timelineJobOutcomeIDs[jobState]; !ok {
			t.Errorf("job outcome %s has no catalog text", jobState)
		}
	}
	s, _ := newServer(t)
	disclosure, err := s.operator.DataDisclosure(store.DefaultRetention(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if len(disclosure.Categories) != len(operator.DataCategoryKeys()) {
		t.Fatalf("the disclosure names %d categories, the operator knows %d", len(disclosure.Categories), len(operator.DataCategoryKeys()))
	}
	for _, category := range disclosure.Categories {
		ids, ok := dataCategoryIDs[category.Key]
		if !ok {
			t.Errorf("data category %s has no catalog text", category.Key)
			continue
		}
		if (category.FreeText != "") != (ids.freeText != "") {
			t.Errorf("data category %s: free text %q, catalog free text %q", category.Key, category.FreeText, ids.freeText)
		}
		if (category.Retention.RingRows > 0) != (ids.ring != "") {
			t.Errorf("data category %s: ring rows %d, catalog ring %q", category.Key, category.Retention.RingRows, ids.ring)
		}
		if _, ok := dataSourceIDs[category.Source]; !ok {
			t.Errorf("data source %s has no catalog text", category.Source)
		}
		if _, ok := dataRetirementIDs[category.Retention.Kind]; !ok {
			t.Errorf("retention kind %s has no catalog retirement text", category.Retention.Kind)
		}
		row := dataCategoryTextOf(category)
		for name, part := range map[string]struct {
			text     displayText
			operator string
		}{
			"title": {row.Title, category.Title}, "holds": {row.Holds, category.Holds},
			"source": {row.Source, category.SourceSentence}, "retention": {row.Retention, category.RetentionSentence},
			"retirement": {row.Retirement, category.RetirementSentence}, "free text": {row.FreeTextSentence, category.FreeTextSentence},
		} {
			if _, verbatim := part.text.(verbatimText); verbatim {
				t.Errorf("data category %s shows its %s as a bare code", category.Key, name)
			}
			// English says what the export and the operator API say.
			assertOperatorSentence(t, string(category.Key)+" "+name, part.text, part.operator)
		}
	}
}
