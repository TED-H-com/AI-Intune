package store

import (
	"database/sql"
	"errors"
	"testing"
	"time"
)

func recordHubStart(t *testing.T, s *Store, listeningSince, downFrom time.Time) {
	t.Helper()
	if err := s.RecordHubStart(listeningSince, downFrom); err != nil {
		t.Fatalf("record hub start: %v", err)
	}
}

func wantNoHubStop(t *testing.T, d Detail) {
	t.Helper()
	if !d.Facts.HubDownFrom.IsZero() || !d.Facts.HubListeningSince.IsZero() {
		t.Fatalf("hub stop window = %s to %s, want none",
			d.Facts.HubDownFrom.Format(time.RFC3339), d.Facts.HubListeningSince.Format(time.RFC3339))
	}
}

// Defect: after the Hub itself stopped and restarted, devices whose check-ins
// failed only because the Hub was down were marked Unreachable. The deadline
// now restarts from when the Hub listened again.
func TestADeviceThatCouldNotCheckInWhileTheHubWasDownIsNotUnreachable(t *testing.T) {
	s := newTestStore(t)
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	id := mustEnroll(t, s, "sample-waiting", checkin.Add(-time.Hour))
	checkinWithSettings(t, s, id, "", checkin)
	recordHubStart(t, s, checkin.Add(16*time.Minute), checkin.Add(time.Minute))

	back := detailAt(t, s, id, checkin.Add(17*time.Minute))
	wantReachable(t, back)
	if !back.Facts.HubDownFrom.Equal(checkin.Add(time.Minute)) ||
		!back.Facts.HubListeningSince.Equal(checkin.Add(16*time.Minute)) {
		t.Fatalf("hub stop window = %s to %s, want %s to %s",
			back.Facts.HubDownFrom.Format(time.RFC3339), back.Facts.HubListeningSince.Format(time.RFC3339),
			checkin.Add(time.Minute).Format(time.RFC3339), checkin.Add(16*time.Minute).Format(time.RFC3339))
	}
	wantReachable(t, detailAt(t, s, id, checkin.Add(16*time.Minute+3*time.Minute+30*time.Second)))
	wantUnreachable(t, detailAt(t, s, id, checkin.Add(16*time.Minute+3*time.Minute+31*time.Second)),
		"No check-in since 17:47 UTC; unreachable since 18:06 UTC")
}

// A device whose deadline ran out before the Hub stopped was already
// unreachable, and stays unreachable since its own deadline.
func TestADeviceUnreachableBeforeTheHubStoppedKeepsItsOwnDeadline(t *testing.T) {
	s := newTestStore(t)
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	id := mustEnroll(t, s, "sample-gone", checkin.Add(-time.Hour))
	checkinWithSettings(t, s, id, "", checkin.Add(-10*time.Minute))
	recordHubStart(t, s, checkin.Add(16*time.Minute), checkin.Add(time.Minute))

	wantUnreachable(t, detailAt(t, s, id, checkin.Add(17*time.Minute)),
		"No check-in since 17:37 UTC; unreachable since 17:40 UTC")
}

// The stop counts only when both ends are recorded and readable, the stop
// began before the restart, and the judgement is made after the restart.
func TestAHubStopCountsOnlyWithBothEndsInOrder(t *testing.T) {
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, s *Store)
		at      time.Duration
	}{
		{"no recorded start", func(t *testing.T, s *Store) {}, 17 * time.Minute},
		{"first start", func(t *testing.T, s *Store) {
			recordHubStart(t, s, checkin.Add(16*time.Minute), time.Time{})
		}, 17 * time.Minute},
		{"stop after the restart", func(t *testing.T, s *Store) {
			recordHubStart(t, s, checkin.Add(16*time.Minute), checkin.Add(20*time.Minute))
		}, 17 * time.Minute},
		{"stop at the restart", func(t *testing.T, s *Store) {
			recordHubStart(t, s, checkin.Add(16*time.Minute), checkin.Add(16*time.Minute))
		}, 17 * time.Minute},
		{"unreadable stop", func(t *testing.T, s *Store) {
			recordHubStart(t, s, checkin.Add(16*time.Minute), checkin.Add(time.Minute))
			setMeta(t, s, hubDownFromKey, "yesterday")
		}, 17 * time.Minute},
		{"unreadable restart", func(t *testing.T, s *Store) {
			recordHubStart(t, s, checkin.Add(16*time.Minute), checkin.Add(time.Minute))
			setMeta(t, s, hubListeningSinceKey, "soon")
		}, 17 * time.Minute},
		{"judged before the restart", func(t *testing.T, s *Store) {
			recordHubStart(t, s, checkin.Add(16*time.Minute), checkin.Add(time.Minute))
		}, 10 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			id := mustEnroll(t, s, "sample-default", checkin.Add(-time.Hour))
			checkinWithSettings(t, s, id, "", checkin)
			tc.prepare(t, s)

			d := detailAt(t, s, id, checkin.Add(tc.at))
			wantNoHubStop(t, d)
			wantUnreachable(t, d, "No check-in since 17:47 UTC; unreachable since 17:50 UTC")
		})
	}
}

func setMeta(t *testing.T, s *Store, key, value string) {
	t.Helper()
	if _, err := s.DB().Exec(`UPDATE schema_meta SET value=? WHERE key=?`, value, key); err != nil {
		t.Fatalf("set %s: %v", key, err)
	}
}

func readMeta(t *testing.T, s *Store, key string) (string, bool) {
	t.Helper()
	var value string
	err := s.DB().QueryRow(`SELECT value FROM schema_meta WHERE key=?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	return value, true
}

// RecordHubStart writes both ends, and a start with no earlier run removes the
// stop an older run left.
func TestRecordHubStartReplacesBothEnds(t *testing.T) {
	s := newTestStore(t)
	start := time.Date(2026, 12, 27, 18, 3, 10, 0, time.UTC)
	recordHubStart(t, s, start, start.Add(-15*time.Minute))
	if v, ok := readMeta(t, s, hubListeningSinceKey); !ok || v != "2026-12-27T18:03:10Z" {
		t.Fatalf("hub_listening_since = %q, %v", v, ok)
	}
	if v, ok := readMeta(t, s, hubDownFromKey); !ok || v != "2026-12-27T17:48:10Z" {
		t.Fatalf("hub_down_from = %q, %v", v, ok)
	}

	recordHubStart(t, s, start.Add(time.Hour), time.Time{})
	if v, ok := readMeta(t, s, hubListeningSinceKey); !ok || v != "2026-12-27T19:03:10Z" {
		t.Fatalf("hub_listening_since = %q, %v", v, ok)
	}
	if v, ok := readMeta(t, s, hubDownFromKey); ok {
		t.Fatalf("hub_down_from = %q after a start with no earlier run", v)
	}
}
