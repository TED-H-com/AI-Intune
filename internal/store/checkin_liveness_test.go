package store

import (
	"context"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// wantNoOfflineNotice fails when a sweep at at would send an offline notice
// (recovery false) or a recovery notice (recovery true) for the machine.
func wantNoOfflineNotice(t *testing.T, s *Store, at time.Time, recovery bool) {
	t.Helper()
	sends, err := s.ClaimOfflineAlerts(at)
	if err != nil {
		t.Fatal(err)
	}
	for _, send := range sends {
		ok, err := s.OfflineAlertEligible(send, at)
		if err != nil {
			t.Fatal(err)
		}
		if ok && send.Recovery == recovery {
			t.Fatalf("sweep at %s sends %s (recovery %v)", at.Format("15:04:05"), send.Kind, send.Recovery)
		}
	}
}

func recordHealthyCheckin(t *testing.T, s *Store, id, digest string, at time.Time) {
	t.Helper()
	hb := healthyCheckin(at)
	hb.SettingsDigest = digest
	if err := s.RecordCheckin(id, hb, at); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordObservation(id, healthyBatch(at), at); err != nil {
		t.Fatal(err)
	}
}

// Defect: a device answered a 3600 s policy at its check-in sleeps for that
// interval. When the operator reassigned a two-minute policy before its next
// check-in, the Hub judged it by the two-minute policy, marked it Unreachable
// and sent an offline notice. The Hub now judges it by the settings it was
// answered with until its next check-in.
func TestAReassignmentAfterTheAnswerDoesNotShortenTheDevicesDeadline(t *testing.T) {
	s := newTestStore(t)
	t0 := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	id := mustEnroll(t, s, "sample-revert", t0.Add(-time.Hour))
	def := settingpolicy.MustDigest(settingpolicy.Defaults())
	recordHealthyCheckin(t, s, id, def, t0)
	slow := publishSetting(t, s, "slow", 0, settingsAt(3600, 3600), "p1")
	brisk := publishSetting(t, s, "brisk", 0, settingsAt(120, 900), "p2")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "slow", slow.Revision, "a1")

	t1 := t0.Add(2 * time.Minute)
	hb := healthyCheckin(t1)
	hb.SettingsDigest = def
	answer, err := s.RecordCheckinAnswer(id, hb, t1)
	if err != nil || answer.Digest != slow.Digest || answer.Settings.CheckinIntervalSeconds != 3600 || answer.ResolveErr != nil {
		t.Fatalf("answer = %+v, %v; want the 3600 s policy", answer, err)
	}
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "brisk", brisk.Revision, "a2")

	deadline := t1.Add(time.Hour + 786*time.Second)
	if d := detailAt(t, s, id, t1.Add(10*time.Minute)); d.State == state.Unreachable ||
		!state.CheckinDeadline(d.Facts).Equal(deadline) {
		t.Fatalf("ten minutes after the answer: %s %q, deadline %s; want reachable until %s",
			d.State, d.Reason, state.CheckinDeadline(d.Facts).Format("15:04:05"), deadline.Format("15:04:05"))
	}
	wantNoOfflineNotice(t, s, t1.Add(14*time.Minute), false)
	wantReachable(t, detailAt(t, s, id, deadline))
	wantUnreachable(t, detailAt(t, s, id, deadline.Add(time.Second)),
		"No check-in since 17:02 UTC; unreachable since 18:15 UTC")
}

// Defect: a device silent since its last check-in on the two-minute default
// read Online again, with a recovery notice, once the operator assigned it a
// slower policy it never received. Its deadline now stays where its last
// answer put it.
func TestASlowerAssignmentDoesNotReviveASilentDevice(t *testing.T) {
	s := newTestStore(t)
	t0 := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	id := mustEnroll(t, s, "sample-dead", t0.Add(-time.Hour))
	recordHealthyCheckin(t, s, id, settingpolicy.MustDigest(settingpolicy.Defaults()), t0)
	if sends, err := s.ClaimOfflineAlerts(t0.Add(4 * time.Minute)); err != nil || len(sends) != 0 {
		t.Fatalf("first sweep: %+v %v", sends, err)
	}
	sends, err := s.ClaimOfflineAlerts(t0.Add(14 * time.Minute))
	if err != nil || len(sends) != 1 || sends[0].Recovery {
		t.Fatalf("offline notice: %+v %v", sends, err)
	}
	if err := s.FinishOfflineAlert(sends[0], true); err != nil {
		t.Fatal(err)
	}

	slow := publishSetting(t, s, "slow", 0, settingsAt(3600, 3600), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "slow", slow.Revision, "a1")
	at := t0.Add(20 * time.Minute)
	wantUnreachable(t, detailAt(t, s, id, at), "No check-in since 17:00 UTC; unreachable since 17:03 UTC")
	wantNoOfflineNotice(t, s, at, true)
}

