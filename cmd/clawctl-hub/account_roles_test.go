package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/totp"
)

// roleSession signs a new account with the given role in, enrolls its
// authenticator with the preceding slot (so the current slot stays free for a
// step-up) and returns its session cookie and TOTP secret.
func roleSession(t *testing.T, h http.Handler, st *store.Store, username, role string) (*http.Cookie, string) {
	t.Helper()
	const password = "a long test password"
	if err := st.CreateHubUser(username, "", password, role, ""); err != nil {
		t.Fatal(err)
	}
	w := accountRequest(h, "POST", "/login", "username="+username+"&password=a+long+test+password", nil)
	if len(w.Result().Cookies()) == 0 {
		t.Fatalf("%s sign-in: %d", username, w.Code)
	}
	session := w.Result().Cookies()[0]
	// With MFA required, a new account lands on forced enrollment, which every
	// role can open.
	w = accountRequest(h, "GET", "/", "", session)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/account/security" {
		t.Fatalf("%s before enrollment: %d %q", username, w.Code, w.Header().Get("Location"))
	}
	w = accountRequest(h, "POST", "/account/security/totp/begin", "", session)
	if w.Code != http.StatusOK {
		t.Fatalf("%s begins enrollment: %d", username, w.Code)
	}
	var id string
	if err := st.DB().QueryRow(`SELECT account_id FROM hub_accounts WHERE username=?`, username).Scan(&id); err != nil {
		t.Fatal(err)
	}
	secret, err := st.BeginTOTPEnrollment(id)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := totp.Code(secret, time.Now().Unix()/30-1)
	if _, err = st.ConfirmTOTPForSession(id, code, session.Value); err != nil {
		t.Fatal(err)
	}
	return session, secret
}

func TestLocalAccountRolesAtTheBoundary(t *testing.T) {
	unsetMFARequirement(t)
	h, st := localAccountHandler(t)
	if _, err := st.CreateFirstAdmin("admin", "a long test password"); err != nil {
		t.Fatal(err)
	}
	viewer, _ := roleSession(t, h, st, "vera", store.RoleViewer)
	operator, secret := roleSession(t, h, st, "otto", store.RoleOperator)

	for _, path := range []string{"/", "/machines", "/account/security"} {
		if w := accountRequest(h, "GET", path, "", viewer); w.Code != http.StatusOK {
			t.Fatalf("viewer GET %s: %d", path, w.Code)
		}
	}
	// A missing permission is a 403 page that names the role, never a sign-in redirect.
	w := accountRequest(h, "POST", "/tenant/schedules/preview", "reason=x", viewer)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Your role (viewer) does not include operate permission") {
		t.Fatalf("viewer operate: %d %q", w.Code, w.Header().Get("Location"))
	}
	w = accountRequest(h, "GET", "/account/users", "", operator)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Your role (operator) does not include admin permission") {
		t.Fatalf("operator admin page: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w = accountRequest(h, "GET", "/account/users", "", viewer); w.Code != http.StatusForbidden {
		t.Fatalf("viewer admin page: %d", w.Code)
	}

	// An operator's step-up on an Operate schedule route confirms the person,
	// not an admin role.
	if _, err := st.DB().Exec(`UPDATE hub_sessions SET mfa_verified_at=?`, time.Now().Add(-13*time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	reason := "check disk use on the build hosts"
	body := "reason=" + url.QueryEscape(reason) + "&idempotency_key=operator-step-up"
	w = accountRequest(h, "POST", "/tenant/schedules/preview", body, operator)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Your MFA window has expired") || strings.Contains(w.Body.String(), "admin MFA") {
		t.Fatalf("operator challenge: %d", w.Code)
	}
	code, _ := totp.Code(secret, time.Now().Unix()/30)
	w = accountRequest(h, "POST", "/tenant/schedules/preview", body+"&password=a+long+test+password&code="+code, operator)
	if strings.Contains(w.Body.String(), "Reauthentication failed") || strings.Contains(w.Body.String(), "MFA window has expired") {
		t.Fatalf("operator step-up did not complete: %d", w.Code)
	}
	got, err := st.LookupSession(operator.Value)
	if err != nil || got.Role != store.RoleOperator || !operatorauth.MFAWithin(got.SessionMFAVerifiedAt, time.Now(), time.Minute) {
		t.Fatal("operator step-up proof not persisted", err)
	}
}
