package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

type usageFixture struct{ *aiFixture }

func newUsageFixture(t *testing.T) usageFixture {
	f := &aiFixture{t: t, s: newTestStore(t), now: time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC), id: "m1"}
	f.s.nowFn = func() time.Time { return f.now }
	f.exec(`INSERT INTO machine_registry(machine_id,display_name,created_at,channel)
 VALUES ('m1','Build box',?,'canary'),('m2','Other',?,NULL),('m3','Retired',?,NULL)`, fmtTime(f.now), fmtTime(f.now), fmtTime(f.now))
	if err := f.s.RetireMachine("m3", f.now); err != nil {
		t.Fatal(err)
	}
	return usageFixture{f}
}

func (f usageFixture) read(machine string, days int) UsageReport {
	f.t.Helper()
	r, err := f.s.UsageReport(machine, days, f.now, time.UTC)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f usageFixture) window(id, at, session string, input int64) {
	f.t.Helper()
	f.exec(`INSERT INTO ai_usage_windows VALUES (?,'claude-code-otel',1,?,?,'other',?,?,4,2,1)`, id, fmtTime(f.now), at, session, input)
}

func (f usageFixture) run(id, source, at string, job, status, tokens any) {
	f.t.Helper()
	f.exec(`INSERT INTO ticket_occupancy_observation
 (observation_id,machine_id,provider,measured_at,received_at,occupant_evidence,job_id,run_status,total_tokens,source)
 VALUES (?,?,'provider',?,?,'',?,?,?,?)`, newID(), id, at, fmtTime(f.now), job, status, tokens, source)
}

func TestUsageReportPeriod(t *testing.T) {
	f := newUsageFixture(t)
	for days, from := range map[int]string{1: "2026-12-29", 7: "2026-12-23", 30: "2026-11-30"} {
		r, err := f.s.UsageReport("m1", days, f.now.Add(time.Nanosecond), time.UTC)
		if err != nil || r.SchemaVersion != 2 || r.Zone != "UTC" || r.EvaluatedAt != f.now || r.Days != days || fmtTime(r.From) != from+"T00:00:00Z" || fmtTime(r.To) != "2026-12-30T00:00:00Z" || len(r.Machines[0].ByDay) != days {
			t.Fatalf("period %+v: %v", r, err)
		}
	}
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	f.window("m1", "2026-03-08T04:59:00Z", "early", 10)
	f.window("m1", "2026-03-08T05:00:00Z", "late", 20)
	r, err := f.s.UsageReport("m1", 2, time.Date(2026, 3, 9, 3, 0, 0, 0, time.UTC), zone)
	if err != nil || r.FirstDay != "2026-03-07" || r.LastDay != "2026-03-08" || r.Zone != zone.String() || fmtTime(r.From) != "2026-03-07T05:00:00Z" || fmtTime(r.To) != "2026-03-09T04:00:00Z" || r.To.Sub(r.From) != 47*time.Hour {
		t.Fatalf("DST %+v: %v", r, err)
	}
	d := r.Machines[0].ByDay
	if len(d) != 2 || d[0].Day != "2026-03-08" || d[1].Day != "2026-03-07" || d[0].Claude.InputUncached != 20 || d[1].Claude.InputUncached != 10 {
		t.Fatalf("days %+v", d)
	}

	// This day starts at 01:00. The preceding 23:59:59 belongs to yesterday.
	zone, err = time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}
	f.window("m1", "2018-11-04T02:59:59Z", "yesterday", 10)
	f.window("m1", "2018-11-04T03:00:00Z", "today", 20)
	r, err = f.s.UsageReport("m1", 1, time.Date(2018, 11, 4, 12, 0, 0, 0, time.UTC), zone)
	if err != nil || r.FirstDay != "2018-11-04" || r.LastDay != r.FirstDay || fmtTime(r.From) != "2018-11-04T03:00:00Z" ||
		r.Machines[0].ByDay[0].Day != r.LastDay || *r.Machines[0].TotalTokens != 27 || r.Machines[0].Lights.Budget.TokensToday != 27 {
		t.Fatalf("midnight transition %+v: %v", r, err)
	}
}

