package store

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func collectDiagnosticsFixture(t *testing.T) (*Store, string, time.Time) {
	t.Helper()
	st := newTestStore(t)
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	st.nowFn = func() time.Time { return now }
	machineID := mustEnroll(t, st, "diag-cnode", now.Add(-time.Hour))
	checkin := healthyCheckin(now.Add(-time.Minute))
	checkin.CollectDiagnosticsV1 = true
	if err := st.RecordCheckin(machineID, checkin, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	return st, machineID, now
}

func collectDiagnosticsRequest(machineID string, preview OperatorCollectDiagnosticsPreviewResult, key string) OperatorCollectDiagnosticsRequest {
	body := fmt.Sprintf("%s|%d|%s|%s", machineID, preview.ExecutionTimeoutSeconds, preview.PreviewDigest, key)
	digest := sha256.Sum256([]byte(body))
	return OperatorCollectDiagnosticsRequest{
		MachineID: machineID, ExecutionTimeout: preview.ExecutionTimeoutSeconds,
		ConfirmDisplayName: preview.DisplayName, PreviewDigest: preview.PreviewDigest,
		Reason: "agent stopped reporting", IdempotencyKey: key,
		RequestDigest: fmt.Sprintf("sha256:%x", digest), CreatedBy: "operator:tailscale-user:7",
		Audit: AuditEntry{SourceAddr: "100.64.0.7", AuthSubject: "tailscale-user:7",
			AuthCapability: "example.com/cap/clawctl-operate", SourceKind: "operator-api"},
	}
}

func testDiagnosticsBundle(t *testing.T, at time.Time) string {
	t.Helper()
	uptime, age := int64(7200), int64(30)
	raw, err := json.Marshal(model.DiagnosticsBundle{
		SchemaVersion: model.DiagnosticsBundleSchemaVersion, CollectedAt: at.UTC(),
		Agent: model.DiagnosticsAgent{Version: "v0.1.0", OS: "linux", Arch: "amd64", GoVersion: "go1.27.5",
			StartedAt: at.Add(-time.Hour).UTC()},
		Host: model.DiagnosticsHost{UptimeSeconds: &uptime, RootDiskFreeBytes: 1 << 30, RootDiskTotalBytes: 4 << 30,
			LastObservationAgeSeconds: &age},
		Journal:   []model.DiagnosticsJournalEntry{{ResourceKind: "device", ResourceID: "diagnostics", MaxSeen: 1}},
		RecentLog: model.DiagnosticsRecentLog{Lines: []string{"job started"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// runCollectDiagnosticsJob plays the Agent's side of one successful job: start,
// the bundle, the fixed verification, then finish.
func runCollectDiagnosticsJob(t *testing.T, st *Store, result OperatorCollectDiagnosticsResult,
	machineID string, now time.Time, bundle string,
) {
	t.Helper()
	token, err := st.ClaimJob(result.JobID, machineID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	at := func(d time.Duration) time.Time { return now.Add(d) }
	if err := st.AppendJobEvent(result.JobID, machineID, token, 1, "start", `{}`, at(time.Second), at(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdvanceJobByAgent(result.JobID, machineID, token, deploy.Start, at(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendJobEvent(result.JobID, machineID, token, 2, model.CollectDiagnosticsEventPhase, bundle,
		at(1500*time.Millisecond), at(1500*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	st.nowFn = func() time.Time { return at(2 * time.Second) }
	if err := st.RecordVerification(result.JobID, machineID, token,
		model.CollectDiagnosticsVerificationRuleID, model.CollectDiagnosticsVerificationCommand, 0,
		model.CollectDiagnosticsVerificationStdout, "", true, at(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendJobEvent(result.JobID, machineID, token, 3, "finish", `{}`, at(3*time.Second), at(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdvanceJobByAgent(result.JobID, machineID, token, deploy.FinishWork, at(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.MarkSucceededIfVerified(result.JobID, at(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	st.nowFn = func() time.Time { return at(6 * time.Second) }
}

func TestCheckinRecordsCollectDiagnosticsCapability(t *testing.T) {
	st, machineID, now := collectDiagnosticsFixture(t)
	preview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	if preview.CollectDiagnosticsV1 == nil || !*preview.CollectDiagnosticsV1 {
		t.Fatalf("capability=%v", preview.CollectDiagnosticsV1)
	}
	checkin := healthyCheckin(now.Add(-30 * time.Second))
	if err := st.RecordCheckin(machineID, checkin, now.Add(-30*time.Second)); err != nil {
		t.Fatal(err)
	}
	preview, err = st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	if preview.CollectDiagnosticsV1 != nil && *preview.CollectDiagnosticsV1 {
		t.Fatal("a newer check-in without the capability left it confirmed")
	}
	if len(preview.Blockers) != 1 || preview.Blockers[0] != OperatorCollectDiagnosticsBlockerCapabilityUnconfirmed {
		t.Fatalf("blockers=%v", preview.Blockers)
	}
}

func TestOperatorCollectDiagnosticsPreviewApplyAndReplayAreAtomic(t *testing.T) {
	st, machineID, now := collectDiagnosticsFixture(t)
	preview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	if preview.MachineID != machineID || preview.DisplayName != "diag-cnode" ||
		preview.Kind != model.CollectDiagnosticsJobKind || preview.ResourceKind != model.CollectDiagnosticsResourceKind ||
		preview.ResourceID != model.CollectDiagnosticsResourceID ||
		preview.SpecDigest != operatorCollectDiagnosticsSpecDigest() ||
		preview.ExecutionTimeoutSeconds != model.CollectDiagnosticsDefaultTimeoutSeconds ||
		preview.ChangesMachineConfiguration || !preview.CreatesDesiredState || !preview.CreatesJob ||
		!preview.DeliveryRequiresJobsEnabled || preview.JobsEnabled == nil || !*preview.JobsEnabled ||
		preview.ActiveJobCount != 0 || preview.CurrentResourceRevision != 0 || preview.PlannedRevision != 1 ||
		len(preview.Blockers) != 0 || preview.Blockers == nil || preview.PreviewDigest == "" || !preview.PreviewedAt.Equal(now) {
		t.Fatalf("preview=%+v", preview)
	}
	raw, err := json.Marshal(preview)
	if err != nil || !strings.Contains(string(raw), `"collect_diagnostics_v1":true`) ||
		!strings.Contains(string(raw), `"blockers":[]`) || strings.Contains(string(raw), "device_sync") {
		t.Fatalf("preview JSON=%s err=%v", raw, err)
	}
	req := collectDiagnosticsRequest(machineID, preview, "collect-diagnostics-success")
	result, err := st.ApplyOperatorCollectDiagnostics(req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Replayed || !result.Audited || result.JobID == "" || result.DesiredID == "" || result.Revision != 1 ||
		result.PreviewDigest != preview.PreviewDigest || !result.CreatedAt.Equal(now) {
		t.Fatalf("result=%+v", result)
	}
	desired, err := st.DesiredState(result.DesiredID)
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.Job(result.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if desired.ScopeType != "machine" || desired.ScopeID != machineID ||
		desired.ResourceKind != model.CollectDiagnosticsResourceKind || desired.ResourceID != model.CollectDiagnosticsResourceID ||
		desired.Spec != model.CollectDiagnosticsSpecJSON || job.State != deploy.NotStarted ||
		job.ArtifactDigest != operatorCollectDiagnosticsSpecDigest() || job.Irreversible ||
		job.ExecutionTimeout != model.CollectDiagnosticsDefaultTimeoutSeconds {
		t.Fatalf("desired=%+v job=%+v", desired, job)
	}
	replay, err := st.ApplyOperatorCollectDiagnostics(req)
	if err != nil || !replay.Replayed || replay.JobID != result.JobID || replay.DesiredID != result.DesiredID {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
	if countRows(t, st, `SELECT COUNT(*) FROM jobs`) != 1 || countRows(t, st, `SELECT COUNT(*) FROM desired_state`) != 1 ||
		countRows(t, st, `SELECT COUNT(*) FROM operator_idempotency`) != 1 {
		t.Fatal("replay duplicated collect-diagnostics authority rows")
	}
	entries, err := st.Audit(machineID, 10)
	if err != nil || len(entries) != 2 || entries[0].Action != AuditCollectDiagnostics ||
		!entries[0].IsOperatorReplay() || !entries[1].OK ||
		!strings.HasPrefix(entries[1].Detail, "collect diagnostics job="+result.JobID) {
		t.Fatalf("audit=%+v err=%v", entries, err)
	}
	bundle, err := st.JobDiagnosticsBundle(result.JobID)
	if err != nil || bundle.Received || bundle.MachineID != machineID || bundle.State != deploy.NotStarted {
		t.Fatalf("bundle before the Agent ran=%+v err=%v", bundle, err)
	}
}

func TestOperatorCollectDiagnosticsTypedGateRejectionsCreateNoIntent(t *testing.T) {
	for _, test := range []struct {
		name        string
		prepare     func(*testing.T, *Store, string, time.Time)
		timeout     int
		wantBlocker OperatorCollectDiagnosticsBlocker
		wantCode    string
		wantError   error
	}{
		{
			name: "capability unconfirmed", timeout: model.CollectDiagnosticsDefaultTimeoutSeconds,
			prepare: func(t *testing.T, st *Store, machineID string, now time.Time) {
				checkin := healthyCheckin(now.Add(-30 * time.Second))
				checkin.DeviceSyncV1 = true
				if err := st.RecordCheckin(machineID, checkin, now.Add(-30*time.Second)); err != nil {
					t.Fatal(err)
				}
			},
			wantBlocker: OperatorCollectDiagnosticsBlockerCapabilityUnconfirmed,
			wantCode:    OperatorCodeCollectDiagnosticsCapabilityUnconfirmed,
			wantError:   ErrCollectDiagnosticsCapabilityUnconfirmed,
		},
		{
			name: "retired", timeout: model.CollectDiagnosticsDefaultTimeoutSeconds,
			prepare: func(t *testing.T, st *Store, machineID string, now time.Time) {
				if err := st.RetireMachine(machineID, now); err != nil {
					t.Fatal(err)
				}
			},
			wantBlocker: OperatorCollectDiagnosticsBlockerRetired,
			wantCode:    OperatorCodeMachineRetired, wantError: ErrMachineRetired,
		},
		{
			name: "jobs disabled", timeout: model.CollectDiagnosticsDefaultTimeoutSeconds,
			prepare: func(t *testing.T, st *Store, machineID string, now time.Time) {
				disabled := false
				checkin := healthyCheckin(now.Add(-30 * time.Second))
				checkin.JobsEnabled, checkin.CollectDiagnosticsV1 = &disabled, true
				if err := st.RecordCheckin(machineID, checkin, now.Add(-30*time.Second)); err != nil {
					t.Fatal(err)
				}
			},
			wantBlocker: OperatorCollectDiagnosticsBlockerExecutionDisabled,
			wantCode:    OperatorCodeAgentExecutionDisabled, wantError: ErrAgentExecutionDisabled,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			st, machineID, now := collectDiagnosticsFixture(t)
			test.prepare(t, st, machineID, now)
			preview, err := st.PreviewOperatorCollectDiagnostics(machineID, test.timeout)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, blocker := range preview.Blockers {
				found = found || blocker == test.wantBlocker
			}
			if !found {
				t.Fatalf("blockers=%v want %s", preview.Blockers, test.wantBlocker)
			}
			_, err = st.ApplyOperatorCollectDiagnostics(collectDiagnosticsRequest(machineID, preview,
				"collect-diagnostics-reject-"+test.name))
			var rejection *OperatorRequestError
			if !errors.Is(err, test.wantError) || !errors.As(err, &rejection) ||
				rejection.Code != test.wantCode || !rejection.Audited {
				t.Fatalf("rejection=%+v err=%v", rejection, err)
			}
			if countRows(t, st, `SELECT COUNT(*) FROM desired_state`) != 0 ||
				countRows(t, st, `SELECT COUNT(*) FROM jobs`) != 0 {
				t.Fatal("typed rejection wrote collect-diagnostics intent")
			}
		})
	}
}

func TestOperatorCollectDiagnosticsRefusesTimeoutOutsideItsRange(t *testing.T) {
	st, machineID, _ := collectDiagnosticsFixture(t)
	for _, timeout := range []int{0, model.CollectDiagnosticsMaxTimeoutSeconds + 1} {
		if _, err := st.PreviewOperatorCollectDiagnostics(machineID, timeout); !errors.Is(err, ErrBadCollectDiagnosticsTimeout) {
			t.Fatalf("timeout %d err=%v", timeout, err)
		}
	}
}

func TestOperatorCollectDiagnosticsRejectsPreviewAfterCapabilityReceiptChanges(t *testing.T) {
	st, machineID, now := collectDiagnosticsFixture(t)
	preview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	// The device stops reporting the capability the operator confirmed.
	checkin := healthyCheckin(now.Add(-10 * time.Second))
	checkin.CollectDiagnosticsV1 = false
	if err := st.RecordCheckin(machineID, checkin, now.Add(-10*time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err = st.ApplyOperatorCollectDiagnostics(collectDiagnosticsRequest(machineID, preview, "collect-diagnostics-stale"))
	var rejection *OperatorRequestError
	if !errors.Is(err, ErrCollectDiagnosticsPreviewStale) || !errors.As(err, &rejection) ||
		rejection.Code != OperatorCodeCollectDiagnosticsPreviewStale || !rejection.Audited {
		t.Fatalf("rejection=%+v err=%v", rejection, err)
	}
	if !strings.Contains(rejection.Detail, "diagnostics") || strings.Contains(rejection.Detail, "sync") {
		t.Fatalf("stale detail=%q", rejection.Detail)
	}
}

func TestOperatorCollectDiagnosticsAndDeviceSyncKeepSeparateResources(t *testing.T) {
	st, machineID, now := collectDiagnosticsFixture(t)
	checkin := healthyCheckin(now.Add(-30 * time.Second))
	checkin.CollectDiagnosticsV1, checkin.DeviceSyncV1 = true, true
	if err := st.RecordCheckin(machineID, checkin, now.Add(-30*time.Second)); err != nil {
		t.Fatal(err)
	}
	diagPreview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	diag, err := st.ApplyOperatorCollectDiagnostics(collectDiagnosticsRequest(machineID, diagPreview, "diag-then-sync"))
	if err != nil {
		t.Fatal(err)
	}
	runCollectDiagnosticsJob(t, st, diag, machineID, now, testDiagnosticsBundle(t, now))
	syncPreview, err := st.PreviewOperatorDeviceSync(machineID, model.DeviceSyncDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	if syncPreview.CurrentResourceRevision != 0 || syncPreview.PlannedRevision != 1 || len(syncPreview.Blockers) != 0 {
		t.Fatalf("device sync saw the diagnostics resource: %+v", syncPreview)
	}
	again, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil || again.CurrentResourceRevision != 1 || again.PlannedRevision != 2 {
		t.Fatalf("second diagnostics preview=%+v err=%v", again, err)
	}
	if _, err := st.ApplyOperatorDeviceSync(deviceSyncRequest(machineID, syncPreview, "diag-then-sync-sync")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.JobDiagnosticsBundle(func() string {
		var jobID string
		if err := st.DB().QueryRow(`SELECT j.job_id FROM jobs j JOIN desired_state d ON d.desired_id=j.desired_id
			WHERE d.resource_id=?`, model.DeviceSyncResourceID).Scan(&jobID); err != nil {
			t.Fatal(err)
		}
		return jobID
	}()); !errors.Is(err, ErrDiagnosticsJobNotFound) {
		t.Fatalf("device sync job read as a diagnostics job: err=%v", err)
	}
}

func TestOperatorCollectDiagnosticsSucceededJobReplaysAndReadsItsBundle(t *testing.T) {
	st, machineID, now := collectDiagnosticsFixture(t)
	preview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	req := collectDiagnosticsRequest(machineID, preview, "collect-diagnostics-succeeded")
	result, err := st.ApplyOperatorCollectDiagnostics(req)
	if err != nil {
		t.Fatal(err)
	}
	runCollectDiagnosticsJob(t, st, result, machineID, now, testDiagnosticsBundle(t, now.Add(time.Second)))
	replay, err := st.ApplyOperatorCollectDiagnostics(req)
	if err != nil || !replay.Replayed || replay.JobID != result.JobID {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
	bundle, err := st.JobDiagnosticsBundle(result.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if !bundle.Received || bundle.State != deploy.Succeeded || !bundle.ReceivedAt.Equal(now.Add(time.Second)) ||
		bundle.Bundle.Agent.Version != "v0.1.0" || *bundle.Bundle.Host.UptimeSeconds != 7200 ||
		len(bundle.Bundle.RecentLog.Lines) != 1 || len(bundle.Bundle.Journal) != 1 {
		t.Fatalf("bundle=%+v", bundle)
	}
	if _, err := st.JobDiagnosticsBundle("missing-job"); !errors.Is(err, ErrDiagnosticsJobNotFound) {
		t.Fatalf("missing job err=%v", err)
	}
}

func TestOperatorCollectDiagnosticsReplayRequiresTheBundleTranscript(t *testing.T) {
	for _, test := range []struct {
		name         string
		tamper       func(*testing.T, *Store, string)
		readerBroken bool
	}{
		{name: "bundle event missing", tamper: func(t *testing.T, st *Store, jobID string) {
			if _, err := st.DB().Exec(`DELETE FROM job_events WHERE job_id=? AND seq=2`, jobID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "bundle with unknown field", readerBroken: true, tamper: func(t *testing.T, st *Store, jobID string) {
			if _, err := st.DB().Exec(`UPDATE job_events SET payload=replace(payload,'"schema_version":1','"schema_version":1,"command":"id"')
				WHERE job_id=? AND seq=2`, jobID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "bundle holding a credential", readerBroken: true, tamper: func(t *testing.T, st *Store, jobID string) {
			if _, err := st.DB().Exec(`UPDATE job_events SET payload=replace(payload,'job started','token=abcdef0123456789')
				WHERE job_id=? AND seq=2`, jobID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "empty bundle", readerBroken: true, tamper: func(t *testing.T, st *Store, jobID string) {
			if _, err := st.DB().Exec(`UPDATE job_events SET payload='{}' WHERE job_id=? AND seq=2`, jobID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "bundle on the start event", tamper: func(t *testing.T, st *Store, jobID string) {
			if _, err := st.DB().Exec(`UPDATE job_events SET payload=(SELECT payload FROM job_events WHERE job_id=? AND seq=2)
				WHERE job_id=? AND seq=1`, jobID, jobID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "bundle from another producer", readerBroken: true, tamper: func(t *testing.T, st *Store, jobID string) {
			if _, err := st.DB().Exec(`UPDATE job_events SET producer_id='other-machine' WHERE job_id=? AND seq=2`, jobID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "bundle received after the verification", tamper: func(t *testing.T, st *Store, jobID string) {
			if _, err := st.DB().Exec(`UPDATE job_events SET received_at=? WHERE job_id=? AND seq=2`,
				fmtTime(time.Date(2026, 12, 16, 12, 0, 3, 0, time.UTC)), jobID); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			st, machineID, now := collectDiagnosticsFixture(t)
			preview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
			if err != nil {
				t.Fatal(err)
			}
			req := collectDiagnosticsRequest(machineID, preview, "collect-diagnostics-tamper-"+test.name)
			result, err := st.ApplyOperatorCollectDiagnostics(req)
			if err != nil {
				t.Fatal(err)
			}
			runCollectDiagnosticsJob(t, st, result, machineID, now, testDiagnosticsBundle(t, now))
			test.tamper(t, st, result.JobID)
			beforeAudit := countRows(t, st, `SELECT COUNT(*) FROM audit_log WHERE action='collect-diagnostics'`)
			if _, err := st.ApplyOperatorCollectDiagnostics(req); err == nil ||
				!strings.Contains(err.Error(), operatorCollectDiagnosticsCacheInvalid) {
				t.Fatalf("tampered transcript replay err=%v", err)
			}
			if countRows(t, st, `SELECT COUNT(*) FROM audit_log WHERE action='collect-diagnostics'`) != beforeAudit ||
				countRows(t, st, `SELECT COUNT(*) FROM jobs`) != 1 {
				t.Fatal("tampered transcript replay changed collect-diagnostics authority")
			}
			if _, err := st.JobDiagnosticsBundle(result.JobID); test.readerBroken && err == nil {
				t.Fatal("the bundle reader trusted a tampered bundle")
			}
		})
	}
}

func TestDiagnosticsBundleReaderRefusesASecondBundleEvent(t *testing.T) {
	st, machineID, now := collectDiagnosticsFixture(t)
	preview, err := st.PreviewOperatorCollectDiagnostics(machineID, model.CollectDiagnosticsDefaultTimeoutSeconds)
	if err != nil {
		t.Fatal(err)
	}
	result, err := st.ApplyOperatorCollectDiagnostics(collectDiagnosticsRequest(machineID, preview, "two-bundles"))
	if err != nil {
		t.Fatal(err)
	}
	token, err := st.ClaimJob(result.JobID, machineID, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	bundle := testDiagnosticsBundle(t, now)
	for seq := 1; seq <= 2; seq++ {
		at := now.Add(time.Duration(seq) * time.Second)
		if err := st.AppendJobEvent(result.JobID, machineID, token, seq, model.CollectDiagnosticsEventPhase,
			bundle, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.JobDiagnosticsBundle(result.JobID); err == nil ||
		!strings.Contains(err.Error(), "more than one bundle") {
		t.Fatalf("err=%v", err)
	}
}
