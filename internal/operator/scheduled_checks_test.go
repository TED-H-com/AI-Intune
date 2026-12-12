package operator

import (
	"reflect"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/scheduledcheck"
)

func TestScheduledCheckResults(t *testing.T) {
	for _, tc := range []struct {
		status, want string
		failures     int
		findings     []CheckFinding
	}{
		{"passed", "passed", 0, nil},
		{"failed", "failed", 5, []CheckFinding{{Reason: "failed_runs", Count: 5}}},
		{"failed", "failed", scheduledcheck.HistoryLimit, []CheckFinding{{Reason: "failed_runs_at_least", Count: scheduledcheck.HistoryLimit}}},
		{"not_run", "not_run", 1, nil},
		{"pending", "not_run", 0, nil},
	} {
		t.Run(tc.status, func(t *testing.T) {
			r := scheduledcheck.Result{Status: tc.status, At: time.Date(2026, 10, 19, 16, 0, 0, 0, time.UTC), Reason: "create private script directory\nignored", ConsecutiveFailures: tc.failures}
			got := projectScheduledCheck(scheduledcheck.Schedule{ScriptID: "fleet-probe-v2", Name: "fleet-daily-health"}, r)
			if got.Status != tc.want || got.RanAt != "2026-10-19T16:00:00Z" || got.ScriptID != "fleet-probe-v2" || got.Schedule != "fleet-daily-health" || !reflect.DeepEqual(got.Findings, tc.findings) {
				t.Fatalf("projection: %+v", got)
			}
			if got.Reason != "create private script directory" {
				t.Fatalf("reason = %q", got.Reason)
			}
		})
	}
}
