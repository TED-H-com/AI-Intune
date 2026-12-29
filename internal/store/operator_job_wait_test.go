package store

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// The previews call a device silent past the deadline the device page uses,
// and name its last check-in.
func TestJobPreviewsSayWhenTheDeviceIsNotReporting(t *testing.T) {
	cases := []struct {
		name    string
		fixture func(*testing.T) (*Store, string, time.Time)
		preview func(*Store, string) (JobWait, int, error)
	}{
		{"device sync", deviceSyncFixture, func(st *Store, id string) (JobWait, int, error) {
			p, err := st.PreviewOperatorDeviceSync(id, model.DeviceSyncDefaultTimeoutSeconds)
			return p.JobWait, len(p.Blockers), err
		}},
		{"collect diagnostics", collectDiagnosticsFixture, func(st *Store, id string) (JobWait, int, error) {
			p, err := st.PreviewOperatorCollectDiagnostics(id, model.CollectDiagnosticsDefaultTimeoutSeconds)
			return p.JobWait, len(p.Blockers), err
		}},
		{"noop", diagnosticNoopFixture, func(st *Store, id string) (JobWait, int, error) {
			p, err := st.PreviewOperatorDiagnosticNoop(id, OperatorDiagnosticNoopDefaultTimeout)
			return p.JobWait, len(p.Blockers), err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, id, now := tc.fixture(t)
			if wait, blockers, err := tc.preview(st, id); err != nil || blockers != 0 || wait.NotReportingSince != nil {
				t.Fatalf("reporting device wait=%+v blockers=%d err=%v", wait, blockers, err)
			}
			schedule, ok, err := st.NextCheckin(id, now)
			if err != nil || !ok {
				t.Fatalf("schedule ok=%v err=%v", ok, err)
			}
			st.nowFn = func() time.Time { return schedule.Deadline }
			if wait, _, err := tc.preview(st, id); err != nil || wait.NotReportingSince != nil {
				t.Fatalf("at the deadline wait=%+v err=%v", wait, err)
			}
			st.nowFn = func() time.Time { return schedule.Deadline.Add(time.Second) }
			wait, blockers, err := tc.preview(st, id)
			if err != nil || blockers != 0 || wait.NotReportingSince == nil ||
				!wait.NotReportingSince.Equal(now.Add(-time.Minute)) {
				t.Fatalf("past the deadline wait=%+v blockers=%d err=%v", wait, blockers, err)
			}
		})
	}
}
