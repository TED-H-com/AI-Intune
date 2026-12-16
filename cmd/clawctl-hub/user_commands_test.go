package main

import (
	"io"
	"strings"
	"testing"
)

func TestUserCommands(t *testing.T) {
	st := boundaryStore(t)
	var seq int
	var name, path string
	if err := st.DB().QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	args := func(user string) []string { return []string{"--db", path, "--username", user} }
	add := func(user, email, password string) error {
		return runAdminPasswordCommand("add-admin", append(args(user), "--email", email), strings.NewReader(password))
	}
	for _, password := range []string{"short", strings.Repeat("x", 259)} {
		if err := add("alice", "alice@example.com", password); err == nil {
			t.Fatal("invalid password")
		}
	}
	if err := add(" ALICE ", " ALICE@Example.com ", usersPassword+"\r\n"); err != nil {
		t.Fatal(err)
	}
	if err := add("bob", "bob@example.com", usersPassword); err != nil {
		t.Fatal(err)
	}
	if err := add("carol", "alice@example.com", usersPassword); err == nil {
		t.Fatal("duplicate email")
	}
	if err := runUserCommand("set-email", append(args("bob"), "--email", "alice@example.com"), io.Discard); err == nil {
		t.Fatal("duplicate email update")
	}
	if err := runUserCommand("set-email", append(args("bob"), "--email", "invalid"), io.Discard); err == nil {
		t.Fatal("invalid email")
	}
	if err := runUserCommand("set-email", args("bob"), io.Discard); err == nil {
		t.Fatal("missing email flag cleared")
	}
	if err := runUserCommand("set-email", append(args("bob"), "--email", ""), io.Discard); err != nil {
		t.Fatal(err)
	}
	bob, err := st.VerifyPassword("bob", usersPassword, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	token, err := st.CreateSession(bob, "192.0.2.1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = runUserCommand("rename-user", append(args("bob"), "--new-username", "carol"), io.Discard); err != nil {
		t.Fatal(err)
	}
	if a, err := st.LookupSession(token); err != nil || a.Username != "carol" {
		t.Fatal(a, err)
	}
	if err = runResetAdminPassword(args("carol"), strings.NewReader("a replacement password")); err != nil {
		t.Fatal(err)
	}
	if _, err = st.LookupSession(token); err == nil {
		t.Fatal("reset left session")
	}
	if _, err = st.VerifyPassword("carol", "a replacement password", "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	if err = runResetAdminPassword(args("missing"), strings.NewReader(usersPassword)); err == nil || !strings.Contains(err.Error(), "account not found") {
		t.Fatal(err)
	}
	if err = runUserCommand("disable-user", args("carol"), io.Discard); err != nil {
		t.Fatal(err)
	}
	// A repeat exits 0 and says nothing changed.
	var out strings.Builder
	if err = runUserCommand("disable-user", args("CAROL"), &out); err != nil || out.String() != "No change: carol is already disabled.\n" {
		t.Fatalf("repeat disable: %q %v", out.String(), err)
	}
	if err = runUserCommand("disable-user", args("alice"), io.Discard); err == nil {
		t.Fatal("last admin disabled")
	}
	out.Reset()
	if err = runUserCommand("enable-user", args("carol"), &out); err != nil || out.String() != "" {
		t.Fatalf("enable: %q %v", out.String(), err)
	}
	if err = runUserCommand("enable-user", args("carol"), &out); err != nil || out.String() != "No change: carol is already enabled.\n" {
		t.Fatalf("repeat enable: %q %v", out.String(), err)
	}
	if _, err = st.VerifyPassword("carol", "a replacement password", "192.0.2.1"); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"add-admin", "add-user", "set-email", "rename-user", "disable-user", "enable-user", "set-role"} {
		if got, err := classifyTopLevel([]string{command}); err != nil || got != command {
			t.Fatal(got, err)
		}
	}
}

func TestUserRoleCommands(t *testing.T) {
	st := boundaryStore(t)
	var seq int
	var name, path string
	if err := st.DB().QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	args := func(user string, more ...string) []string {
		return append([]string{"--db", path, "--username", user}, more...)
	}
	if err := runAdminPasswordCommand("add-admin", args("alice"), strings.NewReader(usersPassword)); err != nil {
		t.Fatal(err)
	}
	if err := runAdminPasswordCommand("add-user", args("bob"), strings.NewReader(usersPassword)); err == nil || !strings.Contains(err.Error(), "--role") {
		t.Fatal("add-user without --role", err)
	}
	if err := runAdminPasswordCommand("add-user", args("bob", "--role", "owner"), strings.NewReader(usersPassword)); err == nil || !strings.Contains(err.Error(), "admin, operator or viewer") {
		t.Fatal("unknown role", err)
	}
	if err := runAdminPasswordCommand("add-user", args("bob", "--role", " Viewer ", "--email", "bob@example.com"), strings.NewReader(usersPassword)); err != nil {
		t.Fatal(err)
	}
	role := func(user string) string {
		var r string
		if err := st.DB().QueryRow(`SELECT role FROM hub_accounts WHERE username=?`, user).Scan(&r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	if got := role("bob"); got != "viewer" {
		t.Fatal(got)
	}
	var out strings.Builder
	if err := runUserCommand("set-role", args("bob"), &out); err == nil {
		t.Fatal("set-role without --role")
	}
	if err := runUserCommand("set-role", args("bob", "--role", "operator"), &out); err != nil || out.String() != "" || role("bob") != "operator" {
		t.Fatalf("set-role: %q %v %s", out.String(), err, role("bob"))
	}
	if err := runUserCommand("set-role", args("BOB", "--role", "operator"), &out); err != nil || out.String() != "No change: bob already has this role.\n" {
		t.Fatalf("repeat set-role: %q %v", out.String(), err)
	}
	if err := runUserCommand("set-role", args("alice", "--role", "viewer"), io.Discard); err == nil || !strings.Contains(err.Error(), "last active admin") || role("alice") != "admin" {
		t.Fatal("last admin demoted", err)
	}
	if err := runUserCommand("set-role", args("bob", "--role", "admin"), io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := runUserCommand("set-role", args("alice", "--role", "viewer"), io.Discard); err != nil || role("alice") != "viewer" {
		t.Fatal(err, role("alice"))
	}
}