func TestUsageReportClaude(t *testing.T) {
	f := newUsageFixture(t)
	f.window("m1", "2026-12-22T23:59:00Z", "before", 900)
	f.window("m1", "2026-12-23T00:00:00Z", "a", 1)
	f.window("m1", "2026-12-29T00:00:00Z", "a", 2)
	f.window("m1", "2026-12-29T01:00:00Z", "b", 3)
	f.window("m1", fmtTime(f.now), "", 4)
	f.window("m1", "2026-12-30T00:00:00Z", "after", 900)
	f.window("m2", fmtTime(f.now.Add(time.Hour)), "a", 8)
	f.window("m3", fmtTime(f.now), "retired", 999)
	r := f.read("", 7)
	if len(r.Machines) != 2 || r.Machines[0].MachineID != "m1" || r.Machines[1].MachineID != "m2" || r.Machines[0].ByDay != nil || r.Machines[0].DisplayName != "Build box" {
		t.Fatalf("roster %+v", r.Machines)
	}
	want := UsageClaudeCounts{InputUncached: 10, CacheRead: 16, CacheWrite: 8, Output: 4, Total: 38, Sessions: 2, LastWindow: f.now}
	m := r.Machines[0]
	if m.Claude.State != "data" || *m.Claude.Counts != want || *m.TotalTokens != 38 || m.Partial {
		t.Fatalf("machine %+v counts %+v", m, m.Claude.Counts)
	}
	if c := r.Totals.Claude.Counts; r.Totals.Claude.State != "data" || c.Sessions != 3 || c.Total != 53 || c.LastWindow != f.now.Add(time.Hour) || *r.Totals.TotalTokens != 53 {
		t.Fatalf("fleet %+v", c)
	}
	r = f.read("m1", 7)
	if len(r.Machines) != 1 || *r.Totals.Claude.Counts != want {
		t.Fatalf("machine scope %+v", r)
	}
	d := r.Machines[0].ByDay
	if len(d) != 7 || d[0].Claude.Sessions != 2 || *d[0].TotalTokens != 30 || d[6].Claude.Sessions != 1 || *d[6].TotalTokens != 8 {
		t.Fatal(d)
	}
	for i, row := range d {
		if row.Day != f.now.AddDate(0, 0, -i).Format(time.DateOnly) || row.OpenClaw != nil || (i > 0 && i < 6 && (row.Claude != nil || row.TotalTokens != nil)) {
			t.Fatal(row)
		}
	}
}

func TestUsageReportOpenClaw(t *testing.T) {
	f := newUsageFixture(t)
	const logs, jsonl = "cron_run_logs", "cron_runs_jsonl"
	const start = "2026-12-28T00:00:00Z"
	at := fmtTime(f.now)
	f.run("m1", logs, start, "a", "error", nil)
	f.run("m1", jsonl, start, "a", "ok", 100)
	f.run("m1", logs, start, "b", "error", 200)
	f.run("m1", jsonl, start, "b", "ok", 1)
	f.run("m1", logs, start, "c", "other", nil)
	f.run("m1", jsonl, start, "c", "error", nil)
	f.run("m1", logs, start, nil, "ok", 0)
	f.run("m1", jsonl, start, nil, "error", 999)
	f.run("m1", logs, at, nil, nil, 5)
	f.run("m1", logs, "2026-12-27T23:59:59Z", "a", "ok", 999)
	f.run("m1", logs, "2026-12-30T00:00:00Z", "a", "ok", 999)
	f.run("m2", logs, at, nil, "ok", 7)
	f.run("m3", logs, at, nil, "ok", 999)
	r := f.read("m1", 2)
	m := r.Machines[0]
	c := m.OpenClaw.Counts
	if m.OpenClaw.State != "data" || c.Runs != 5 || c.OK != 2 || c.Failed != 1 || c.Tokens != 305 || c.UnknownTokens != 1 || fmtTime(*c.LastOK) != start || *m.TotalTokens != 305 || !m.Partial || !r.Totals.Partial {
		t.Fatalf("%+v %+v", m, c)
	}
	d := m.ByDay
	if d[0].OpenClaw.LastOK != nil || d[0].OpenClaw.Runs != 1 || *d[0].TotalTokens != 5 || d[1].OpenClaw.Runs != 4 || *d[1].TotalTokens != 300 || d[1].Claude != nil {
		t.Fatal(d)
	}
	total := f.read("", 2).Totals
	if c := total.OpenClaw.Counts; c.Runs != 6 || c.OK != 3 || c.Failed != 1 || c.UnknownTokens != 1 || *total.TotalTokens != 312 || *c.LastOK != f.now || !total.Partial {
		t.Fatalf("%+v", c)
	}
}

