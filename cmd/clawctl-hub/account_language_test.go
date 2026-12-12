package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

// The setup, sign-in and account pages are English pages; each says so in
// its Content-Language header as well as in <html lang>.
func TestAccountPagesDeclareTheirLanguage(t *testing.T) {
	t.Setenv("CLAWCTL_REQUIRE_MFA", "0")
	h, _ := localAccountHandler(t)
	check := func(path string, status int, body, contentLanguage string) {
		t.Helper()
		if contentLanguage != "en" || !strings.Contains(body, `<html lang="en">`) {
			t.Errorf("%s (%d) declares Content-Language %q; want en like its <html lang>", path, status, contentLanguage)
		}
	}
	for _, path := range []string{"/setup", "/login"} {
		w := accountRequest(h, "GET", path, "", nil)
		check(path, w.Code, w.Body.String(), w.Header().Get("Content-Language"))
	}
	refused := accountRequest(h, "POST", "/login", "username=nobody&password=wrong+password+here", nil)
	check("/login refused", refused.Code, refused.Body.String(), refused.Header().Get("Content-Language"))

	body := url.Values{"username": {"admin"}, "password": {"long admin password"}, "setup_code": {"abcd-efgh-ijkl-mnop"}}.Encode()
	w := accountRequest(h, "POST", "/setup", body, nil)
	if w.Code != 303 || len(w.Result().Cookies()) != 1 {
		t.Fatalf("setup: %d %s", w.Code, w.Body.String())
	}
	session := w.Result().Cookies()[0]
	for _, path := range []string{"/account/security", "/account/users"} {
		w := accountRequest(h, "GET", path, "", session)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		check(path, w.Code, w.Body.String(), w.Header().Get("Content-Language"))
	}
}

// The identity check that a console action asks for is an account page too,
// even when the console page around it is in Traditional Chinese.
func TestStepUpChallengeDeclaresItsLanguage(t *testing.T) {
	b := &operatorBoundary{cloud: &cloudBoundaryConfig{requireMFA: true}}
	r := httptest.NewRequest("POST", "https://hub.example.com/action", strings.NewReader("reason=maintenance"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Language", "zh-Hant")
	r = operatorauth.WithPrincipal(r, operatorauth.Principal{AuthMethod: operatorauth.AuthMethodLocalAccountSession})
	w := httptest.NewRecorder()
	if b.authorizeActionMFA(w, r, "POST /v1/operator/deployments", operatorRoutePolicy{Permission: operatorauth.Admin, Representation: operatorHTML}) {
		t.Fatal("action without MFA was allowed")
	}
	if got := w.Header().Get("Content-Language"); w.Code != 403 || got != "en" || !strings.Contains(w.Body.String(), `<html lang="en">`) {
		t.Fatalf("identity check (%d) declares Content-Language %q; want en like its <html lang>", w.Code, got)
	}
}
