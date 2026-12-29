package web

import (
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// fakeDailyReport answers with body for whatever window it is asked about,
// and remembers the window, so a test can see which period the page asked for.
func fakeDailyReport(body string, asked *time.Duration) DailyReportReader {
	return func(now time.Time, window time.Duration) (operator.DailyReportResult, error) {
		*asked = window
		now = now.UTC().Truncate(time.Second)
		return operator.DailyReportResult{
			SchemaVersion: operator.DailyReportSchemaVersion, EvaluatedAt: now,
			Since: now.Add(-window), WindowSeconds: int64(window / time.Second), Body: body,
		}, nil
	}
}

// The page shows the text the channels receive, as written, for the period it
// asked the Hub about; a later period is a link that asks for that period.
func TestTheDailyReportPageShowsTheTextTheChannelsReceive(t *testing.T) {
	s, _ := newServer(t)
	var asked time.Duration
	report := "Fleet: 3 of 3 reporting\n<script>alert(1)</script> & more\n→ http://100.64.0.1:8787/\n"
	s.SetDailyReport(fakeDailyReport(report, &asked), "08:00", true)

	for _, locale := range []string{"en", "zh-Hant"} {
		body := getInLanguage(t, s, "/reports/daily", locale)
		if asked != operator.DefaultDailyReportWindow {
			t.Fatalf("%s: the page asked for %s, want the API default %s", locale, asked, operator.DefaultDailyReportWindow)
		}
		if !strings.Contains(body, html.EscapeString(report)) {
			t.Errorf("%s: the report text is not on the page as written", locale)
		}
		if strings.Contains(body, "<script>alert(1)</script>") {
			t.Errorf("%s: the report text reached the page unescaped", locale)
		}
		for _, id := range []string{"daily_report.heading", "daily_report.summary", "daily_report.as_written", "daily_report.text.heading"} {
			if want := html.EscapeString(catalogText(t, locale, id)); !strings.Contains(body, want) {
				t.Errorf("%s: %s missing: %q", locale, id, want)
			}
		}
		if want := html.EscapeString(catalogText(t, locale, "daily_report.send_at", "08:00")); !strings.Contains(body, want) {
			t.Errorf("%s: the send time is missing: %q", locale, want)
		}
	}

	body := get(t, s, "/reports/daily?days=7")
	if asked != 7*24*time.Hour {
		t.Fatalf("?days=7 asked for %s", asked)
	}
	if !strings.Contains(body, `<option value="7" selected>`) {
		t.Error("the period form does not show seven days as chosen")
	}
	for _, days := range dailyReportDays {
		if !strings.Contains(body, `<option value="`+itoa(days)+`"`) {
			t.Errorf("the period form does not offer %d days", days)
		}
	}
}

// The send time states the schedule the Hub keeps: the configured time in Hub
// time, and a report that has not gone out today is sent about a minute after
// a later start (the report loop's first check).
func TestTheDailyReportPageStatesWhenTheReportGoesOut(t *testing.T) {
	s, _ := newServer(t)
	var asked time.Duration
	s.SetDailyReport(fakeDailyReport("5/5 reporting\nalive; 0 changes\n", &asked), "21:30", true)
	for locale, want := range map[string]string{
		"en":      "The Hub sends it every day at 21:30, Hub time, and it covers the time since the last report that went out. If the Hub starts after that time and today's report has not gone out, it sends the report about a minute after it starts.",
		"zh-Hant": "Hub 每天在 Hub 當地時間 21:30 送出，內容涵蓋上一份送出之後到那一刻。如果 Hub 在這個時間之後才啟動、而今天的報告還沒送出，它會在啟動後約一分鐘送出。",
	} {
		if body := html.UnescapeString(getInLanguage(t, s, "/reports/daily", locale)); !strings.Contains(body, want) {
			t.Errorf("%s: the page does not say %q", locale, want)
		}
	}
}

// The periods on offer are the API's default and limit with two between; the
// page refuses any other query rather than show a period nobody asked for.
func TestTheDailyReportPageRefusesAPeriodItDoesNotOffer(t *testing.T) {
	if first, last := dailyReportDays[0], dailyReportDays[len(dailyReportDays)-1]; time.Duration(first)*24*time.Hour != operator.DefaultDailyReportWindow ||
		time.Duration(last)*24*time.Hour != operator.MaxDailyReportWindow {
		t.Fatalf("offered periods %v do not run from the API default to its limit", dailyReportDays)
	}
	s, _ := newServer(t)
	var asked time.Duration
	s.SetDailyReport(fakeDailyReport("alive; 0 changes\n", &asked), "08:00", true)
	for _, query := range []string{"?", "?days=2", "?days=31", "?days=07", "?days=", "?days=1&days=7", "?since_seconds=60", "?days=1;x"} {
		asked = 0
		rec := webRequest(t, s, "/reports/daily"+query)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", query, rec.Code)
		}
		if asked != 0 {
			t.Errorf("%s: the page built a report for a refused query", query)
		}
	}
}

