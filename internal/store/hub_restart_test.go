package store

import (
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
	if len(d.Facts.HubStops) != 0 {
		t.Fatalf("hub stops = %+v, want none", d.Facts.HubStops)
	}
}

func insertHubStop(t *testing.T, s *Store, listeningSince, downFrom string) {
	t.Helper()
	if _, err := s.DB().Exec(`INSERT INTO hub_stops (listening_since, down_from) VALUES (?, ?)`,
		listeningSince, downFrom); err != nil {
		t.Fatalf("insert hub stop: %v", err)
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
	if len(back.Facts.HubStops) != 1 || !back.Facts.HubStops[0].DownFrom.Equal(checkin.Add(time.Minute)) ||
		!back.Facts.HubStops[0].ListeningSince.Equal(checkin.Add(16*time.Minute)) {
		t.Fatalf("hub stops = %+v, want one from %s to %s", back.Facts.HubStops,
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
			insertHubStop(t, s, "2026-12-27T18:03:10Z", "yesterday")
		}, 17 * time.Minute},
		{"unreadable restart", func(t *testing.T, s *Store) {
			insertHubStop(t, s, "soon", "2026-12-27T17:48:10Z")
		}, 17 * time.Minute},
		{"stored stop after its restart", func(t *testing.T, s *Store) {
			insertHubStop(t, s, "2026-12-27T18:03:10Z", "2026-12-27T18:05:10Z")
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

func hubStopRows(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.DB().Query(`SELECT down_from || ' ' || listening_since FROM hub_stops ORDER BY listening_since`)
	if err != nil {
		t.Fatalf("read hub stops: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatalf("read hub stop: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read hub stops: %v", err)
	}
	return out
}

// RecordHubStart adds one stop per start that follows an earlier run, and
// keeps only the newest hubStopsKept stops.
func TestRecordHubStartKeepsTheNewestStops(t *testing.T) {
	s := newTestStore(t)
	start := time.Date(2026, 12, 27, 18, 3, 10, 0, time.UTC)
	recordHubStart(t, s, start, start.Add(-15*time.Minute))
	recordHubStart(t, s, start.Add(time.Hour), time.Time{})
	recordHubStart(t, s, start.Add(2*time.Hour), start.Add(2*time.Hour))
	if got := hubStopRows(t, s); len(got) != 1 || got[0] != "2026-12-27T17:48:10Z 2026-12-27T18:03:10Z" {
		t.Fatalf("hub stops = %q, want only the stop before 18:03:10", got)
	}

	for i := 1; i <= hubStopsKept+4; i++ {
		at := start.Add(time.Duration(i) * 10 * time.Minute)
		recordHubStart(t, s, at, at.Add(-time.Minute))
	}
	got := hubStopRows(t, s)
	if len(got) != hubStopsKept {
		t.Fatalf("kept %d hub stops, want %d", len(got), hubStopsKept)
	}
	oldest := start.Add(5 * 10 * time.Minute)
	if want := fmtTime(oldest.Add(-time.Minute)) + " " + fmtTime(oldest); got[0] != want {
		t.Fatalf("oldest kept stop = %q, want %q", got[0], want)
	}
}
