package state

import (
	"testing"
	"time"
)

// A check-in deadline that had not run out when the Hub went down restarts
// from the moment the Hub listened again. One that ran out before the Hub went
// down stays where it was, and so does one later than the restarted deadline.
// Stops apply oldest first, so a deadline carried past one stop is carried
// past the next stop that began before it ran out.
func TestCheckinDeadlineRestartsFromTheHubsRestart(t *testing.T) {
	checkin := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	stop := HubStop{DownFrom: checkin.Add(30 * time.Second), ListeningSince: checkin.Add(20 * time.Minute)}
	wait := CheckinInterval + UnreachableGrace
	for _, tc := range []struct {
		name     string
		last     time.Time
		interval time.Duration
		stops    []HubStop
		want     time.Time
	}{
		{"deadline after the stop", checkin, 0, []HubStop{stop}, stop.ListeningSince.Add(wait)},
		{"the device's own interval and grace count from the restart", checkin, 10 * time.Minute, []HubStop{stop},
			stop.ListeningSince.Add(10*time.Minute + 186*time.Second)},
		{"deadline before the stop", checkin.Add(-10 * time.Minute), 0, []HubStop{stop},
			checkin.Add(-10*time.Minute + wait)},
		{"deadline exactly at the stop", stop.DownFrom.Add(-wait), 0, []HubStop{stop}, stop.DownFrom},
		{"check-in after the restart", stop.ListeningSince.Add(time.Minute), 0, []HubStop{stop},
			stop.ListeningSince.Add(time.Minute + wait)},
		{"no recorded stop", checkin, 0, nil, checkin.Add(wait)},
		{"stop without a down time", checkin, 0, []HubStop{{ListeningSince: stop.ListeningSince}}, checkin.Add(wait)},
		{"stop without a restart", checkin, 0, []HubStop{{DownFrom: stop.DownFrom}}, checkin.Add(wait)},
		{"a stop without a down time before a recorded stop", checkin, 0,
			[]HubStop{{ListeningSince: checkin.Add(10 * time.Minute)}, stop}, stop.ListeningSince.Add(wait)},
		{"a stop whose down time is not before its restart", checkin, 0,
			[]HubStop{{DownFrom: checkin.Add(3 * time.Minute), ListeningSince: checkin.Add(2 * time.Minute)}},
			checkin.Add(wait)},
		{"a second quick restart carries the deadline again", checkin, 0, []HubStop{stop,
			{DownFrom: checkin.Add(20*time.Minute + 35*time.Second), ListeningSince: checkin.Add(21 * time.Minute)}},
			checkin.Add(21*time.Minute + wait)},
		{"a stop after the carried deadline ran out", checkin, 0, []HubStop{stop,
			{DownFrom: stop.ListeningSince.Add(wait), ListeningSince: checkin.Add(40 * time.Minute)}},
			stop.ListeningSince.Add(wait)},
		{"a stop before the check-in", checkin, 0, []HubStop{{DownFrom: checkin.Add(-time.Hour),
			ListeningSince: checkin.Add(-time.Minute)}}, checkin.Add(wait)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := Facts{EverCheckedIn: true, LastCheckinReceived: tc.last, CheckinInterval: tc.interval, HubStops: tc.stops}
			if got := CheckinDeadline(f); !got.Equal(tc.want) {
				t.Fatalf("CheckinDeadline = %s, want %s", got.Format(time.RFC3339), tc.want.Format(time.RFC3339))
			}
			if !IsReportingAt(f, tc.want) || IsReportingAt(f, tc.want.Add(time.Second)) {
				t.Fatalf("IsReportingAt does not turn false exactly after %s", tc.want.Format(time.RFC3339))
			}
		})
	}
}

