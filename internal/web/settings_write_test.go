package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/channels"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

var (
	formKeyRE      = regexp.MustCompile(`name="idempotency_key" value="([^"]*)"`)
	formRevisionRE = regexp.MustCompile(`name="expected_revision" value="([^"]*)"`)
)

// settingsWriteRequest posts a console form the way a browser on the Hub's own
// page would, in one language.
func settingsWriteRequest(t *testing.T, s *Server, method, path string, form url.Values, p operatorauth.Principal, lang string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	s.Routes(mux)
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "http://example.com")
	r.Header.Set("Accept-Language", lang)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, operatorauth.WithPrincipal(r, p))
	return w
}

func formFields(t *testing.T, body string) (keys, revisions []string) {
	t.Helper()
	for _, m := range formKeyRE.FindAllStringSubmatch(body, -1) {
		keys = append(keys, m[1])
	}
	for _, m := range formRevisionRE.FindAllStringSubmatch(body, -1) {
		revisions = append(revisions, m[1])
	}
	return keys, revisions
}

func TestLoopFormsCarryKeyAndRevisionAndRefuseStaleChanges(t *testing.T) {
	s, st := newServer(t)
	m := onlineMachine(t, st, "loop-safe-write")
	admin := diskWebPrincipal(true, true, "fixture")
	admin.MFAVerifiedAt = time.Now()
	viewer := diskWebPrincipal(false, false, "")

	if w := settingsWriteRequest(t, s, "GET", "/attention/loops", nil, viewer, "en"); w.Code != 200 || strings.Contains(w.Body.String(), "idempotency_key") {
		t.Fatalf("viewer page: status %d, carries a key: %v", w.Code, strings.Contains(w.Body.String(), "idempotency_key"))
	}
	page := settingsWriteRequest(t, s, "GET", "/attention/loops", nil, admin, "en")
	keys, revisions := formFields(t, page.Body.String())
	if page.Code != 200 || len(keys) != 1 || !strings.HasPrefix(keys[0], "web-loop-policy-") || len(revisions) != 1 || revisions[0] != "1" {
		t.Fatalf("policy form: status %d keys %v revisions %v", page.Code, keys, revisions)
	}
	policy := url.Values{"action": {"policy"}, "threshold": {"10"}, "window_seconds": {"120"}, "idempotency_key": {keys[0]}, "expected_revision": {revisions[0]}}
	if w := settingsWriteRequest(t, s, "POST", "/attention/loops", policy, admin, "en"); w.Code != http.StatusSeeOther || w.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("policy save: %d %q", w.Code, w.Header().Get("Idempotency-Replayed"))
	}
	if w := settingsWriteRequest(t, s, "POST", "/attention/loops", policy, admin, "en"); w.Code != http.StatusSeeOther || w.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("policy replay: %d %q", w.Code, w.Header().Get("Idempotency-Replayed"))
	}
	if p, err := st.LoopPolicy(); err != nil || p.Threshold != 10 || p.Revision != 2 {
		t.Fatalf("policy after save and replay: %+v %v", p, err)
	}
	// A second form drawn before the save still says revision 1.
	for _, lang := range []string{"en", "zh-Hant"} {
		stale := url.Values{"action": {"policy"}, "threshold": {"20"}, "window_seconds": {"120"}, "idempotency_key": {"web-loop-policy-stale-" + lang}, "expected_revision": {"1"}}
		w := settingsWriteRequest(t, s, "POST", "/attention/loops", stale, admin, lang)
		want := mustText(t, navigationLocale(lang), "settings_write.refusal.changed")
		if w.Code != http.StatusConflict || !strings.Contains(html.UnescapeString(w.Body.String()), want) {
			t.Fatalf("%s stale policy: %d\n%s", lang, w.Code, tail(w.Body.String(), 400))
		}
		assertOneLanguage(t, lang+" stale policy", w.Body.String(), lang)
	}
	if p, _ := st.LoopPolicy(); p.Threshold != 10 {
		t.Fatal("stale form overwrote the policy", p)
	}

	now := time.Now().UTC().Truncate(time.Second)
	a := model.CallActivity{ProcessSignature: strings.Repeat("c", 64), CallSignature: strings.Repeat("d", 64)}
	for i := 0; i <= 30; i++ {
		a.TotalCalls = int64(i)
		at := now.Add(time.Duration(i) * time.Second)
		if err := st.RecordCheckin(m, model.Checkin{SentAt: at, CallActivity: []model.CallActivity{a}}, at); err != nil {
			t.Fatal(err)
		}
	}
	episodes, err := st.LoopEpisodes(m)
	if err != nil || len(episodes) != 1 {
		t.Fatal("episode fixture", episodes, err)
	}
	// The machine page carries the episode form too, with no policy form.
	machine := settingsWriteRequest(t, s, "GET", "/machines/"+m, nil, admin, "en")
	keys, revisions = formFields(t, machine.Body.String())
	episodeKey := ""
	for _, k := range keys {
		if strings.HasPrefix(k, "web-loop-episode-") {
			episodeKey = k
		}
		if strings.HasPrefix(k, "web-loop-policy-") {
			t.Fatal("machine page drew a policy key")
		}
	}
	if machine.Code != 200 || episodeKey == "" {
		t.Fatalf("machine page episode form: %d %v", machine.Code, keys)
	}
	id := strconv.FormatInt(episodes[0].ID, 10)
	ack := url.Values{"action": {"acknowledge"}, "id": {id}, "idempotency_key": {episodeKey}, "expected_revision": {"1"}}
	if w := settingsWriteRequest(t, s, "POST", "/attention/loops", ack, admin, "en"); w.Code != http.StatusSeeOther {
		t.Fatalf("acknowledge: %d %s", w.Code, tail(w.Body.String(), 300))
	}
	// Resolving from a page drawn before the acknowledgement is refused.
	resolve := url.Values{"action": {"resolve"}, "id": {id}, "idempotency_key": {"web-loop-episode-stale"}, "expected_revision": {"1"}}
	if w := settingsWriteRequest(t, s, "POST", "/attention/loops", resolve, admin, "en"); w.Code != http.StatusConflict {
		t.Fatalf("stale resolve: %d", w.Code)
	}
	resolve.Set("idempotency_key", "web-loop-episode-fresh")
	resolve.Set("expected_revision", "2")
	if w := settingsWriteRequest(t, s, "POST", "/attention/loops", resolve, admin, "en"); w.Code != http.StatusSeeOther {
		t.Fatalf("resolve: %d %s", w.Code, tail(w.Body.String(), 300))
	}
	episodes, _ = st.LoopEpisodes(m)
	if episodes[0].ResolvedAt == nil || episodes[0].AcknowledgedAt == nil || episodes[0].Revision != 3 {
		t.Fatalf("episode after decisions: %+v", episodes[0])
	}
	// A resolved episode shows no form and draws no key.
	keys, _ = formFields(t, settingsWriteRequest(t, s, "GET", "/machines/"+m, nil, admin, "en").Body.String())
	for _, k := range keys {
		if strings.HasPrefix(k, "web-loop-episode-") {
			t.Fatal("resolved episode still has a form key")
		}
	}
	entries, err := st.Audit(m, 50)
	if err != nil {
		t.Fatal(err)
	}
	decisions := 0
	for _, e := range entries {
		if e.Action == store.AuditLoopAcknowledge || e.Action == store.AuditLoopResolve {
			decisions++
			if e.SourceKind == "" || e.IdempotencyKey == "" {
				t.Fatalf("loop decision audit row has no source or key: %+v", e)
			}
		}
	}
	if decisions < 2 {
		t.Fatalf("loop decisions audited for the machine: %d", decisions)
	}
}

