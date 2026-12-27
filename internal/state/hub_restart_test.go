package state

import (
	"testing"
	"time"
)

// A check-in deadline that runs out after the Hub went down restarts from the
// moment the Hub listened again. One that ran out before the Hub went down
// stays where it was, and so does one later than the restarted deadline.
func TestCheckinDeadlineRestartsFromTheHubsRestart(t *testing.T) {
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	downFrom := checkin.Add(time.Minute)
	listening := checkin.Add(16 * time.Minute)
	for _, tc := range []struct {
		name                string
		last                time.Time
		interval            time.Duration
		downFrom, listening time.Time
		want                time.Time
	}{
		{"deadline after the stop", checkin, 0, downFrom, listening,
			listening.Add(CheckinInterval + UnreachableGrace)},
		{"the device's own interval counts from the restart", checkin, 10 * time.Minute, downFrom, listening,
			listening.Add(10*time.Minute + UnreachableGrace)},
		{"deadline before the stop", checkin.Add(-10 * time.Minute), 0, downFrom, listening,
			checkin.Add(-10*time.Minute + CheckinInterval + UnreachableGrace)},
		{"deadline exactly at the stop", downFrom.Add(-(CheckinInterval + UnreachableGrace)), 0, downFrom, listening,
			downFrom},
		{"check-in after the restart", listening.Add(time.Minute), 0, downFrom, listening,
			listening.Add(time.Minute + CheckinInterval + UnreachableGrace)},
		{"no recorded stop", checkin, 0, time.Time{}, time.Time{},
			checkin.Add(CheckinInterval + UnreachableGrace)},
		{"restart without a stop", checkin, 0, time.Time{}, listening,
			checkin.Add(CheckinInterval + UnreachableGrace)},
		{"stop without a restart", checkin, 0, downFrom, time.Time{},
			checkin.Add(CheckinInterval + UnreachableGrace)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := Facts{EverCheckedIn: true, LastCheckinReceived: tc.last, CheckinInterval: tc.interval,
				HubDownFrom: tc.downFrom, HubListeningSince: tc.listening}
			if got := CheckinDeadline(f); !got.Equal(tc.want) {
				t.Fatalf("CheckinDeadline = %s, want %s", got.Format(time.RFC3339), tc.want.Format(time.RFC3339))
			}
			if !IsReportingAt(f, tc.want) || IsReportingAt(f, tc.want.Add(time.Second)) {
				t.Fatalf("IsReportingAt does not turn false exactly after %s", tc.want.Format(time.RFC3339))
			}
		})
	}
}

// The verdict uses the same deadline: a device whose last check-in came a
// minute before the Hub stopped is Online a minute after the Hub returns, and
// unreachable from the restart plus its interval and grace.
func TestDeriveDoesNotCountTheHubsStopAgainstADevice(t *testing.T) {
	f := healthy()
	f.LastCheckinReceived = now.Add(-17 * time.Minute)
	f.HubDownFrom = now.Add(-16 * time.Minute)
	f.HubListeningSince = now.Add(-time.Minute)
	if j := Derive(f); j.State != Online {
		t.Fatalf("a minute after the Hub returned: %s (%s), want Online", j.State, j.Reason)
	}

	f.Now = f.HubListeningSince.Add(CheckinInterval + UnreachableGrace)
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