// The agent waits its interval plus or minus a fifth of it. The grace keeps
// the default interval's 66 seconds beyond the latest jittered check-in on
// every interval, and stays 90 seconds on intervals up to the default.
func TestCheckinGraceCoversTheAgentsJitter(t *testing.T) {
	for _, tc := range []struct {
		interval, grace, dueBy time.Duration
	}{
		{30 * time.Second, 90 * time.Second, 36 * time.Second},
		{CheckinInterval, 90 * time.Second, 144 * time.Second},
		{10 * time.Minute, 186 * time.Second, 12 * time.Minute},
		{time.Hour, 786 * time.Second, 72 * time.Minute},
	} {
		if got := CheckinGrace(tc.interval); got != tc.grace {
			t.Errorf("CheckinGrace(%s) = %s, want %s", tc.interval, got, tc.grace)
		}
		last := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
		f := Facts{EverCheckedIn: true, LastCheckinReceived: last, CheckinInterval: tc.interval}
		if got := CheckinDueBy(f); !got.Equal(last.Add(tc.dueBy)) {
			t.Errorf("CheckinDueBy on %s = %s, want %s", tc.interval, got.Format(time.RFC3339), last.Add(tc.dueBy).Format(time.RFC3339))
		}
		if latest, deadline := last.Add(tc.interval+tc.interval/5), CheckinDeadline(f); deadline.Sub(latest) < 66*time.Second {
			t.Errorf("deadline on %s is %s after the latest jittered check-in, want at least 66s", tc.interval, deadline.Sub(latest))
		}
	}
	last := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	stopped := Facts{EverCheckedIn: true, LastCheckinReceived: last, CheckinInterval: time.Hour,
		HubStops: []HubStop{{DownFrom: last.Add(time.Minute), ListeningSince: last.Add(90 * time.Minute)}}}
	if got, want := CheckinDueBy(stopped), last.Add(90*time.Minute+72*time.Minute); !got.Equal(want) {
		t.Errorf("CheckinDueBy after a stop = %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
	}
}

// The verdict uses the same deadline: a device whose last check-in came a
// minute before the Hub stopped is Online a minute after the Hub returns, and
// unreachable from the restart plus its interval and grace.
func TestDeriveDoesNotCountTheHubsStopAgainstADevice(t *testing.T) {
	f := healthy()
	f.LastCheckinReceived = now.Add(-17 * time.Minute)
	f.HubStops = []HubStop{{DownFrom: now.Add(-16 * time.Minute), ListeningSince: now.Add(-time.Minute)}}
	if j := Derive(f); j.State != Online {
		t.Fatalf("a minute after the Hub returned: %s (%s), want Online", j.State, j.Reason)
	}

	f.Now = f.HubStops[0].ListeningSince.Add(CheckinInterval + UnreachableGrace)
	if j := Derive(f); j.State != Online {
		t.Fatalf("at the restarted deadline: %s (%s), want Online", j.State, j.Reason)
	}

	f.Now = f.Now.Add(time.Second)
	j := Derive(f)
	const want = "No check-in since 11:43 UTC; unreachable since 12:02 UTC"
	if j.State != Unreachable || j.Reason != want {
		t.Fatalf("one second past the restarted deadline: %s, %q; want Unreachable, %q", j.State, j.Reason, want)
	}
}

// An observation deadline that had not run out when the Hub went down
// restarts from the moment the Hub listened again, with the machine's own
// limit: two of its measurement intervals, never less than ObservationStale.
// One that ran out before the Hub went down stays where it was.
func TestObservationDeadlineRestartsFromTheHubsRestart(t *testing.T) {
	observed := time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)
	stop := HubStop{DownFrom: observed.Add(5 * time.Minute), ListeningSince: observed.Add(20 * time.Minute)}
	for _, tc := range []struct {
		name     string
		last     time.Time
		interval time.Duration
		stops    []HubStop
		want     time.Time
	}{
		{"deadline after the stop", observed, 0, []HubStop{stop}, stop.ListeningSince.Add(ObservationStale)},
		{"the device's own interval counts from the restart", observed, 15 * time.Minute, []HubStop{stop},
			stop.ListeningSince.Add(30 * time.Minute)},
		{"deadline before the stop", observed.Add(-30 * time.Minute), 0, []HubStop{stop},
			observed.Add(-30*time.Minute + ObservationStale)},
		{"deadline exactly at the stop", stop.DownFrom.Add(-ObservationStale), 0, []HubStop{stop}, stop.DownFrom},
		{"no recorded stop", observed, 0, nil, observed.Add(ObservationStale)},
		{"stop without a down time", observed, 0, []HubStop{{ListeningSince: stop.ListeningSince}},
			observed.Add(ObservationStale)},
		{"a second restart carries the deadline again", observed, 0, []HubStop{stop,
			{DownFrom: observed.Add(30 * time.Minute), ListeningSince: observed.Add(31 * time.Minute)}},
			observed.Add(31*time.Minute + ObservationStale)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := Facts{HasObservation: true, LastObservation: tc.last, ObservationInterval: tc.interval, HubStops: tc.stops}
			if got := ObservationDeadline(f); !got.Equal(tc.want) {
				t.Fatalf("ObservationDeadline = %s, want %s", got.Format(time.RFC3339), tc.want.Format(time.RFC3339))
			}
			f.Now = tc.want
			if isObservationStale(f) {
				t.Fatalf("stale at its deadline %s", tc.want.Format(time.RFC3339))
			}
			f.Now = tc.want.Add(time.Second)
			if !isObservationStale(f) {
				t.Fatalf("not stale a second after its deadline %s", tc.want.Format(time.RFC3339))
			}
		})
	}
}

// A device that reports normally does not turn Degraded because the Hub was
// down for 15 minutes: its observation, sent before the stop, is current until
// the restart plus its limit, and stale only after that.
func TestDeriveDoesNotCountTheHubsStopAgainstADevicesObservation(t *testing.T) {
	f := healthy()
	f.LastObservation = now.Add(-26 * time.Minute)
	f.HubStops = []HubStop{{DownFrom: now.Add(-24 * time.Minute), ListeningSince: now.Add(-9 * time.Minute)}}
	if j := Derive(f); j.State != Online {
		t.Fatalf("nine minutes after the Hub returned: %s (%s), want Online", j.State, j.Reason)
	}

	f.Now = f.HubStops[0].ListeningSince.Add(ObservationStale)
	f.LastCheckinReceived = f.Now.Add(-30 * time.Second)
	if j := Derive(f); j.State != Online {
		t.Fatalf("at the restarted deadline: %s (%s), want Online", j.State, j.Reason)
	}

	f.Now = f.Now.Add(time.Second)
	j := Derive(f)
	const want = "The agent is online, but its state data has not been updated for 37m"
	if j.State != Degraded || j.Reason != want {
		t.Fatalf("one second past the restarted deadline: %s, %q; want Degraded, %q", j.State, j.Reason, want)
	}
	if len(j.Findings) == 0 || j.Findings[0].Code != "agent.observation-stale" {
		t.Fatalf("findings %+v, want agent.observation-stale first", j.Findings)
	}
}
