package store

import (
	"testing"
	"time"
)

func (f usageFixture) sweep(at time.Time) {
	f.t.Helper()
	if err := f.s.EvaluateUsageAlerts(at); err != nil {
		f.t.Fatal(err)
	}
}

func TestUsageAlertBudget(t *testing.T) {
	f := newUsageFixture(t)
	f.now = time.Date(2026, 12, 29, 4, 59, 0, 0, time.UTC)
	f.exec("INSERT INTO ai_usage_alert_settings VALUES(1,'America/New_York',10,NULL,3,3,6,1)")
	f.window("m1", fmtTime(f.now), "a", 3)
	f.sweep(f.now)
	f.sweep(f.now.Add(time.Second))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes", 1)
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE subject='2026-12-28' AND value=10 AND threshold=10 AND evaluated_at='2026-12-29T04:59:01Z'", 1)
	f.exec("UPDATE ai_usage_alert_settings SET day_zone='UTC'")
	f.sweep(f.now.Add(2 * time.Second))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE closed_reason='day_ended'", 1)
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE subject='2026-12-29' AND closed_at IS NULL", 1)
	f.exec("UPDATE ai_usage_alert_settings SET daily_budget_tokens=11")
	f.sweep(f.now.Add(3 * time.Second))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE closed_reason='threshold_changed'", 1)
	f.exec("UPDATE ai_usage_alert_settings SET day_zone='America/New_York',daily_budget_tokens=9")
	f.sweep(f.now.Add(4 * time.Second))
	f.exec("UPDATE ai_usage_alert_settings SET daily_budget_tokens=NULL")
	f.sweep(f.now.Add(5 * time.Second))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE closed_reason='light_off'", 1)
	f.exec("UPDATE ai_usage_alert_settings SET daily_budget_tokens=10")
	f.sweep(f.now.Add(6 * time.Second))
	f.sweep(f.now.Add(time.Minute))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE closed_reason='day_ended'", 2)
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE closed_at IS NULL", 0)
	f.sweep(f.now.Add(30*24*time.Hour + time.Minute))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes", 1)
	f.sweep(f.now.Add(31 * 24 * time.Hour))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes", 0)
}

func TestUsageAlertRate(t *testing.T) {
	f := newUsageFixture(t)
	f.exec("INSERT INTO ai_usage_alert_settings VALUES(1,'UTC',NULL,100,3,3,6,1)")
	for i := 1; i <= 3; i++ {
		f.window("m1", fmtTime(f.now.Add(-time.Duration(i)*time.Minute)), "a", 27)
	}
	at := func(i int) time.Time { return f.now.Add(time.Duration(i) * time.Minute) }
	check := func(minute int, want string) {
		t.Helper()
		f.sweep(at(minute))
		var below, evaluated string
		err := f.s.db.QueryRow("SELECT below_since,evaluated_at FROM ai_usage_alert_episodes WHERE closed_at IS NULL").Scan(&below, &evaluated)
		if err != nil || below != want || evaluated != fmtTime(at(minute)) {
			t.Fatalf("minute %d: %s %s want %s %v", minute, below, evaluated, want, err)
		}
	}
	check(0, "")
	check(1, "")
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE light='rate' AND subject='' AND value=102 AND threshold=100", 1)
	f.exec("DELETE FROM ai_usage_windows")
	f.window("m1", fmtTime(at(1)), "a", 72)
	check(2, fmtTime(at(2)))
	check(4, fmtTime(at(2)))
	f.exec("UPDATE ai_usage_windows SET input_uncached=73")
	check(5, "")
	f.exec("DELETE FROM ai_usage_windows")
	check(6, fmtTime(at(6)))
	check(9, fmtTime(at(9)))
	for i := 11; i < 39; i += 2 {
		check(i, fmtTime(at(9)))
	}
	check(38, fmtTime(at(9)))
	f.sweep(at(39))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE closed_reason='recovered' AND closed_at='2026-12-29T15:39:00Z'", 1)
	for i := 40; i <= 42; i++ {
		f.window("m1", fmtTime(at(i)), "b", 27)
	}
	check(43, "")
	f.exec("UPDATE ai_usage_alert_settings SET rate_15m_tokens=NULL")
	f.sweep(at(44))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE closed_reason='light_off'", 1)
}

func TestUsageAlertStall(t *testing.T) {
	f := newUsageFixture(t)
	checkClosed := func(job, reason string) {
		t.Helper()
		ref := UsageJobRef("m1", job)
		var n int
		err := f.s.db.QueryRow("SELECT count(*) FROM ai_usage_alert_episodes WHERE machine_id='m1' AND light='stall' AND subject=? AND closed_reason=?", ref, reason).Scan(&n)
		if err != nil || n != 1 {
			t.Fatalf("%s closed %s: count=%d err=%v", ref, reason, n, err)
		}
	}
	for _, job := range []string{"old", "recover", "retire", ""} {
		for i := range 3 {
			f.run("m1", "cron_run_logs", fmtTime(f.now.Add(-time.Duration(i)*time.Minute)), job, "error", 10)
		}
	}
	f.sweep(f.now)
	f.sweep(f.now.Add(time.Minute))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes", 3)
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE light='stall' AND threshold=6 AND runs=3 AND failures=3 AND value=30 AND anchor_at='2026-12-29T15:00:00Z'", 3)
	f.run("m1", "cron_run_logs", fmtTime(f.now.Add(-time.Second)), "recover", "ok", 0)
	f.sweep(f.now.Add(2 * time.Minute))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE closed_at IS NULL", 3)
	f.run("m1", "cron_run_logs", fmtTime(f.now.Add(3*time.Minute)), "recover", "ok", nil)
	f.sweep(f.now.Add(3 * time.Minute))
	checkClosed("recover", "recovered")
	f.run("m1", "cron_run_logs", fmtTime(f.now.Add(7*24*time.Hour)), "retire", "other", 0)
	f.sweep(f.now.Add(8 * 24 * time.Hour))
	f.count("SELECT count(*) FROM ai_usage_alert_episodes WHERE closed_at IS NULL", 2)
	f.sweep(f.now.Add(8*24*time.Hour + time.Second))
	checkClosed("old", "no_data")
	if err := f.s.RetireMachine("m1", f.now.Add(9*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.sweep(f.now.Add(9 * 24 * time.Hour))
	checkClosed("retire", "machine_retired")
}
