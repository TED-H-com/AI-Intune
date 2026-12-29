package main

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestUsageAlertBodies(t *testing.T) {
	const jobID = "alpha-nightly"
	ref := store.UsageJobRef("box/1", jobID)
	for _, tc := range []struct{ light, lane, subject, kind, line string }{
		{"budget", "raise", "2026-12-29", "usage-budget:id", "used 125 AI tokens on 2026-12-29 (Asia/Taipei). Daily budget: 100."},
		{"rate", "raise", "", "usage-rate:id", "used 125 AI tokens in the last 15 minutes. Rate threshold: 100."},
		{"rate", "recovery", "", "usage-rate:id:recovery", "AI token rate stayed below 80% of 100 for 30 minutes."},
		{"stall", "raise", ref, "usage-stall:id", "OpenClaw job " + ref + ": the last 5 runs used tokens and the last 3 failed, with no successful run in 100 hours."},
		{"stall", "recovery", ref, "usage-stall:id:recovery", "OpenClaw job " + ref + " succeeded again."},
		{"stall", "raise", "job\nname", "usage-stall:id", "OpenClaw job job name: the last 5 runs used tokens and the last 3 failed, with no successful run in 100 hours."},
		{"stall", "recovery", "job\nname", "usage-stall:id:recovery", "OpenClaw job job name succeeded again."},
	} {
		d := store.UsageAlertDelivery{MachineID: "box/1", EpisodeID: "id", Light: tc.light, Lane: tc.lane, Subject: tc.subject, Value: 125, Threshold: 100, Runs: 5, Failures: 3}
		if usageAlertKind(d) != tc.kind {
			t.Error(usageAlertKind(d))
		}
		if body := usageAlertBody(d, "Asia/Taipei", ""); body != "box/1 "+tc.line+"\n" || strings.Contains(body, jobID) {
			t.Error(body)
		}
		d.DisplayName = "My\tbox"
		if body := usageAlertBody(d, "Asia/Taipei", "https://example.test"); body != "My box (box/1) "+tc.line+"\n\u2192 https://example.test/machines/box%2F1\n" || strings.Contains(body, jobID) {
			t.Error(body)
		}
	}
}

func TestUsageAlertSenderStallJobRef(t *testing.T) {
	f := usageReportFixture(t)
	fake := &offlineFakeNotifier{}
	h := hub{store: f.store, notifierOverride: fake}
	const jobID = "alpha-nightly"
	ref := store.UsageJobRef(f.machine.id, jobID)
	now := f.store.Now()
	run := func(at time.Time, status string) {
		t.Helper()
		stamp := at.Format(time.RFC3339)
		_, err := f.store.DB().Exec(`INSERT INTO ticket_occupancy_observation
 (observation_id,machine_id,provider,measured_at,received_at,occupant_evidence,job_id,run_status,total_tokens,source)
 VALUES (?,?,'provider',?,?,'',?,?,10,'cron_run_logs')`, stamp, f.machine.id, stamp, stamp, jobID, status)
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		run(now.Add(-time.Duration(i)*time.Minute), "error")
	}
	h.sweepUsageAlerts(now)
	if len(fake.bodies) != 1 || !strings.Contains(fake.bodies[0], "OpenClaw job "+ref+":") || strings.Contains(fake.bodies[0], jobID) {
		t.Fatalf("stall notifications = %q", fake.bodies)
	}
	later := now.Add(time.Minute)
	run(later, "ok")
	h.sweepUsageAlerts(later)
	if len(fake.bodies) != 2 || !strings.Contains(fake.bodies[1], "OpenClaw job "+ref+" succeeded again.") || strings.Contains(fake.bodies[1], jobID) {
		t.Fatalf("recovery notifications = %q", fake.bodies)
	}
}

func TestUsageAlertSender(t *testing.T) {
	f := usageReportFixture(t)
	h := hub{store: f.store}
	now := f.store.Now()
	exec := func(q string) {
		t.Helper()
		if _, err := f.store.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	check := func(reservations, due int) {
		t.Helper()
		var n int
		if err := f.store.DB().QueryRow("SELECT count(*) FROM ai_usage_alert_reservations").Scan(&n); err != nil || n != reservations {
			t.Fatal(n, err)
		}
		if d, err := f.store.DueUsageAlerts(now); err != nil || len(d) != due {
			t.Fatal(d, err)
		}
	}
	exec("INSERT INTO ai_usage_alert_settings VALUES(1,'UTC',175,NULL,3,3,6,1)")
	h.sweepUsageAlerts(now)
	check(0, 1)
	items, _ := f.store.DueUsageAlerts(now)
	fake := &offlineFakeNotifier{}
	h.notifierOverride = fake
	exec("UPDATE ai_usage_alert_episodes SET closed_at=opened_at,closed_reason='light_off'")
	if err := h.sendUsageAlert(items[0], now); err != nil || len(fake.kinds) != 0 {
		t.Fatal(err, fake.kinds)
	}
	check(0, 0)
	h.notifierOverride = nil
	h.sweepUsageAlerts(now)
	items, _ = f.store.DueUsageAlerts(now)
	kind := usageAlertKind(items[0])
	if err := f.store.RecordNotification(kind, "fake", "sent", true, "", now); err != nil {
		t.Fatal(err)
	}
	h.notifierOverride = fake
	h.sweepUsageAlerts(now)
	check(0, 0)
	exec("UPDATE ai_usage_alert_settings SET daily_budget_tokens=NULL")
	h.sweepUsageAlerts(now)
	exec("UPDATE ai_usage_alert_settings SET daily_budget_tokens=100")
	h.notifierOverride = nil
	h.sweepUsageAlerts(now)
	items, _ = f.store.DueUsageAlerts(now)
	kind = usageAlertKind(items[0])
	if err := f.store.RecordNotification(kind, "fake", "failed", false, "failure", now); err != nil {
		t.Fatal(err)
	}
	h.notifierOverride = fake
	h.sweepUsageAlerts(now.Add(time.Second))
	if len(fake.kinds) != 0 {
		t.Fatal(fake.kinds)
	}
	check(0, 1)
	h.sweepUsageAlerts(now.Add(time.Minute))
	check(1, 0)
	if len(fake.kinds) != 1 || fake.kinds[0] != kind || fake.bodies[0] != usageAlertBody(items[0], "UTC", "") {
		t.Fatal(fake)
	}
}