func TestUsageReportJobRefs(t *testing.T) {
	f := newUsageFixture(t)
	const stalled, healthy = "alpha-nightly", "beta-nightly"
	for i := range 3 {
		at := fmtTime(f.now.Add(-time.Duration(i) * time.Minute))
		f.run(f.id, "cron_run_logs", at, stalled, "error", 10)
		f.run(f.id, "cron_run_logs", at, healthy, "ok", 20)
	}
	ref := UsageJobRef(f.id, stalled)
	checkReport := func() {
		t.Helper()
		r := f.read(f.id, 1)
		if len(r.Machines) != 1 || r.Machines[0].MachineID != f.id {
			t.Fatalf("machines = %+v", r.Machines)
		}
		if light := r.Machines[0].Lights.Stall; light.State != "suspected" || !slices.Equal(light.Jobs, []string{ref}) {
			t.Fatalf("stall light = %+v, want only %s", light, ref)
		}
		body, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), ref) || strings.Contains(string(body), stalled) || strings.Contains(string(body), healthy) {
			t.Fatalf("unexpected job identifiers in report: %s", body)
		}
	}
	checkReport()
	f.sweep(f.now)
	open, err := openUsageEpisodes(f.s.rdb, f.id)
	if err != nil {
		t.Fatal(err)
	}
	if episodes := open[f.id]; len(episodes) != 1 || episodes[0].light != "stall" || episodes[0].subject != ref {
		t.Fatalf("open episodes = %+v, want one stall for %s", episodes, ref)
	}
	checkReport()
}

func TestUsageReportStates(t *testing.T) {
	f := newUsageFixture(t)
	check := func(claude, claw string, partial bool) {
		t.Helper()
		r := f.read("", 1)
		m, v := r.Machines[0], r.Totals
		if m.Claude.State != claude || m.OpenClaw.State != claw || m.Partial != partial || m.TotalTokens != nil || m.Claude.Counts != nil || m.OpenClaw.Counts != nil ||
			v.Claude.State != claude || v.OpenClaw.State != claw || v.Partial != partial || v.TotalTokens != nil {
			t.Fatalf("%+v %+v", m, v)
		}
	}
	check("off", "not_reported", false)
	// An unreadable role body does not make metrics expected.
	f.exec(`INSERT INTO ai_roles VALUES ('broken',1,'{','bad','admin',?)`, fmtTime(f.now))
	f.exec(`INSERT INTO ai_role_assignments VALUES ('machine','m2',1,'role','broken',1,'admin',?,NULL)`, fmtTime(f.now))
	check("off", "not_reported", false)
	f.sign()
	f.publish(aiTestDraft)
	f.publish(`{"schema":"ai-role/v1","role":"client","tools":["claude"],"requirements":{"usage":{"claude_code_metrics":true}}}`)
	f.assign("canary", "role", 1)
	check("off", "not_reported", false)
	f.assign("m1", "role", 2)
	check("no_data", "not_reported", true)
	f.assign("canary", "role", 2)
	f.assign("m1", "role", 1)
	check("off", "not_reported", false)
	f.assign("m1", "inherit", 0)
	check("no_data", "not_reported", true)
	f.assign("m1", "none", 0)
	check("off", "not_reported", false)
	f.exec(`INSERT INTO observed_latest VALUES ('m1','cli_tool','openclaw','obs',?,?,
 '{"name":"openclaw","present":false}','agent',1)`, fmtTime(f.now), fmtTime(f.now))
	check("off", "not_installed", false)
	f.exec(`UPDATE observed_latest SET payload='{"name":"openclaw","present":true}'`)
	check("off", "no_data", true)
	f.exec(`INSERT INTO observed_latest VALUES ('m2','cli_tool','openclaw','obs',?,?,
 '{"name":"openclaw","present":false}','agent',1)`, fmtTime(f.now), fmtTime(f.now))
	check("off", "no_data", true)
	f.assign("m1", "inherit", 0)
	check("no_data", "no_data", true)
	f.run("m2", "cron_run_logs", fmtTime(f.now), nil, "ok", 0)
	f.window("m2", fmtTime(f.now), "", 5)
	r := f.read("", 1)
	if r.Totals.Claude.State != "data" || r.Totals.OpenClaw.State != "data" || !r.Totals.Partial || *r.Totals.TotalTokens != 12 || r.Machines[1].Partial {
		t.Fatal(r)
	}
	f.window("m1", fmtTime(f.now), "", 6)
	if m := f.read("m1", 1).Machines[0]; !m.Partial || *m.TotalTokens != 13 {
		t.Fatal(m)
	}
	f.run("m1", "cron_run_logs", fmtTime(f.now), nil, "ok", 2)
	if m := f.read("m1", 1).Machines[0]; m.Partial || *m.TotalTokens != 15 || *m.ByDay[0].TotalTokens != 15 {
		t.Fatal(m)
	}
}

