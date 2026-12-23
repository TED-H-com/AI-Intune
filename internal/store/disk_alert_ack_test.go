package store

import (
	"strings"
	"testing"
	"time"
)

// An open critical alert someone has acknowledged is sent the way a warning
// is: once. What is due is its first delivery if it never had one, and the
// recovery notice once it clears.
func TestAcknowledgedCriticalDiskAlertIsNotDueAgain(t *testing.T) {
	s, req, now := safeDiskFixture(t)
	machine := req.Targets[0]
	add := func(id string, acknowledged bool, cleared any) {
		t.Helper()
		var acknowledgedAt any
		if acknowledged {
			acknowledgedAt = fmtTime(now.Add(-8 * time.Hour))
		}
		if _, err := s.db.Exec(`INSERT INTO disk_alerts(id,machine_id,condition_key,severity,opened_at,cleared_at,last_reading,acknowledged_at,acknowledgement_reason)
 VALUES (?,?,?,'critical',?,?,?,?,'Investigating capacity')`, id, machine, id, fmtTime(now.Add(-9*time.Hour)), cleared, fmtTime(now), acknowledgedAt); err != nil {
			t.Fatal(err)
		}
	}
	sent := func(id string, at time.Time) {
		t.Helper()
		if err := s.RecordNotification("disk-alert:"+id, "fixture", "safe body", true, "", at); err != nil {
			t.Fatal(err)
		}
	}
	add("acknowledged-sent", true, nil)
	sent("acknowledged-sent", now.Add(-7*time.Hour))
	add("acknowledged-unsent", true, nil)
	add("open-sent", false, nil)
	sent("open-sent", now.Add(-7*time.Hour))
	add("acknowledged-cleared", true, fmtTime(now.Add(-time.Hour)))
	sent("acknowledged-cleared", now.Add(-7*time.Hour))

	due, err := s.DiskAlertNotificationBatchSeverity("", "", now)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range due {
		ids = append(ids, a.ID)
		if wantAcknowledged := strings.HasPrefix(a.ID, "acknowledged-"); (a.AcknowledgedAt != nil) != wantAcknowledged {
			t.Errorf("%s acknowledged_at = %v", a.ID, a.AcknowledgedAt)
		}
	}
	if got := strings.Join(ids, ","); got != "acknowledged-unsent,open-sent,acknowledged-cleared" {
		t.Fatalf("due = %s", got)
	}
	// Later does not bring it back.
	later, err := s.DiskAlertNotificationBatchSeverity("", "critical", now.Add(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range later {
		if a.ID == "acknowledged-sent" {
			t.Fatal("an acknowledged alert became due again a month later")
		}
	}
}

// The banner counts what still waits for someone: open and unacknowledged.
func TestDiskAlertBannerLeavesOutAcknowledgedAlerts(t *testing.T) {
	s, req, now := safeDiskFixture(t)
	add := func(id, severity string, acknowledgedAt, cleared any) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO disk_alerts(id,machine_id,condition_key,severity,opened_at,cleared_at,last_reading,acknowledged_at) VALUES(?,?,?,?,?,?,?,?)`,
			id, req.Targets[0], id, severity, fmtTime(now), cleared, fmtTime(now), acknowledgedAt); err != nil {
			t.Fatal(err)
		}
	}
	add("critical-open", "critical", nil, nil)
	add("critical-acknowledged", "critical", fmtTime(now), nil)
	add("warn-open", "warn", nil, nil)
	add("warn-open-2", "warn", nil, nil)
	add("warn-acknowledged", "warn", fmtTime(now), nil)
	add("critical-cleared", "critical", nil, fmtTime(now))
	counts, err := s.DiskAlertBannerCounts()
	if err != nil || counts.OpenCritical != 1 || counts.OpenWarn != 2 {
		t.Fatalf("counts = %+v, err = %v; want 1 critical and 2 warnings", counts, err)
	}
}
