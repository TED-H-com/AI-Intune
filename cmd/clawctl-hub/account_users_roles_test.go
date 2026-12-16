package main

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The Users page creates a user with the role the admin chose, changes a
// role, names the refusals an admin can act on, and the Account security page
// links to admin pages only for an admin.
func TestUsersPageRoles(t *testing.T) {
	t.Setenv("CLAWCTL_REQUIRE_MFA", "0")
	h, st := localAccountHandler(t)
	if _, err := st.CreateFirstAdmin("alice", usersPassword); err != nil {
		t.Fatal(err)
	}
	cookie := adminSession(t, st)
	role := func(username string) string {
		t.Helper()
		var r string
		if err := st.DB().QueryRow(`SELECT role FROM hub_accounts WHERE username=?`, username).Scan(&r); err != nil {
			t.Fatal(username, err)
		}
		return r
	}
	// Each form submit comes from its own address, so the per-address limit on
	// account forms does not decide the outcome.
	attempt := 0
	post := func(action string, fields url.Values) *httptest.ResponseRecorder {
		t.Helper()
		attempt++
		r := httptest.NewRequest("POST", "https://hub.example.com/account/users/"+action, strings.NewReader(fields.Encode()))
		r.RemoteAddr = fmt.Sprintf("198.51.100.%d:1234", attempt)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	refused := func(action string, fields url.Values, want string) {
		t.Helper()
		w := post(action, fields)
		if w.Code != 400 || !strings.Contains(w.Body.String(), `<p role="alert">`+want+`</p>`) {
			t.Fatal(action, w.Code, w.Body.String())
		}
	}

	page := accountRequest(h, "GET", "/account/users", "", cookie).Body.String()
	for _, want := range []string{"<h1>Users</h1>", `<form method="post" action="/account/users/role">`, `<select name="role" required><option value="">Choose a role</option>`, "<dt>Operator</dt>", "<td>Admin</td>"} {
		if !strings.Contains(page, want) {
			t.Fatalf("users page lacks %q:\n%s", want, page)
		}
	}

	// A new user needs a role the admin chose.
	fields := url.Values{"username": {"bob"}, "initial_password": {usersPassword}, "password": {usersPassword}}
	refused("create", fields, userRoleRequired)
	fields.Set("role", "root")
	refused("create", fields, userRoleRequired)
	if users, err := st.ListHubUsers(); err != nil || len(users) != 1 {
		t.Fatal("a refused create added a user", users, err)
	}
	fields.Set("role", "viewer")
	if w := post("create", fields); w.Code != 303 || w.Header().Get("Location") != "/account/users?updated=create" {
		t.Fatal(w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if role("bob") != "viewer" || !strings.Contains(accountRequest(h, "GET", "/account/users", "", cookie).Body.String(), "<td>bob</td><td></td><td>Viewer</td>") {
		t.Fatal("bob was not created as a viewer:", role("bob"))
	}

	// Change a role; a repeat says no change.
	change := url.Values{"username": {"BOB"}, "role": {"operator"}, "password": {usersPassword}}
	w := post("role", change)
	if w.Code != 303 || w.Header().Get("Location") != "/account/users?updated=role" || role("bob") != "operator" {
		t.Fatal(w.Code, w.Header().Get("Location"), role("bob"), w.Body.String())
	}
	if page := accountRequest(h, "GET", "/account/users?updated=role", "", cookie).Body.String(); !strings.Contains(page, `<p role="status">Role changed. It applies to the user&#39;s next request.</p>`) {
		t.Fatal(page)
	}
	if w = post("role", change); w.Code != 303 || w.Header().Get("Location") != "/account/users?unchanged=role" {
		t.Fatal(w.Code, w.Header().Get("Location"))
	}
	if page := accountRequest(h, "GET", "/account/users?unchanged=role", "", cookie).Body.String(); !strings.Contains(page, `<p role="status">No change: that user already has this role.</p>`) {
		t.Fatal(page)
	}
	change.Set("role", "")
	refused("role", change, userRoleRequired)

	// An admin cannot change their own role, whatever the case of the name.
	own := url.Values{"username": {" Alice "}, "role": {"viewer"}, "password": {usersPassword}}
	refused("role", own, userOwnRole)
	if role("alice") != "admin" {
		t.Fatal("alice changed her own role")
	}
	var changed, failed int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action='hub-user-role-changed' AND outcome='ok' AND detail='role: viewer -> operator'`).Scan(&changed); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action='hub-user-role-changed' AND outcome<>'ok'`).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	if changed != 1 || failed < 2 {
		t.Fatalf("role audit rows: changed=%d failed=%d", changed, failed)
	}

	// Account security names the role and links admin pages only for an admin.
	security := accountRequest(h, "GET", "/account/security", "", cookie).Body.String()
	if !strings.Contains(security, "Your role: <strong>Admin</strong>") || !strings.Contains(security, `<a href="/account/users">Users</a>`) || !strings.Contains(security, `<a href="/account/service-tokens">`) {
		t.Fatal(security)
	}
	for _, r := range []string{"operator", "viewer"} {
		if _, err := st.ChangeHubUser("role-changed", "bob", r, "", ""); err != nil {
			t.Fatal(err)
		}
		login := accountRequest(h, "POST", "/login", "username=bob&password=a+long+test+password", nil)
		if login.Code != 303 || len(login.Result().Cookies()) == 0 {
			t.Fatal(r, login.Code, login.Body.String())
		}
		bob := login.Result().Cookies()[0]
		security = accountRequest(h, "GET", "/account/security", "", bob).Body.String()
		name := map[string]string{"operator": "Operator", "viewer": "Viewer"}[r]
		if !strings.Contains(security, "Your role: <strong>"+name+"</strong>") || strings.Contains(security, "/account/users") || strings.Contains(security, "/account/service-tokens") {
			t.Fatal(r, security)
		}
		if w := accountRequest(h, "GET", "/account/users", "", bob); w.Code != 403 {
			t.Fatal(r, "opened the Users page:", w.Code)
		}
	}
}
