package report

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
)

// 三台在 90 秒內一起從失聯恢復的 fixture（跟 simultaneity_test 同一組）。
// 眨眼時刻 = Outages 裡最早的失聯時刻 = now − 4h − 1min。
func blinkFixture(now time.Time) Input {
	return Input{
		Now: now, Since: now.Add(-24 * time.Hour), Expected: 4,
		Machines: []Machine{
			{ID: "a", DisplayName: "samplehub1", State: state.Degraded, Reason: "grok 過期",
				Changed: true, PreviousState: state.Unreachable, StateSince: at(now, -4*time.Hour),
				Outages: []Outage{{EnteredAt: at(now, -4*time.Hour-time.Minute)}}},
			{ID: "b", DisplayName: "sampleagent2", State: state.Degraded, Reason: "claude 過期",
				Changed: true, PreviousState: state.Unreachable, StateSince: at(now, -4*time.Hour+time.Minute),
				Outages: []Outage{{EnteredAt: at(now, -4*time.Hour-30*time.Second)}}},
			{ID: "c", DisplayName: "sampleagent4", State: state.Degraded, Reason: "claude 過期",
				Changed: true, PreviousState: state.Unreachable, StateSince: at(now, -4*time.Hour+90*time.Second),
				Outages: []Outage{{EnteredAt: at(now, -4*time.Hour)}}},
			{ID: "d", DisplayName: "sampleagent3", State: state.Online, StateSince: at(now, -20*time.Hour)},
		},
	}
}

// 2026-09-06 03:55Z 那次：三台同一秒失聯，Hub 自己的日誌說它 03:53–03:55 不在。
// 早報要把這兩件事接起來講，而不是「通常是 Hub」這種泛話。
func TestBlinkIsExplainedByHubRestartInItsOwnJournal(t *testing.T) {
	now := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)
	in := blinkFixture(now)
	blinkAt := at(now, -4*time.Hour-time.Minute)
	in.HubEvents = []HubEvent{
		// started 通常在眨眼**之前**幾十秒：失聯轉換是 Hub 回來對帳之後才寫的。
		{At: blinkAt.Add(-40 * time.Second), Kind: "started",
			Detail: "v0.9 started; gap=2m; previous_alive=09-06 11:52:30"},
	}
	got := Render(in)
	if !strings.Contains(got, "the Hub itself was not listening: ") || !strings.Contains(got, "gap=2m") {
		t.Errorf("Hub 的日誌明明記到它重啟過，早報卻沒把成因講出來\n%s", got)
	}
	if strings.Contains(got, "the cause is not explained yet") {
		t.Errorf("有證據還說沒解釋\n%s", got)
	}
}

// 9/4 00:46 那次：Hub 沒重啟、也沒記到卡住。這時候要**明說**沒有解釋，
// 不能講成「Hub 沒問題」—— 日誌看不到網路斷線。
func TestBlinkWithoutJournalEvidenceSaysSoExplicitly(t *testing.T) {
	now := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)
	in := blinkFixture(now)
	in.HubEvents = []HubEvent{
		// 三小時前的一次重啟，跟這次眨眼無關 —— 不准拿來當解釋。
		{At: at(now, -7*time.Hour), Kind: "started", Detail: "v0.9 started; gap=1m; previous_alive=09-06 04:58:00"},
		// 「stopping」自己不解釋任何事（跟著的 started 才是）。
		{At: at(now, -4*time.Hour-2*time.Minute), Kind: "stopping", Detail: "received stop signal"},
	}
	got := Render(in)
	if !strings.Contains(got, "the cause is not explained yet") {
		t.Errorf("沒有證據卻沒說「沒解釋」—— 那會讓人以為 Hub 被排除了\n%s", got)
	}
	if strings.Contains(got, "gap=1m") {
		t.Errorf("三小時前的重啟被拿來解釋現在的眨眼\n%s", got)
	}
	// 泛話那句仍然要在：它是行動建議（先查 Hub），不是成因。
	if !strings.Contains(got, "the Hub itself was not listening") {
		t.Errorf("行動建議不見了\n%s", got)
	}
}

// 重啟跟卡住同時落在窗口裡的時候，講解釋力最強的那個（重啟）。
func TestBlinkCausePrefersRestartOverStall(t *testing.T) {
	now := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)
	in := blinkFixture(now)
	blinkAt := at(now, -4*time.Hour-time.Minute)
	in.HubEvents = []HubEvent{
		{At: blinkAt.Add(-3 * time.Minute), Kind: "reconcile_slow", Detail: "reconcile_duration=45s; interval=30s"},
		{At: blinkAt.Add(-20 * time.Second), Kind: "started", Detail: "v0.9 started; gap=3m; previous_alive=09-06 07:56:00"},
		{At: blinkAt.Add(-2 * time.Minute), Kind: "loop_stall", Detail: "loop_stall=4m; interval=30s"},
	}
	got := Render(in)
	if !strings.Contains(got, "gap=3m") {
		t.Errorf("窗口裡有重啟卻沒優先講它\n%s", got)
	}
	if strings.Contains(got, "reconcile_duration=") || strings.Contains(got, "loop_stall=") {
		t.Errorf("同一次眨眼講了兩個成因\n%s", got)
	}
}

func TestBlinkCauseAfterLastCheckin(t *testing.T) {
	at := func(minute, second int) time.Time {
		return time.Date(2026, 9, 12, 9, minute, second, 0, time.UTC)
	}
	first, last := at(53, 43), at(53, 47)
	restart := HubEvent{At: at(49, 0), Kind: "started", Detail: "Hub restarted"}
	stall := HubEvent{At: at(56, 18), Kind: "loop_stall", Detail: "reconciliation stalled"}
	const unexplained = "the cause is not explained yet"
	for _, tc := range []struct {
		name   string
		a, b   time.Time
		events []HubEvent
		want   string
	}{
		{"later stall", first, last, []HubEvent{restart, stall}, "09:56 reconciliation stalled"},
		{"early restart", first, last, []HubEvent{restart}, unexplained},
		{"between receipts", first, last, []HubEvent{{At: at(53, 45), Kind: "started", Detail: "Hub restarted"}}, unexplained},
		{"same second", first, last, []HubEvent{{At: last, Kind: "started", Detail: "Hub restarted"}}, unexplained},
		{"one unknown", first, time.Time{}, []HubEvent{restart}, unexplained},
		{"both unknown", time.Time{}, time.Time{}, []HubEvent{restart, stall}, "09:49 Hub restarted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := Input{
				Now: at(59, 0), Since: at(0, 0), Expected: 2, HubEvents: tc.events,
				Machines: []Machine{
					{ID: "a", DisplayName: "Alpha", State: state.Unreachable,
						Outages: []Outage{{EnteredAt: at(57, 0), LastCheckin: tc.a}}},
					{ID: "b", DisplayName: "Beta", State: state.Unreachable,
						Outages: []Outage{{EnteredAt: at(57, 5), LastCheckin: tc.b}}},
				},
			}
			if got := Render(in); !strings.Contains(got, tc.want) {
				t.Fatalf("want %q in report, got %s", tc.want, got)
			}
		})
	}
}
