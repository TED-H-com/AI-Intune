package store

import (
	"context"
	"github.com/TED-H-com/AI-Intune/internal/channels"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func signinFixture(t *testing.T) (*Store, string) {
	t.Helper()
	s := newTestStore(t)
	id := mustEnroll(t, s, "Example host", time.Now().UTC())
	if _, e := s.DB().Exec(`UPDATE machine_registry SET os='linux' WHERE machine_id=?`, id); e != nil {
		t.Fatal(e)
	}
	return s, id
}
func TestSigninLifecycleAndCodeNeverPersisted(t *testing.T) {
	s, m := signinFixture(t)
	ctx := context.Background()
	v, e := s.StartSignin(ctx, m, "agy", 2, AuditEntry{})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.StartSignin(ctx, m, "agy", 2, AuditEntry{}); e == nil {
		t.Fatal("duplicate active sign-in")
	}
	commands := s.SigninCommands(m)
	if len(commands) != 1 || commands[0].Operation != "start" {
		t.Fatalf("commands %#v", commands)
	}
	if len(s.SigninCommands(m)) != 0 {
		t.Fatal("start delivered twice")
	}
	if e = s.UpdateSignin("foreign", model.SigninUpdate{ID: v.ID, State: "done"}); e == nil {
		t.Fatal("cross-machine update accepted")
	}
	if e = s.UpdateSignin(m, model.SigninUpdate{ID: v.ID, State: "waiting_for_code", URL: "https://evil.example/secret"}); e != nil {
		t.Fatal(e)
	}
	if s.SigninDisplay(v.ID).URL != "" {
		t.Fatal("untrusted URL")
	}
	code := "synthetic-ONE-use-code-87241"
	if e = s.SigninAction(ctx, v.ID, "code", code, AuditEntry{}); e != nil {
		t.Fatal(e)
	}
	if e = s.SigninAction(ctx, v.ID, "code", code, AuditEntry{}); e == nil {
		t.Fatal("code submitted twice")
	}
	commands = s.SigninCommands(m)
	if len(commands) != 1 || commands[0].Code != code {
		t.Fatal("code not delivered")
	}
	if len(s.SigninCommands(m)) != 0 {
		t.Fatal("code delivered twice")
	}
	// Search every textual database column, including audit, and SQLite/WAL files.
	rows, e := s.DB().Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if e != nil {
		t.Fatal(e)
	}
	var tables []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	for _, table := range tables {
		rows, e := s.DB().Query(`SELECT * FROM "` + table + `"`)
		if e != nil {
			t.Fatal(e)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptr := make([]any, len(cols))
			for i := range vals {
				ptr[i] = &vals[i]
			}
			if e = rows.Scan(ptr...); e != nil {
				t.Fatal(e)
			}
			for _, val := range vals {
				if text, ok := val.(string); ok && strings.Contains(text, code) {
					t.Fatalf("code persisted in %s", table)
				}
			}
		}
		rows.Close()
	}
	var dbpath string
	var seq int
	var name string
	if e = s.DB().QueryRow(`PRAGMA database_list`).Scan(&seq, &name, &dbpath); e != nil {
		t.Fatal(e)
	}
	paths, _ := filepath.Glob(dbpath + "*")
	for _, path := range paths {
		b, _ := os.ReadFile(path)
		if strings.Contains(string(b), code) {
			t.Fatalf("code written to %s", filepath.Base(path))
		}
	}
	if e = s.SigninAction(ctx, v.ID, "cancel", "", AuditEntry{}); e != nil {
		t.Fatal(e)
	}
	if e = s.UpdateSignin(m, model.SigninUpdate{ID: v.ID, State: "done"}); e == nil {
		t.Fatal("cancelled session revived")
	}
	if _, e = s.StartSignin(ctx, m, "agy", 2, AuditEntry{}); e != nil {
		t.Fatal(e)
	}
}
func TestSigninExpiryAndAtomicAudit(t *testing.T) {
	s, m := signinFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	s.nowFn = func() time.Time { return now }
	v, e := s.StartSignin(context.Background(), m, "codex", 1, AuditEntry{})
	if e != nil {
		t.Fatal(e)
	}
	now = now.Add(16 * time.Minute)
	if e = s.ExpireSignins(); e != nil {
		t.Fatal(e)
	}
	var state string
	_ = s.DB().QueryRow(`SELECT state FROM signin_sessions WHERE id=?`, v.ID).Scan(&state)
	if state != "expired" {
		t.Fatal(state)
	}
	var count int
	_ = s.DB().QueryRow(`SELECT count(*) FROM audit_log WHERE action='signin_result' AND subject=?`, v.ID).Scan(&count)
	if count != 1 {
		t.Fatal(count)
	}
	if _, e = s.DB().Exec(`CREATE TRIGGER fail_signin_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT,'fixture'); END`); e != nil {
		t.Fatal(e)
	}
	if _, e = s.StartSignin(context.Background(), m, "grok", 1, AuditEntry{}); e == nil {
		t.Fatal("audit failure accepted")
	}
	_ = s.DB().QueryRow(`SELECT count(*) FROM signin_sessions WHERE cli='grok'`).Scan(&count)
	if count != 0 {
		t.Fatal("unaudited session persisted")
	}
}
func TestSigninsGroupAccountsAcrossHosts(t *testing.T) {
	s, m := signinFixture(t)
	other := mustEnroll(t, s, "Another host", time.Now().UTC())
	now := time.Now().UTC()
	for _, id := range []string{m, other} {
		if e := s.RecordSigninHealth(id, []model.AuthHealth{{CLI: "agy", Slot: 1, Account: "person@example.com", Status: "logged_out"}, {CLI: "agy", Slot: 2, Status: "ok"}}, now); e != nil {
			t.Fatal(e)
		}
	}
	groups, e := s.Signins()
	if e != nil {
		t.Fatal(e)
	}
	if len(groups) != 2 {
		t.Fatal(groups)
	}
	for _, g := range groups {
		if len(g.Hosts) != 2 {
			t.Fatal(g)
		}
		if g.Account != "" && g.Needs != 2 {
			t.Fatal(g)
		}
	}
}
func TestSigninNotificationDedupe(t *testing.T) {
	s, m := signinFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	s.nowFn = func() time.Time { return now }
	if e := s.MutateChannel(context.Background(), "save", testSigninChannel(), "", AuditEntry{}); e != nil {
		t.Fatal(e)
	}
	update := func(status string) {
		t.Helper()
		if e := s.RecordSigninHealth(m, []model.AuthHealth{{CLI: "codex", Slot: 1, Status: status}}, now); e != nil {
			t.Fatal(e)
		}
	}
	update("ok")
	update("logged_out")
	v, e := s.ClaimSigninNotifications()
	if e != nil || len(v) != 0 {
		t.Fatal("default enabled", e, v)
	}
	if _, e = s.SetSigninNotificationChannel(context.Background(), SigninNotificationWrite{ChannelID: "example", ExpectedRevision: 1, IdempotencyKey: "notify-1"}); e != nil {
		t.Fatal(e)
	}
	update("ok")
	update("logged_out")
	v, e = s.ClaimSigninNotifications()
	if e != nil || len(v) != 1 {
		t.Fatal(e, v)
	}
	update("ok")
	update("logged_out")
	v, e = s.ClaimSigninNotifications()
	if e != nil || len(v) != 0 {
		t.Fatal("dedupe", e, v)
	}
	now = now.Add(13 * time.Hour)
	update("expiring")
	update("logged_out")
	v, e = s.ClaimSigninNotifications()
	if e != nil || len(v) != 1 {
		t.Fatal(e, v)
	}
}

func testSigninChannel() channels.Config {
	return channels.Config{ID: "example", Kind: "webhook", URLRef: "env://EXAMPLE_WEBHOOK", SecretRef: "env://EXAMPLE_SECRET"}
}

// A queued sign-in's next check-in is due by the latest jittered check-in of
// the device: its latest check-in received by now plus the interval its
// verdict uses and a fifth of it. That interval comes from the settings the
// Hub answered the check-in with and the settings it reported, so an
// assignment made after the check-in moves nothing until the next one.
func TestNextCheckinUsesTheDevicesAnsweredInterval(t *testing.T) {
	s, m := signinFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	if _, ok, err := s.NextCheckin(m, now); err != nil || ok {
		t.Fatalf("never checked in: ok=%v err=%v", ok, err)
	}
	// A check-in received after now does not count; the Hub records check-ins
	// as they arrive, so the one it judges carries the latest answer.
	for _, at := range []time.Time{now.Add(time.Minute), now.Add(-3 * time.Minute), now.Add(-2 * time.Minute), now.Add(-40 * time.Second)} {
		if err := s.RecordCheckin(m, healthyCheckin(at), at); err != nil {
			t.Fatal(err)
		}
	}
	want := func(label string, last time.Time, dueBy, deadline time.Duration) {
		t.Helper()
		got, ok, err := s.NextCheckin(m, now)
		if err != nil || !ok || !got.Last.Equal(last) || !got.DueBy.Equal(last.Add(dueBy)) || !got.Deadline.Equal(last.Add(deadline)) {
			t.Fatalf("%s: schedule = %+v ok=%v err=%v, want last %s due by +%s unreachable after +%s",
				label, got, ok, err, last.Format(time.RFC3339), dueBy, deadline)
		}
		facts, err := s.Facts(m, now)
		if err != nil || !state.CheckinDueBy(facts).Equal(got.DueBy) || !state.CheckinDeadline(facts).Equal(got.Deadline) {
			t.Fatalf("%s: Facts give due by %s and deadline %s, sign-ins %s and %s (%v)", label,
				state.CheckinDueBy(facts), state.CheckinDeadline(facts), got.DueBy, got.Deadline, err)
		}
	}
	last := now.Add(-40 * time.Second)
	want("default policy", last, 144*time.Second, 210*time.Second)

	slow := publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, m, "slow", slow.Revision, "a1")
	want("assigned after the check-in", last, 144*time.Second, 210*time.Second)

	last = now.Add(-30 * time.Second)
	checkinWithSettings(t, s, m, settingpolicy.MustDigest(settingpolicy.Defaults()), last)
	want("answered the 600 s policy", last, 12*time.Minute, 10*time.Minute+186*time.Second)

	fast := publishSetting(t, s, "fast", 0, settingsAt(120, 600), "p2")
	assignSetting(t, s, settingpolicy.ScopeMachine, m, "fast", fast.Revision, "a2")
	want("reassigned after the answer", last, 12*time.Minute, 10*time.Minute+186*time.Second)

	last = now.Add(-20 * time.Second)
	checkinWithSettings(t, s, m, slow.Digest, last)
	want("answered two minutes, still reporting 600 s", last, 12*time.Minute, 10*time.Minute+186*time.Second)
}

