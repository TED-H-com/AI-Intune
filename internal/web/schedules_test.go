package web

import (
	"html"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

func scheduleWebPrincipal() operatorauth.Principal {
	p := diskWebPrincipal(false, false, "")
	names, _ := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	p.GrantedCapabilities.Operate = names.Operate
	p.AuthorizedCapability = names.Operate
	return p
}
func scheduleTestForm(machine string) url.Values {
	return url.Values{"name": {"daily-probe"}, "script_id": {"fleet-probe-v1"}, "args": {"{}"}, "targets": {machine}, "cron": {"0 12 * * *"}, "tz": {"America/New_York"}, "enabled": {"true"}, "expected_revision": {"0"}, "reason": {"daily fleet health"}, "operation": {"upsert"}}
}
func TestScheduleWebPreviewApplyAndRunNow(t *testing.T) {
	s, st := newServer(t)
	machine := onlineMachine(t, st, "Probe machine")
	enabled := true
	now := time.Now().UTC()
	if err := st.RecordCheckin(machine, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, ScriptV1: true}, now); err != nil {
		t.Fatal(err)
	}
	p := scheduleWebPrincipal()
	w := diskWebRequest(t, s, "POST", schedulesBack+"/preview", scheduleTestForm(machine), p, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "</html>") || !strings.Contains(w.Body.String(), "Upcoming runs") {
		t.Fatal(w.Code, w.Body.String())
	}
	apply := diskWebHidden(t, w.Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm")
	bad := url.Values{}
	for k, v := range apply {
		bad[k] = v
	}
	bad.Set("preview_digest", "stale")
	w = diskWebRequest(t, s, "POST", schedulesBack+"/apply", bad, p, false)
	if w.Code < 400 {
		t.Fatal("stale digest accepted")
	}
	w = diskWebRequest(t, s, "POST", schedulesBack+"/apply", apply, p, false)
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	location := w.Header().Get("Location")
	items, err := st.ScheduleList()
	if err != nil || len(items) != 1 || items[0].TZ != "America/New_York" {
		t.Fatal(items, err)
	}
	w = diskWebRequest(t, s, "POST", schedulesBack+"/apply", apply, p, false)
	if w.Code != 303 || w.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = diskWebRequest(t, s, "POST", location+"/run-now", url.Values{}, p, false)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	run := diskWebHidden(t, w.Body.String(), "idempotency_key", "expected_revision", "confirm")
	if run.Get("expected_revision") != "1" || !strings.Contains(w.Body.String(), "Reviewed revision: 1.") {
		t.Fatalf("run-now review does not carry the reviewed revision: %v", run)
	}
	unbound := url.Values{"idempotency_key": {"run-unbound"}, "confirm": {"yes"}}
	w = diskWebRequest(t, s, "POST", location+"/run-now", unbound, p, false)
	if w.Code != 428 || !strings.Contains(w.Body.String(), "did not say which schedule revision was reviewed") {
		t.Fatal(w.Code, w.Body.String())
	}
	for i := 0; i < 2; i++ {
		w = diskWebRequest(t, s, "POST", location+"/run-now", run, p, false)
		if w.Code != 303 {
			t.Fatal(w.Code, w.Body.String())
		}
		if i == 1 && w.Header().Get("Idempotency-Replayed") != "true" {
			t.Fatal("no replay header")
		}
	}
	ids, err := st.ScheduleJobIDs(items[0].ID)
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	for _, path := range []string{schedulesBack, location, location + "/edit"} {
		w = diskWebRequest(t, s, "GET", path, nil, p, false)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "</html>") {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	toggle := url.Values{"operation": {"set-enabled"}, "id": {items[0].ID}, "expected_revision": {"1"}, "enabled": {"false"}, "reason": {"maintenance"}}
	w = diskWebRequest(t, s, "POST", schedulesBack+"/preview", toggle, p, false)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	apply = diskWebHidden(t, w.Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm")
	w = diskWebRequest(t, s, "POST", schedulesBack+"/apply", apply, p, false)
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	got, err := st.ScheduleGet(items[0].ID)
	if err != nil || got.Enabled || got.TZ != "America/New_York" {
		t.Fatal(got, err)
	}
	// The old run-now review is now revision-stale (with a fresh key).
	run.Set("idempotency_key", "run-after-edit")
	w = diskWebRequest(t, s, "POST", location+"/run-now", run, p, false)
	if w.Code != 412 || !strings.Contains(w.Body.String(), "This schedule changed after you opened the review.") {
		t.Fatal(w.Code, w.Body.String())
	}
	if ids, err = st.ScheduleJobIDs(items[0].ID); err != nil || len(ids) != 1 {
		t.Fatal("stale run-now enqueued jobs", ids, err)
	}
	// The old configuration preview is now revision-stale (with a fresh key).
	apply.Set("idempotency_key", "revision-stale")
	w = diskWebRequest(t, s, "POST", schedulesBack+"/apply", apply, p, false)
	if w.Code < 400 {
		t.Fatal("stale revision accepted")
	}
}
func TestScheduleWebPermissionsAndValidation(t *testing.T) {
	s, st := newServer(t)
	machine := onlineMachine(t, st, "Probe machine")
	p := scheduleWebPrincipal()
	form := scheduleTestForm(machine)
	for _, principal := range []operatorauth.Principal{{}, diskWebPrincipal(false, false, "")} {
		w := diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, principal, false)
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", schedulesBack, nil))
	if w.Code != 403 {
		t.Fatal("unauthenticated list", w.Code)
	}
	form.Set("script_id", "bat-sweep-report-v1")
	w = diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, p, false)
	if w.Code != 403 {
		t.Fatal("write allowed", w.Code)
	}
	form = scheduleTestForm(machine)
	form.Set("args", `{"unknown":true}`)
	w = diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, p, false)
	if w.Code < 400 || !strings.Contains(w.Body.String(), "role=\"alert\"") {
		t.Fatal("no inline schema error", w.Code, w.Body.String())
	}
	form = scheduleTestForm(machine)
	form.Add("name", "duplicate")
	w = diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, p, false)
	if w.Code != 400 {
		t.Fatal("duplicate accepted")
	}
}

