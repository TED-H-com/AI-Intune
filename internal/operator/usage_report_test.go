package operator

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestUsageReportCSV(t *testing.T) {
	c := &store.UsageClaudeCounts{InputUncached: 1, CacheRead: 2, CacheWrite: 3, Output: 4, Total: 10, Sessions: 2}
	o := &store.UsageOpenClawCounts{Runs: 8, OK: 6, Failed: 1, Tokens: 77, UnknownTokens: 1}
	n := int64(87)
	m := store.UsageMachine{MachineID: "m1", DisplayName: "Box", Claude: store.UsageClaude{State: "data", Counts: c}, OpenClaw: store.UsageOpenClaw{State: "data", Counts: o}, TotalTokens: &n, Partial: true}
	m.Lights.Budget.State = "within"
	m.Lights.Rate.State = "high"
	m.Lights.Stall.State = "suspected"
	r := store.UsageReport{FirstDay: "2026-12-28", LastDay: "2026-12-29", From: time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC),
		Machines: []store.UsageMachine{m, {MachineID: "m2", DisplayName: "Lab", Claude: store.UsageClaude{State: "off"}, OpenClaw: store.UsageOpenClaw{State: "not_installed"}}}}
	r.Machines[1].Lights.Budget.State = "off"
	r.Machines[1].Lights.Rate.State = "off"
	r.Machines[1].Lights.Stall.State = "none"
	check := func(file, content string) {
		t.Helper()
		doc := UsageReportCSV(r)
		got, err := ReportCSV(doc)
		if err != nil || doc.Filename != file || got != "\ufeff"+content {
			t.Fatalf("%s %v\n%s", doc.Filename, err, got)
		}
	}
	check("ai-usage-2026-12-28-to-2026-12-29.csv",
		"machine_id,display_name,claude_state,claude_input_uncached,claude_cache_read,claude_cache_write,claude_output,claude_total,claude_sessions,openclaw_state,openclaw_runs,openclaw_ok,openclaw_failed,openclaw_tokens,openclaw_unknown_tokens,total_tokens,partial,budget_light,rate_light,stall_light\n"+
			"m1,Box,data,1,2,3,4,10,2,data,8,6,1,77,1,87,true,within,high,suspected\nm2,Lab,off,,,,,,,not_installed,,,,,,,false,off,off,none\n")
	r.Machines = r.Machines[:1]
	r.Machines[0].ByDay = []store.UsageDay{{Day: "2026-12-29", Claude: c, OpenClaw: o, TotalTokens: &n}, {Day: "2026-12-28"}}
	check("ai-usage-m1-2026-12-28-to-2026-12-29.csv",
		"day,claude_input_uncached,claude_cache_read,claude_cache_write,claude_output,claude_total,claude_sessions,openclaw_runs,openclaw_ok,openclaw_failed,openclaw_tokens,openclaw_unknown_tokens,total_tokens\n"+
			"2026-12-29,1,2,3,4,10,2,8,6,1,77,1,87\n2026-12-28,,,,,,,,,,,,\n")
}
