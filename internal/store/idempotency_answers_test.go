package store

import "testing"

// wantOperatorCode fails the test unless err is an operator refusal with
// the given code. Every write answers a missing or reused Idempotency-Key
// with the same two codes, so the console and API clients can rely on them.
func wantOperatorCode(t *testing.T, what string, err error, code string) {
	t.Helper()
	if got := operatorCode(err); got != code {
		t.Fatalf("%s: code %q (%v), want %s", what, got, err, code)
	}
}

// conflictAuditRows counts failed audit rows that carry the shared
// idempotency conflict evidence.
func conflictAuditRows(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.rdb.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE outcome='failed' AND detail=?`, idempotencyConflictAudit).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestScheduleManageReusedKeyAnswersIdempotencyConflict(t *testing.T) {
	s, r, a, _ := scriptFixture(t)
	apply := func(req ScheduleRequest, key string) error {
		t.Helper()
		p, err := s.ScheduleManage(req, "upsert", false, "", a)
		if err != nil {
			t.Fatal(err)
		}
		req.PreviewDigest = p.PreviewDigest
		_, err = s.ScheduleManage(req, "upsert", true, key, a)
		return err
	}
	req := ScheduleRequest{Name: "probe-check", ScriptID: r.ScriptID, ScriptSHA256: r.ScriptSHA256, Args: r.Args, Targets: r.Targets, Cron: "*/5 * * * *", Enabled: true, Reason: r.Reason}
	if err := apply(req, "schedule-create"); err != nil {
		t.Fatal(err)
	}
	other := req
	other.Name = "probe-check-two"
	wantOperatorCode(t, "reused schedule key", apply(other, "schedule-create"), OperatorCodeIdempotencyConflict)
	if n := conflictAuditRows(t, s); n != 1 {
		t.Fatalf("conflict audit rows = %d, want 1", n)
	}
	wantOperatorCode(t, "missing schedule key", apply(other, ""), OperatorCodeIdempotencyKeyRequired)
}
