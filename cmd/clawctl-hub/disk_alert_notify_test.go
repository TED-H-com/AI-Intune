package main

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestDiskAlertsImmediateSixHourRepeatAndRecovery(t *testing.T) {
	f := newJobsFixture(t, "example-device")
	h := &hub{store: f.store, notifyCmd: "cat >/dev/null"}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	v := 93
	if e := f.store.DiskAlertReading(f.machine.id, "mount:fixture:critical", "critical", &v, 93, now); e != nil {
		t.Fatal(e)
	}
	items, _ := f.store.DiskAlertsList("")
	kind := "disk-alert:" + items[0].ID
	h.sendDiskAlerts(now)
	h.sendDiskAlerts(now.Add(time.Minute))
	h.sendDiskAlerts(now.Add(6*time.Hour - time.Second))
	if n := notificationRows(t, h, kind); n != 1 {
		t.Fatal("early repeat", n)
	}
	h.sendDiskAlerts(now.Add(6 * time.Hour))
	if n := notificationRows(t, h, kind); n != 2 {
		t.Fatal("six-hour repeat missing", n)
	}
	v = 90
	if e := f.store.DiskAlertReading(f.machine.id, "mount:fixture:critical", "critical", &v, 93, now.Add(7*time.Hour)); e != nil {
		t.Fatal(e)
	}
	if e := f.store.DiskAlertReading(f.machine.id, "mount:fixture:critical", "critical", &v, 93, now.Add(7*time.Hour+5*time.Minute)); e != nil {
		t.Fatal(e)
	}
	h.sendDiskAlerts(now.Add(8 * time.Hour))
	h.sendDiskAlerts(now.Add(9 * time.Hour))
	if n := notificationRows(t, h, kind+":recovery"); n != 1 {
		t.Fatal("recovery dedupe", n)
	}
}
func TestDiskWarnAlertsOncePerEpisode(t *testing.T) {
	f := newJobsFixture(t, "example-device")
	h := &hub{store: f.store, notifyCmd: "cat >/dev/null"}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	v := 85
	if e := f.store.DiskAlertReading(f.machine.id, "mount:fixture:warn", "warn", &v, 85, now); e != nil {
		t.Fatal(e)
	}
	items, _ := f.store.DiskAlertsList("")
	kind := "disk-alert:" + items[0].ID
	h.sendDiskAlerts(now)
	h.sendDiskAlerts(now.Add(6 * time.Hour))
	h.sendDiskAlerts(now.Add(24 * time.Hour))
	if n := notificationRows(t, h, kind); n != 1 {
		t.Fatal("warning repeated", n)
	}
}

func TestDiskNotificationFlappingUsesStableConditionThrottle(t *testing.T) {
	for _, severity := range []string{"critical", "warn"} {
		t.Run(severity, func(t *testing.T) {
			f := newJobsFixture(t, "example-device")
			h := &hub{store: f.store, notifyCmd: "cat >/dev/null"}
			now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
			key := "mount:flap:" + severity
			threshold := 93
			if severity == "warn" {
				threshold = 85
			}
			high := threshold
			low := threshold - 3
			for i := 0; i < 4; i++ {
				at := now.Add(time.Duration(i) * 10 * time.Minute)
				if e := f.store.DiskAlertReading(f.machine.id, key, severity, &high, threshold, at); e != nil {
					t.Fatal(e)
				}
				h.sendDiskAlerts(at)
				if e := f.store.DiskAlertReading(f.machine.id, key, severity, &low, threshold, at.Add(time.Minute)); e != nil {
					t.Fatal(e)
				}
				if e := f.store.DiskAlertReading(f.machine.id, key, severity, &low, threshold, at.Add(6*time.Minute)); e != nil {
					t.Fatal(e)
				}
				h.sendDiskAlerts(at.Add(7 * time.Minute))
			}
			items, _ := f.store.DiskAlertsList("")
			if len(items) != 4 {
				t.Fatal("episodes discarded", len(items))
			}
			sent := 0
			for _, a := range items {
				stats, e := f.store.NotifyKindStats("disk-alert:" + a.ID)
				if e != nil {
					t.Fatal(e)
				}
				if stats.HasSuccess {
					sent++
				}
			}
			if sent != 1 {
				t.Fatal("flapping generated repeated deliveries", sent)
			}
			window := 6 * time.Hour
			if severity == "warn" {
				window = 24 * time.Hour
			}
			if e := f.store.DiskAlertReading(f.machine.id, key, severity, &high, threshold, now.Add(window)); e != nil {
				t.Fatal(e)
			}
			h.sendDiskAlerts(now.Add(window))
			items, _ = f.store.DiskAlertsList("")
			sent = 0
			for _, a := range items {
				stats, _ := f.store.NotifyKindStats("disk-alert:" + a.ID)
				if stats.HasSuccess {
					sent++
				}
			}
			if sent != 2 {
				t.Fatal("stable cooldown never reopened", sent)
			}
		})
	}
}

func acknowledgeDiskAlert(t *testing.T, st *store.Store, id string) {
	t.Helper()
	admin := store.AuditEntry{AuthSubject: "human-admin", AuthMethod: operatorauth.AuthMethodLocalAccountSession,
		AuthCapability: "admin", AuthDecision: string(operatorauth.Authorized)}
	req := store.DiskAlertAckRequest{ID: id, Reason: "Volume is being replaced on Friday"}
	preview, err := st.DiskAlertAcknowledge(req, false, "", admin)
	if err != nil {
		t.Fatal(err)
	}
	req.ExpiresAt, req.PreviewDigest = preview.ExpiresAt, preview.PreviewDigest
	if _, err := st.DiskAlertAcknowledge(req, true, "acknowledge-"+id, admin); err != nil {
		t.Fatal(err)
	}
}