func TestScheduleWebAdminFreshReauthentication(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "Admin probe")
	account, err := st.CreateFirstAdmin("schedule-admin", diskFixturePassword)
	if err != nil {
		t.Fatal(err)
	}
	p := diskWebPrincipal(true, true, account.AccountID)
	// Boundary authorizes a read schedule as Operate even for a local admin.
	names, _ := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	p.GrantedCapabilities.Operate = names.Operate
	p.AuthorizedCapability = names.Operate
	form := scheduleTestForm(id)
	form.Del("enabled")
	w := diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, p, true)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	apply := diskWebHidden(t, w.Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm")
	apply.Set("password", "wrong-password")
	w = diskWebRequest(t, s, "POST", schedulesBack+"/apply", apply, p, true)
	if w.Code != 403 || strings.Contains(w.Body.String(), "wrong-password") {
		t.Fatal("reauth failed open", w.Code)
	}
	apply.Set("password", diskFixturePassword)
	w = diskWebRequest(t, s, "POST", schedulesBack+"/apply", apply, p, false)
	if w.Code != 403 {
		t.Fatal("MFA bypassed", w.Code)
	}
	w = diskWebRequest(t, s, "POST", schedulesBack+"/apply", apply, p, true)
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSchedulePreviewTargetReasonsKeepLines(t *testing.T) {
	s, st := newServer(t)
	first := onlineMachine(t, st, "First target")
	second := onlineMachine(t, st, "Second target")
	disabled := false
	now := time.Now().UTC()
	for _, id := range []string{first, second} {
		if err := st.RecordCheckin(id, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &disabled, ScriptV1: true}, now); err != nil {
			t.Fatal(err)
		}
	}
	form := scheduleTestForm(first)
	form["targets"] = []string{first, second}
	w := diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, scheduleWebPrincipal(), false)
	body := w.Body.String()
	if w.Code != 400 || !keepsLineBreaks(body) {
		t.Fatal(w.Code, body)
	}
	for _, name := range []string{"First target", "Second target"} {
		if !strings.Contains(body, name+": jobs disabled in latest check-in") {
			t.Fatal(body)
		}
	}
}

