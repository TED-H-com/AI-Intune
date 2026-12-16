package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// recordCollectDiagnosticsCheckin records a heartbeat from an Agent with jobs
// on. collect says whether that Agent reported that it can send a diagnostics
// bundle on request.
func recordCollectDiagnosticsCheckin(t *testing.T, f jobsFixture, collect bool) {
	t.Helper()
	jobsEnabled := true
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: jobsTestNow,
		AgentVersion: "collect-diagnostics-api-test", BootID: "boot-collect-diagnostics", AgentSeq: 1,
		JobsEnabled: &jobsEnabled, CollectDiagnosticsV1: collect,
	}, jobsTestNow); err != nil {
		t.Fatal(err)
	}
}

// sendDiagnosticsBundle plays the Agent's side of one collect-diagnostics job:
// it claims the job, reports a start and then the bundle event.
func sendDiagnosticsBundle(t *testing.T, st *store.Store, jobID, machineID string) model.DiagnosticsBundle {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	token, err := st.ClaimJob(jobID, machineID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AppendJobEvent(jobID, machineID, token, 1, "start", `{}`, now, now); err != nil {
		t.Fatal(err)
	}
	uptime := int64(7200)
	bundle := model.DiagnosticsBundle{
		SchemaVersion: model.DiagnosticsBundleSchemaVersion, CollectedAt: now,
		Agent: model.DiagnosticsAgent{Version: "v0.1.0", OS: "linux", Arch: "amd64", GoVersion: "go1.27.5",
			StartedAt: now.Add(-time.Hour)},
		Host:    model.DiagnosticsHost{UptimeSeconds: &uptime, RootDiskFreeBytes: 1 << 30, RootDiskTotalBytes: 4 << 30},
		Journal: []model.DiagnosticsJournalEntry{{ResourceKind: "device", ResourceID: "diagnostics", MaxSeen: 1}},
		RecentLog: model.DiagnosticsRecentLog{Lines: []string{"agent: check-in sent", "agent: job started"},
			OmittedLines: 3, RedactedLines: 1},
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AppendJobEvent(jobID, machineID, token, 2, model.CollectDiagnosticsEventPhase, string(raw), now, now); err != nil {
		t.Fatal(err)
	}
	return bundle
}

// createCollectDiagnosticsJob records a capable check-in and creates one
// collect diagnostics job through the operator API, returning its job ID.
func createCollectDiagnosticsJob(t *testing.T, f jobsFixture) string {
	t.Helper()
	recordCollectDiagnosticsCheckin(t, f, true)
	base := "/v1/operator/machines/" + f.machine.id
	previewRec := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-preview", "", `{"execution_timeout_seconds":60}`)
	var preview store.OperatorCollectDiagnosticsPreviewResult
	if err := json.Unmarshal(previewRec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	created := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-jobs", "read-key", fmt.Sprintf(
		`{"execution_timeout_seconds":60,"confirm_display_name":"cnode-operator","preview_digest":%q,"reason":"read the bundle"}`, preview.PreviewDigest))
	var result store.OperatorCollectDiagnosticsResult
	if err := json.Unmarshal(created.Body.Bytes(), &result); err != nil || created.Code != http.StatusCreated {
		t.Fatalf("create=%d body=%s err=%v", created.Code, created.Body.String(), err)
	}
	return result.JobID
}

func TestOperatorCollectDiagnosticsPreviewCreateReplayAndAudit(t *testing.T) {
	f := observedOperatorFixture(t)
	recordCollectDiagnosticsCheckin(t, f, true)
	base := "/v1/operator/machines/" + f.machine.id
	previewRec := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-preview", "",
		`{"execution_timeout_seconds":45}`)
	if previewRec.Code != http.StatusOK || previewRec.Header().Get("Cache-Control") != "no-store" ||
		previewRec.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("preview=%d headers=%v body=%s", previewRec.Code, previewRec.Header(), previewRec.Body.String())
	}
	var preview store.OperatorCollectDiagnosticsPreviewResult
	if err := json.Unmarshal(previewRec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.MachineID != f.machine.id || preview.DisplayName != "cnode-operator" ||
		preview.Kind != model.CollectDiagnosticsJobKind || preview.ExecutionTimeoutSeconds != 45 ||
		preview.ChangesMachineConfiguration || !preview.CreatesJob ||
		preview.CollectDiagnosticsV1 == nil || !*preview.CollectDiagnosticsV1 ||
		preview.JobsEnabled == nil || !*preview.JobsEnabled || preview.LatestCheckinSentAt == nil ||
		preview.ActiveJobCount != 0 || preview.Blockers == nil || len(preview.Blockers) != 0 ||
		preview.PreviewDigest == "" {
		t.Fatalf("preview=%+v", preview)
	}
	body := fmt.Sprintf(`{"execution_timeout_seconds":45,"confirm_display_name":"cnode-operator","preview_digest":%q,"reason":"agent stopped reporting"}`, preview.PreviewDigest)
	fresh := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-jobs", "collect-diagnostics-api-key", body)
	if fresh.Code != http.StatusCreated || fresh.Header().Get("Idempotency-Replayed") != "" ||
		fresh.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("fresh=%d headers=%v body=%s", fresh.Code, fresh.Header(), fresh.Body.String())
	}
	var result store.OperatorCollectDiagnosticsResult
	if err := json.Unmarshal(fresh.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.JobID == "" || result.DesiredID == "" || result.MachineID != f.machine.id ||
		result.DisplayName != "cnode-operator" || result.Replayed || result.Revision != result.PlannedRevision ||
		result.PreviewDigest != preview.PreviewDigest ||
		fresh.Header().Get("Location") != "/v1/operator/jobs/"+result.JobID ||
		fresh.Header().Get("ETag") != fmt.Sprintf(`"collect-diagnostics-revision-%d"`, result.Revision) {
		t.Fatalf("result=%+v headers=%v", result, fresh.Header())
	}
	job, err := f.store.Job(result.JobID)
	if err != nil || job.MachineID != f.machine.id || job.DesiredID != result.DesiredID ||
		job.ExecutionTimeout != 45 || job.State != deploy.NotStarted {
		t.Fatalf("job=%+v err=%v", job, err)
	}
	replay := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-jobs", "collect-diagnostics-api-key", body)
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay=%d headers=%v body=%s", replay.Code, replay.Header(), replay.Body.String())
	}
	var replayed store.OperatorCollectDiagnosticsResult
	if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil || !replayed.Replayed ||
		replayed.JobID != result.JobID || replayed.DesiredID != result.DesiredID {
		t.Fatalf("replayed=%+v err=%v", replayed, err)
	}
	entries, err := f.store.Audit(f.machine.id, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("audit=%+v err=%v", entries, err)
	}
	for _, entry := range entries {
		if entry.Action != store.AuditCollectDiagnostics || entry.AuthSubject != "tailscale-user:42" ||
			entry.AuthCapability != "example.com/cap/clawctl-operate" || entry.SourceKind != "operator-api" ||
			entry.RequestDigest == "" || entry.IdempotencyKey != "collect-diagnostics-api-key" || !entry.OK {
			t.Fatalf("audit=%+v", entry)
		}
	}
}

