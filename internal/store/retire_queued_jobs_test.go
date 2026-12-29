package store

import (
	"errors"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// queueJobForTest queues a job for machineID on a desired state with the given
// resource and spec, as the device actions and deployments do.
func queueJobForTest(t *testing.T, st *Store, machineID, kind, id, spec string) string {
	t.Helper()
	desiredID, revision, err := st.CreateDesiredState("machine", machineID, kind, id, spec, "operator:test")
	if err != nil {
		t.Fatal(err)
	}
	jobID, err := st.CreateJob(machineID, desiredID, revision, NewJob{ArtifactDigest: "sha256:" + kind + id})
	if err != nil {
		t.Fatal(err)
	}
	return jobID
}

func lifecycleRejectionCode(err error) string {
	var rejection *OperatorRequestError
	if errors.As(err, &rejection) {
		return rejection.Code
	}
	return ""
}

// Retiring a device withdraws each device action queued for it that no device
// has claimed (sync device data, collect diagnostics, the diagnostic job): the
// preview counts them, and the retirement ends them as rejected at its own
// time. A restore withdraws nothing.
func TestRetireWithdrawsQueuedDeviceActions(t *testing.T) {
	for name, resource := range map[string][3]string{
		"sync device data":    {model.DeviceSyncResourceKind, model.DeviceSyncResourceID, model.DeviceSyncSpecJSON},
		"collect diagnostics": {model.CollectDiagnosticsResourceKind, model.CollectDiagnosticsResourceID, model.CollectDiagnosticsSpecJSON},
		"diagnostic job":      {OperatorDiagnosticNoopResourceKind, OperatorDiagnosticNoopResourceID, OperatorDiagnosticNoopSpec},
	} {
		t.Run(name, func(t *testing.T) {
			st := newTestStore(t)
			now := time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC)
			st.nowFn = func() time.Time { return now }
			machineID := mustEnroll(t, st, "retire-queued", now.Add(-time.Hour))
			other := mustEnroll(t, st, "retire-queued-other", now.Add(-time.Hour))
			jobID := queueJobForTest(t, st, machineID, resource[0], resource[1], resource[2])
			otherJob := queueJobForTest(t, st, other, resource[0], resource[1], resource[2])

			preview := lifecyclePreview(t, st, machineID, MachineLifecycleRetired)
			if len(preview.Blockers) != 0 || preview.ActiveJobCount != 1 || preview.QueuedJobsWithdrawn != 1 {
				t.Fatalf("retire preview blockers=%v active=%d withdrawn=%d, want none, 1 and 1",
					preview.Blockers, preview.ActiveJobCount, preview.QueuedJobsWithdrawn)
			}
			result, err := st.ApplyOperatorMachineLifecycle(operatorLifecycleRequest(machineID, preview, "retire-queued"))
			if err != nil || !result.Changed || result.State != MachineLifecycleRetired {
				t.Fatalf("retire result=%+v err=%v", result, err)
			}
			if got := countRows(t, st, `SELECT COUNT(*) FROM jobs WHERE job_id=? AND state=? AND terminal_at=?
			 AND lease_token IS NULL AND lease_expires_at IS NULL`, jobID, deploy.Rejected, fmtTime(now)); got != 1 {
				t.Fatalf("queued job was not withdrawn at the retirement time")
			}
			if got := countRows(t, st, `SELECT COUNT(*) FROM jobs WHERE job_id=? AND state=?`, otherJob, deploy.NotStarted); got != 1 {
				t.Fatal("retiring one device withdrew another device's job")
			}
			if restore := lifecyclePreview(t, st, machineID, MachineLifecycleActive); restore.QueuedJobsWithdrawn != 0 ||
				len(restore.Blockers) != 0 {
				t.Fatalf("restore preview withdrawn=%d blockers=%v", restore.QueuedJobsWithdrawn, restore.Blockers)
			}
		})
	}
}

