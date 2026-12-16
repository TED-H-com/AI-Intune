package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// A Hub upgraded from a build whose role CHECK allowed only admin keeps its
// accounts and their sessions' foreign keys, and then accepts the new roles.
func TestHubAccountRoleCheckMigratesInPlace(t *testing.T) {
	fastAccountHashes(t)
	path := filepath.Join(t.TempDir(), "hub.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := s.CreateFirstAdmin("alice", testAdminPassword)
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.CreateSession(alice, "192.0.2.1", "")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// Recreate the old column definition the way an older build left it.
	for _, stmt := range []string{
		`ALTER TABLE hub_accounts ADD COLUMN role_old TEXT NOT NULL DEFAULT 'admin' CHECK (role_old IN ('admin'))`,
		`UPDATE hub_accounts SET role_old=role`,
		`ALTER TABLE hub_accounts DROP COLUMN role`,
		`ALTER TABLE hub_accounts RENAME COLUMN role_old TO role`,
	} {
		if _, err = db.Exec(stmt); err != nil {
			t.Fatal(stmt, err)
		}
	}
	var before string
	if err = db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='hub_accounts'`).Scan(&before); err != nil || strings.Contains(before, "'viewer'") {
		t.Fatal(before, err)
	}
	db.Close()
	for range 2 {
		s, err = Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var schema string
		if err = s.rdb.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='hub_accounts'`).Scan(&schema); err != nil || !strings.Contains(schema, "'operator'") || !strings.Contains(schema, "'viewer'") || strings.Contains(schema, "role_v2") {
			t.Fatal(schema, err)
		}
		if a, err := s.LookupSession(token); err != nil || a.Role != RoleAdmin {
			t.Fatal(a, err)
		}
		if err = s.CreateHubUser("bob", "", testAdminPassword, RoleViewer, alice.AccountID); err != nil && !strings.Contains(err.Error(), "UNIQUE") && !errors.Is(err, ErrUserUpdate) {
			t.Fatal(err)
		}
		var role string
		if err = s.rdb.QueryRow(`SELECT role FROM hub_accounts WHERE username='bob'`).Scan(&role); err != nil || role != RoleViewer {
			t.Fatal(role, err)
		}
		var fkProblems int
		if err = s.rdb.QueryRow(`SELECT count(*) FROM pragma_foreign_key_check`).Scan(&fkProblems); err != nil || fkProblems != 0 {
			t.Fatal(fkProblems, err)
		}
		s.Close()
	}
}