// A check-in recorded without its answer, as an earlier Hub recorded them,
// is judged by the settings the Hub assigns now.
func TestACheckinWithoutARecordedAnswerUsesTheAssignedInterval(t *testing.T) {
	s := newTestStore(t)
	t0 := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	id := mustEnroll(t, s, "sample-earlier", t0.Add(-time.Hour))
	recordHealthyCheckin(t, s, id, settingpolicy.MustDigest(settingpolicy.Defaults()), t0)
	if _, err := s.DB().Exec(`DELETE FROM machine_checkin_answer WHERE machine_id=?`, id); err != nil {
		t.Fatal(err)
	}
	slow := publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "slow", slow.Revision, "a1")
	d := detailAt(t, s, id, t0.Add(time.Minute))
	if d.Facts.CheckinInterval != 10*time.Minute {
		t.Fatalf("interval without a recorded answer = %s, want the assigned 10m", d.Facts.CheckinInterval)
	}

	// An answer recorded for an earlier check-in does not belong to a later one.
	recordHealthyCheckin(t, s, id, slow.Digest, t0.Add(2*time.Minute))
	if _, err := s.DB().Exec(`UPDATE machine_checkin_answer SET sent_at=? WHERE machine_id=?`,
		fmtTime(t0), id); err != nil {
		t.Fatal(err)
	}
	fast := publishSetting(t, s, "fast", 0, settingsAt(60, 600), "p2")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "fast", fast.Revision, "a2")
	if d := detailAt(t, s, id, t0.Add(3*time.Minute)); d.Facts.CheckinInterval != 10*time.Minute {
		t.Fatalf("interval with another check-in's answer = %s, want the reported 10m", d.Facts.CheckinInterval)
	}
}

// Defect: two quick Hub restarts forgot the first stop, and a device that
// could not check in while the Hub was down read Unreachable five seconds
// after the second restart, with an offline notice due.
func TestASecondQuickRestartKeepsTheFirstStop(t *testing.T) {
	s := newTestStore(t)
	t0 := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	id := mustEnroll(t, s, "sample-restarts", t0.Add(-time.Hour))
	recordHealthyCheckin(t, s, id, settingpolicy.MustDigest(settingpolicy.Defaults()), t0)
	recordHubStart(t, s, t0.Add(20*time.Minute), t0.Add(30*time.Second))
	recordHubStart(t, s, t0.Add(21*time.Minute), t0.Add(20*time.Minute+35*time.Second))

	at := t0.Add(21*time.Minute + 5*time.Second)
	wantReachable(t, detailAt(t, s, id, at))
	wantNoOfflineNotice(t, s, at, false)
	deadline := t0.Add(21*time.Minute + 3*time.Minute + 30*time.Second)
	wantReachable(t, detailAt(t, s, id, deadline))
	wantUnreachable(t, detailAt(t, s, id, deadline.Add(time.Second)),
		"No check-in since 17:00 UTC; unreachable since 17:24 UTC")
}

// Defect: the agent waits its interval plus up to a fifth of it, but the
// deadline added a fixed 90 seconds. A healthy hourly device read Unreachable
// for minutes between check-ins, with an offline notice due. The grace now
// grows with the interval.
func TestAJitteredHourlyCheckinIsNotUnreachable(t *testing.T) {
	s := newTestStore(t)
	t0 := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	id := mustEnroll(t, s, "sample-hourly", t0.Add(-time.Hour))
	hourly := publishSetting(t, s, "hourly", 0, settingsAt(3600, 3600), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "hourly", hourly.Revision, "a1")
	recordHealthyCheckin(t, s, id, hourly.Digest, t0)

	latest := t0.Add(72 * time.Minute)
	for _, at := range []time.Time{t0.Add(3700 * time.Second), latest} {
		wantReachable(t, detailAt(t, s, id, at))
		wantNoOfflineNotice(t, s, at, false)
	}
	deadline := latest.Add(66 * time.Second)
	wantReachable(t, detailAt(t, s, id, deadline))
	wantUnreachable(t, detailAt(t, s, id, deadline.Add(time.Second)),
		"No check-in since 17:00 UTC; unreachable since 18:13 UTC")
}