// A failure to build the report is an error page, not an empty preview that
// reads as "nothing happened"; the cause stays in the Hub log.
func TestTheDailyReportPageSaysSoWhenTheReportCannotBeBuilt(t *testing.T) {
	s, _ := newServer(t)
	s.SetDailyReport(func(time.Time, time.Duration) (operator.DailyReportResult, error) {
		return operator.DailyReportResult{}, errors.New("store is closed: secret detail")
	}, "08:00", true)
	rec := webRequest(t, s, "/reports/daily")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret detail") {
		t.Error("the error page shows the internal cause")
	}
}

// A console built without the Hub's report builder says it cannot preview,
// instead of showing an empty report.
func TestTheDailyReportPageWithoutABuilderSaysItCannotPreview(t *testing.T) {
	s, _ := newServer(t)
	body := get(t, s, "/reports/daily")
	if want := html.EscapeString(catalogText(t, "en", "daily_report.unavailable")); !strings.Contains(body, want) {
		t.Errorf("missing %q", want)
	}
	if strings.Contains(body, `<pre class="copy wrap">`) {
		t.Error("an unavailable preview still shows a report text block")
	}
}

// The reports landing page leads to the preview in both languages.
func TestTheReportsPageLeadsToTheDailyReport(t *testing.T) {
	s, _ := newServer(t)
	for _, locale := range []string{"en", "zh-Hant"} {
		body := getInLanguage(t, s, "/reports", locale)
		want := `<a href="/reports/daily">` + html.EscapeString(catalogText(t, locale, "reports.daily.link")) + `</a>`
		if !strings.Contains(body, want) {
			t.Errorf("%s: the reports page has no link %q", locale, want)
		}
	}
}

// catalogText is what a page in locale ("en" or "zh-Hant") shows for a
// catalog id.
func catalogText(t *testing.T, locale, id string, args ...any) string {
	t.Helper()
	target := navigationLocaleEnglish
	if locale == "zh-Hant" {
		target = navigationLocaleTraditionalChinese
	}
	return mustTextOf(t, localized(id, args...), target)
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestDailyReportWithoutNotifier(t *testing.T) {
	for lang, want := range map[string]string{
		"en":      "This Hub has no notification destination, so the daily report is not sent. Set <code>CLAWCTL_NOTIFY_ENV</code> or <code>CLAWCTL_NOTIFY_CMD</code> and restart the Hub.",
		"zh-Hant": "這個 Hub 沒有通知目的地，所以每日報告不會送出。請設定 <code>CLAWCTL_NOTIFY_ENV</code> 或 <code>CLAWCTL_NOTIFY_CMD</code>，再重新啟動 Hub。",
	} {
		s, _ := newServer(t)
		var asked time.Duration
		s.SetDailyReport(fakeDailyReport("Sample fleet", &asked), "08:00", false)
		body := getInLanguage(t, s, dailyReportPath, lang)
		if !strings.Contains(body, want) || !strings.Contains(body, "Sample fleet") {
			t.Errorf("%s missing destination instructions or report preview", lang)
		}
		for _, claim := range []string{catalogText(t, lang, "daily_report.send_at", "08:00"), catalogText(t, lang, "daily_report.summary"), catalogText(t, lang, "daily_report.as_written")} {
			if strings.Contains(body, html.EscapeString(claim)) {
				t.Errorf("%s promises delivery without a notifier: %s", lang, claim)
			}
		}
	}
}

func TestReportCatalogueDelivery(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		for lang, off := range map[string]string{"en": "Daily report delivery is off. Preview the report text.", "zh-Hant": "每日報告傳送已關閉，可預覽報告文字。"} {
			s, _ := newServer(t)
			var asked time.Duration
			s.SetDailyReport(fakeDailyReport("Sample fleet", &asked), "08:00", enabled)
			body := getInLanguage(t, s, "/reports", lang)
			if !strings.Contains(body, `href="/reports/daily"`) || strings.Contains(body, catalogText(t, lang, "reports.daily.note")) != enabled || strings.Contains(body, off) == enabled {
				t.Errorf("%s catalogue does not match delivery=%t", lang, enabled)
			}
			daily := getInLanguage(t, s, dailyReportPath, lang)
			for _, key := range []string{"CLAWCTL_NOTIFY_ENV", "CLAWCTL_NOTIFY_CMD"} {
				if strings.Contains(daily, "<code>"+key+"</code>") == enabled {
					t.Errorf("%s delivery=%t, wrong instruction for %s", lang, enabled, key)
				}
			}
		}
	}
}