// A job the device has claimed, and a queued job that is not a device action,
// keep the device from being retired; the preview still counts the queued
// device actions beside them.
func TestRetireStaysBlockedByJobsItDoesNotWithdraw(t *testing.T) {
	st := newTestStore(t)
	now := time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return now }

	claimed := mustEnroll(t, st, "retire-claimed", now.Add(-time.Hour))
	claimedJob := queueJobForTest(t, st, claimed, model.DeviceSyncResourceKind, model.DeviceSyncResourceID, model.DeviceSyncSpecJSON)
	if _, err := st.ClaimJob(claimedJob, claimed, now, time.Minute); err != nil {
		t.Fatal(err)
	}
	deployment := mustEnroll(t, st, "retire-deployment", now.Add(-time.Hour))
	queueJobForTest(t, st, deployment, OperatorDiagnosticNoopResourceKind, OperatorDiagnosticNoopResourceID, `{"kind":"install"}`)
	queueJobForTest(t, st, deployment, model.DeviceSyncResourceKind, model.DeviceSyncResourceID, model.DeviceSyncSpecJSON)

	for machineID, want := range map[string][2]int64{claimed: {1, 0}, deployment: {2, 1}} {
		preview := lifecyclePreview(t, st, machineID, MachineLifecycleRetired)
		if len(preview.Blockers) != 1 || preview.Blockers[0] != MachineLifecycleBlockerNonterminalJobs ||
			preview.ActiveJobCount != want[0] || preview.QueuedJobsWithdrawn != want[1] {
			t.Fatalf("%s retire preview blockers=%v active=%d withdrawn=%d, want the job blocker, %d and %d",
				machineID, preview.Blockers, preview.ActiveJobCount, preview.QueuedJobsWithdrawn, want[0], want[1])
		}
		_, err := st.ApplyOperatorMachineLifecycle(operatorLifecycleRequest(machineID, preview, "retire-blocked-"+machineID))
		if code := lifecycleRejectionCode(err); code != OperatorCodeMachineActiveJob {
			t.Fatalf("%s retire err=%v, want %s", machineID, err, OperatorCodeMachineActiveJob)
		}
		if got := countRows(t, st, `SELECT COUNT(*) FROM jobs WHERE machine_id=? AND state=?`, machineID, deploy.Rejected); got != 0 {
			t.Fatalf("%s: a refused retirement withdrew %d jobs", machineID, got)
		}
	}
}

// A retire preview that counted a queued device action is stale once the
// device claims that job: the retirement no longer withdraws it.
func TestRetirePreviewGoesStaleWhenTheDeviceClaimsAQueuedAction(t *testing.T) {
	st := newTestStore(t)
	now := time.Date(2026, 9, 14, 12, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return now }
	machineID := mustEnroll(t, st, "retire-race", now.Add(-time.Hour))
	jobID := queueJobForTest(t, st, machineID, model.DeviceSyncResourceKind, model.DeviceSyncResourceID, model.DeviceSyncSpecJSON)
	preview := lifecyclePreview(t, st, machineID, MachineLifecycleRetired)
	if len(preview.Blockers) != 0 || preview.QueuedJobsWithdrawn != 1 {
		t.Fatalf("preview blockers=%v withdrawn=%d", preview.Blockers, preview.QueuedJobsWithdrawn)
	}
	if _, err := st.ClaimJob(jobID, machineID, now, time.Minute); err != nil {
		t.Fatal(err)
	}
	_, err := st.ApplyOperatorMachineLifecycle(operatorLifecycleRequest(machineID, preview, "retire-race"))
	if code := lifecycleRejectionCode(err); code != OperatorCodePreviewStale {
		t.Fatalf("retire after the claim err=%v, want %s", err, OperatorCodePreviewStale)
	}
	if got := countRows(t, st, `SELECT COUNT(*) FROM jobs WHERE job_id=? AND state=?`, jobID, deploy.Claimed); got != 1 {
		t.Fatal("the claimed job changed")
	}
	if got := countRows(t, st, `SELECT COUNT(*) FROM machine_registry WHERE machine_id=? AND retired_at IS NULL`, machineID); got != 1 {
		t.Fatal("the device was retired")
	}
}