// A sign-in whose CLI exit failed it keeps the exit status the agent sent.
// Any other result, an absent status from an older agent, or a status outside
// 1 to 255 keeps none.
func TestSigninKeepsTheExitStatusOfAFailedCLI(t *testing.T) {
	status := func(v int) *int { return &v }
	for _, tc := range []struct {
		name   string
		update model.SigninUpdate
		want   *int
	}{
		{"failed exit", model.SigninUpdate{State: "failed", Reason: "exit_failed", ExitStatus: status(3)}, status(3)},
		{"older agent", model.SigninUpdate{State: "failed", Reason: "exit_failed"}, nil},
		{"zero", model.SigninUpdate{State: "failed", Reason: "exit_failed", ExitStatus: status(0)}, nil},
		{"out of range", model.SigninUpdate{State: "failed", Reason: "exit_failed", ExitStatus: status(256)}, nil},
		{"timeout", model.SigninUpdate{State: "failed", Reason: "timeout", ExitStatus: status(3)}, nil},
		{"success", model.SigninUpdate{State: "done", Reason: "success", ExitStatus: status(3)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, m := signinFixture(t)
			v, err := s.StartSignin(context.Background(), m, "claude", 1, AuditEntry{})
			if err != nil {
				t.Fatal(err)
			}
			s.SigninCommands(m)
			tc.update.ID = v.ID
			if err := s.UpdateSignin(m, tc.update); err != nil {
				t.Fatal(err)
			}
			sessions, err := s.SigninSessions()
			if err != nil || len(sessions) != 1 {
				t.Fatalf("sessions %#v: %v", sessions, err)
			}
			got := sessions[0].ExitStatus
			if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
				t.Fatalf("exit status %s, want %s", exitStatusText(got), exitStatusText(tc.want))
			}
			if display := s.SigninDisplay(v.ID).ExitStatus; (display == nil) != (tc.want == nil) {
				t.Fatalf("displayed exit status %v, want %v", display, tc.want)
			}
		})
	}
}

// A ledger from before the exit status opens with the column added and its
// sessions reading no status.
func TestSigninExitStatusColumnIsAddedToAnOlderLedger(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	id := mustEnroll(t, st, "Example host", time.Now().UTC())
	if _, err := st.DB().Exec(`UPDATE machine_registry SET os='linux' WHERE machine_id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.StartSignin(context.Background(), id, "claude", 1, AuditEntry{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`ALTER TABLE signin_sessions DROP COLUMN exit_status`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sessions, err := st.SigninSessions()
	if err != nil || len(sessions) != 1 || sessions[0].ExitStatus != nil {
		t.Fatalf("sessions %#v: %v", sessions, err)
	}
	if _, err := st.DB().Exec(`UPDATE signin_sessions SET exit_status=0`); err == nil {
		t.Fatal("exit status 0 stored")
	}
}

func exitStatusText(v *int) string {
	if v == nil {
		return "none"
	}
	return strconv.Itoa(*v)
}
