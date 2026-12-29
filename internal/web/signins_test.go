package web

import (
	"context"
	"github.com/TED-H-com/AI-Intune/internal/channels"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSigninsWebAdminMFAAndCSRF(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	if e := st.UpsertMachine(store.Machine{MachineID: "fixture", DisplayName: "Example host", OS: "linux", CreatedAt: now}); e != nil {
		t.Fatal(e)
	}
	if e := st.RecordSigninHealth("fixture", []model.AuthHealth{{CLI: "agy", Slot: 1, Account: "person@example.com", Status: "logged_out"}}, now); e != nil {
		t.Fatal(e)
	}
	mux := http.NewServeMux()
	s.signinRoutes(mux)
	request := func(method, path string, form url.Values, p operatorauth.Principal, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r = operatorauth.WithPrincipal(r, p)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cache enabled")
		}
		return w
	}
	viewer := diskWebPrincipal(false, false, "")
	admin := diskWebPrincipal(true, true, "fixture")
	admin.MFAVerifiedAt = time.Now()
	form := url.Values{"target": {"fixture:agy:1"}}
	if w := request("GET", "/signins", nil, viewer, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Example host") || strings.Contains(w.Body.String(), `action="/signins/start"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("POST", "/signins/start", form, viewer, "http://example.com"); w.Code != 403 {
		t.Fatal("viewer start", w.Code)
	}
	stale := admin
	stale.MFAVerifiedAt = time.Now().Add(-time.Hour)
	if w := request("POST", "/signins/start", form, stale, "http://example.com"); w.Code != 403 {
		t.Fatal("stale MFA", w.Code)
	}
	if w := request("POST", "/signins/start", form, admin, ""); w.Code != 403 {
		t.Fatal("missing CSRF evidence", w.Code)
	}
	if w := request("POST", "/signins/start", form, admin, "https://evil.example"); w.Code != 403 {
		t.Fatal("cross-origin", w.Code)
	}
	if w := request("POST", "/signins/start", form, admin, "http://example.com"); w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	sessions, e := st.SigninSessions()
	if e != nil || len(sessions) != 1 {
		t.Fatal(e, sessions)
	}
	id := sessions[0].ID
	st.SigninCommands("fixture")
	if e = st.UpdateSignin("fixture", model.SigninUpdate{ID: id, State: "waiting_for_code", URL: "https://accounts.google.com/o/oauth2/auth?fixture=1"}); e != nil {
		t.Fatal(e)
	}
	if w := request("GET", "/signins", nil, admin, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "rel=\"noopener noreferrer\"") || !strings.Contains(w.Body.String(), "Paste the code") || w.Header().Get("Refresh") != "" || !strings.Contains(w.Body.String(), "<script>"+SigninRefreshScript+"</script>") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request("GET", "/v1/operator/signins", nil, viewer, ""); w.Code != 200 || strings.Contains(w.Body.String(), "https://") || strings.Contains(w.Body.String(), id) {
		t.Fatal("API leaked session data", w.Body.String())
	}
	for _, op := range []string{"code", "cancel"} {
		f := url.Values{"signin_code": {"synthetic-paste-code"}}
		if op == "cancel" {
			f = nil
		}
		path := "/signins/" + id + "/" + op
		for _, p := range []operatorauth.Principal{viewer, stale} {
			if w := request("POST", path, f, p, "http://example.com"); w.Code != 403 {
				t.Fatal(op, w.Code)
			}
		}
		if w := request("POST", path, f, admin, "http://example.com"); w.Code != 303 {
			t.Fatal(op, w.Code, w.Body.String())
		}
	}
}

type fakeSigninProvider struct{ sent []channels.Message }

func (p *fakeSigninProvider) Name() string { return "example" }
func (p *fakeSigninProvider) Kind() string { return "webhook" }
func (p *fakeSigninProvider) Health(context.Context) (channels.HealthStatus, error) {
	return channels.Ready, nil
}
func (p *fakeSigninProvider) Send(_ context.Context, m channels.Message) error {
	p.sent = append(p.sent, m)
	return nil
}
func TestSigninNotificationUsesProviderAndSafeText(t *testing.T) {
	s, _ := newServer(t)
	s.hubBase = "https://hub.example.com"
	p := &fakeSigninProvider{}
	s.sendSigninNotification(context.Background(), p, store.SigninNotification{DisplayName: "Example host", CLI: "codex", Account: "person@example.com"})
	if len(p.sent) != 1 || !strings.Contains(p.sent[0].Text, "https://hub.example.com/signins") || !strings.Contains(p.sent[0].Text, "Example host") {
		t.Fatal(p.sent)
	}
}

