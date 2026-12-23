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

// A delivery failure is an attempt that keeps failing while a delivery is
// still owed. An acknowledged alert that was delivered once is owed none: the
// failed repeat it leaves behind does not open the warning, and closes one
// that opened before the acknowledgement. An alert that was never delivered is
// still owed its one delivery after the acknowledgement.
func TestAFailedRepeatOfAnAcknowledgedDiskAlertIsNotADeliveryFailure(t *testing.T) {
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	const key = "mount:fixture:critical"
	open := func(t *testing.T, f jobsFixture) store.DiskAlert {
		t.Helper()
		items, err := f.store.DiskAlertsList("")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range items {
			if a.ClearedAt == nil && a.ConditionKey == key {
				return a
			}
		}
		t.Fatal("no open critical alert")
		return store.DiskAlert{}
	}
	warningOpen := func(t *testing.T, f jobsFixture) bool {
		t.Helper()
		items, err := f.store.DiskAlertsList("")
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range items {
			if a.ClearedAt == nil && a.ConditionKey == "delivery-failed:"+key {
				return true
			}
		}
		return false
	}
	// reconcile is what each disk report does for every open critical alert.
	reconcile := func(t *testing.T, f jobsFixture, at time.Time) {
		t.Helper()
		if err := f.store.DiskCriticalDeliveryWarning(f.machine.id, open(t, f), at); err != nil {
			t.Fatal(err)
		}
	}
	start := func(t *testing.T) (jobsFixture, *hub) {
		t.Helper()
		f := newJobsFixture(t, "example-device")
		critical := 93
		if err := f.store.DiskAlertReading(f.machine.id, key, "critical", &critical, 93, now); err != nil {
			t.Fatal(err)
		}
		return f, &hub{store: f.store, notifyCmd: "cat >/dev/null"}
	}

	t.Run("acknowledged after the repeat failed", func(t *testing.T) {
		f, h := start(t)
		h.sendDiskAlerts(now)
		h.notifyCmd = "exit 1"
		repeat := now.Add(6 * time.Hour)
		h.sendDiskAlerts(repeat)
		kind := "disk-alert:" + open(t, f).ID
		if n := notificationRows(t, h, kind); n != 2 {
			t.Fatalf("notification rows = %d, want the delivery and the failed repeat", n)
		}
		reconcile(t, f, repeat.Add(20*time.Minute))
		if !warningOpen(t, f) {
			t.Fatal("a repeat that is owed and has failed for 20 minutes opened no delivery warning")
		}
		acknowledgeDiskAlert(t, f.store, open(t, f).ID)
		for _, minutes := range []time.Duration{30, 35, 40} {
			reconcile(t, f, repeat.Add(minutes*time.Minute))
		}
		if warningOpen(t, f) {
			t.Fatal("the delivery warning of an acknowledged, delivered alert stayed open")
		}
		h.sendDiskAlerts(repeat.Add(12 * time.Hour))
		reconcile(t, f, repeat.Add(12*time.Hour))
		if n := notificationRows(t, h, kind); n != 2 || warningOpen(t, f) {
			t.Fatalf("after the acknowledgement: rows = %d, delivery warning open = %t", n, warningOpen(t, f))
		}
	})

	t.Run("acknowledged before the warning could open", func(t *testing.T) {
		f, h := start(t)
		h.sendDiskAlerts(now)
		h.notifyCmd = "exit 1"
		repeat := now.Add(6 * time.Hour)
		h.sendDiskAlerts(repeat)
		acknowledgeDiskAlert(t, f.store, open(t, f).ID)
		for _, minutes := range []time.Duration{20, 60, 600} {
			reconcile(t, f, repeat.Add(minutes*time.Minute))
			if warningOpen(t, f) {
				t.Fatalf("delivery warning opened %d minutes after a failed repeat nobody is owed", minutes)
			}
		}
	})

	// A sender reads its batch, sends, and reconciles each alert afterwards
	// with the copy it read. An acknowledgement that lands in between counts.
	t.Run("acknowledged after the caller read the alert", func(t *testing.T) {
		f, h := start(t)
		h.sendDiskAlerts(now)
		h.notifyCmd = "exit 1"
		repeat := now.Add(6 * time.Hour)
		h.sendDiskAlerts(repeat)
		read := open(t, f)
		acknowledgeDiskAlert(t, f.store, read.ID)
		if read.AcknowledgedAt != nil {
			t.Fatal("the copy read before the acknowledgement carries it")
		}
		if err := f.store.DiskCriticalDeliveryWarning(f.machine.id, read, repeat.Add(20*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if warningOpen(t, f) {
			t.Fatal("delivery warning opened for an alert acknowledged after the caller read it")
		}
	})

	t.Run("acknowledged and never delivered", func(t *testing.T) {
		f, h := start(t)
		h.notifyCmd = "exit 1"
		h.sendDiskAlerts(now)
		acknowledgeDiskAlert(t, f.store, open(t, f).ID)
		reconcile(t, f, now.Add(20*time.Minute))
		if !warningOpen(t, f) {
			t.Fatal("an alert that was never delivered is owed its delivery: the warning must open")
		}
	})
}