// The answer row belongs to one check-in. When retention removes that
// check-in, for example after a Hub that records no answers wrote the newer
// ones, the answer goes with it and the device is judged by the settings
// assigned now.
func TestTheAnswerGoesWithItsCheckin(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	id := mustEnroll(t, s, "answered", now.Add(-60*24*time.Hour))
	checkinAt(t, s, id, now.Add(-30*24*time.Hour))
	newer := fmtTime(now.Add(-time.Minute))
	if _, err := s.db.Exec(`INSERT INTO machine_checkins (machine_id, sent_at, received_at) VALUES (?,?,?)`,
		id, newer, newer); err != nil {
		t.Fatal(err)
	}
	if n := rowsFor(t, s, "machine_checkin_answer", id); n != 1 {
		t.Fatalf("answer rows before retention = %d, want 1", n)
	}
	if _, err := s.Prune(now, DefaultRetention(), false); err != nil {
		t.Fatal(err)
	}
	if n := rowsFor(t, s, "machine_checkins", id); n != 1 {
		t.Fatalf("check-ins after retention = %d, want the newest one", n)
	}
	if n := rowsFor(t, s, "machine_checkin_answer", id); n != 0 {
		t.Fatalf("answer rows after retention removed their check-in = %d, want 0", n)
	}
}

// An answer belongs to the check-in it answered. A later check-in written
// without one, for example by a Hub that records no answers, is judged by the
// settings assigned now and the ones it reported, not by the earlier
// check-in's slower answer: in the verdict, in the queued sign-in's schedule
// and in the trust an observation puts in the check-in.
func TestAnEarlierCheckinsAnswerDoesNotHoldALaterCheckin(t *testing.T) {
	s := newTestStore(t)
	t0 := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	id := mustEnroll(t, s, "sample-answered-earlier", t0.Add(-time.Hour))
	slow := publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "slow", slow.Revision, "a1")
	defaults := settingpolicy.MustDigest(settingpolicy.Defaults())
	recordHealthyCheckin(t, s, id, defaults, t0)
	fast := publishSetting(t, s, "fast", 0, settingsAt(60, 600), "p2")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "fast", fast.Revision, "a2")
	later := t0.Add(2 * time.Minute)
	if _, err := s.DB().Exec(`INSERT INTO machine_checkins
 (machine_id, sent_at, received_at, clock_skew_seconds, settings_digest) VALUES (?,?,?,0,?)`,
		id, fmtTime(later), fmtTime(later), defaults); err != nil {
		t.Fatal(err)
	}

	// The reported two minutes outlast the assigned 60 s: unreachable 210 s
	// after the later check-in.
	at := later.Add(4 * time.Minute)
	wantUnreachable(t, detailAt(t, s, id, at), "No check-in since 17:02 UTC; unreachable since 17:05 UTC")
	schedule, ok, err := s.NextCheckin(id, at)
	if deadline := later.Add(210 * time.Second); err != nil || !ok || !schedule.Deadline.Equal(deadline) {
		t.Fatalf("next check-in = %+v, %v, %v; want the deadline %s", schedule, ok, err, deadline.Format(time.RFC3339))
	}
	tx, err := s.beginWrite(context.Background(), "test_trusted_checkin")
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, trusted, err := latestTrustedCheckinTx(tx, id, at); err != nil || trusted {
		t.Fatalf("check-in trusted 4 minutes after the later check-in: %v, %v", trusted, err)
	}
}

// The answer row carries the Hub's receipt time of the check-in it answered,
// never the device's clock, so the data page can place it.
func TestTheAnswerCarriesTheHubsReceiptTime(t *testing.T) {
	s := newTestStore(t)
	received := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	id := mustEnroll(t, s, "sample-skewed", received.Add(-time.Hour))
	hb := healthyCheckin(received.Add(time.Hour))
	if err := s.RecordCheckin(id, hb, received); err != nil {
		t.Fatal(err)
	}
	var sentAt, receivedAt string
	if err := s.DB().QueryRow(`SELECT sent_at, received_at FROM machine_checkin_answer WHERE machine_id=?`, id).
		Scan(&sentAt, &receivedAt); err != nil {
		t.Fatal(err)
	}
	if sentAt != fmtTime(received.Add(time.Hour)) || receivedAt != fmtTime(received) {
		t.Fatalf("answer sent_at=%s received_at=%s, want the device's %s and the Hub's %s",
			sentAt, receivedAt, fmtTime(received.Add(time.Hour)), fmtTime(received))
	}
}
