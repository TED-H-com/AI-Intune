package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestUsageReportCLI(t *testing.T) {
	f := usageReportFixture(t)
	base, deps := reportCLIServer(t, f)
	run := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if err := runUsageReportCommandWithDeps(t.Context(), append(args, "--hub-url", base), &out, &stderr, deps); err != nil {
			t.Fatalf("%v: %v %s", args, err, stderr.String())
		}
		return out.String()
	}
	fleet := run()
	if !strings.HasPrefix(fleet, "Days 2026-12-23 to 2026-12-29, UTC\n") || !strings.Contains(fleet, "CLAUDE CODE") || !regexp.MustCompile(`TOTAL +BUDGET +RATE +STALL`).MatchString(fleet) || !regexp.MustCompile(`Off +Off +None`).MatchString(fleet) ||
		!strings.Contains(fleet, f.machine.id) || !strings.Contains(fleet, "All machines") || !strings.Contains(fleet, "Not reported") || strings.Count(fleet, " 175") != 4 {
		t.Fatal(fleet)
	}
	daily := run("--machine", f.machine.id, "--days", "2")
	if !strings.HasPrefix(daily, "Days 2026-12-28 to 2026-12-29, UTC\n") || !regexp.MustCompile(`(?m)^Usage collection +Not reported$`).MatchString(daily) || !strings.Contains(daily, "Claude Code") ||
		!regexp.MustCompile(`Daily budget +Off\n15-minute rate +Off\nOpenClaw stall +None\nDAY +INPUT`).MatchString(daily) || !strings.Contains(daily, "OpenClaw") || !strings.Contains(daily, "No data") || !strings.Contains(daily, "175") || strings.LastIndex(daily, "2026-12-29") > strings.LastIndex(daily, "2026-12-28") {
		t.Fatal(daily)
	}
	var r store.UsageReport
	if err := json.Unmarshal([]byte(run("--json")), &r); err != nil || r.Days != 7 || *r.Totals.TotalTokens != 175 {
		t.Fatal(r, err)
	}
	if rows := reportCLIExportRows(t, run("--csv")); len(rows) != 2 || rows[0][16] != "partial" || rows[1][15] != "175" {
		t.Fatal(rows)
	}
	if rows := reportCLIExportRows(t, run("--csv", "--machine", f.machine.id)); len(rows) != 8 || rows[1][0] != "2026-12-29" || rows[1][12] != "175" {
		t.Fatal(rows)
	}
	for _, args := range [][]string{{"--days", "0"}, {"--days", "31"}, {"--days", "07"}, {"--days", "+7"}, {"--json", "--csv"}, {"--machine", "missing"}} {
		var out, stderr bytes.Buffer
		err := runUsageReportCommandWithDeps(t.Context(), append(args, "--hub-url", base), &out, &stderr, deps)
		if err == nil || out.Len() != 0 || (args[0] == "--machine" && err.Error() != "Machine not found.") {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestUsageReportCLITotals(t *testing.T) {
	n := int64(175)
	for _, c := range []struct {
		tokens  *int64
		partial bool
		want    string
	}{{&n, false, "175"}, {&n, true, "175 Partial"}, {nil, true, "No data"}, {nil, false, "Not collected"}} {
		if got := usageTotalLabel(c.tokens, c.partial); got != c.want {
			t.Errorf("usageTotalLabel(%v, %v) = %q, want %q", c.tokens != nil, c.partial, got, c.want)
		}
	}
}
