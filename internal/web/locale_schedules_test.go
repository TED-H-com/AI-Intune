package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

// scheduleRequestInLanguage is diskWebRequest with an Accept-Language header.
func scheduleRequestInLanguage(t *testing.T, s *Server, method, path string, form url.Values, p operatorauth.Principal, acceptLanguage string) *httptest.ResponseRecorder {
	t.Helper()
	return scheduleRequest(t, s, method, path, form, p, acceptLanguage, false)
}

func scheduleRequest(t *testing.T, s *Server, method, path string, form url.Values, p operatorauth.Principal, acceptLanguage string, optout bool) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	s.Routes(mux)
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Language", acceptLanguage)
	r = operatorauth.WithPrincipal(r, p)
	if optout {
		r = WithMFAEnforcementDisabled(r)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

// scheduleLanguagePage is one schedule or offline alert page and the catalog
// texts it must show in the request language.
type scheduleLanguagePage struct {
	name string
	get  func(acceptLanguage string) *httptest.ResponseRecorder
	ids  []displayText
}

// TestSchedulePagesRenderInTheRequestLanguage renders every schedule and
// offline alert page, refusals included, in English and Traditional Chinese.
// Each declares the request language, shows only that language apart from
// data such as names, cron lines and the Hub's own checks, and shows its
// catalog texts.
func TestSchedulePagesRenderInTheRequestLanguage(t *testing.T) {
	empty, _ := newServer(t)
	s, st := newServer(t)
	machine := onlineMachine(t, st, "Probe machine")
	jobs := true
	now := time.Now().UTC()
	if err := st.RecordCheckin(machine, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &jobs, ScriptV1: true}, now); err != nil {
		t.Fatal(err)
	}
	account, err := st.CreateFirstAdmin("schedule-admin", diskFixturePassword)
	if err != nil {
		t.Fatal(err)
	}
	operate, viewer := scheduleWebPrincipal(), diskWebPrincipal(false, false, "")
	names, _ := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	admin, tailnetAdmin := diskWebPrincipal(true, true, account.AccountID), diskWebPrincipal(true, false, "")
	for _, p := range []*operatorauth.Principal{&admin, &tailnetAdmin} {
		p.GrantedCapabilities.Operate, p.AuthorizedCapability = names.Operate, names.Operate
	}

	// The reason is data the operator typed; one word keeps it out of the
	// language checks on both pages.
	form := func(name string, enabled bool) url.Values {
		f := scheduleTestForm(machine)
		f.Set("name", name)
		f.Set("enabled", strconv.FormatBool(enabled))
		f.Set("reason", "health-check")
		return f
	}
	create := func(f url.Values) string {
		preview := diskWebRequest(t, s, "POST", schedulesBack+"/preview", f, operate, false)
		applied := diskWebRequest(t, s, "POST", schedulesBack+"/apply", diskWebHidden(t, preview.Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm"), operate, false)
		if applied.Code != http.StatusSeeOther {
			t.Fatal(applied.Code, applied.Body.String())
		}
		return applied.Header().Get("Location")
	}
	enabledPath := create(form("daily-probe", true))
	pausedPath := create(form("paused-probe", false))
	if _, err := st.DB().Exec(`UPDATE schedules SET paused_reason='script_changed' WHERE name='paused-probe'`); err != nil {
		t.Fatal(err)
	}
	wrongPassword := diskWebHidden(t, scheduleRequest(t, s, "POST", schedulesBack+"/preview", form("reauth-probe", true), admin, "en", true).Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm")
	wrongPassword.Set("password", "wrong-password")
	stale := diskWebHidden(t, diskWebRequest(t, s, "POST", schedulesBack+"/preview", form("stale-probe", true), operate, false).Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm")
	stale.Set("preview_digest", "stale")

	request := func(server *Server, method, path string, f url.Values, p operatorauth.Principal) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			return scheduleRequestInLanguage(t, server, method, path, f, p, acceptLanguage)
		}
	}
	withoutMFA := func(path string, f url.Values, p operatorauth.Principal) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			return scheduleRequest(t, s, "POST", path, f, p, acceptLanguage, true)
		}
	}
	refusedArgs := form("refused-probe", true)
	refusedArgs.Set("args", `{"unknown":true}`)
	writeScript := form("write-probe", true)
	writeScript.Set("script_id", "bat-sweep-report-v1")
	offline := func(path string, f url.Values) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			if f == nil {
				return adminGetInLanguage(t, s, path, acceptLanguage)
			}
			return postFormInLanguage(t, s, path, f, acceptLanguage)
		}
	}
	walkSchedulePages(t, []scheduleLanguagePage{
		{"empty schedules", request(empty, "GET", schedulesBack, nil, operate), []displayText{
			localized("schedules.heading"), localized("schedules.summary"), localized("schedules.new"), localized("schedules.empty"),
		}},
		{"schedules", request(s, "GET", schedulesBack, nil, operate), []displayText{
			localized("schedules.column.next"), localized("schedules.state.enabled"), localized("schedules.state.disabled"),
			localized("schedules.next.disabled"), localized("schedules.paused.catalog", "script_changed"), localized("schedules.last.never"),
			localized("schedules.mode.read"),
		}},
		{"schedule", request(s, "GET", enabledPath, nil, operate), []displayText{
			localized("schedules.detail.definition"), localized("schedules.detail.next"), localized("schedules.detail.preview_off"),
			localized("schedules.detail.preview_run"), localized("schedules.runs.note"), localized("schedules.runs.empty"),
			localized("schedules.mode.read"),
		}},
		{"paused schedule", request(s, "GET", pausedPath, nil, operate), []displayText{
			localized("schedules.state.disabled"), localized("schedules.next.disabled"), localized("schedules.paused.catalog", "script_changed"),
		}},
		{"new schedule", request(s, "GET", schedulesBack+"/new", nil, operate), []displayText{
			localized("schedules.new"), localized("schedules.form.summary"), localized("schedules.form.dst"), localized("schedules.form.enabled"),
			localized("schedules.mode.read"),
		}},
		{"administrator new schedule", request(s, "GET", schedulesBack+"/new", nil, admin), []displayText{
			localized("schedules.mode.write"), localized("schedules.write_admin"),
		}},
		{"edit schedule", request(s, "GET", enabledPath+"/edit", nil, operate), []displayText{
			localized("schedules.form.edit_heading"), localized("schedules.form.cron_hint"), localized("schedules.reason"),
		}},
		{"refused definition", request(s, "POST", schedulesBack+"/preview", refusedArgs, operate), []displayText{
			localized("schedules.refusal.check"), localized("schedules.form.name"),
		}},
		{"schedule review", request(s, "POST", schedulesBack+"/preview", form("weekly-probe", true), operate), []displayText{
			localized("schedules.preview.heading"), localized("schedules.preview.definition"), localized("schedules.preview.upcoming"),
			localized("schedules.preview.reason", "health-check"), localized("schedules.preview.apply"),
		}},
		{"disabled schedule review", request(s, "POST", schedulesBack+"/preview", form("idle-probe", false), operate), []displayText{
			localized("schedules.preview.heading"), localized("schedules.next.disabled"),
		}},
		{"administrator review", request(s, "POST", schedulesBack+"/preview", form("admin-probe", true), admin), []displayText{
			localized("reauth.session"),
		}},
		{"administrator review without MFA", withoutMFA(schedulesBack+"/preview", form("admin-probe", true), admin), []displayText{
			localized("reauth.legend"), localized("reauth.password"), localized("reauth.code_if_set"), localized("reauth.not_saved"),
		}},
		{"tailnet administrator review", request(s, "POST", schedulesBack+"/preview", form("admin-probe", true), tailnetAdmin), []displayText{
			localized("reauth.tailscale"),
		}},
		{"administrator check schedules", withoutMFA("/checks/schedules/preview", url.Values{"target": {machine}}, admin), []displayText{
			localized("schedules.setup.save"), localized("reauth.legend"),
		}},
		{"run now review", request(s, "POST", enabledPath+"/run-now", url.Values{}, operate), []displayText{
			localized("schedules.preview.run_heading"), localized("schedules.preview.run_summary", "daily-probe"), localized("schedules.preview.run"),
			localized("schedules.preview.run_revision", int64(1)),
		}},
		{"run now without a reviewed revision", request(s, "POST", enabledPath+"/run-now", url.Values{"confirm": {"yes"}, "idempotency_key": {"locale-unbound"}}, operate), []displayText{
			localized("schedules.refusal.failed"), localized("schedules.refusal.run_revision"),
		}},
		{"run now after the schedule changed", request(s, "POST", enabledPath+"/run-now", url.Values{"confirm": {"yes"}, "idempotency_key": {"locale-stale"}, "expected_revision": {"99"}}, operate), []displayText{
			localized("schedules.refusal.failed"), localized("schedules.refusal.run_changed"),
		}},
		{"disabled check schedules", request(s, "POST", "/checks/schedules/preview", url.Values{"target": {machine}}, operate), []displayText{
			localized("checks.setup.heading"), localized("schedules.setup.summary"), localized("schedules.setup.save"),
			localized("schedules.setup.saved"), localized("schedules.setup.back"),
		}},
		{"viewer refusal", request(s, "POST", schedulesBack+"/preview", form("viewer-probe", true), viewer), []displayText{
			localized("schedules.refusal.forbidden"), localized("schedules.refusal.access"), localized("schedules.back"),
		}},
		{"write script refusal", request(s, "POST", schedulesBack+"/preview", writeScript, operate), []displayText{
			localized("schedules.refusal.admin"), localized("schedules.refusal.write"),
		}},
		{"failed reauthentication", withoutMFA(schedulesBack+"/apply", wrongPassword, admin), []displayText{
			localized("schedules.refusal.failed"), localized("schedules.refusal.reauth"),
		}},
		{"incomplete confirmation", request(s, "POST", schedulesBack+"/apply", url.Values{"request": {"{}"}}, operate), []displayText{
			localized("schedules.refusal.invalid_form"), localized("schedules.refusal.again"),
		}},
		{"stale confirmation", request(s, "POST", schedulesBack+"/apply", stale, operate), []displayText{
			localized("schedules.refusal.failed"), localized("schedules.refusal.check"),
		}},
		{"unknown schedule", request(s, "GET", schedulesBack+"/no-such-schedule", nil, operate), []displayText{
			localized("schedules.refusal.failed"), localized("schedules.refusal.not_found"),
		}},
		{"offline alerts", offline(offlineAlertsBack, nil), []displayText{
			localized("schedules.offline.heading"), localized("schedules.offline.summary"), localized("time.minutes", 10),
			localized("schedules.offline.counting"), localized("schedules.offline.scope"), localized("schedules.offline.channels"),
			localized("schedules.offline.minutes"), localized("schedules.offline.preview"),
		}},
		{"offline alert review", offline(offlineAlertsBack+"/preview", url.Values{"minutes": {"8"}, "reason": {"notify sooner"}}), []displayText{
			localized("schedules.offline.confirm"), localized("schedules.offline.change", 10, 8), localized("schedules.offline.reason", "notify sooner"),
			localized("schedules.offline.type_confirm"), localized("schedules.offline.apply"),
		}},
		{"offline alert form refusal", offline(offlineAlertsBack+"/apply", url.Values{"minutes": {"not-a-number"}}), []displayText{
			localized("schedules.offline.failed"), localized("schedules.offline.refusal.form"), localized("schedules.offline.back"),
		}},
		{"offline alert range refusal", offline(offlineAlertsBack+"/preview", url.Values{"minutes": {"0"}, "reason": {"too soon"}}), []displayText{
			localized("schedules.offline.failed"), localized("schedules.offline.refusal.range"),
		}},
	})
}