// Acknowledging a critical alert ends its six-hour repeat. The alert stays
// open, its recovery is still announced, and the next episode starts over.
func TestAcknowledgingACriticalDiskAlertEndsItsRepeat(t *testing.T) {
	f := newJobsFixture(t, "example-device")
	h := &hub{store: f.store, notifyCmd: "cat >/dev/null"}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	const key = "mount:fixture:critical"
	reading := func(percent int, at time.Time) {
		t.Helper()
		if err := f.store.DiskAlertReading(f.machine.id, key, "critical", &percent, 93, at); err != nil {
			t.Fatal(err)
		}
	}
	openAlert := func() store.DiskAlert {
		t.Helper()
		items, err := f.store.DiskAlertsList("")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range items {
			if a.ClearedAt == nil {
				return a
			}
		}
		t.Fatal("no open alert")
		return store.DiskAlert{}
	}

	reading(93, now)
	first := openAlert()
	kind := "disk-alert:" + first.ID
	h.sendDiskAlerts(now)
	h.sendDiskAlerts(now.Add(6 * time.Hour))
	if n := notificationRows(t, h, kind); n != 2 {
		t.Fatalf("sent %d times before the acknowledgement, want the first delivery and one repeat", n)
	}

	acknowledgeDiskAlert(t, f.store, first.ID)
	for _, hours := range []time.Duration{12, 18, 24, 72} {
		h.sendDiskAlerts(now.Add(hours * time.Hour))
	}
	if n := notificationRows(t, h, kind); n != 2 {
		t.Fatalf("an acknowledged alert was sent %d more times", n-2)
	}
	if a := openAlert(); a.ID != first.ID || a.AcknowledgedAt == nil {
		t.Fatalf("the acknowledged alert is no longer the open one: %+v", a)
	}

	reading(90, now.Add(73*time.Hour))
	reading(90, now.Add(73*time.Hour+5*time.Minute))
	h.sendDiskAlerts(now.Add(74 * time.Hour))
	h.sendDiskAlerts(now.Add(75 * time.Hour))
	if n := notificationRows(t, h, kind+":recovery"); n != 1 {
		t.Fatalf("recovery of the acknowledged alert was sent %d times, want once", n)
	}

	reading(95, now.Add(90*time.Hour))
	second := openAlert()
	if second.ID == first.ID || second.AcknowledgedAt != nil {
		t.Fatalf("the next episode carries the earlier acknowledgement: %+v", second)
	}
	h.sendDiskAlerts(now.Add(90 * time.Hour))
	h.sendDiskAlerts(now.Add(96 * time.Hour))
	if n := notificationRows(t, h, "disk-alert:"+second.ID); n != 2 {
		t.Fatalf("the next episode was sent %d times, want the first delivery and one repeat", n)
	}
}

// The message for an alert that will come back says what stops it.
func TestCriticalDiskAlertMessageSaysWhatEndsTheRepeat(t *testing.T) {
	f := newJobsFixture(t, "example-device")
	h := &hub{store: f.store, notifyCmd: "cat >/dev/null"}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	critical, warn := 93, 85
	if err := f.store.DiskAlertReading(f.machine.id, "mount:fixture:critical", "critical", &critical, 93, now); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DiskAlertReading(f.machine.id, "mount:fixture:warn", "warn", &warn, 85, now); err != nil {
		t.Fatal(err)
	}
	h.sendDiskAlerts(now)
	bodies := map[string]string{}
	rows, err := f.store.DB().Query(`SELECT a.severity,n.body FROM notifications n JOIN disk_alerts a ON n.kind='disk-alert:'||a.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var severity, body string
		if err := rows.Scan(&severity, &body); err != nil {
			t.Fatal(err)
		}
		bodies[severity] = body
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	const repeat = "Sent again every six hours until acknowledged or cleared."
	if len(bodies) != 2 || !strings.HasSuffix(bodies["critical"], "\n"+repeat) || strings.Contains(bodies["warn"], repeat) {
		t.Fatalf("messages = %q", bodies)
	}
}

// An alert acknowledged before its first delivery is sent once, and the
// message does not promise a repeat.
func TestADiskAlertAcknowledgedBeforeItsFirstDeliveryIsSentOnce(t *testing.T) {
	f := newJobsFixture(t, "example-device")
	h := &hub{store: f.store, notifyCmd: "cat >/dev/null"}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	critical := 93
	if err := f.store.DiskAlertReading(f.machine.id, "mount:fixture:critical", "critical", &critical, 93, now); err != nil {
		t.Fatal(err)
	}
	items, err := f.store.DiskAlertsList("")
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	acknowledgeDiskAlert(t, f.store, items[0].ID)
	for _, hours := range []time.Duration{0, 6, 12, 24} {
		h.sendDiskAlerts(now.Add(hours * time.Hour))
	}
	rows, err := f.store.DB().Query(`SELECT body FROM notifications WHERE kind=?`, "disk-alert:"+items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var bodies []string
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, body)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 || strings.Contains(bodies[0], "Sent again") {
		t.Fatalf("messages = %q, want one without the promise of a repeat", bodies)
	}
}
