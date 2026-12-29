package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func kinds(gs []hubGap) string {
	var ks []string
	for _, g := range gs {
		ks = append(ks, g.kind)
	}
	return strings.Join(ks, ",")
}

// 三種異常各自獨立、門檻方向要對。這是時間相關的判斷，只有純函式測得到。
func TestHubLoopGapsClassifiesEachAnomaly(t *testing.T) {
	const s = time.Second
	cases := []struct {
		name             string
		wall, mono, took time.Duration
		want             string
	}{
		{"正常一輪", 30 * s, 30 * s, 200 * time.Millisecond, ""},
		{"對帳慢一點但沒過節奏", 45 * s, 45 * s, 15 * s, ""},
		{"對帳本身超過節奏", 61 * s, 61 * s, 31 * s, store.HubReconcileSlow},
		{"迴圈 100 秒沒被排到（3×30 以上）", 100 * s, 100 * s, 1 * s, store.HubLoopStall},
		{"迴圈剛好 90 秒不算", 91 * s, 91 * s, 1 * s, ""},
		{"主機睡了 10 分鐘：牆上走了、程序沒走", 600 * s, 30 * s, 1 * s, store.HubClockJump},
		{"時鐘往回調：牆上比程序少走，不記", 0, 30 * s, 1 * s, ""},
		{"卡住又慢：兩筆都記", 200 * s, 200 * s, 40 * s, store.HubLoopStall + "," + store.HubReconcileSlow},
	}
	for _, c := range cases {
		if got := kinds(hubLoopGaps(c.wall, c.mono, c.took)); got != c.want {
			t.Errorf("%s：wall=%v mono=%v took=%v → %q，要 %q", c.name, c.wall, c.mono, c.took, got, c.want)
		}
	}
}

// 記下來的字要有數字：「卡住過」沒用，「4 分鐘沒被排到」才能對早報。
func TestHubLoopGapDetailCarriesTheDuration(t *testing.T) {
	gs := hubLoopGaps(4*time.Minute, 4*time.Minute, 0)
	if len(gs) != 1 || !strings.Contains(gs[0].detail, "loop_stall=4m") {
		t.Errorf("detail 沒有把長度講出來：%+v", gs)
	}
}

// journalStart 第一次跑要記 previous_alive none；第二次要記 gap。
func TestJournalStartReportsGapSinceLastAlive(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &hub{store: st}
	now := time.Date(2026, 9, 6, 3, 55, 48, 0, time.UTC)

	h.journalStart(now)
	evs, err := st.HubEventsBetween(now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil || len(evs) != 1 || evs[0].Kind != store.HubStarted {
		t.Fatalf("第一次起來沒記到 started：%v %+v", err, evs)
	}
	if !strings.Contains(evs[0].Detail, "first start, no earlier run on record") {
		t.Errorf("第一次啟動缺少 previous_alive 狀態：%q", evs[0].Detail)
	}

	if err := st.TouchHubAlive(now.Add(-145 * time.Second)); err != nil {
		t.Fatal(err)
	}
	h.journalStart(now.Add(time.Second))
	evs, _ = st.HubEventsBetween(now.Add(-time.Minute), now.Add(time.Minute))
	if len(evs) != 2 || !strings.Contains(evs[1].Detail, "down for 2m") {
		t.Errorf("第二次啟動缺少 gap：%+v", evs)
	}
}

// A requested stop is the last moment the Hub ran. The next start measures
// from it, not from the reconcile round before it.
func TestJournalStartMeasuresARequestedStop(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &hub{store: st}
	now := time.Date(2026, 9, 6, 3, 55, 48, 0, time.UTC)
	if err := st.TouchHubAlive(now.Add(-28 * time.Second)); err != nil {
		t.Fatal(err)
	}
	h.journalStop(now.Add(-6 * time.Second))
	h.journalStart(now)
	evs, err := st.HubEventsBetween(now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil || len(evs) != 2 || evs[0].Kind != store.HubStopping || evs[1].Kind != store.HubStarted {
		t.Fatalf("events = %+v, %v", evs, err)
	}
	if !strings.Contains(evs[1].Detail, "down for 6s; last running ") {
		t.Errorf("start after a requested stop = %q", evs[1].Detail)
	}
}

// Every start that follows an earlier run records a stop: when the previous
// run was last alive and when this run started listening. A start with no
// earlier run on record adds none, and later stops add to earlier ones.
func TestJournalStartRecordsTheHubsStops(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &hub{store: st}
	now := time.Date(2026, 9, 6, 3, 55, 48, 0, time.UTC)
	want := func(stops ...string) {
		t.Helper()
		rows, err := st.DB().Query(`SELECT down_from || ' ' || listening_since FROM hub_stops ORDER BY listening_since`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var stop string
			if err := rows.Scan(&stop); err != nil {
				t.Fatal(err)
			}
			got = append(got, stop)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if strings.Join(got, "|") != strings.Join(stops, "|") {
			t.Fatalf("hub stops = %q, want %q", got, stops)
		}
	}

	h.journalStart(now)
	want()

	if err := st.TouchHubAlive(now.Add(5 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	h.journalStart(now.Add(20 * time.Minute))
	want("2026-09-06T04:00:48Z 2026-09-06T04:15:48Z")

	if _, err := st.DB().Exec(`DELETE FROM schema_meta WHERE key='hub_last_alive'`); err != nil {
		t.Fatal(err)
	}
	h.journalStart(now.Add(40 * time.Minute))
	want("2026-09-06T04:00:48Z 2026-09-06T04:15:48Z")

	if err := st.TouchHubAlive(now.Add(41 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	h.journalStart(now.Add(42 * time.Minute))
	want("2026-09-06T04:00:48Z 2026-09-06T04:15:48Z", "2026-09-06T04:36:48Z 2026-09-06T04:37:48Z")
}
