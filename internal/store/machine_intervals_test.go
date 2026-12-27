package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// detailAt is what a device page reads at one instant: the facts the Hub
// collected and the verdict it derived from them.
func detailAt(t *testing.T, s *Store, machineID string, at time.Time) Detail {
	t.Helper()
	d, err := s.Detail(machineID, at)
	if err != nil {
		t.Fatalf("detail at %s: %v", at.Format(time.RFC3339), err)
	}
	return d
}

func wantIntervals(t *testing.T, d Detail, checkin, observation time.Duration) {
	t.Helper()
	if d.Facts.CheckinInterval != checkin || d.Facts.ObservationInterval != observation {
		t.Fatalf("intervals = check-in %v, observation %v; want %v, %v",
			d.Facts.CheckinInterval, d.Facts.ObservationInterval, checkin, observation)
	}
}

func wantReachable(t *testing.T, d Detail) {
	t.Helper()
	if d.State == state.Unreachable {
		t.Fatalf("%s: Unreachable (%s)", d.Now.Format(time.RFC3339), d.Reason)
	}
}

func wantUnreachable(t *testing.T, d Detail, reason string) {
	t.Helper()
	if d.State != state.Unreachable || d.Reason != reason {
		t.Fatalf("%s: state %s, reason %q; want Unreachable, %q",
			d.Now.Format(time.RFC3339), d.State, d.Reason, reason)
	}
}

// Defect: a device assigned a 600 s check-in was Unreachable 3.5 minutes after
// every check-in. It is now held to its own interval plus the grace, which
// covers its 120 s of jitter: 186 s.
func TestAnAssigned600SecondCheckinIsUnreachableOnlyAfterItsOwnInterval(t *testing.T) {
	s := newTestStore(t)
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	id := mustEnroll(t, s, "sample-slow", checkin.Add(-time.Hour))
	slow := publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "slow", slow.Revision, "a1")
	checkinWithSettings(t, s, id, slow.Digest, checkin)

	quiet := detailAt(t, s, id, checkin.Add(9*time.Minute))
	wantIntervals(t, quiet, 10*time.Minute, 30*time.Minute)
	wantReachable(t, quiet)
	deadline := checkin.Add(13*time.Minute + 6*time.Second)
	if got := state.CheckinDeadline(quiet.Facts); !got.Equal(deadline) {
		t.Fatalf("CheckinDeadline = %s, want %s", got.Format(time.RFC3339), deadline.Format(time.RFC3339))
	}
	wantReachable(t, detailAt(t, s, id, deadline))
	wantUnreachable(t, detailAt(t, s, id, deadline.Add(time.Second)),
		"No check-in since 17:47 UTC; unreachable since 18:00 UTC")
}

// The Hub has assigned 600 s, but the device's latest check-in still reports
// the defaults it ran before it picked the new settings up.
func TestADeviceSwitchingToASlowerCheckinKeepsTheSlowerInterval(t *testing.T) {
	s := newTestStore(t)
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	id := mustEnroll(t, s, "sample-switching", checkin.Add(-time.Hour))
	slow := publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "slow", slow.Revision, "a1")
	checkinWithSettings(t, s, id, settingpolicy.MustDigest(settingpolicy.Defaults()), checkin)

	d := detailAt(t, s, id, checkin.Add(9*time.Minute))
	wantIntervals(t, d, 10*time.Minute, 30*time.Minute)
	wantReachable(t, d)
}

// The Hub has assigned a faster check-in, but the device's latest check-in
// still reports the product defaults, so it is held to the default interval
// until it reports the new settings.
func TestADeviceSwitchingToAFasterCheckinKeepsTheDefaultIntervalUntilItReports(t *testing.T) {
	s := newTestStore(t)
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	id := mustEnroll(t, s, "sample-faster", checkin.Add(-time.Hour))
	fast := publishSetting(t, s, "fast", 0, settingsAt(60, 300), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "fast", fast.Revision, "a1")
	checkinWithSettings(t, s, id, settingpolicy.MustDigest(settingpolicy.Defaults()), checkin)

	d := detailAt(t, s, id, checkin.Add(3*time.Minute+30*time.Second))
	wantIntervals(t, d, 2*time.Minute, 10*time.Minute)
	wantReachable(t, d)
	wantUnreachable(t, detailAt(t, s, id, checkin.Add(3*time.Minute+31*time.Second)),
		"No check-in since 17:47 UTC; unreachable since 17:50 UTC")
}