func TestScriptPreviewErrorKeepsLinesAndEscapesNames(t *testing.T) {
	s, _ := newServer(t)
	w := httptest.NewRecorder()
	r := operatorauth.WithPrincipal(httptest.NewRequest("GET", "/", nil), scheduleWebPrincipal())
	s.diskOpsError(w, r, &store.OperatorRequestError{Code: "SCRIPT_INVALID", Detail: "<first>: retired\nsecond: no check-in yet"}, "/machines")
	body := w.Body.String()
	if w.Code != 400 || !keepsLineBreaks(body) || !strings.Contains(body, "&lt;first&gt;: retired\nsecond: no check-in yet") {
		t.Fatal(w.Code, body)
	}
}

func TestScheduleWebSwitchFleetProbeV2(t *testing.T) {
	s, st := newServer(t)
	machine := onlineMachine(t, st, "Probe machine")
	enabled := true
	now := time.Now().UTC()
	if err := st.RecordCheckin(machine, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, ScriptV1: true}, now); err != nil {
		t.Fatal(err)
	}
	p := scheduleWebPrincipal()
	form := scheduleTestForm(machine)
	for _, id := range []string{"fleet-probe-v1", "fleet-probe-v2"} {
		form.Set("script_id", id)
		if id == "fleet-probe-v2" {
			form.Set("args", "")
		}
		w := diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, p, false)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		apply := diskWebHidden(t, w.Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm")
		w = diskWebRequest(t, s, "POST", schedulesBack+"/apply", apply, p, false)
		if w.Code != 303 {
			t.Fatal(w.Code, w.Body.String())
		}
		items, err := st.ScheduleList()
		if err != nil || len(items) != 1 || items[0].ScriptID != id || string(items[0].Args) != "{}" {
			t.Fatal(items, err)
		}
		form.Set("id", items[0].ID)
		form.Set("expected_revision", "1")
		w = diskWebRequest(t, s, "GET", w.Header().Get("Location")+"/edit", nil, p, false)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `value="fleet-probe-v2"`) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestSchedulePreviewPageListsTheStoresUpcomingRuns(t *testing.T) {
	s, st := newServer(t)
	machine := onlineMachine(t, st, "Probe machine")
	enabled := true
	now := time.Now().UTC()
	if err := st.RecordCheckin(machine, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, ScriptV1: true}, now); err != nil {
		t.Fatal(err)
	}
	p := scheduleWebPrincipal()
	w := diskWebRequest(t, s, "POST", schedulesBack+"/preview", scheduleTestForm(machine), p, false)
	body := w.Body.String()
	disabled := mustText(t, navigationLocaleEnglish, "schedules.next.disabled")
	if w.Code != 200 || strings.Count(body, "EST · ")+strings.Count(body, "EDT · ") != store.ScheduleUpcomingRuns || strings.Contains(body, disabled) {
		t.Fatal(w.Code, body)
	}
	form := scheduleTestForm(machine)
	form.Set("enabled", "false")
	w = diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, p, false)
	body = w.Body.String()
	if w.Code != 200 || !strings.Contains(body, disabled) || strings.Contains(body, "EST · ") || strings.Contains(body, "EDT · ") {
		t.Fatal(w.Code, body)
	}
}