func TestUsageReportSaturation(t *testing.T) {
	f := newUsageFixture(t)
	f.window("m1", fmtTime(f.now), "a", math.MaxInt64)
	f.window("m1", fmtTime(f.now), "b", math.MaxInt64)
	f.window("m2", fmtTime(f.now), "a", UsageTotalMax-8)
	f.run("m2", "cron_run_logs", fmtTime(f.now), nil, "ok", 2)
	r := f.read("", 1)
	a, b := r.Machines[0], r.Machines[1]
	if usageValue(math.NaN()) != UsageTotalMax || a.Claude.Counts.InputUncached != UsageTotalMax || a.Claude.Counts.Total != UsageTotalMax ||
		b.Claude.Counts.Total != UsageTotalMax-1 || *b.TotalTokens != UsageTotalMax || *r.Totals.TotalTokens != UsageTotalMax || r.Totals.Claude.Counts.InputUncached != UsageTotalMax {
		t.Fatal(r)
	}
}

func TestUsageReportErrorsAndReceiver(t *testing.T) {
	f := newUsageFixture(t)
	for _, id := range []string{"absent", "m3"} {
		_, err := f.s.UsageReport(id, 1, f.now, time.UTC)
		aiRefusal(t, err, OperatorCodeMachineNotFound)
	}
	for _, days := range []int{0, 31, 1} {
		zone := time.UTC
		if days == 1 {
			zone = nil
		}
		if _, err := f.s.UsageReport("", days, f.now, zone); !errors.Is(err, ErrInvalidUsageReport) {
			t.Fatal(err)
		}
	}
	f.exec(`INSERT INTO ai_policy_machine_state(machine_id,usage_receiver,usage_receiver_at)
 VALUES ('m1','listening',?),('m2','',?)`, fmtTime(f.now), fmtTime(f.now))
	r := f.read("", 1)
	if r.Machines[1].Receiver != nil || *r.Machines[0].Receiver != (UsageReceiver{State: "listening", ReportedAt: f.now}) {
		t.Fatal(r)
	}
}

func TestUsageReportPlans(t *testing.T) {
	f := newUsageFixture(t)
	for _, tc := range []struct{ query, alias, index, column string }{
		{usageClaudeQuery, "w", "ix_ai_usage_windows_recent", "window_start"},
		{usageOpenClawQuery, "o", "ix_occupancy_machine", "measured_at"},
	} {
		for _, days := range []int{0, 7, 30} {
			rows, err := f.s.rdb.Query("EXPLAIN QUERY PLAN "+usageQuery(tc.query, days), make([]any, 3+3*days)...)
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
			want := fmt.Sprintf("SEARCH %s USING INDEX %s (machine_id=? AND %s>? AND %s<?)", tc.alias, tc.index, tc.column, tc.column)
			got := strings.Join(plan, "\n") + "\n"
			if !strings.Contains(got, want) || strings.Contains(got, "SCAN "+tc.alias+" ") || strings.Contains(got, "SCAN "+tc.alias+"\n") {
				t.Errorf("want %s in\n%s", want, got)
			}
		}
	}
}