// An Agent that never said it can collect diagnostics gets no job: the
// preview names the blocker, and a create with that preview is refused as a
// fleet fact (409), so automation does not retry the same request.
func TestOperatorCollectDiagnosticsRefusesAnAgentThatCannotCollect(t *testing.T) {
	f := observedOperatorFixture(t)
	recordCollectDiagnosticsCheckin(t, f, false)
	base := "/v1/operator/machines/" + f.machine.id
	missing := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-preview", "", `{}`)
	assertAPIError(t, missing, http.StatusBadRequest, store.OperatorCodeBadCollectDiagnosticsTimeout)
	previewRec := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-preview", "",
		fmt.Sprintf(`{"execution_timeout_seconds":%d}`, model.CollectDiagnosticsDefaultTimeoutSeconds))
	var preview store.OperatorCollectDiagnosticsPreviewResult
	if err := json.Unmarshal(previewRec.Body.Bytes(), &preview); err != nil || previewRec.Code != http.StatusOK {
		t.Fatalf("preview=%d body=%s err=%v", previewRec.Code, previewRec.Body.String(), err)
	}
	if len(preview.Blockers) != 1 || preview.Blockers[0] != store.OperatorCollectDiagnosticsBlockerCapabilityUnconfirmed {
		t.Fatalf("preview=%+v", preview)
	}
	body := fmt.Sprintf(`{"execution_timeout_seconds":%d,"confirm_display_name":"cnode-operator","preview_digest":%q,"reason":"old agent"}`,
		model.CollectDiagnosticsDefaultTimeoutSeconds, preview.PreviewDigest)
	rejected := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-jobs", "old-agent-key", body)
	assertAPIError(t, rejected, http.StatusConflict, store.OperatorCodeCollectDiagnosticsCapabilityUnconfirmed)
	jobs, err := f.store.ListJobs(f.machine.id, 10)
	if err != nil || len(jobs) != 0 {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
}

