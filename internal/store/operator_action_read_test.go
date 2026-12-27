package store

import (
	"reflect"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestReadOperatorFixedActionsMatchesPreviews(t *testing.T) {
	for _, tc := range []string{"both", "sync", "diagnostics", "disabled", "unknown", "retired", "busy"} {
		t.Run(tc, func(t *testing.T) {
			st, id, now := deviceSyncFixture(t)
			c := healthyCheckin(now)
			c.DeviceSyncV1 = tc != "diagnostics"
			c.CollectDiagnosticsV1 = tc != "sync"
			enabled := tc != "disabled"
			c.JobsEnabled = &enabled
			if tc == "unknown" {
				c.JobsEnabled = nil
			}
			if err := st.RecordCheckin(id, c, now); err != nil {
				t.Fatal(err)
			}
			switch tc {
			case "retired":
				if err := st.RetireMachine(id, now); err != nil {
					t.Fatal(err)
				}
			case "busy":
				p, err := st.PreviewOperatorDeviceSync(id, model.DeviceSyncDefaultTimeoutSeconds)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := st.ApplyOperatorDeviceSync(deviceSyncRequest(id, p, "sample-sync")); err != nil {
					t.Fatal(err)
				}
			}
			sync, err := st.PreviewOperatorDeviceSync(id, model.DeviceSyncDefaultTimeoutSeconds)
			if err != nil {
				t.Fatal(err)
			}
			diagnostics, err := st.PreviewOperatorCollectDiagnostics(id, model.CollectDiagnosticsDefaultTimeoutSeconds)
			if err != nil {
				t.Fatal(err)
			}
			reads := 0
			if err := st.TraceSQL(func(q string, _ []any, _ time.Duration) {
				if q == "SELECT received_at FROM machine_checkins WHERE machine_id=?" {
					reads++
				}
			}); err != nil {
				t.Fatal(err)
			}
			got, err := st.ReadOperatorFixedActions(t.Context(), id, true, true)
			if err != nil || got.SyncErr != nil || got.DiagnosticsErr != nil || reads != 1 {
				t.Fatalf("read errors %v %v %v, history scans %d", err, got.SyncErr, got.DiagnosticsErr, reads)
			}
			if !reflect.DeepEqual(got.Sync, sync.OperatorDeviceSyncImpact) || !reflect.DeepEqual(got.Diagnostics, diagnostics.OperatorCollectDiagnosticsImpact) {
				t.Error("catalogue and form impacts differ")
			}
		})
	}
}

func TestReadOperatorFixedActionsRejectsNoncanonicalHistory(t *testing.T) {
	st, id, now := deviceSyncFixture(t)
	// Keep the latest check-in valid so only the history scan sees the offset.
	older := now.Add(-2 * time.Minute)
	if _, err := st.DB().Exec(`INSERT INTO machine_checkins(machine_id,sent_at,received_at,jobs_enabled)
		VALUES (?1,?2,replace(?2,'Z','+00:00'),1)`, id, fmtTime(older)); err != nil {
		t.Fatal(err)
	}
	_, err := st.PreviewOperatorDeviceSync(id, model.DeviceSyncDefaultTimeoutSeconds)
	if err == nil || err.Error() != "store: device sync target projection is invalid" {
		t.Errorf("sync preview error = %v, want invalid projection", err)
	}
	_, err = st.PreviewOperatorCollectDiagnostics(id, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err == nil || err.Error() != "store: collect diagnostics target projection is invalid" {
		t.Errorf("diagnostics preview error = %v, want invalid projection", err)
	}
	if _, err := st.ReadOperatorFixedActions(t.Context(), id, true, true); err == nil {
		t.Error("read accepted a noncanonical receipt in check-in history")
	}
}
