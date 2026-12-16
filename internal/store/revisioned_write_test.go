package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func loopEpisodeFixture(t *testing.T) (*Store, LoopEpisode) {
	t.Helper()
	s := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	m := mustEnroll(t, s, "loop-safe-write", now)
	a := model.CallActivity{ProcessSignature: strings.Repeat("c", 64), CallSignature: strings.Repeat("d", 64)}
	for i := 0; i <= 60; i++ {
		a.TotalCalls = int64(i)
		at := now.Add(time.Duration(i) * time.Second)
		if err := s.RecordCheckin(m, model.Checkin{SentAt: at, CallActivity: []model.CallActivity{a}}, at); err != nil {
			t.Fatal(err)
		}
	}
	episodes, err := s.LoopEpisodes(m)
	if err != nil || len(episodes) != 1 || episodes[0].Revision != 1 {
		t.Fatalf("episode fixture: %+v %v", episodes, err)
	}
	return s, episodes[0]
}

func auditRows(t *testing.T, s *Store, action AuditAction) (ok, failed int) {
	t.Helper()
	rows, err := s.DB().Query(`SELECT outcome='ok',COALESCE(idempotency_key,''),COALESCE(request_digest,'') FROM audit_log WHERE action=?`, string(action))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var success bool
		var key, digest string
		if err := rows.Scan(&success, &key, &digest); err != nil {
			t.Fatal(err)
		}
		if key == "" || !strings.HasPrefix(digest, "sha256:") {
			t.Fatalf("%s audit row without key or digest: %q %q", action, key, digest)
		}
		if success {
			ok++
		} else {
			failed++
		}
	}
	return ok, failed
}

// TestLoopPolicyWriteTakesTheSafeWritePattern: a key replays its first
// answer, a stale revision is refused, a missing one is refused, and every
// attempt leaves an audit row with its key and digest.
func TestLoopPolicyWriteTakesTheSafeWritePattern(t *testing.T) {
	s := newTestStore(t)
	write := func(key string, threshold int, revision int64) (RevisionedWriteResult, error) {
		return s.LoopWrite(LoopWriteRequest{Operation: LoopWritePolicy, Policy: LoopPolicy{Threshold: threshold, WindowSeconds: 600},
			ExpectedRevision: revision, IdempotencyKey: key})
	}
	if _, err := write("", 30, 1); operatorCode(err) != OperatorCodeIdempotencyKeyRequired {
		t.Fatalf("no key: %v", err)
	}
	first, err := write("policy-a", 30, 1)
	if err != nil || first.Revision != 2 || first.Replayed {
		t.Fatalf("first: %+v %v", first, err)
	}
	again, err := write("policy-a", 30, 1)
	if err != nil || again.Revision != 2 || !again.Replayed {
		t.Fatalf("replay: %+v %v", again, err)
	}
	if _, err := write("policy-a", 40, 1); operatorCode(err) != OperatorCodeIdempotencyConflict {
		t.Fatalf("same key, other body: %v", err)
	}
	if _, err := write("policy-b", 40, 1); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("stale revision: %v", err)
	}
	if _, err := write("policy-c", 40, 0); operatorCode(err) != OperatorCodePreconditionRequired {
		t.Fatalf("no revision: %v", err)
	}
	if _, err := write("policy-d", 1, 2); operatorCode(err) != OperatorCodeLoopInvalid {
		t.Fatalf("invalid threshold: %v", err)
	}
	// A refused key keeps its refusal.
	if _, err := write("policy-b", 40, 1); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("refusal replay: %v", err)
	}
	p, err := s.LoopPolicy()
	if err != nil || p.Threshold != 30 || p.Revision != 2 {
		t.Fatalf("policy after writes: %+v %v", p, err)
	}
	ok, failed := auditRows(t, s, AuditLoopPolicy)
	if ok != 2 || failed != 5 {
		t.Fatalf("audit rows ok=%d failed=%d, want 2 and 5", ok, failed)
	}
}

