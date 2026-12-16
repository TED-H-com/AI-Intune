package localauth

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestAccountPrincipalPreservesSessionFields(t *testing.T) {
	verified := time.Date(2026, time.October, 15, 12, 0, 0, 0, time.UTC)
	account := store.HubAccount{AccountID: "account-1", Username: "operator", Role: "admin", SessionMFAVerifiedAt: verified}
	names := operatorauth.CapabilityNames{View: "test-view", Operate: "test-operate", Admin: "test-admin"}
	want := operatorauth.Principal{
		MFAVerifiedAt: verified,
		NodeStableID:  "local-session", DeviceName: "browser",
		TailnetUserID: "local:account-1", TailnetUserLogin: "operator", TailnetDisplayName: "operator",
		AuthMethod: operatorauth.AuthMethodLocalAccountSession, GrantedCapabilities: names,
	}
	if got := AccountPrincipal(account, names); got != want {
		t.Fatalf("AccountPrincipal() = %+v, want %+v", got, want)
	}
	for _, tc := range []struct {
		name, role string
		disabled   bool
		want       operatorauth.CapabilityNames
	}{
		{name: "viewer", role: "viewer", want: operatorauth.CapabilityNames{View: "test-view"}},
		{name: "operator", role: "operator", want: operatorauth.CapabilityNames{View: "test-view", Operate: "test-operate"}},
		{name: "admin", role: "admin", want: names},
		{name: "unknown role", role: "owner"},
		{name: "no role", role: ""},
		{name: "disabled admin", role: "admin", disabled: true},
		{name: "disabled operator", role: "operator", disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account.Role, account.Disabled = tc.role, tc.disabled
			if got := AccountPrincipal(account, names).GrantedCapabilities; got != tc.want {
				t.Fatalf("GrantedCapabilities = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A signed-in account whose role does not cover a route gets 403 with its
// principal, so the boundary says so instead of sending it back to sign in.
func TestAuthorizeRefusesAMissingRoleWith403(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, err := st.CreateFirstAdmin("alice", "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(st, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		role    string
		allowed []operatorauth.Permission
	}{
		{"viewer", []operatorauth.Permission{operatorauth.View}},
		{"operator", []operatorauth.Permission{operatorauth.View, operatorauth.Operate}},
	} {
		username := "user-" + tc.role
		if err = st.CreateHubUser(username, "", "correct horse battery staple", tc.role, admin.AccountID); err != nil {
			t.Fatal(err)
		}
		account, err := st.VerifyPassword(username, "correct horse battery staple", "192.0.2.1")
		if err != nil {
			t.Fatal(err)
		}
		token, err := st.CreateSession(account, "192.0.2.1", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, permission := range []operatorauth.Permission{operatorauth.View, operatorauth.Operate, operatorauth.Admin} {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = "192.0.2.1:1234"
			r.AddCookie(&http.Cookie{Name: CookieName(false), Value: token})
			authed, decision := a.Authorize(r, permission)
			if slices.Contains(tc.allowed, permission) {
				if authed == nil || !decision.Allowed {
					t.Fatalf("%s %s: %+v", tc.role, permission, decision)
				}
				continue
			}
			if authed != nil || decision.Allowed || decision.HTTPStatus != 403 || decision.Code != operatorauth.CapabilityRequired || decision.Principal.TailnetUserLogin != username || !strings.Contains(decision.Detail, "Your role ("+tc.role+")") {
				t.Fatalf("%s %s: %+v", tc.role, permission, decision)
			}
		}
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: CookieName(false), Value: "not-a-session"})
	if _, decision := a.Authorize(r, operatorauth.View); decision.HTTPStatus != 401 || decision.Code != operatorauth.Unauthenticated {
		t.Fatalf("unknown session: %+v", decision)
	}
}