func TestOperatorCollectDiagnosticsTransportAndDomainRejections(t *testing.T) {
	f := observedOperatorFixture(t)
	recordCollectDiagnosticsCheckin(t, f, true)
	base := "/v1/operator/machines/" + f.machine.id
	bad := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-jobs", "transport-key", `{"unknown":true}`)
	assertAPIError(t, bad, http.StatusBadRequest, "BAD_REQUEST")
	entries, err := f.store.Audit(f.machine.id, 10)
	if err != nil || len(entries) != 1 || entries[0].Action != store.AuditCollectDiagnostics ||
		!entries[0].IsOperatorTransportRejection() || entries[0].RequestDigest != "" {
		t.Fatalf("transport audit=%+v err=%v", entries, err)
	}
	tooLong := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-preview", "", `{"execution_timeout_seconds":301}`)
	assertAPIError(t, tooLong, http.StatusBadRequest, store.OperatorCodeBadCollectDiagnosticsTimeout)
	previewRec := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-preview", "", `{"execution_timeout_seconds":60}`)
	var p store.OperatorCollectDiagnosticsPreviewResult
	if err := json.Unmarshal(previewRec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	wrongName := fmt.Sprintf(`{"execution_timeout_seconds":60,"confirm_display_name":"wrong","preview_digest":%q,"reason":"test mismatch"}`, p.PreviewDigest)
	rejected := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-jobs", "domain-key", wrongName)
	assertAPIError(t, rejected, http.StatusBadRequest, store.OperatorCodeConfirmationMismatch)
	replayed := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-jobs", "domain-key", wrongName)
	if replayed.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("a refused request replays its refusal: headers=%v body=%s", replayed.Header(), replayed.Body.String())
	}
	stale := fmt.Sprintf(`{"execution_timeout_seconds":90,"confirm_display_name":"cnode-operator","preview_digest":%q,"reason":"stale"}`, p.PreviewDigest)
	staleRec := diagnosticOperatorRequest(t, f.mux, base+"/collect-diagnostics-jobs", "stale-key", stale)
	assertAPIError(t, staleRec, http.StatusPreconditionFailed, store.OperatorCodeCollectDiagnosticsPreviewStale)
}

// The bundle read answers "not yet" until the Agent's bundle event arrives,
// then returns the bundle; both answers match the published schema. Any other
// kind of job, or no job, is 404, and the read takes no query.
func TestOperatorJobDiagnosticsReadsTheBundleOnceItArrives(t *testing.T) {
	doc := readOperatorOpenAPIDocument(t)
	schema := openAPIDocumentSuccessSchema(t, openAPIDocumentOperation(t, doc, "GET /v1/operator/jobs/{id}/diagnostics"), "200")
	validator := openAPIValidator{root: doc}
	f := observedOperatorFixture(t)
	jobID := createCollectDiagnosticsJob(t, f)
	path := "/v1/operator/jobs/" + jobID + "/diagnostics"

	read := func() operator.JobDiagnosticsResult {
		t.Helper()
		rec := openAPIViewRequest(f.mux, path)
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s = %d headers=%v body=%s", path, rec.Code, rec.Header(), rec.Body.String())
		}
		if problems := validator.validate("$", schema, decodeOpenAPIJSON(t, rec.Body.Bytes()), true); len(problems) != 0 {
			t.Fatalf("GET %s does not match the document:\n%s", path, strings.Join(problems, "\n"))
		}
		var got operator.JobDiagnosticsResult
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	waiting := read()
	if waiting.JobID != jobID || waiting.MachineID != f.machine.id || waiting.DisplayName != "cnode-operator" ||
		waiting.Received || waiting.Bundle != nil || waiting.ReceivedAt != nil || waiting.State == "" {
		t.Fatalf("waiting=%+v", waiting)
	}

	sent := sendDiagnosticsBundle(t, f.store, jobID, f.machine.id)
	got := read()
	if !got.Received || got.Bundle == nil || got.ReceivedAt == nil ||
		got.Bundle.Agent.Version != sent.Agent.Version || !got.Bundle.CollectedAt.Equal(sent.CollectedAt) ||
		len(got.Bundle.RecentLog.Lines) != 2 || got.Bundle.RecentLog.RedactedLines != 1 ||
		got.Bundle.Host.UptimeSeconds == nil || *got.Bundle.Host.UptimeSeconds != 7200 {
		t.Fatalf("received=%+v bundle=%+v", got, got.Bundle)
	}

	other := f.newJob(t, "sha256:"+strings.Repeat("b", 64))
	for _, missing := range []string{"/v1/operator/jobs/" + other + "/diagnostics", "/v1/operator/jobs/no-such-job/diagnostics"} {
		rec := openAPIViewRequest(f.mux, missing)
		assertAPIError(t, rec, http.StatusNotFound, "JOB_NOT_FOUND")
	}
	query := openAPIViewRequest(f.mux, path+"?limit=1")
	if query.Code != http.StatusBadRequest {
		t.Fatalf("query = %d body=%s", query.Code, query.Body.String())
	}
}