func TestLoopEpisodeDecisionsTakeTheSafeWritePattern(t *testing.T) {
	s, e := loopEpisodeFixture(t)
	ack := LoopWriteRequest{Operation: LoopWriteAcknowledge, EpisodeID: e.ID, ExpectedRevision: e.Revision, IdempotencyKey: "ack-a"}
	out, err := s.LoopWrite(ack)
	if err != nil || out.Revision != 2 {
		t.Fatalf("acknowledge: %+v %v", out, err)
	}
	if out, err = s.LoopWrite(ack); err != nil || !out.Replayed {
		t.Fatalf("acknowledge replay: %+v %v", out, err)
	}
	// A second person resolving from the page they loaded before the
	// acknowledgement is refused rather than acting on what they did not see.
	if _, err := s.LoopWrite(LoopWriteRequest{Operation: LoopWriteResolve, EpisodeID: e.ID, ExpectedRevision: 1, IdempotencyKey: "resolve-stale"}); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("stale resolve: %v", err)
	}
	if _, err := s.LoopWrite(LoopWriteRequest{Operation: LoopWriteResolve, EpisodeID: e.ID, ExpectedRevision: 2, IdempotencyKey: "resolve-a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoopWrite(LoopWriteRequest{Operation: LoopWriteResolve, EpisodeID: e.ID, ExpectedRevision: 3, IdempotencyKey: "resolve-b"}); operatorCode(err) != OperatorCodeLoopNotFound {
		t.Fatalf("resolve twice: %v", err)
	}
	if _, err := s.LoopWrite(LoopWriteRequest{Operation: LoopWriteAcknowledge, EpisodeID: e.ID + 100, ExpectedRevision: 1, IdempotencyKey: "ack-missing"}); operatorCode(err) != OperatorCodeLoopNotFound {
		t.Fatalf("missing episode: %v", err)
	}
	episodes, _ := s.LoopEpisodes(e.MachineID)
	if len(episodes) != 1 || episodes[0].ResolvedAt == nil || episodes[0].AcknowledgedAt == nil || episodes[0].Revision != 3 {
		t.Fatalf("episode after decisions: %+v", episodes)
	}
	var machine string
	if err := s.DB().QueryRow(`SELECT machine_id FROM audit_log WHERE action=? AND outcome='ok' LIMIT 1`, string(AuditLoopResolve)).Scan(&machine); err != nil || machine != e.MachineID {
		t.Fatalf("resolve audit machine %q %v", machine, err)
	}
	if ok, failed := auditRows(t, s, AuditLoopAcknowledge); ok != 2 || failed != 1 {
		t.Fatalf("acknowledge audit ok=%d failed=%d", ok, failed)
	}
	if ok, failed := auditRows(t, s, AuditLoopResolve); ok != 1 || failed != 2 {
		t.Fatalf("resolve audit ok=%d failed=%d", ok, failed)
	}
}

func TestSigninNotificationWriteTakesTheSafeWritePattern(t *testing.T) {
	s, _ := signinFixture(t)
	if e := s.MutateChannel(context.Background(), "save", testSigninChannel(), "", AuditEntry{}); e != nil {
		t.Fatal(e)
	}
	setting, err := s.SigninNotificationSetting()
	if err != nil || setting.ChannelID != "" || setting.Revision != 1 {
		t.Fatalf("default setting %+v %v", setting, err)
	}
	set := func(key, channel string, revision int64) (RevisionedWriteResult, error) {
		return s.SetSigninNotificationChannel(context.Background(), SigninNotificationWrite{ChannelID: channel, ExpectedRevision: revision, IdempotencyKey: key})
	}
	if out, err := set("notify-a", "example", 1); err != nil || out.Revision != 2 {
		t.Fatalf("set: %+v %v", out, err)
	}
	if out, err := set("notify-a", "example", 1); err != nil || !out.Replayed {
		t.Fatalf("replay: %+v %v", out, err)
	}
	if _, err := set("notify-b", "", 1); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("stale: %v", err)
	}
	if _, err := set("notify-c", "missing", 2); operatorCode(err) != OperatorCodeChannelNotFound {
		t.Fatalf("missing channel: %v", err)
	}
	if out, err := set("notify-d", "", 2); err != nil || out.Revision != 3 {
		t.Fatalf("turn off: %+v %v", out, err)
	}
	if setting, err = s.SigninNotificationSetting(); err != nil || setting.ChannelID != "" || setting.Revision != 3 {
		t.Fatalf("setting after writes %+v %v", setting, err)
	}
	if ok, failed := auditRows(t, s, AuditSigninNotifications); ok != 3 || failed != 2 {
		t.Fatalf("audit ok=%d failed=%d", ok, failed)
	}
}

// TestRevisionColumnsAreAddedToOlderLedgers opens a ledger written before
// the revision columns existed and checks the rows start at revision 1.
func TestRevisionColumnsAreAddedToOlderLedgers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE loop_policy_old(id INTEGER PRIMARY KEY CHECK(id=1),threshold INTEGER NOT NULL,window_seconds INTEGER NOT NULL)`,
		`INSERT INTO loop_policy_old SELECT id,threshold,window_seconds FROM loop_policy`,
		`DROP TABLE loop_policy`,
		`ALTER TABLE loop_policy_old RENAME TO loop_policy`,
		`CREATE TABLE signin_notification_setting_old(id INTEGER PRIMARY KEY CHECK(id=1), channel_id TEXT NOT NULL DEFAULT '')`,
		`DROP TABLE signin_notification_setting`,
		`ALTER TABLE signin_notification_setting_old RENAME TO signin_notification_setting`,
	} {
		if _, err := s.DB().Exec(stmt); err != nil {
			t.Fatal(stmt, err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	p, err := reopened.LoopPolicy()
	if err != nil || p.Revision != 1 || p.Threshold != 50 {
		t.Fatalf("migrated policy %+v %v", p, err)
	}
	setting, err := reopened.SigninNotificationSetting()
	if err != nil || setting.Revision != 1 {
		t.Fatalf("migrated notification setting %+v %v", setting, err)
	}
}
