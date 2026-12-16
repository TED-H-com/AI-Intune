package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestRecentLogKeepsTheNewestLinesOldestFirst(t *testing.T) {
	ring := newRecentLog(3)
	if _, err := fmt.Fprint(ring, "one\ntwo\nthree\nfour\nfi"); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprint(ring, "ve\n\n   \n"); err != nil {
		t.Fatal(err)
	}
	lines, dropped := ring.snapshot()
	var got []string
	for _, line := range lines {
		got = append(got, line.text)
	}
	if strings.Join(got, ",") != "three,four,five" || dropped != 2 {
		t.Fatalf("lines=%q dropped=%d", got, dropped)
	}
}

func TestRecentLogFlushesALineThatNeverEnds(t *testing.T) {
	ring := newRecentLog(4)
	if _, err := ring.Write([]byte(strings.Repeat("x", recentLogPartialMax+1))); err != nil {
		t.Fatal(err)
	}
	lines, _ := ring.snapshot()
	if len(lines) != 1 || len(lines[0].text) != model.DiagnosticsMaxLogLineBytes || len(ring.partial) != 0 {
		t.Fatalf("lines=%d first=%d partial=%d", len(lines), len(lines[0].text), len(ring.partial))
	}
}

func TestCleanRecentLogLineRedactsAndTrims(t *testing.T) {
	line := cleanRecentLogLine("2026/12/16 job failed token=abcdef0123456789 for ops@example.com\r")
	if !line.redacted || strings.Contains(line.text, "abcdef0123456789") || strings.Contains(line.text, "ops@example.com") {
		t.Fatalf("line=%+v", line)
	}
	plain := cleanRecentLogLine("\tagent started\x01ok ")
	if plain.redacted || plain.text != "agent started ok" {
		t.Fatalf("plain=%+v", plain)
	}
	long := cleanRecentLogLine(strings.Repeat("é", model.DiagnosticsMaxLogLineBytes))
	if len(long.text) > model.DiagnosticsMaxLogLineBytes || !strings.HasSuffix(long.text, "é") {
		t.Fatalf("long line was cut inside a character: %d bytes", len(long.text))
	}
	invalid := cleanRecentLogLine("bad \xff byte")
	if !strings.Contains(invalid.text, "�") {
		t.Fatalf("invalid=%q", invalid.text)
	}
}

func diagnosticsTestJob() model.JobResponse {
	job := testJob("collect-diagnostics", 1, model.CollectDiagnosticsJobKind,
		specDigest([]byte(model.CollectDiagnosticsSpecJSON)))
	job.ResourceKind, job.ResourceID = model.CollectDiagnosticsResourceKind, model.CollectDiagnosticsResourceID
	job.Spec, job.ExecutionTimeout = []byte(model.CollectDiagnosticsSpecJSON), model.CollectDiagnosticsDefaultTimeoutSeconds
	return job
}

func diagnosticsTestExecutor(t *testing.T, ring *recentLog) diagnosticsExecutor {
	t.Helper()
	uptime := int64(5400)
	return diagnosticsExecutor{
		now:         func() time.Time { return jobsTestNow },
		journalPath: filepath.Join(t.TempDir(), "agent-journal.json"),
		recent:      ring,
		heartbeat: func(context.Context) (model.Checkin, error) {
			return model.Checkin{AgentVersion: "v0.1.0", AgentStartedAt: jobsTestNow.Add(-time.Hour),
				UptimeSeconds: &uptime, DiskFreeBytes: 100, DiskTotalBytes: 400}, nil
		},
		euid: func() int { return 1000 },
	}
}

func TestDiagnosticsExecutorBuildsAValidBundleAndFixedEvidence(t *testing.T) {
	ring := newRecentLog(model.DiagnosticsMaxLogLines)
	if _, err := fmt.Fprint(ring, "agent started\nsecret token=abcdef0123456789 seen\n"); err != nil {
		t.Fatal(err)
	}
	exec := diagnosticsTestExecutor(t, ring)
	journal := newWatermarkJournal()
	journal.set(resourceScope{Kind: model.DeviceSyncResourceKind, ID: model.DeviceSyncResourceID},
		deploy.Watermarks{MaxSeen: 4, MaxApplied: 3})
	if err := saveWatermarkJournal(exec.journalPath, journal); err != nil {
		t.Fatal(err)
	}
	report := &jobReport{}
	verification, err := exec.Run(withJobReport(t.Context(), report), diagnosticsTestJob())
	if err != nil {
		t.Fatal(err)
	}
	if len(verification) != 1 || verification[0].RuleID != model.CollectDiagnosticsVerificationRuleID ||
		verification[0].Command != model.CollectDiagnosticsVerificationCommand ||
		verification[0].StdoutExcerpt != model.CollectDiagnosticsVerificationStdout || !verification[0].Passed ||
		!verification[0].VerifiedAt.Equal(jobsTestNow) {
		t.Fatalf("verification=%+v", verification)
	}
	phase, payload, ok := report.event()
	if !ok || phase != model.CollectDiagnosticsEventPhase {
		t.Fatalf("report phase=%q ok=%v", phase, ok)
	}
	bundle, err := model.DecodeDiagnosticsBundle(payload)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Agent.Version != "v0.1.0" || bundle.Agent.RunsAsRoot || !bundle.Agent.StartedAt.Equal(jobsTestNow.Add(-time.Hour)) ||
		*bundle.Host.UptimeSeconds != 5400 || bundle.Host.RootDiskTotalBytes != 400 ||
		len(bundle.Journal) != 1 || bundle.Journal[0].MaxSeen != 4 || bundle.Journal[0].MaxApplied != 3 ||
		len(bundle.RecentLog.Lines) != 2 || bundle.RecentLog.RedactedLines != 1 {
		t.Fatalf("bundle=%+v", bundle)
	}
	if strings.Contains(string(payload), "abcdef0123456789") {
		t.Fatalf("bundle kept a credential: %s", payload)
	}
}