// TestDisabledScheduleShowsNoNextRun: a disabled schedule does not run, so its
// preview, the schedule list and its own page show no next run time.
func TestDisabledScheduleShowsNoNextRun(t *testing.T) {
	s, st := newServer(t)
	machine := onlineMachine(t, st, "Probe machine")
	enabled := true
	now := time.Now().UTC()
	if err := st.RecordCheckin(machine, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, ScriptV1: true}, now); err != nil {
		t.Fatal(err)
	}
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	// The form's schedule runs at noon in New York, so the next run an
	// enabled copy would show is today's or tomorrow's noon there.
	var slots []string
	for day := 0; day < 2; day++ {
		y, m, d := now.In(newYork).AddDate(0, 0, day).Date()
		noon := time.Date(y, m, d, 12, 0, 0, 0, newYork)
		slots = append(slots, noon.UTC().Format(time.RFC3339), noon.Format(time.RFC3339), noon.Format("2006-01-02 15:04"))
	}
	p := scheduleWebPrincipal()
	form := scheduleTestForm(machine)
	form.Set("enabled", "false")
	preview := scheduleRequestInLanguage(t, s, "POST", schedulesBack+"/preview", form, p, "en")
	if preview.Code != http.StatusOK {
		t.Fatal(preview.Code, preview.Body.String())
	}
	applied := diskWebRequest(t, s, "POST", schedulesBack+"/apply", diskWebHidden(t, preview.Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm"), p, false)
	if applied.Code != http.StatusSeeOther {
		t.Fatal(applied.Code, applied.Body.String())
	}
	pages := map[string]string{
		"preview": preview.Body.String(),
		"list":    scheduleRequestInLanguage(t, s, "GET", schedulesBack, nil, p, "en").Body.String(),
		"detail":  scheduleRequestInLanguage(t, s, "GET", applied.Header().Get("Location"), nil, p, "en").Body.String(),
	}
	for name, body := range pages {
		for _, slot := range slots {
			if strings.Contains(body, slot) {
				t.Errorf("the %s of a disabled schedule shows the next run %s", name, slot)
			}
		}
	}
	disabled := mustText(t, navigationLocaleEnglish, "schedules.next.disabled")
	for name, body := range pages {
		if !strings.Contains(html.UnescapeString(body), disabled) {
			t.Errorf("the %s of a disabled schedule does not say %q", name, disabled)
		}
	}
}

// TestScheduleFormOffersWriteScriptsOnlyToAdmins: an Operate user is not
// shown write scripts as dead options; an Admin can pick them.
func TestScheduleFormOffersWriteScriptsOnlyToAdmins(t *testing.T) {
	s, _ := newServer(t)
	admin := diskWebPrincipal(true, false, "")
	names, _ := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	admin.GrantedCapabilities.Operate = names.Operate
	for _, test := range []struct {
		name  string
		p     operatorauth.Principal
		write bool
	}{{"operator", scheduleWebPrincipal(), false}, {"administrator", admin, true}} {
		body := diskWebRequest(t, s, "GET", schedulesBack+"/new", nil, test.p, false).Body.String()
		if got := strings.Contains(body, `value="bat-sweep-report-v1"`); got != test.write || strings.Contains(body, "disabled>") {
			t.Errorf("%s form offers write scripts = %v (want %v) or shows a disabled option", test.name, got, test.write)
		}
	}
}

// keepsLineBreaks reports whether the page shows its status detail with the
// stylesheet rule that keeps the detail's line breaks.
func keepsLineBreaks(body string) bool {
	return strings.Contains(body, "status-detail\">") && strings.Contains(body, ".status-detail{white-space:pre-line}")
}

func TestDiskOpsErrorGivesOneSentenceForAMissingOrReusedKey(t *testing.T) {
	s, _ := newServer(t)
	for _, tc := range []struct {
		code, detail, lang, want string
		status                   int
	}{
		{store.OperatorCodeIdempotencyConflict, "This key was used for another request. Send this request with a new Idempotency-Key.", "en", "This confirmation was already used for a different request.", 409},
		{store.OperatorCodeIdempotencyConflict, "This key was used for another request. Send this request with a new Idempotency-Key.", "zh-Hant", "這個確認已用於另一個要求", 409},
		{store.OperatorCodeIdempotencyKeyRequired, "Idempotency-Key is required and must be at most 200 bytes.", "en", "This confirmation is incomplete.", 400},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/tenant/disk-policies/apply", nil)
		r.Header.Set("Accept-Language", tc.lang)
		r = operatorauth.WithPrincipal(r, scheduleWebPrincipal())
		s.diskOpsError(w, r, &store.OperatorRequestError{Code: tc.code, Detail: tc.detail}, "/tenant/disk-policies")
		body := w.Body.String()
		if w.Code != tc.status || !strings.Contains(body, tc.want) || strings.Contains(body, tc.detail) {
			t.Fatalf("%s %s: %d %s", tc.code, tc.lang, w.Code, body)
		}
	}
}