// The device left the channel that assigned 600 s, so nothing is assigned now,
// but its latest check-in still reports the 600 s settings it runs until its
// next one.
func TestADeviceBackOnDefaultsKeepsTheIntervalItLastReported(t *testing.T) {
	s := newTestStore(t)
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	id := mustEnroll(t, s, "sample-leaving", checkin.Add(-time.Hour))
	slow := publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
	setChannel(t, s, id, "canary")
	assignSetting(t, s, settingpolicy.ScopeChannel, "canary", "slow", slow.Revision, "a1")
	checkinWithSettings(t, s, id, slow.Digest, checkin)
	setChannel(t, s, id, "stable")

	if got, err := s.ResolveMachineSettings(id); err != nil || got.Source != settingpolicy.SourceDefault {
		t.Fatalf("assigned settings = %+v, %v; want the product defaults", got, err)
	}
	d := detailAt(t, s, id, checkin.Add(9*time.Minute))
	wantIntervals(t, d, 10*time.Minute, 30*time.Minute)
	wantReachable(t, d)
}

// Moving a device from a 600 s policy to a 120 s one keeps 600 s until the
// device reports the new settings, and only then holds it to 120 s.
func TestAMoveToAFasterPolicyCountsTheOldIntervalUntilTheDeviceReportsTheNewOne(t *testing.T) {
	s := newTestStore(t)
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	id := mustEnroll(t, s, "sample-moving", checkin.Add(-time.Hour))
	slow := publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
	brisk := publishSetting(t, s, "brisk", 0, settingsAt(120, 900), "p2")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "slow", slow.Revision, "a1")
	checkinWithSettings(t, s, id, slow.Digest, checkin)
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "brisk", brisk.Revision, "a2")

	d := detailAt(t, s, id, checkin.Add(9*time.Minute))
	wantIntervals(t, d, 10*time.Minute, 30*time.Minute)
	wantReachable(t, d)

	moved := checkin.Add(10 * time.Minute)
	checkinWithSettings(t, s, id, brisk.Digest, moved)
	wantIntervals(t, detailAt(t, s, id, moved.Add(time.Minute)), 2*time.Minute, 15*time.Minute)
	wantReachable(t, detailAt(t, s, id, moved.Add(3*time.Minute+30*time.Second)))
	wantUnreachable(t, detailAt(t, s, id, moved.Add(3*time.Minute+31*time.Second)),
		"No check-in since 17:57 UTC; unreachable since 18:00 UTC")
}

// A digest the Hub never published, or none at all, adds nothing to the
// product defaults.
func TestAnUnknownOrMissingReportedDigestKeepsTheDefaultInterval(t *testing.T) {
	for name, digest := range map[string]string{
		"unknown digest": "sha256:" + strings.Repeat("f", 64),
		"no digest":      "",
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
			id := mustEnroll(t, s, "sample-default", checkin.Add(-time.Hour))
			publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
			checkinWithSettings(t, s, id, digest, checkin)

			d := detailAt(t, s, id, checkin.Add(3*time.Minute+30*time.Second))
			wantIntervals(t, d, 2*time.Minute, 10*time.Minute)
			wantReachable(t, d)
			wantUnreachable(t, detailAt(t, s, id, checkin.Add(3*time.Minute+31*time.Second)),
				"No check-in since 17:47 UTC; unreachable since 17:50 UTC")
		})
	}
}

// An observation is normalised by the clock skew of a check-in that is still
// fresh, and fresh means the device's own check-in interval plus the grace.
func TestAnObservationTrustsACheckinThatIsFreshForTheDevicesOwnInterval(t *testing.T) {
	s := newTestStore(t)
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	id := mustEnroll(t, s, "sample-slow", checkin.Add(-time.Hour))
	slow := publishSetting(t, s, "slow", 0, settingsAt(600, 1800), "p1")
	assignSetting(t, s, settingpolicy.ScopeMachine, id, "slow", slow.Revision, "a1")
	if err := s.RecordCheckin(id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: checkin.Add(-time.Second),
		AgentVersion: "test", SettingsDigest: slow.Digest,
	}, checkin); err != nil {
		t.Fatalf("record checkin: %v", err)
	}

	for _, tc := range []struct {
		name    string
		age     time.Duration
		trusted bool
	}{
		{"9 min", 9 * time.Minute, true},
		{"12 min", 12 * time.Minute, true},
		{"at the deadline", 13*time.Minute + 6*time.Second, true},
		{"one second past the deadline", 13*time.Minute + 7*time.Second, false},
		{"14 min", 14 * time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := s.beginWrite(context.Background(), "test_trusted_checkin")
			if err != nil {
				t.Fatalf("begin: %v", err)
			}
			defer tx.Rollback()
			skew, trusted, err := latestTrustedCheckinTx(tx, id, checkin.Add(tc.age))
			if err != nil {
				t.Fatalf("latestTrustedCheckinTx: %v", err)
			}
			wantSkew := time.Duration(0)
			if tc.trusted {
				wantSkew = -time.Second
			}
			if trusted != tc.trusted || skew != wantSkew {
				t.Fatalf("check-in %v old: trusted %v, skew %v; want %v, %v",
					tc.age, trusted, skew, tc.trusted, wantSkew)
			}
		})
	}
}