func TestSigninNotificationFormCarriesKeyAndRevision(t *testing.T) {
	s, st := newServer(t)
	cfg := channels.Config{ID: "example", Kind: "webhook", URLRef: "env://EXAMPLE_WEBHOOK", SecretRef: "env://EXAMPLE_SECRET"}
	if err := st.MutateChannel(context.Background(), "save", cfg, "", store.AuditEntry{}); err != nil {
		t.Fatal(err)
	}
	admin := diskWebPrincipal(true, true, "fixture")
	admin.MFAVerifiedAt = time.Now()
	page := settingsWriteRequest(t, s, "GET", "/signins", nil, admin, "en")
	keys, revisions := formFields(t, page.Body.String())
	if page.Code != 200 || len(keys) != 1 || !strings.HasPrefix(keys[0], "web-signin-notifications-") || len(revisions) != 1 || revisions[0] != "1" {
		t.Fatalf("notification form: %d keys %v revisions %v", page.Code, keys, revisions)
	}
	viewer := diskWebPrincipal(false, false, "")
	if w := settingsWriteRequest(t, s, "GET", "/signins", nil, viewer, "en"); w.Code != 200 || strings.Contains(w.Body.String(), "idempotency_key") {
		t.Fatalf("viewer sign-ins page: %d", w.Code)
	}
	form := url.Values{"channel": {"example"}, "idempotency_key": {keys[0]}, "expected_revision": {revisions[0]}}
	if w := settingsWriteRequest(t, s, "POST", "/signins/notifications", form, admin, "en"); w.Code != http.StatusSeeOther || w.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("save: %d %s", w.Code, tail(w.Body.String(), 300))
	}
	if w := settingsWriteRequest(t, s, "POST", "/signins/notifications", form, admin, "en"); w.Code != http.StatusSeeOther || w.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay: %d %q", w.Code, w.Header().Get("Idempotency-Replayed"))
	}
	if got, err := st.SigninNotificationSetting(); err != nil || got.ChannelID != "example" || got.Revision != 2 {
		t.Fatalf("setting after save and replay: %+v %v", got, err)
	}
	for _, test := range []struct {
		form   url.Values
		status int
		says   string
	}{
		{url.Values{"channel": {""}, "idempotency_key": {"web-notify-stale"}, "expected_revision": {"1"}}, http.StatusConflict, "settings_write.refusal.changed"},
		{url.Values{"channel": {"gone"}, "idempotency_key": {"web-notify-gone"}, "expected_revision": {"2"}}, http.StatusBadRequest, "signins.refusal.channel"},
		{url.Values{"channel": {""}, "expected_revision": {"2"}}, http.StatusBadRequest, "settings_write.refusal.incomplete"},
		{url.Values{"channel": {""}, "idempotency_key": {"web-notify-norev"}}, http.StatusPreconditionRequired, "settings_write.refusal.incomplete"},
	} {
		for _, lang := range []string{"en", "zh-Hant"} {
			w := settingsWriteRequest(t, s, "POST", "/signins/notifications", test.form, admin, lang)
			want := mustText(t, navigationLocale(lang), test.says)
			if w.Code != test.status || !strings.Contains(html.UnescapeString(w.Body.String()), want) {
				t.Errorf("%s %v: %d, want %d saying %q\n%s", lang, test.form, w.Code, test.status, want, tail(w.Body.String(), 400))
				continue
			}
			assertOneLanguage(t, lang+" notification refusal", w.Body.String(), lang)
		}
	}
	if got, _ := st.SigninNotificationSetting(); got.ChannelID != "example" || got.Revision != 2 {
		t.Fatalf("a refused form changed the setting: %+v", got)
	}
}
