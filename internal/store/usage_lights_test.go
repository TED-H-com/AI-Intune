package store

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUsageJobRef(t *testing.T) {
	const want = "job-6c011ee8"
	if got := UsageJobRef("m-1", "nightly"); got != want {
		t.Fatalf("job reference = %q, want %q", got, want)
	}
	if UsageJobRef("m-2", "nightly") == want {
		t.Fatal("same reference on both machines")
	}
}

func TestUsageJobRefCollision(t *testing.T) {
	f := newUsageFixture(t)
	// Insert the successful job first. Query order gives alpha the reference.
	f.run("m1", "cron_run_logs", fmtTime(f.now), "beta", "ok", 10)
	earlier := f.now.Add(-time.Minute)
	f.run("m1", "cron_run_logs", fmtTime(earlier), "alpha", "error", 20)
	f.run("m2", "cron_run_logs", fmtTime(f.now), "beta", "ok", 30)
	rows, err := f.s.rdb.Query(usageStallQuery, "", fmtTime(earlier), fmtTime(f.now.Add(time.Second)), 3)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	readings := map[string]usageReading{
		"m1": {jobs: map[string]*usageJob{}},
		"m2": {jobs: map[string]*usageJob{}},
	}
	const ref = "job-12345678"
	if err := groupUsageStallRuns(rows, readings, func(string, string) string { return ref }); err != nil {
		t.Fatal(err)
	}
	a := readings["m1"].jobs[ref]
	if len(readings["m1"].jobs) != 1 || a == nil || !a.lastOK.IsZero() || !slices.Equal(a.runs, []usageRun{{earlier, "error", 20}}) {
		t.Fatalf("first job on m1 = %+v", a)
	}
	b := readings["m2"].jobs[ref]
	if len(readings["m2"].jobs) != 1 || b == nil || !b.lastOK.Equal(f.now) || !slices.Equal(b.runs, []usageRun{{f.now, "ok", 30}}) {
		t.Fatalf("independent job on m2 = %+v", b)
	}
}

func TestUsageReadings(t *testing.T) {
	f := newUsageFixture(t)
	f.now = time.Date(2026, 12, 29, 5, 20, 0, 0, time.UTC)
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	at := func(minutes int) string { return fmtTime(f.now.Add(time.Duration(minutes) * time.Minute)) }
	f.window("m1", "2026-12-29T04:59:59Z", "before", 900)
	f.window("m1", at(-20), "midnight", 1)
	f.window("m1", at(-15), "in", 2)
	f.window("m1", at(0), "now", 3)
	f.window("m3", at(-15), "retired", 900)
	run := func(at string, id, tokens any) { f.run("m1", "cron_run_logs", at, id, "error", tokens) }
	run("2026-12-29T04:59:59Z", "early", 500)
	run(at(-20), "start", 11)
	run(at(-15), "a", nil)
	f.run("m1", "cron_runs_jsonl", at(-15), "a", "error", 12)
	run("2026-12-29T05:05:30Z", "a", 13)
	f.run("m1", "cron_runs_jsonl", "2026-12-29T05:05:30Z", "a", "ok", 901)
	run(at(-14), "unknown", nil)
	run(at(-13), "", 14)
	run(at(-12), nil, 15)
	run(at(0), "end", 16)
	f.run("m3", "cron_run_logs", at(-1), "a", "ok", 17)
	f.run("m1", "cron_run_logs", at(-60), "a", "ok", 0)
	f.run("m1", "cron_run_logs", at(-61), "a", "ok", 0)
	data, err := f.s.usageReadings("", f.now, zone, UsageAlertValues{StallRuns: 1, StallFailures: 2})
	if err != nil {
		t.Fatal(err)
	}
	r := data["m1"]
	report, err := f.s.UsageReport("m1", 1, f.now, zone)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 2 || data["m3"].jobs != nil || data["m2"].recent != 0 || r.today != 8+9+10+11+12+13+14+15+16 ||
		r.today != *report.Machines[0].TotalTokens || r.recent != 9+12+13+14+15 || r.minutes != 6 {
		t.Fatalf("readings %+v report %+v", data, report)
	}
	a := r.jobs[UsageJobRef("m1", "a")]
	if r.jobs[""] != nil || r.jobs[UsageJobRef("m1", "")] != nil || r.jobs[UsageJobRef("m1", "end")] == nil ||
		a == nil || len(a.runs) != 2 || a.runs[0].tokens != 13 || a.runs[1].tokens != 12 || fmtTime(a.lastOK) != at(-60) {
		t.Fatal(r.jobs)
	}
}

