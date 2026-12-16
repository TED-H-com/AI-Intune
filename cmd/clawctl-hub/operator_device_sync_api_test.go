package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// recordDeviceSyncCheckin records a heartbeat from an Agent with jobs on. sync
// says whether that Agent reported that it can send a full report on request.
func recordDeviceSyncCheckin(t *testing.T, f jobsFixture, sync bool) {
	t.Helper()
	jobsEnabled := true
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: jobsTestNow,
		AgentVersion: "device-sync-api-test", BootID: "boot-device-sync", AgentSeq: 1,
		JobsEnabled: &jobsEnabled, DeviceSyncV1: sync,
	}, jobsTestNow); err != nil {
		t.Fatal(err)
	}
}

func TestOperatorDeviceSyncPreviewCreateReplayAndAudit(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDeviceSyncCheckin(t, f, true)
	base := "/v1/operator/machines/" + f.machine.id
	previewRec := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-preview", "",
		`{"execution_timeout_seconds":45}`)
	if previewRec.Code != http.StatusOK || previewRec.Header().Get("Cache-Control") != "no-store" ||
		previewRec.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("preview=%d headers=%v body=%s", previewRec.Code, previewRec.Header(), previewRec.Body.String())
	}
	var preview store.OperatorDeviceSyncPreviewResult
	if err := json.Unmarshal(previewRec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.MachineID != f.machine.id || preview.DisplayName != "cnode-operator" ||
		preview.Kind != model.DeviceSyncJobKind || preview.ExecutionTimeoutSeconds != 45 ||
		preview.ChangesMachineConfiguration || !preview.CreatesJob ||
		preview.DeviceSyncV1 == nil || !*preview.DeviceSyncV1 ||
		preview.JobsEnabled == nil || !*preview.JobsEnabled || preview.LatestCheckinSentAt == nil ||
		preview.ActiveJobCount != 0 || preview.Blockers == nil || len(preview.Blockers) != 0 ||
		preview.PreviewDigest == "" {
		t.Fatalf("preview=%+v", preview)
	}
	body := fmt.Sprintf(`{"execution_timeout_seconds":45,"confirm_display_name":"cnode-operator","preview_digest":%q,"reason":"refresh after a disk swap"}`, preview.PreviewDigest)
	fresh := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-jobs", "device-sync-api-key", body)
	if fresh.Code != http.StatusCreated || fresh.Header().Get("Idempotency-Replayed") != "" ||
		fresh.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("fresh=%d headers=%v body=%s", fresh.Code, fresh.Header(), fresh.Body.String())
	}
	var result store.OperatorDeviceSyncResult
	if err := json.Unmarshal(fresh.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.JobID == "" || result.DesiredID == "" || result.MachineID != f.machine.id ||
		result.DisplayName != "cnode-operator" || result.Replayed || result.Revision != result.PlannedRevision ||
		result.PreviewDigest != preview.PreviewDigest ||
		fresh.Header().Get("Location") != "/v1/operator/jobs/"+result.JobID ||
		fresh.Header().Get("ETag") != fmt.Sprintf(`"device-sync-revision-%d"`, result.Revision) {
		t.Fatalf("result=%+v headers=%v", result, fresh.Header())
	}
	job, err := f.store.Job(result.JobID)
	if err != nil || job.MachineID != f.machine.id || job.DesiredID != result.DesiredID ||
		job.ExecutionTimeout != 45 || job.State != deploy.NotStarted {
		t.Fatalf("job=%+v err=%v", job, err)
	}
	replay := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-jobs", "device-sync-api-key", body)
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay=%d headers=%v body=%s", replay.Code, replay.Header(), replay.Body.String())
	}
	var replayed store.OperatorDeviceSyncResult
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil || !replayed.Replayed ||
		replayed.JobID != result.JobID || replayed.DesiredID != result.DesiredID {
		t.Fatalf("replayed=%+v err=%v", replayed, err)
	}
	entries, err := f.store.Audit(f.machine.id, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("audit=%+v err=%v", entries, err)
	}
	for _, entry := range entries {
		if entry.Action != store.AuditDeviceSync || entry.AuthSubject != "tailscale-user:42" ||
			entry.AuthCapability != "example.com/cap/clawctl-operate" || entry.SourceKind != "operator-api" ||
			entry.RequestDigest == "" || entry.IdempotencyKey != "device-sync-api-key" || !entry.OK {
			t.Fatalf("audit=%+v", entry)
		}
	}
}

