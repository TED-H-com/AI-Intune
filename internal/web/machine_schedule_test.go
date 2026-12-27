package web

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// The device page takes the unreachable time from the monitor, so it counts
// down to the same deadline as the verdict, including one that restarted
// after the Hub was down.
func TestScheduleCountsDownToTheMonitorsUnreachableTime(t *testing.T) {
	last := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	unreachable := last.Add(19*time.Minute + 30*time.Second)
	monitor := operator.MachineMonitor{EverCheckedIn: true, LastCheckinReceivedAt: &last,
		CheckinIntervalSeconds: 120, UnreachableAt: &unreachable}

	// The latest a check-in can arrive is the deadline less the grace (90 s)
	// plus the agent's jitter (a fifth of two minutes).
	due := unreachable.Add(-66 * time.Second)

	before := scheduleOfMachineMonitor(monitor, last.Add(17*time.Minute))
	want := Schedule{Known: true, DueAt: due, UnreachableAt: unreachable,
		Countdown: localized("machine.checkin.countdown", durationText(2*time.Minute+30*time.Second))}
	if !reflect.DeepEqual(before, want) {
		t.Fatalf("schedule before the due time = %+v, want %+v", before, want)
	}

	late := scheduleOfMachineMonitor(monitor, due.Add(36*time.Second))
	want.Overdue = true
	want.Countdown = localized("machine.checkin.countdown", durationText(30*time.Second))
	if !reflect.DeepEqual(late, want) {
		t.Fatalf("schedule past the due time = %+v, want %+v", late, want)
	}

	after := scheduleOfMachineMonitor(monitor, unreachable.Add(30*time.Second))
	want.Countdown = localized("machine.checkin.countdown_passed", durationText(30*time.Second))
	if !reflect.DeepEqual(after, want) {
		t.Fatalf("schedule after the deadline = %+v, want %+v", after, want)
	}

	monitor.UnreachableAt = nil
	if got := scheduleOfMachineMonitor(monitor, last.Add(time.Minute)); got.Known {
		t.Fatalf("schedule without an unreachable time = %+v, want none", got)
	}
}

// After the Hub itself was down, the device page counts down from when the
// Hub listened again instead of saying the device is past its threshold.
func TestMachinePageCountsDownFromTheHubsRestart(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "samplehub1")
	now := time.Now().UTC()
	old := now.Add(-10 * time.Minute).Format(time.RFC3339Nano)
	if _, err := st.DB().Exec(`UPDATE machine_checkins SET received_at=? WHERE machine_id=?`, old, id); err != nil {
		t.Fatal(err)
	}
	listening := now.Add(-time.Minute).Truncate(time.Second)
	if err := st.RecordHubStart(listening, now.Add(-9*time.Minute)); err != nil {
		t.Fatal(err)
	}

	body := getInLanguage(t, s, "/machines/"+id, "zh-Hant")
	deadline := listening.Add(3*time.Minute + 30*time.Second).Local().Format("15:04:05")
	if !strings.Contains(body, deadline) || !strings.Contains(body, "沒消息就判失聯") ||
		strings.Contains(body, "已經超過判定門檻") {
		t.Fatalf("device page does not count down to %s after the Hub restart", deadline)
	}
}