func TestDiagnosticsExecutorDropsOldestLinesUntilTheBundleFits(t *testing.T) {
	ring := newRecentLog(model.DiagnosticsMaxLogLines)
	for i := range model.DiagnosticsMaxLogLines + 10 {
		fmt.Fprintf(ring, "%04d %s\n", i, strings.Repeat("y", model.DiagnosticsMaxLogLineBytes))
	}
	report := &jobReport{}
	if _, err := diagnosticsTestExecutor(t, ring).Run(withJobReport(t.Context(), report), diagnosticsTestJob()); err != nil {
		t.Fatal(err)
	}
	_, payload, _ := report.event()
	bundle, err := model.DecodeDiagnosticsBundle(payload)
	if err != nil {
		t.Fatal(err)
	}
	kept := len(bundle.RecentLog.Lines)
	if len(payload) > model.DiagnosticsBundleMaxBytes || kept == 0 || kept >= model.DiagnosticsMaxLogLines ||
		bundle.RecentLog.OmittedLines != model.DiagnosticsMaxLogLines+10-kept ||
		!strings.HasPrefix(bundle.RecentLog.Lines[kept-1], fmt.Sprintf("%04d", model.DiagnosticsMaxLogLines+9)) {
		t.Fatalf("payload=%d kept=%d omitted=%d", len(payload), kept, bundle.RecentLog.OmittedLines)
	}
}

func TestDiagnosticsExecutorKeepsGoingWhenAFactIsOdd(t *testing.T) {
	exec := diagnosticsTestExecutor(t, newRecentLog(4))
	exec.heartbeat = func(context.Context) (model.Checkin, error) {
		return model.Checkin{AgentVersion: "v1 password=hunter22", DiskFreeBytes: 9, DiskTotalBytes: 1}, nil
	}
	exec.euid = func() int { return 0 }
	report := &jobReport{}
	if _, err := exec.Run(withJobReport(t.Context(), report), diagnosticsTestJob()); err != nil {
		t.Fatal(err)
	}
	_, payload, _ := report.event()
	bundle, err := model.DecodeDiagnosticsBundle(payload)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Agent.Version != "unknown" || !bundle.Agent.RunsAsRoot || !bundle.Agent.StartedAt.Equal(bundle.CollectedAt) ||
		bundle.Host.RootDiskFreeBytes != 0 || bundle.Host.RootDiskTotalBytes != 0 || bundle.Host.UptimeSeconds != nil {
		t.Fatalf("bundle=%+v", bundle)
	}
}

func TestDiagnosticsExecutorRejectsEveryShapeExceptFixedV1(t *testing.T) {
	exec := diagnosticsTestExecutor(t, newRecentLog(4))
	for name, mutate := range map[string]func(*model.JobResponse){
		"wrong kind":    func(job *model.JobResponse) { job.Spec = []byte(`{"kind":"noop","schema_version":1}`) },
		"wrong version": func(job *model.JobResponse) { job.Spec = []byte(`{"kind":"collect-diagnostics","schema_version":2}`) },
		"unknown field": func(job *model.JobResponse) {
			job.Spec = []byte(`{"kind":"collect-diagnostics","schema_version":1,"path":"/"}`)
		},
		"trailing JSON":       func(job *model.JobResponse) { job.Spec = []byte(model.CollectDiagnosticsSpecJSON + `{}`) },
		"wrong resource kind": func(job *model.JobResponse) { job.ResourceKind = "openclaw" },
		"wrong resource id":   func(job *model.JobResponse) { job.ResourceID = "sync" },
		"irreversible":        func(job *model.JobResponse) { job.Irreversible = true },
		"zero timeout":        func(job *model.JobResponse) { job.ExecutionTimeout = 0 },
		"oversized timeout": func(job *model.JobResponse) {
			job.ExecutionTimeout = model.CollectDiagnosticsMaxTimeoutSeconds + 1
		},
	} {
		t.Run(name, func(t *testing.T) {
			job := diagnosticsTestJob()
			mutate(&job)
			report := &jobReport{}
			if _, err := exec.Run(withJobReport(t.Context(), report), job); !errors.Is(err, errUnsupported) {
				t.Fatalf("err=%v", err)
			}
			if _, _, ok := report.event(); ok {
				t.Fatal("a refused job still left a bundle to send")
			}
		})
	}
}