func TestUsageReadingBounds(t *testing.T) {
	f := newUsageFixture(t)
	f.now = time.Date(2026, 12, 29, 15, 0, 30, 0, time.UTC)
	// [now-60m, now) touches 61 minute labels at a sub-minute offset.
	for i := range 60 {
		f.run("m1", "cron_run_logs", fmtTime(f.now.Add(time.Duration(i-60)*time.Minute)), nil, "ok", 0)
	}
	f.run("m1", "cron_run_logs", fmtTime(f.now.Add(-20*time.Second)), nil, "ok", 0)
	f.window("m1", fmtTime(f.now.Add(-15*time.Minute)), "first", 0)
	f.window("m1", fmtTime(f.now.Add(-15*time.Minute-time.Second)), "before", 100)
	data, err := f.s.usageReadings("m1", f.now, time.UTC, UsageAlertValues{StallRuns: 1, StallFailures: 1})
	if err != nil {
		t.Fatal(err)
	}
	if r := data["m1"]; len(data) != 1 || r.minutes != 60 || r.recent != 7 {
		t.Fatalf("readings %+v", data)
	}
}

func TestUsageReadingPlans(t *testing.T) {
	f := newUsageFixture(t)
	for query, n := range map[string]int{usageTokenQuery: 8, usageStallQuery: 4} {
		rows, err := f.s.rdb.Query("EXPLAIN QUERY PLAN "+query, make([]any, n)...)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var a, b, c int
			var detail string
			if err := rows.Scan(&a, &b, &c, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		text := strings.Join(plan, "\n")
		if !strings.Contains(text, "SEARCH o USING INDEX ix_occupancy_machine (machine_id=? AND measured_at>? AND measured_at<?)") ||
			query == usageTokenQuery && !strings.Contains(text, "SEARCH w USING INDEX ix_ai_usage_windows_recent (machine_id=? AND window_start>? AND window_start<?)") {
			t.Error(text)
		}
	}
}

func TestUsageLightRules(t *testing.T) {
	n := int64(100)
	for _, tc := range []struct {
		threshold    *int64
		tokens       int64
		minutes      int
		budget, rate string
	}{
		{nil, 100, 3, "off", "off"}, {&n, 99, 3, "within", "below"}, {&n, 100, 2, "over", "not_enough_data"}, {&n, 100, 3, "over", "high"},
	} {
		if usageBudgetState(tc.threshold, tc.tokens, false) != tc.budget || usageRateState(tc.threshold, tc.tokens, tc.minutes, false) != tc.rate {
			t.Error(tc)
		}
	}
	now := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)
	v := UsageAlertValues{StallHours: 6, StallRuns: 3, StallFailures: 2}
	good := usageRun{now, "error", 2}
	for _, tc := range []struct {
		name                  string
		count, runs, failures int
		change                func(*usageJob)
		want                  bool
	}{
		{"short", 2, 3, 2, nil, false},
		{"zero", 3, 3, 2, func(j *usageJob) { j.runs[2].tokens = 0 }, false},
		{"other", 3, 3, 2, func(j *usageJob) { j.runs[1].status = "skipped" }, false},
		{"ok", 3, 3, 2, func(j *usageJob) { j.lastOK = now.Add(-5 * time.Hour) }, false},
		{"old", 3, 3, 2, func(j *usageJob) { j.runs[0].at = now.Add(-7 * time.Hour) }, false},
		{"boundary", 3, 3, 2, func(j *usageJob) { j.runs[0].at = now.Add(-6 * time.Hour) }, false},
		{"tokens", 3, 3, 2, func(j *usageJob) { j.runs[2].status = "other"; j.lastOK = now.Add(-6 * time.Hour) }, true},
		{"failures", 3, 2, 3, func(j *usageJob) { j.runs[2].tokens = 0 }, true},
		{"failure count", 2, 2, 3, nil, false},
		{"", 3, 3, 2, nil, false},
	} {
		v.StallRuns, v.StallFailures = tc.runs, tc.failures
		j := &usageJob{runs: slices.Repeat([]usageRun{good}, tc.count)}
		if tc.change != nil {
			tc.change(j)
		}
		if usageStalled(v, tc.name, j, now) != tc.want {
			t.Error(tc.name)
		}
	}
	v.DailyBudgetTokens = &n
	v.Rate15mTokens = &n
	v.StallRuns, v.StallFailures = 1, 1
	job := &usageJob{runs: []usageRun{good}}
	a, b, c := UsageJobRef("m1", "a"), UsageJobRef("m1", "b"), UsageJobRef("m1", "c")
	r := usageReading{jobs: map[string]*usageJob{c: job, a: job}}
	open := []usageEpisode{{light: "budget", subject: "today"}, {light: "rate"}, {light: "stall", subject: b}, {light: "stall", subject: c}}
	lights := usageLights(v, r, open, "today", now)
	want := []string{a, b, c}
	slices.Sort(want)
	if lights.Budget.State != "over" || lights.Rate.State != "high" || lights.Stall.State != "suspected" || !slices.Equal(lights.Stall.Jobs, want) {
		t.Fatal(lights)
	}
	if usageLights(v, r, open, "tomorrow", now).Budget.State != "within" {
		t.Fatal("yesterday's budget")
	}
}
