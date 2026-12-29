package operator

import (
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	DefaultUsageReportDays = 7
	MaxUsageReportDays     = store.UsageReportMaxDays
)

func (s *Service) UsageReport(machine string, days int, now time.Time) (store.UsageReport, error) {
	if days == 0 {
		days = DefaultUsageReportDays
	}
	settings, err := s.store.UsageAlertSettings()
	if err != nil {
		return store.UsageReport{}, err
	}
	zone, err := time.LoadLocation(settings.DayZone)
	if err != nil {
		return store.UsageReport{}, err
	}
	return s.store.UsageReportWithSettings(machine, days, now, zone, settings)
}

// UsageDates returns the inclusive local dates for the report heading and download.
func UsageDates(report store.UsageReport) (string, string) {
	return report.FirstDay, report.LastDay
}

func UsageReportCSV(report store.UsageReport) ReportCSVDocument {
	first, last := UsageDates(report)
	name := first + "-to-" + last + ".csv"
	var doc ReportCSVDocument
	columns := func(keys ...string) {
		for _, key := range keys {
			doc.Columns = append(doc.Columns, ReportCSVColumn{Key: key, Header: key})
		}
	}
	daily := len(report.Machines) == 1 && report.Machines[0].ByDay != nil
	if daily {
		name = report.Machines[0].MachineID + "-" + name
		columns("day")
	} else {
		columns("machine_id", "display_name", "claude_state")
	}
	doc.Filename = "ai-usage-" + name
	columns("claude_input_uncached", "claude_cache_read", "claude_cache_write", "claude_output", "claude_total", "claude_sessions")
	if !daily {
		columns("openclaw_state")
	}
	columns("openclaw_runs", "openclaw_ok", "openclaw_failed", "openclaw_tokens", "openclaw_unknown_tokens", "total_tokens")
	if !daily {
		columns("partial", "budget_light", "rate_light", "stall_light")
	}
	row := func(m store.UsageMachine, day string, c *store.UsageClaudeCounts, o *store.UsageOpenClawCounts, total *int64) {
		var cells []string
		if daily {
			cells = append(cells, day)
		} else {
			cells = append(cells, m.MachineID, m.DisplayName, m.Claude.State)
		}
		if c == nil {
			cells = append(cells, "", "", "", "", "", "")
		} else {
			for _, n := range []int64{c.InputUncached, c.CacheRead, c.CacheWrite, c.Output, c.Total, c.Sessions} {
				cells = append(cells, strconv.FormatInt(n, 10))
			}
		}
		if !daily {
			cells = append(cells, m.OpenClaw.State)
		}
		if o == nil {
			cells = append(cells, "", "", "", "", "")
		} else {
			for _, n := range []int64{o.Runs, o.OK, o.Failed, o.Tokens, o.UnknownTokens} {
				cells = append(cells, strconv.FormatInt(n, 10))
			}
		}
		value := ""
		if total != nil {
			value = strconv.FormatInt(*total, 10)
		}
		cells = append(cells, value)
		if !daily {
			cells = append(cells, strconv.FormatBool(m.Partial), m.Lights.Budget.State, m.Lights.Rate.State, m.Lights.Stall.State)
		}
		doc.Rows = append(doc.Rows, cells)
	}
	for _, m := range report.Machines {
		if daily {
			for _, d := range m.ByDay {
				row(m, d.Day, d.Claude, d.OpenClaw, d.TotalTokens)
			}
		} else {
			row(m, "", m.Claude.Counts, m.OpenClaw.Counts, m.TotalTokens)
		}
	}
	return doc
}