func TestHubUserRoles(t *testing.T) {
	fastAccountHashes(t)
	s := newTestStore(t)
	alice, err := s.CreateFirstAdmin("alice", testAdminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateHubUser("bob", "bob@example.com", testAdminPassword, RoleViewer, alice.AccountID); err != nil {
		t.Fatal(err)
	}
	if err = s.CreateHubUser("mallory", "", testAdminPassword, "owner", alice.AccountID); !errors.Is(err, ErrUserRole) {
		t.Fatal("unknown role accepted", err)
	}
	users, err := s.ListHubUsers()
	if err != nil || len(users) != 2 || users[1].Username != "bob" || users[1].Role != RoleViewer {
		t.Fatal(users, err)
	}
	bob, err := s.VerifyPassword("bob", testAdminPassword, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	token, err := s.CreateSession(bob, "192.0.2.1", "")
	if err != nil {
		t.Fatal(err)
	}
	if a, err := s.LookupSession(token); err != nil || a.Role != RoleViewer {
		t.Fatal(a, err)
	}

	// A viewer cannot change anyone's role, its own included.
	if _, err = s.ChangeHubUser("role-changed", "bob", RoleAdmin, "", bob.AccountID); err == nil {
		t.Fatal("viewer promoted itself")
	}
	if _, err = s.ChangeHubUser("role-changed", "bob", "owner", "", alice.AccountID); !errors.Is(err, ErrUserRole) {
		t.Fatal("unknown role accepted", err)
	}
	change, err := s.ChangeHubUser("role-changed", "bob", RoleOperator, "", alice.AccountID)
	if err != nil || change.Unchanged {
		t.Fatal(change, err)
	}
	// The open session sees the new role on its next request.
	if a, err := s.LookupSession(token); err != nil || a.Role != RoleOperator {
		t.Fatal(a, err)
	}
	var detail, outcome string
	if err = s.rdb.QueryRow(`SELECT detail,outcome FROM audit_log WHERE action=? ORDER BY rowid DESC LIMIT 1`, AuditHubUserRoleChanged).Scan(&detail, &outcome); err != nil || detail != "role: viewer -> operator" || outcome != "ok" {
		t.Fatal(detail, outcome, err)
	}
	change, err = s.ChangeHubUser("role-changed", "bob", RoleOperator, "", alice.AccountID)
	if err != nil || !change.Unchanged {
		t.Fatal(change, err)
	}
	if err = s.rdb.QueryRow(`SELECT detail FROM audit_log WHERE action=? ORDER BY rowid DESC LIMIT 1`, AuditHubUserRoleChanged).Scan(&detail); err != nil || detail != "no change: role already operator" {
		t.Fatal(detail, err)
	}

	// An admin cannot change its own role, and the last active admin keeps it.
	if _, err = s.ChangeHubUser("role-changed", "alice", RoleViewer, "", alice.AccountID); !errors.Is(err, ErrLastAdmin) && !errors.Is(err, ErrUserUpdate) {
		t.Fatal("admin demoted itself", err)
	}
	if _, err = s.ChangeHubUser("role-changed", "alice", RoleViewer, "", ""); !errors.Is(err, ErrLastAdmin) {
		t.Fatal("last admin demoted", err)
	}
	if _, err = s.ChangeHubUser("role-changed", "bob", RoleAdmin, "", alice.AccountID); err != nil {
		t.Fatal(err)
	}
	// A disabled admin does not count as the remaining admin.
	if _, err = s.ChangeHubUser("disabled", "bob", "", "", alice.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ChangeHubUser("role-changed", "alice", RoleViewer, "", ""); !errors.Is(err, ErrLastAdmin) {
		t.Fatal("last active admin demoted while the other admin is disabled", err)
	}
	if _, err = s.ChangeHubUser("enabled", "bob", "", "", alice.AccountID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ChangeHubUser("role-changed", "alice", RoleViewer, "", ""); err != nil {
		t.Fatal(err)
	}
	var admins int
	if err = s.rdb.QueryRow(`SELECT count(*) FROM hub_accounts WHERE role='admin' AND disabled_at IS NULL`).Scan(&admins); err != nil || admins != 1 {
		t.Fatal(admins, err)
	}
	var failures int
	if err = s.rdb.QueryRow(`SELECT count(*) FROM audit_log WHERE action=? AND outcome='failed'`, AuditHubUserRoleChanged).Scan(&failures); err != nil || failures != 5 {
		t.Fatal(failures, err)
	}
}

func TestConcurrentDemotionsKeepOneAdmin(t *testing.T) {
	fastAccountHashes(t)
	s := newTestStore(t)
	alice, err := s.CreateFirstAdmin("alice", testAdminPassword)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.CreateHubUser("bob", "", testAdminPassword, RoleAdmin, alice.AccountID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	for _, name := range []string{"alice", "bob"} {
		go func(name string) {
			_, err := s.ChangeHubUser("role-changed", name, RoleOperator, "", "")
			done <- err
		}(name)
	}
	successes := 0
	for range 2 {
		if <-done == nil {
			successes++
		}
	}
	var admins int
	if err = s.rdb.QueryRow(`SELECT count(*) FROM hub_accounts WHERE role='admin' AND disabled_at IS NULL`).Scan(&admins); err != nil || successes != 1 || admins != 1 {
		t.Fatal(successes, admins, err)
	}
}
