package operator

import (
	"time"

	"github.com/TED-H-com/AI-Intune/internal/scheduledcheck"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
)

// ScheduledCheckReports reuses the read-report presentation without exposing
// raw script output. Missing recent slots supersede older successful jobs.
func (s *Service) ScheduledCheckReports(now time.Time) (map[string][]ReadReport, error) {
	schedules, err := s.store.ScheduledChecks(now.Add(-30*24*time.Hour), now, false)
	if err != nil {
		return nil, err
	}
	out := map[string][]ReadReport{}
	for _, schedule := range schedules {
		if scriptcatalog.IsReadReport(schedule.ScriptID) {
			continue
		}
		for _, target := range schedule.Targets {
			out[target.MachineID] = append(out[target.MachineID], projectScheduledCheck(schedule, target))
		}
	}
	return out, nil
}

func projectScheduledCheck(schedule scheduledcheck.Schedule, target scheduledcheck.Result) ReadReport {
	out := ReadReport{ScriptID: schedule.ScriptID, Status: "not_run", Schedule: scheduledcheck.Text(schedule.Name, 100), Reason: scheduledcheck.Reason(target.Reason)}
	if !target.At.IsZero() {
		out.RanAt = target.At.UTC().Format(time.RFC3339)
	}
	switch target.Status {
	case "passed", "failed":
		out.Status = target.Status
	}
	if target.ConsecutiveFailures >= scheduledcheck.HistoryLimit {
		out.Findings = append(out.Findings, CheckFinding{Reason: "failed_runs_at_least", Count: target.ConsecutiveFailures})
	} else if target.ConsecutiveFailures > 1 {
		out.Findings = append(out.Findings, CheckFinding{Reason: "failed_runs", Count: target.ConsecutiveFailures})
	}
	return out
}