// An Agent that never said it can sync gets no job: the preview names the
// blocker, and a create with that preview is refused as a fleet fact (409),
// so automation does not retry the same request.
func TestOperatorDeviceSyncRefusesAnAgentThatCannotSync(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDeviceSyncCheckin(t, f, false)
	base := "/v1/operator/machines/" + f.machine.id
	// The JSON API takes no implied timeout: the digest binds the number the
	// caller chose. The console and CLI fill in the default themselves.
	missing := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-preview", "", `{}`)
	assertAPIError(t, missing, http.StatusBadRequest, store.OperatorCodeBadDeviceSyncTimeout)
	previewRec := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-preview", "",
		fmt.Sprintf(`{"execution_timeout_seconds":%d}`, model.DeviceSyncDefaultTimeoutSeconds))
	var preview store.OperatorDeviceSyncPreviewResult
	if err := json.Unmarshal(previewRec.Body.Bytes(), &preview); err != nil || previewRec.Code != http.StatusOK {
		t.Fatalf("preview=%d body=%s err=%v", previewRec.Code, previewRec.Body.String(), err)
	}
	if preview.ExecutionTimeoutSeconds != model.DeviceSyncDefaultTimeoutSeconds ||
		len(preview.Blockers) != 1 || preview.Blockers[0] != store.OperatorDeviceSyncBlockerCapabilityUnconfirmed {
		t.Fatalf("preview=%+v", preview)
	}
	body := fmt.Sprintf(`{"execution_timeout_seconds":%d,"confirm_display_name":"cnode-operator","preview_digest":%q,"reason":"old agent"}`,
		model.DeviceSyncDefaultTimeoutSeconds, preview.PreviewDigest)
	rejected := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-jobs", "old-agent-key", body)
	assertAPIError(t, rejected, http.StatusConflict, store.OperatorCodeDeviceSyncCapabilityUnconfirmed)
	jobs, err := f.store.ListJobs(f.machine.id, 10)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestOperatorDeviceSyncTransportAndDomainRejections(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDeviceSyncCheckin(t, f, true)
	base := "/v1/operator/machines/" + f.machine.id
	bad := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-jobs", "transport-key", `{"unknown":true}`)
	assertAPIError(t, bad, http.StatusBadRequest, "BAD_REQUEST")
	entries, err := f.store.Audit(f.machine.id, 10)
	if err != nil || len(entries) != 1 || entries[0].Action != store.AuditDeviceSync ||
		!entries[0].IsOperatorTransportRejection() || entries[0].RequestDigest != "" {
		t.Fatalf("transport audit=%+v err=%v", entries, err)
	}
	tooLong := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-preview", "", `{"execution_timeout_seconds":301}`)
	assertAPIError(t, tooLong, http.StatusBadRequest, store.OperatorCodeBadDeviceSyncTimeout)
	previewRec := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-preview", "", `{"execution_timeout_seconds":60}`)
	var p store.OperatorDeviceSyncPreviewResult
	if err := json.Unmarshal(previewRec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	wrongName := fmt.Sprintf(`{"execution_timeout_seconds":60,"confirm_display_name":"wrong","preview_digest":%q,"reason":"test mismatch"}`, p.PreviewDigest)
	rejected := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-jobs", "domain-key", wrongName)
	assertAPIError(t, rejected, http.StatusBadRequest, store.OperatorCodeConfirmationMismatch)
	replayed := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-jobs", "domain-key", wrongName)
	if replayed.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("a refused request replays its refusal: headers=%v body=%s", replayed.Header(), replayed.Body.String())
	}
	// A preview from before a newer check-in no longer describes the device.
	stale := fmt.Sprintf(`{"execution_timeout_seconds":90,"confirm_display_name":"cnode-operator","preview_digest":%q,"reason":"stale"}`, p.PreviewDigest)
	staleRec := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-jobs", "stale-key", stale)
	assertAPIError(t, staleRec, http.StatusPreconditionFailed, store.OperatorCodeDeviceSyncPreviewStale)
	missingKey := diagnosticOperatorRequest(t, f.mux, base+"/device-sync-jobs", "",
		fmt.Sprintf(`{"execution_timeout_seconds":60,"confirm_display_name":"cnode-operator","preview_digest":%q,"reason":"no key"}`, p.PreviewDigest))
	if missingKey.Code < 400 || missingKey.Code >= 500 {
		t.Fatalf("missing key=%d body=%s", missingKey.Code, missingKey.Body.String())
	}
}