func walkSchedulePages(t *testing.T, pages []scheduleLanguagePage) {
	t.Helper()
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		for _, page := range pages {
			response := page.get(test.acceptLanguage)
			body := response.Body.String()
			if !strings.Contains(body, "</html>") {
				t.Fatalf("%s %s = %d:\n%s", test.tag, page.name, response.Code, tail(body, 400))
			}
			for label, got := range map[string]string{
				"Content-Language": response.Result().Header.Get("Content-Language"),
				"<html lang>":      submatch(htmlLangRE, body),
				"<main lang>":      submatch(mainLangRE, body),
			} {
				if got != test.tag {
					t.Errorf("%s %s declares %s %q, want %q", test.tag, page.name, label, got, test.tag)
				}
			}
			assertOneLanguage(t, test.tag+" "+page.name, body, test.tag)
			text := html.UnescapeString(body)
			for _, id := range page.ids {
				if want := mustTextOf(t, id, navigationLocale(test.tag)); !strings.Contains(text, want) {
					t.Errorf("%s %s is missing %q", test.tag, page.name, want)
				}
			}
		}
	}
}

// TestScheduleRefusalShowsTheHubCheckInEitherLanguage: a refused schedule
// definition says what to do in the request language and shows the Hub's
// own check, line by line, as evidence.
func TestScheduleRefusalShowsTheHubCheckInEitherLanguage(t *testing.T) {
	s, st := newServer(t)
	first := onlineMachine(t, st, "First target")
	second := onlineMachine(t, st, "Second target")
	form := scheduleTestForm(first)
	form["targets"] = []string{first, second}
	evidence := regexp.MustCompile(`(?s)<pre class="copy">(.*?)</pre>`)
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		w := scheduleRequestInLanguage(t, s, "POST", schedulesBack+"/preview", form, scheduleWebPrincipal(), string(locale))
		body := html.UnescapeString(w.Body.String())
		if w.Code != http.StatusBadRequest || !strings.Contains(body, mustText(t, locale, "schedules.refusal.check")) {
			t.Fatalf("%s refusal = %d:\n%s", locale, w.Code, tail(body, 2000))
		}
		// The Hub lists targets in its own order, one line each.
		lines := strings.Split(submatch(evidence, body), "\n")
		sort.Strings(lines)
		if want := []string{"First target: script_v1 capability not advertised in latest check-in", "Second target: script_v1 capability not advertised in latest check-in"}; strings.Join(lines, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s refusal evidence = %q, want %q", locale, lines, want)
		}
	}
}

// TestOfflineAlertQueryErrorFollowsTheRequestLanguage: the plain-text answer
// to a query the page does not take is in the request language.
func TestOfflineAlertQueryErrorFollowsTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		rec := adminGetInLanguage(t, s, offlineAlertsBack+"?minutes=5", string(locale))
		if rec.Code != http.StatusBadRequest || rec.Header().Get("Content-Language") != string(locale) ||
			!queryPageMatches(rec, offlineAlertsBack, mustText(t, locale, "schedules.offline.query")) {
			t.Errorf("%s query error = %d %q %q", locale, rec.Code, rec.Header().Get("Content-Language"), rec.Body.String())
		}
	}
}