func TestSigninsBulkOnlyTargetsAccountsNeedingSignIn(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	for id, status := range map[string]string{"missing": "logged_out", "soon": "expiring", "unknown": "unknown", "healthy": "ok"} {
		if err := st.UpsertMachine(store.Machine{MachineID: id, DisplayName: "Example " + id, OS: "linux", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordSigninHealth(id, []model.AuthHealth{{CLI: "codex", Slot: 1, Account: "person@example.com", Status: status}}, now); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest("GET", "/signins", nil)
	r = operatorauth.WithPrincipal(r, diskWebPrincipal(true, true, "fixture"))
	w := httptest.NewRecorder()
	s.signinsPage(w, r)
	body := w.Body.String()
	start := strings.Index(body, `<form method="post" action="/signins/start">`)
	if start < 0 {
		t.Fatal("bulk form missing")
	}
	end := strings.Index(body[start:], "</form>")
	if end < 0 {
		t.Fatal("bulk form incomplete")
	}
	bulk := body[start : start+end]
	if !strings.Contains(bulk, "Sign in all") || !strings.Contains(bulk, "missing:codex:1") || !strings.Contains(bulk, "soon:codex:1") || strings.Contains(bulk, "unknown:codex:1") || strings.Contains(bulk, "healthy:codex:1") {
		t.Fatal("bulk form targets the wrong accounts", bulk)
	}
}

// A machine whose codex the probe found but could not read the version of
// shows why it cannot sign in from the Hub, has no Sign in button, is left
// out of Sign in all, and a hand-made start for it is refused.
func TestSigninsLeaveOutACLIWhoseVersionWasNotRead(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	for _, id := range []string{"good-one", "good-two", "unread"} {
		if err := st.UpsertMachine(store.Machine{MachineID: id, DisplayName: "Example " + id, OS: "linux", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordSigninHealth(id, []model.AuthHealth{{CLI: "codex", Slot: 1, Account: "person@example.com", Status: "logged_out"}}, now); err != nil {
			t.Fatal(err)
		}
		tool := model.CLITool{Name: "codex", Present: true, OnPath: true, Path: "/usr/local/bin/codex", PresentEvidence: "path",
			Support: model.SupportOK, VersionRaw: "codex-cli 0.178.0", VersionReported: "0.178.0"}
		if id == "unread" {
			tool.Support, tool.VersionRaw, tool.VersionReported = model.SupportUnsupported, "codex (build 7f3c)", ""
		}
		if err := st.RecordObservation(id, model.ObservationBatch{MeasuredAt: now, CLITools: []model.CLITool{tool}}, now); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	s.signinRoutes(mux)
	admin := diskWebPrincipal(true, true, "fixture")
	admin.MFAVerifiedAt = time.Now()
	request := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://example.com")
		r = operatorauth.WithPrincipal(r, admin)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}

	body := request("GET", "/signins", nil).Body.String()
	start := strings.Index(body, `<form method="post" action="/signins/start">`)
	end := strings.Index(body[start:], "</form>")
	if start < 0 || end < 0 {
		t.Fatal("bulk form missing", body)
	}
	bulk := body[start : start+end]
	if !strings.Contains(bulk, "Sign in all") || !strings.Contains(bulk, "good-one:codex:1") || !strings.Contains(bulk, "good-two:codex:1") || strings.Contains(bulk, "unread:codex:1") {
		t.Fatal("Sign in all targets the wrong machines", bulk)
	}
	if strings.Count(body, `value="unread:codex:1"`) != 0 {
		t.Fatal("a Sign in button is offered for the machine whose version was not read")
	}
	if !showsEnglish(t, body, "signins.version_unread") || !showsEnglish(t, body, "signins.version_unread_note") {
		t.Fatal("the row does not say why the machine cannot sign in from the Hub")
	}

	w := request("POST", "/signins/start", url.Values{"target": {"unread:codex:1"}})
	if w.Code != http.StatusConflict || !showsEnglish(t, w.Body.String(), "signins.refusal.version_unread") {
		t.Fatal(w.Code, w.Body.String())
	}
	if sessions, err := st.SigninSessions(); err != nil || len(sessions) != 0 {
		t.Fatal("refused start left a session", sessions, err)
	}
	if w := request("POST", "/signins/start", url.Values{"target": {"good-one:codex:1"}}); w.Code != http.StatusSeeOther {
		t.Fatal(w.Code, w.Body.String())
	}

	api := request("GET", "/v1/operator/signins", nil).Body.String()
	if !strings.Contains(api, `"machine_id":"unread"`) || strings.Count(api, `"version_unread":true`) != 1 {
		t.Fatal("API does not mark the one machine whose version was not read", api)
	}
}

// A fresh trial machine reports every AI CLI signed out, including the ones
// that are not on it. The page asks only for the CLI that is there: the others
// move to Not installed with no Sign in button, and the Apps badge counts
// only the one that needs a sign-in.
func TestSigninsListCLIsTheProbeDidNotFindApart(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	if err := st.UpsertMachine(store.Machine{MachineID: "trial", DisplayName: "Example trial", OS: "linux", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordSigninHealth("trial", []model.AuthHealth{
		{CLI: "claude", Slot: 1, Status: "logged_out"},
		{CLI: "codex", Slot: 1, Status: "logged_out"},
		{CLI: "grok", Slot: 1, Status: "logged_out"},
	}, now); err != nil {
		t.Fatal(err)
	}
	tools := []model.CLITool{
		{Name: "claude", Present: true, OnPath: true, Path: "/usr/local/bin/claude", PresentEvidence: "path",
			Support: model.SupportOK, VersionRaw: "2.1.348 (Claude Code)", VersionReported: "2.1.348"},
		{Name: "codex"}, {Name: "grok"},
	}
	if err := st.RecordObservation("trial", model.ObservationBatch{MeasuredAt: now, CLITools: tools}, now); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.signinRoutes(mux)
	r := httptest.NewRequest("GET", "/signins", nil)
	r = operatorauth.WithPrincipal(r, diskWebPrincipal(true, true, "fixture"))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	body := w.Body.String()
	if !strings.Contains(body, `value="trial:claude:1"`) {
		t.Fatal("no Sign in button for the CLI that is on the machine")
	}
	for _, target := range []string{"trial:codex:1", "trial:grok:1"} {
		if strings.Contains(body, target) {
			t.Fatalf("%s is offered a sign-in although the probe did not find it", target)
		}
	}
	if !showsEnglish(t, body, "signins.not_installed", 2) || !showsEnglish(t, body, "signins.not_installed.summary") {
		t.Fatal("the page does not list the CLIs that are not installed")
	}
	if !showsEnglish(t, body, "nav.signins_needed", 1) || showsEnglish(t, body, "nav.signins_needed", 3) {
		t.Fatal("the Apps badge does not count only the CLI that needs a sign-in")
	}

	r = httptest.NewRequest("GET", "/v1/operator/signins", nil)
	r = operatorauth.WithPrincipal(r, diskWebPrincipal(true, true, "fixture"))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if api := w.Body.String(); strings.Count(api, `"not_installed":true`) != 2 {
		t.Fatal("API does not mark the two CLIs that are not installed", api)
	}
}

// gh has no CLI read in the probe, so the Agent says when it is not on the
// machine. The page then files gh under Not installed with no Sign in button.
func TestSigninsFileGHTheAgentDidNotFindUnderNotInstalled(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	if err := st.UpsertMachine(store.Machine{MachineID: "trial", DisplayName: "Example trial", OS: "linux", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordSigninHealth("trial", []model.AuthHealth{
		{CLI: "gh", Slot: 1, Status: "unknown", Reason: "GitHub CLI (gh) is not installed", NotInstalled: true},
	}, now); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.signinRoutes(mux)
	r := httptest.NewRequest("GET", "/signins", nil)
	r = operatorauth.WithPrincipal(r, diskWebPrincipal(true, true, "fixture"))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	body := w.Body.String()
	if strings.Contains(body, `value="trial:gh:1"`) {
		t.Fatal("gh is offered a sign-in although it is not on the machine")
	}
	if !showsEnglish(t, body, "signins.not_installed", 1) || !strings.Contains(body, "<td>gh · ") {
		t.Fatal("the page does not list gh under Not installed")
	}
}

func TestSigninsExpiredWithoutCLI(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	now := st.Now()
	expired := now.Add(-48 * time.Hour)
	if err := st.RecordObservation(id, model.ObservationBatch{MeasuredAt: now, CLITools: []model.CLITool{{Name: "agy"}},
		Credentials: []model.Credential{{Provider: "gemini", Source: "agy", Status: model.CredExpired, ExpiresAt: &expired}},
		AuthHealth:  []model.AuthHealth{{CLI: "agy", Slot: 1, Status: "logged_out", ExpiresAt: &expired}},
	}, now); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.signinRoutes(mux)
	get := func(path, lang string) string {
		t.Helper()
		req := operatorauth.WithPrincipal(httptest.NewRequest("GET", path, nil), diskWebPrincipal(true, true, "fixture"))
		req.Header.Set("Accept-Language", lang)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("GET %s returned %d", path, w.Code)
		}
		return w.Body.String()
	}
	api := get("/v1/operator/signins", "en")
	for _, want := range []string{`"saved_signin_issue":"expired"`, `"needs":1`, `"not_installed":true`} {
		if !strings.Contains(api, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, tc := range []struct{ lang, fact, step string }{
		{"en", "The saved sign-in has expired. The CLI is not installed.", "Install the CLI on the device and sign in again, or remove the saved sign-in from the device."},
		{"zh-Hant", "已儲存的登入資訊已過期，裝置未安裝此 CLI。", "請在裝置上安裝此 CLI 並重新登入，或從裝置移除已儲存的登入資訊。"},
	} {
		body := get("/signins", tc.lang)
		assertRenderedInterfaceCopy(t, tc.lang+" saved sign-in", body)
		label := func(id string, args ...any) string {
			return mustTextOf(t, localized(id, args...), navigationLocale(tc.lang))
		}
		for _, want := range []string{"sample-host-1", "agy", tc.fact, tc.step, label("nav.signins_needed", 1), label("signins.needs", 1)} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", tc.lang, want)
			}
		}
		for _, bad := range []string{label("signins.not_installed.summary"), label("signins.none_needed"), `action="/signins/start"`} {
			if strings.Contains(body, bad) {
				t.Errorf("%s unexpected %q", tc.lang, bad)
			}
		}
	}
}

// A queued sign-in names the device it waits for and when that device's next
// check-in is due: the last check-in received plus the device's own check-in
// interval and a fifth of it for the agent's jitter, here a 600 s policy.
// Past the due time it names only the device; past the device's deadline it
// says since when the device has not checked in.
func TestSigninQueuedSaysWhoseCheckInItWaitsFor(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC().Truncate(time.Second)
	seen := enroll(t, st, "Example-deb", now.Add(-time.Hour))
	slow := settingpolicy.Settings{SchemaVersion: settingpolicy.SchemaVersion,
		CheckinIntervalSeconds: 600, ObservationIntervalSeconds: 1800}
	expected := int64(0)
	preview, err := store.SettingPolicyPreviewDigest("slow", expected, slow)
	if err != nil {
		t.Fatal(err)
	}
	published, err := st.ApplyOperatorSettingPolicy(store.OperatorSettingPolicyRequest{
		PolicyID: "slow", Settings: slow, ExpectedRevision: &expected, PreviewDigest: preview,
		ConfirmPolicyID: "slow", Reason: "test", PublishedBy: "tester", IdempotencyKey: "publish-slow",
		RequestDigest: "sha256:" + strings.Repeat("a", 64), Audit: store.AuditEntry{SourceAddr: "test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOperatorSettingAssignment(store.OperatorSettingAssignmentRequest{
		Scope: settingpolicy.ScopeMachine, ScopeID: seen, PolicyID: "slow", PolicyRevision: published.Revision,
		PreviewDigest:  store.SettingAssignmentPreviewDigest(settingpolicy.ScopeMachine, seen, "slow", published.Revision),
		ConfirmScopeID: seen, Reason: "test", AssignedBy: "tester", IdempotencyKey: "assign-slow",
		RequestDigest: "sha256:" + strings.Repeat("b", 64), Audit: store.AuditEntry{SourceAddr: "test"},
	}); err != nil {
		t.Fatal(err)
	}
	received := now.Add(-30 * time.Second)
	if err := st.RecordCheckin(seen, checkin(received), received); err != nil {
		t.Fatal(err)
	}
	// Default two-minute interval: due by 144 s, unreachable at 210 s.
	late := enroll(t, st, "Example-late", now.Add(-time.Hour))
	lateReceived := now.Add(-177 * time.Second)
	if err := st.RecordCheckin(late, checkin(lateReceived), lateReceived); err != nil {
		t.Fatal(err)
	}
	silent := enroll(t, st, "Example-old", now.Add(-50*time.Hour))
	silentReceived := now.Add(-46 * time.Hour)
	if err := st.RecordCheckin(silent, checkin(silentReceived), silentReceived); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMachine(store.Machine{MachineID: "queued-new", DisplayName: "Example-ubu", OS: "linux", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for _, machine := range []string{seen, late, silent, "queued-new"} {
		if _, err := st.StartSignin(context.Background(), machine, "agy", 1, store.AuditEntry{}); err != nil {
			t.Fatal(err)
		}
	}
	due := received.Add(12 * time.Minute).Local().Format("15:04:05")
	since := silentReceived.Local().Format("2006-01-02 15:04")
	for _, tc := range []struct {
		language string
		want     []string
	}{
		{"", []string{
			"<p>Queued: waiting for Example-deb's next check-in, due by " + due + ".</p>",
			"<p>Queued: waiting for Example-late's next check-in.</p>",
			"<p>Queued: Example-old has not checked in since " + since + ".</p>",
			"<p>Queued: waiting for Example-ubu's next check-in.</p>",
		}},
		{"zh-TW", []string{
			"<p>已排入：等待 Example-deb 下次報到（預計 " + due + " 前）。</p>",
			"<p>已排入：等待 Example-late 下次報到。</p>",
			"<p>已排入：Example-old 自 " + since + " 起沒有報到。</p>",
			"<p>已排入：等待 Example-ubu 下次報到。</p>",
		}},
	} {
		body := html.UnescapeString(getInLanguage(t, s, "/signins", tc.language))
		for _, want := range tc.want {
			if !strings.Contains(body, want) {
				t.Errorf("%q: missing %s", tc.language, want)
			}
		}
		if strings.Contains(body, "<strong>Queued</strong>") || strings.Contains(body, "<strong>已排入</strong>") {
			t.Errorf("%q: bare queued label", tc.language)
		}
	}
}

// A sign-in whose CLI exit failed it names the command, the exit status and
// the device to run it on. Without a status, the failure sentence is followed
// by the same next step.
func TestSigninExitFailureNamesTheCommandAndItsStatus(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	three := 3
	for _, tc := range []struct {
		machine, name string
		update        model.SigninUpdate
	}{
		{"exit-known", "Example-deb", model.SigninUpdate{State: "failed", Reason: "exit_failed", ExitStatus: &three}},
		{"exit-unknown", "Example-ubu", model.SigninUpdate{State: "failed", Reason: "exit_failed"}},
	} {
		if err := st.UpsertMachine(store.Machine{MachineID: tc.machine, DisplayName: tc.name, OS: "linux", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		session, err := st.StartSignin(context.Background(), tc.machine, "claude", 1, store.AuditEntry{})
		if err != nil {
			t.Fatal(err)
		}
		st.SigninCommands(tc.machine)
		tc.update.ID = session.ID
		if err := st.UpdateSignin(tc.machine, tc.update); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		language string
		want     []string
	}{
		{"", []string{
			"<p>Could not sign in: claude setup-token exited with status 3. Run claude setup-token on Example-deb to see its message, then sign in again.</p>",
			"<p><strong>Could not sign in</strong> The CLI could not complete sign-in. Run claude setup-token on Example-ubu to see its message, then sign in again.</p>",
		}},
		{"zh-TW", []string{
			"<p>無法登入：claude setup-token 以狀態碼 3 結束。請執行 claude setup-token（在 Example-deb 上）查看訊息，然後再登入一次。</p>",
			"<p><strong>無法登入</strong> CLI 無法完成登入。 請執行 claude setup-token（在 Example-ubu 上）查看訊息，然後再登入一次。</p>",
		}},
	} {
		body := html.UnescapeString(getInLanguage(t, s, "/signins", tc.language))
		for _, want := range tc.want {
			if !strings.Contains(body, want) {
				t.Errorf("%q: missing %s", tc.language, want)
			}
		}
	}
}