func TestDiagnosticsExecutorNeedsAWayToSendItsBundle(t *testing.T) {
	if _, err := diagnosticsTestExecutor(t, newRecentLog(4)).Run(t.Context(), diagnosticsTestJob()); err == nil ||
		errors.Is(err, errUnsupported) {
		t.Fatalf("err=%v", err)
	}
}

func TestDiagnosticsJobSendsItsBundleBeforeItsVerification(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "agent-journal.json")
	job := diagnosticsTestJob()
	job.JobID, job.Revision = "diag-run", 7
	ring := newRecentLog(8)
	fmt.Fprint(ring, "agent started\n")
	exec := diagnosticsTestExecutor(t, ring)
	exec.journalPath = journal
	var sent model.JobEventRequest
	bundleStep := hubStep{
		Method: http.MethodPost, Path: "/v1/jobs/diag-run/events", Status: http.StatusAccepted,
		Response: model.JobEventResponse{AcceptedSeq: 2},
		Check: func(t *testing.T, got requestRecord) {
			if err := json.Unmarshal(got.Body, &sent); err != nil {
				t.Fatal(err)
			}
		},
	}
	runScript(t, []hubStep{
		nextStep(job), claimStep(job.JobID), eventStep(job.JobID, "start", 1), bundleStep,
		verificationStep(job.JobID, func(t *testing.T, req model.JobVerificationRequest) {
			if req.RuleID != model.CollectDiagnosticsVerificationRuleID || !req.Passed || req.LeaseToken != "lease-diag-run" {
				t.Errorf("verification=%+v", req)
			}
		}),
		eventStep(job.JobID, "finish", 3), completeStep(job.JobID, string(deploy.Succeeded), false), noJobStep(),
	}, journal, newKindExecutor(noopExecutor{}, deviceSyncExecutor{}, nil, nil, nil).
		withKind(model.CollectDiagnosticsJobKind, exec))
	if sent.Seq != 2 || sent.Phase != model.CollectDiagnosticsEventPhase || sent.LeaseToken != "lease-diag-run" {
		t.Fatalf("bundle event=%+v", sent)
	}
	bundle, err := model.DecodeDiagnosticsBundle(sent.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.RecentLog.Lines) != 1 || bundle.RecentLog.Lines[0] != "agent started" {
		t.Fatalf("bundle=%+v", bundle)
	}
	diagScope := resourceScope{Kind: model.CollectDiagnosticsResourceKind, ID: model.CollectDiagnosticsResourceID}
	if got := readWatermarkJournal(t, journal).get(diagScope); got != (deploy.Watermarks{MaxSeen: 7, MaxApplied: 7}) {
		t.Fatalf("watermarks=%+v", got)
	}
}

func TestDiagnosticsJobSendsNoBundleWhenTheHubRefusesIt(t *testing.T) {
	journal := filepath.Join(t.TempDir(), "agent-journal.json")
	job := diagnosticsTestJob()
	job.JobID = "diag-refused"
	exec := diagnosticsTestExecutor(t, newRecentLog(4))
	exec.journalPath = journal
	refused := hubStep{Method: http.MethodPost, Path: "/v1/jobs/diag-refused/events", Status: http.StatusBadRequest}
	runScript(t, []hubStep{
		nextStep(job), claimStep(job.JobID), eventStep(job.JobID, "start", 1), refused, noJobStep(),
	}, journal, newKindExecutor(noopExecutor{}, deviceSyncExecutor{}, nil, nil, nil).
		withKind(model.CollectDiagnosticsJobKind, exec))
	diagScope := resourceScope{Kind: model.CollectDiagnosticsResourceKind, ID: model.CollectDiagnosticsResourceID}
	if got := readWatermarkJournal(t, journal).get(diagScope); got != (deploy.Watermarks{MaxSeen: 1}) {
		t.Fatalf("a job whose bundle was refused still counted as applied: %+v", got)
	}
}

func TestAgentAdvertisesCollectDiagnostics(t *testing.T) {
	var checkin model.Checkin
	advertiseJobCapabilities(&checkin)
	if !checkin.CollectDiagnosticsV1 {
		t.Fatal("agent did not advertise collect-diagnostics v1")
	}
}

func TestProductionRunnerRegistersCollectDiagnostics(t *testing.T) {
	runner, err := newJobsRunner(jobsOptions{HubURL: "https://hub.example", Token: "agent-token",
		JournalPath: filepath.Join(t.TempDir(), "agent-journal.json"), PollInterval: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	exec, ok := runner.executor.(kindExecutor)
	if !ok {
		t.Fatalf("executor=%T", runner.executor)
	}
	if _, ok := exec.executors[model.CollectDiagnosticsJobKind].(diagnosticsExecutor); !ok {
		t.Fatalf("collect-diagnostics executor=%T", exec.executors[model.CollectDiagnosticsJobKind])
	}
}
