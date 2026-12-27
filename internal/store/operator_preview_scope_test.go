package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// A preview binds the device and the action. A routine check-in or a job on
// another device leaves both unchanged; a rename or a job on the same device
// changes them.

func previewScopeRename(t *testing.T, st *Store, machineID, name string) {
	t.Helper()
	preview, err := st.PreviewOperatorMachineRename(machineID, name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOperatorMachineRename(renameRequest(machineID, preview, "rename-"+name)); err != nil {
		t.Fatal(err)
	}
}

func previewScopeCheckin(t *testing.T, st *Store, machineID string, at time.Time, edit func(*model.Checkin)) {
	t.Helper()
	checkin := healthyCheckin(at)
	if edit != nil {
		edit(&checkin)
	}
	if err := st.RecordCheckin(machineID, checkin, at); err != nil {
		t.Fatal(err)
	}
}

func TestOperatorDeviceSyncPreviewOutlivesCheckinAndOtherDevices(t *testing.T) {
	st, machineID, now := deviceSyncFixture(t)
	preview, err := st.PreviewOperatorDeviceSync(machineID, model.DeviceSyncDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	syncCapable := func(c *model.Checkin) { c.DeviceSyncV1 = true }
	routine := now.Add(-30 * time.Second)
	previewScopeCheckin(t, st, machineID, routine, syncCapable)
	otherID := mustEnroll(t, st, "sync-bnode", now.Add(-time.Hour))
	previewScopeCheckin(t, st, otherID, now.Add(-time.Minute), syncCapable)
	otherPreview, err := st.PreviewOperatorDeviceSync(otherID, model.DeviceSyncDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOperatorDeviceSync(deviceSyncRequest(otherID, otherPreview, "device-sync-other-device")); err != nil {
		t.Fatal(err)
	}
	req := deviceSyncRequest(machineID, preview, "device-sync-after-checkin")
	result, err := st.ApplyOperatorDeviceSync(req)
	if err != nil {
		t.Fatalf("apply after a check-in and another device's sync: %v", err)
	}
	if result.PreviewDigest != preview.PreviewDigest || result.Revision != 2 ||
		result.CurrentResourceRevision != 1 || result.PlannedRevision != 2 ||
		result.LatestCheckinReceivedAt == nil || !result.LatestCheckinReceivedAt.Equal(routine) {
		t.Fatalf("result=%+v", result)
	}
	replay, err := st.ApplyOperatorDeviceSync(req)
	if err != nil || !replay.Replayed || replay.JobID != result.JobID || replay.PreviewDigest != preview.PreviewDigest {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
}

func TestOperatorDeviceSyncPreviewVoidedByRenameOrJobOnDevice(t *testing.T) {
	t.Run("rename", func(t *testing.T) {
		st, machineID, _ := deviceSyncFixture(t)
		preview, err := st.PreviewOperatorDeviceSync(machineID, model.DeviceSyncDefaultTimeoutSeconds)
		if err != nil {
			t.Fatal(err)
		}
		previewScopeRename(t, st, machineID, "sync-renamed")
		req := deviceSyncRequest(machineID, preview, "device-sync-after-rename")
		req.ConfirmDisplayName = "sync-renamed"
		if _, err := st.ApplyOperatorDeviceSync(req); !errors.Is(err, ErrDeviceSyncPreviewStale) {
			t.Fatalf("apply after rename err=%v", err)
		}
	})
	t.Run("job on the device", func(t *testing.T) {
		st, machineID, _ := deviceSyncFixture(t)
		preview, err := st.PreviewOperatorDeviceSync(machineID, model.DeviceSyncDefaultTimeoutSeconds)
		if err != nil {
			t.Fatal(err)
		}
		noop, err := st.PreviewOperatorDiagnosticNoop(machineID, OperatorDiagnosticNoopDefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApplyOperatorDiagnosticNoop(diagnosticNoopRequest(machineID, noop)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApplyOperatorDeviceSync(deviceSyncRequest(machineID, preview, "device-sync-after-job")); !errors.Is(err, ErrDeviceSyncPreviewStale) {
			t.Fatalf("apply after a job opened on the device err=%v", err)
		}
	})
}

func TestOperatorCollectDiagnosticsPreviewOutlivesCheckinAndOtherDevices(t *testing.T) {
	st, machineID, now := collectDiagnosticsFixture(t)
	preview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	collectCapable := func(c *model.Checkin) { c.CollectDiagnosticsV1 = true }
	routine := now.Add(-30 * time.Second)
	previewScopeCheckin(t, st, machineID, routine, collectCapable)
	otherID := mustEnroll(t, st, "diag-bnode", now.Add(-time.Hour))
	previewScopeCheckin(t, st, otherID, now.Add(-time.Minute), collectCapable)
	otherPreview, err := st.PreviewOperatorCollectDiagnostics(otherID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOperatorCollectDiagnostics(collectDiagnosticsRequest(otherID, otherPreview, "collect-other-device")); err != nil {
		t.Fatal(err)
	}
	req := collectDiagnosticsRequest(machineID, preview, "collect-after-checkin")
	result, err := st.ApplyOperatorCollectDiagnostics(req)
	if err != nil {
		t.Fatalf("apply after a check-in and another device's collection: %v", err)
	}
	if result.PreviewDigest != preview.PreviewDigest || result.Revision != 2 ||
		result.CurrentResourceRevision != 1 || result.PlannedRevision != 2 ||
		result.LatestCheckinReceivedAt == nil || !result.LatestCheckinReceivedAt.Equal(routine) {
		t.Fatalf("result=%+v", result)
	}
	replay, err := st.ApplyOperatorCollectDiagnostics(req)
	if err != nil || !replay.Replayed || replay.JobID != result.JobID {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
}

func TestOperatorCollectDiagnosticsPreviewVoidedByRenameOrJobOnDevice(t *testing.T) {
	t.Run("rename", func(t *testing.T) {
		st, machineID, _ := collectDiagnosticsFixture(t)
		preview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
		if err != nil {
			t.Fatal(err)
		}
		previewScopeRename(t, st, machineID, "diag-renamed")
		req := collectDiagnosticsRequest(machineID, preview, "collect-after-rename")
		req.ConfirmDisplayName = "diag-renamed"
		if _, err := st.ApplyOperatorCollectDiagnostics(req); !errors.Is(err, ErrCollectDiagnosticsPreviewStale) {
			t.Fatalf("apply after rename err=%v", err)
		}
	})
	t.Run("job on the device", func(t *testing.T) {
		st, machineID, _ := collectDiagnosticsFixture(t)
		preview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApplyOperatorCollectDiagnostics(collectDiagnosticsRequest(machineID, preview, "collect-first")); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApplyOperatorCollectDiagnostics(collectDiagnosticsRequest(machineID, preview, "collect-second")); !errors.Is(err, ErrCollectDiagnosticsPreviewStale) {
			t.Fatalf("second apply of one preview while its job is open err=%v", err)
		}
	})
}

func TestOperatorDiagnosticNoopPreviewOutlivesCheckinAndOtherDevices(t *testing.T) {
	st, machineID, now := diagnosticNoopFixture(t)
	preview, err := st.PreviewOperatorDiagnosticNoop(machineID, OperatorDiagnosticNoopDefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	previewScopeCheckin(t, st, machineID, now.Add(-30*time.Second), nil)
	otherID := mustEnroll(t, st, "diagnostic-bnode", now.Add(-time.Hour))
	previewScopeCheckin(t, st, otherID, now.Add(-time.Minute), nil)
	otherPreview, err := st.PreviewOperatorDiagnosticNoop(otherID, OperatorDiagnosticNoopDefaultTimeout)
	if err != nil {
		t.Fatal(err)
	}
	otherReq := diagnosticNoopRequest(otherID, otherPreview)
	otherReq.IdempotencyKey, otherReq.RequestDigest = "diagnostic-noop-other", "sha256:diagnostic-other-request"
	if _, err := st.ApplyOperatorDiagnosticNoop(otherReq); err != nil {
		t.Fatal(err)
	}
	result, err := st.ApplyOperatorDiagnosticNoop(diagnosticNoopRequest(machineID, preview))
	if err != nil {
		t.Fatalf("apply after a check-in and another device's drill: %v", err)
	}
	if result.PreviewDigest != preview.PreviewDigest || result.Revision != 2 ||
		result.CurrentResourceRevision != 1 || result.PlannedRevision != 2 {
		t.Fatalf("result=%+v", result)
	}
}

func TestOperatorDiagnosticNoopPreviewVoidedByRenameOrJobOnDevice(t *testing.T) {
	t.Run("rename", func(t *testing.T) {
		st, machineID, _ := diagnosticNoopFixture(t)
		preview, err := st.PreviewOperatorDiagnosticNoop(machineID, OperatorDiagnosticNoopDefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		previewScopeRename(t, st, machineID, "diagnostic-renamed")
		req := diagnosticNoopRequest(machineID, preview)
		req.ConfirmDisplayName = "diagnostic-renamed"
		if _, err := st.ApplyOperatorDiagnosticNoop(req); !errors.Is(err, ErrDiagnosticPreviewStale) {
			t.Fatalf("apply after rename err=%v", err)
		}
	})
	t.Run("job on the device", func(t *testing.T) {
		st, machineID, _ := diagnosticNoopFixture(t)
		preview, err := st.PreviewOperatorDiagnosticNoop(machineID, OperatorDiagnosticNoopDefaultTimeout)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ApplyOperatorDiagnosticNoop(diagnosticNoopRequest(machineID, preview)); err != nil {
			t.Fatal(err)
		}
		second := diagnosticNoopRequest(machineID, preview)
		second.IdempotencyKey, second.RequestDigest = "diagnostic-noop-second", "sha256:diagnostic-second-request"
		if _, err := st.ApplyOperatorDiagnosticNoop(second); !errors.Is(err, ErrDiagnosticPreviewStale) {
			t.Fatalf("second apply of one preview while its job is open err=%v", err)
		}
	})
}

// A receipt an earlier Hub wrote carries the digest that also bound check-in
// times and revisions; replaying it still returns the receipt.
func TestOperatorDeviceSyncReplaysReceiptWithEarlierDigest(t *testing.T) {
	st, machineID, _ := deviceSyncFixture(t)
	preview, err := st.PreviewOperatorDeviceSync(machineID, model.DeviceSyncDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	req := deviceSyncRequest(machineID, preview, "device-sync-earlier-receipt")
	result, err := st.ApplyOperatorDeviceSync(req)
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := st.DB().QueryRow(`SELECT response_json FROM operator_idempotency
		WHERE idempotency_key=?`, req.IdempotencyKey).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	receipt, err := decodeOperatorDeviceSyncReceipt(raw)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := operatorDeviceSyncSnapshot{
		MachineID: receipt.MachineID, DisplayName: receipt.DisplayName,
		LifecycleRevision: receipt.LifecycleRevision, JobsEnabled: receipt.JobsEnabled,
		DeviceSyncV1: receipt.DeviceSyncV1, LatestCheckinSentAt: receipt.LatestCheckinSentAt,
		LatestCheckinReceivedAt: receipt.LatestCheckinReceivedAt, ActiveJobCount: receipt.ActiveJobCount,
		CurrentResourceRevision: receipt.CurrentResourceRevision,
	}
	earlier := preview
	earlier.PreviewDigest = operatorDeviceSyncFullPreviewDigest(snapshot, receipt.OperatorDeviceSyncImpact)
	if earlier.PreviewDigest == preview.PreviewDigest {
		t.Fatal("the earlier digest equals the current one")
	}
	earlierReq := deviceSyncRequest(machineID, earlier, req.IdempotencyKey)
	receipt.PreviewDigest = earlier.PreviewDigest
	changed, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE operator_idempotency SET response_json=?,request_digest=?
		WHERE idempotency_key=?`, string(changed), earlierReq.RequestDigest, req.IdempotencyKey); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE audit_log SET detail=?,request_digest=?
		WHERE action='device-sync' AND idempotency_key=?`,
		operatorDeviceSyncSuccessAuditDetail(receipt), earlierReq.RequestDigest, req.IdempotencyKey); err != nil {
		t.Fatal(err)
	}
	replay, err := st.ApplyOperatorDeviceSync(earlierReq)
	if err != nil || !replay.Replayed || replay.JobID != result.JobID || replay.PreviewDigest != earlier.PreviewDigest {
		t.Fatalf("replay of an earlier receipt=%+v err=%v", replay, err)
	}
}
