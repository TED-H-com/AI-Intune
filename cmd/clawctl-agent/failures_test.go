package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentrelay"
	"github.com/TED-H-com/AI-Intune/internal/batremote"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/coder/websocket"
)

// captureFailures opens the Agent's error log on a temporary file and takes
// over the log output. records closes the error log, which writes what it
// still holds, and returns what the file contains.
func captureFailures(t *testing.T) (logged *bytes.Buffer, records func() []errlog.Record) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	t.Setenv("AI_INTUNE_ERROR_LOG", path)
	logged = &bytes.Buffer{}
	previous, flags, prefix := log.Writer(), log.Flags(), log.Prefix()
	log.SetOutput(logged)
	log.SetFlags(0)
	log.SetPrefix("")
	closeLog := setupAgentErrorLog(config{MachineID: "machine-test"})
	closed := false
	t.Cleanup(func() {
		if !closed {
			closeLog()
		}
		log.SetOutput(previous)
		log.SetFlags(flags)
		log.SetPrefix(prefix)
	})
	return logged, func() []errlog.Record {
		t.Helper()
		closeLog()
		closed = true
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		var out []errlog.Record
		for scanner := bufio.NewScanner(f); scanner.Scan(); {
			var r errlog.Record
			if err := json.Unmarshal(scanner.Bytes(), &r); err != nil {
				t.Fatalf("error log line %q: %v", scanner.Text(), err)
			}
			out = append(out, r)
		}
		return out
	}
}

// useHubLink gives the test the long-running Agent's view of the Hub.
func useHubLink(t *testing.T, now func() time.Time) {
	t.Helper()
	previous := hubLink.Swap(newHubReach(now))
	t.Cleanup(func() { hubLink.Store(previous) })
}

func logLines(logged *bytes.Buffer) []string {
	text := strings.TrimRight(logged.String(), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func TestReportFailureWritesTheLineAndTheRecord(t *testing.T) {
	logged, records := captureFailures(t)
	reportFailure(failureJob, "job %s complete failed: %v", "4f2a6c1e", errors.New("token=secret-value denied"))

	if lines := logLines(logged); len(lines) != 1 || lines[0] != "job 4f2a6c1e complete failed: token=secret-value denied" {
		t.Fatalf("log = %q", lines)
	}
	got := records()
	if len(got) != 1 {
		t.Fatalf("records = %+v", got)
	}
	r := got[0]
	// The record carries the message alone: no log prefix, no clock, and
	// nothing the error log's redaction removes.
	const msg = "job 4f2a6c1e complete failed: [REDACTED] denied"
	if r.MachineID != "machine-test" || r.Component != "intune-agent" || r.Version != version ||
		r.Code != "agent.job.failed" || r.Level != "error" || r.Msg != msg || r.Count != 1 || r.TS.IsZero() ||
		r.Fingerprint != errlog.Fingerprint("intune-agent", "agent.job.failed", msg) {
		t.Fatalf("record = %+v", r)
	}
	if !r.Valid() {
		t.Fatalf("the Hub would refuse %+v", r)
	}
}

// What a log line says does not make it a failure. Each of these was recorded
// while the error log was fed by matching words in the log output.
func TestLogLinesAreNotRecordedForTheirWording(t *testing.T) {
	logged, records := captureFailures(t)
	lines := []string{
		"hub retry method=POST path=/v1/checkins attempt=2 reason=timeout delay=1.67s",
		"release 2026.9.2 installed; the previous update failed and was rolled back",
		"job 4f2a6c1e terminal state failed replayed by Hub",
		"readiness check not started: jobs are disabled",
	}
	for _, line := range lines {
		log.Print(line)
	}
	if got := logLines(logged); len(got) != len(lines) {
		t.Fatalf("log = %q", got)
	}
	if got := records(); len(got) != 0 {
		t.Fatalf("log lines were recorded as failures: %+v", got)
	}
}

func TestFailureCodesAndLevels(t *testing.T) {
	_, records := captureFailures(t)
	want := map[string]string{
		"agent.hub.unreachable":    "warn",
		"agent.observation.failed": "warn",
		"agent.hub_call.failed":    "error",
		"agent.job.failed":         "error",
		"agent.runtime.failed":     "error",
	}
	for _, code := range []string{failureHubUnreachable, failureObservation, failureHubCall, failureJob, failureRuntime} {
		if _, ok := want[code]; !ok {
			t.Errorf("code %q is not one the fleet error log documents", code)
		}
		recordFailure(code, "one failure of "+code, nil)
	}
	got := records()
	if len(got) != len(want) {
		t.Fatalf("records = %+v", got)
	}
	for _, r := range got {
		if r.Level != want[r.Code] || !r.Valid() {
			t.Errorf("%s recorded at level %q, valid=%t; want %q", r.Code, r.Level, r.Valid(), want[r.Code])
		}
	}
}

func TestSubcommandsLogFailuresWithoutAnErrorLog(t *testing.T) {
	var logged bytes.Buffer
	previous, flags, prefix := log.Writer(), log.Flags(), log.Prefix()
	log.SetOutput(&logged)
	log.SetFlags(0)
	log.SetPrefix("")
	defer func() { log.SetOutput(previous); log.SetFlags(flags); log.SetPrefix(prefix) }()
	if failures.Load() != nil || hubLink.Load() != nil {
		t.Fatal("a test left the error log or the Hub link installed")
	}
	refused := &url.Error{Op: "Post", URL: "https://hub.example/v1/checkins", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}
	hubLink.Load().observe(http.MethodPost, "https://hub.example/v1/checkins", refused)
	reportHubCallFailure(refused, "cannot send check-in (will retry): %v", refused)
	if lines := logLines(&logged); len(lines) != 1 || !strings.HasPrefix(lines[0], "cannot send check-in (will retry): ") {
		t.Fatalf("log = %q", lines)
	}
}

func TestErrorLogThatCannotBeOpenedLeavesLoggingAlone(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AI_INTUNE_ERROR_LOG", filepath.Join(blocker, "errors.jsonl"))
	var logged bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&logged)
	closeLog := setupAgentErrorLog(config{ErrorLog: filepath.Join(t.TempDir(), "other.jsonl")})
	defer closeLog()
	if log.Writer() != &logged || failures.Load() != nil {
		t.Fatal("a failed open changed the logger or left an error log installed")
	}
	openErr := os.MkdirAll(blocker, 0700)
	want := "Error log unavailable: " + openErr.Error() + ". This Agent's errors are not uploaded. Set AI_INTUNE_ERROR_LOG to a writable path."
	if lines := logLines(&logged); len(lines) != 1 || !strings.HasSuffix(lines[0], want) {
		t.Fatalf("startup lines = %q", lines)
	}
}

func TestAgentErrorLogStartupDiagnostics(t *testing.T) {
	for _, source := range []string{"config", "home"} {
		t.Run(source, func(t *testing.T) {
			t.Setenv("AI_INTUNE_ERROR_LOG", "")
			var cfg config
			var cause error
			if source == "config" {
				cfg.ErrorLog = t.TempDir()
				_, cause = errlog.NewWriter(cfg.ErrorLog)
			} else {
				if runtime.GOOS == "windows" {
					return // ProgramData does not depend on the home directory.
				}
				t.Setenv("HOME", "")
				_, cause = os.UserHomeDir()
				if paths := errorUploadPaths(config{BATErrorLogs: []string{"bat.jsonl"}}); len(paths) != 1 || paths[0] != "bat.jsonl" {
					t.Errorf("unresolved home upload paths = %v", paths)
				}
			}
			var logged bytes.Buffer
			defer log.SetOutput(log.Writer())
			log.SetOutput(&logged)
			old := agentRecentLog
			defer func() { agentRecentLog = old }()
			agentRecentLog = newRecentLog(model.DiagnosticsMaxLogLines)
			closeLog := setupAgentLogging(cfg)
			defer closeLog()
			want := "Error log unavailable: " + cause.Error() + ". This Agent's errors are not uploaded. Set error_log in agent.json to a writable path."
			lines := logLines(&logged)
			if len(lines) != 1 || !strings.HasSuffix(lines[0], want) {
				t.Errorf("startup lines = %q", lines)
			}
			report := &jobReport{}
			exec := diagnosticsTestExecutor(t, nil)
			if _, err := exec.Run(withJobReport(t.Context(), report), diagnosticsTestJob()); err != nil {
				t.Fatal(err)
			}
			_, payload, _ := report.event()
			bundle, err := model.DecodeDiagnosticsBundle(payload)
			if err != nil {
				t.Fatal(err)
			}
			if got := bundle.RecentLog.Lines; len(got) != 1 || !strings.HasSuffix(got[0], want) {
				t.Fatalf("diagnostics lines = %q", got)
			}
		})
	}
}

func TestAgentErrorLogInstallPaths(t *testing.T) {
	for _, platform := range []string{"linux", "darwin", "windows"} {
		t.Run(platform, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("AI_INTUNE_ERROR_LOG", "")
			t.Setenv("AI_INTUNE_BAT_ERROR_LOGS", "")
			t.Setenv("ProgramData", home)
			path, err := agentErrorLogPath(config{}, platform)
			if err != nil {
				t.Fatal(err)
			}
			switch platform {
			case "linux":
				writable := false
				for line := range strings.SplitSeq(string(unitDirectives(t, "../../ops/clawctl-agent.service")), "\n") {
					if dirs, ok := strings.CutPrefix(line, "ReadWritePaths="); ok {
						for _, dir := range strings.Fields(dirs) {
							// A leading "-" only marks a path the unit may start without.
							root := strings.ReplaceAll(strings.TrimPrefix(dir, "-"), "@@CLAWCTL_AGENT_HOME@@", home)
							if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
								writable = true
							}
						}
					}
				}
				if !writable || path != filepath.Join(home, ".local/share/clawctl/logs/errors.jsonl") {
					t.Fatalf("expected default under unit ReadWritePaths, got %s", path)
				}
			case "darwin":
				raw, err := os.ReadFile("../../ops/install-agent-macos.sh")
				if err != nil {
					t.Fatal(err)
				}
				dir := strings.Replace(filepath.ToSlash(filepath.Dir(path)), filepath.ToSlash(home), "$HOME", 1)
				if filepath.Base(path) != "errors.jsonl" || !strings.Contains(string(raw), `LOG_DIR="`+dir+`"`) || !strings.Contains(string(raw), `ensure_directory "$LOG_DIR" 0700`) {
					t.Fatalf("macOS installer does not create the directory for %s", path)
				}
			case "windows":
				if path != filepath.Join(home, "AI-Intune/logs/errors.jsonl") {
					t.Fatalf("Windows default = %s", path)
				}
			}
			if platform == runtime.GOOS {
				if paths := errorUploadPaths(config{}); len(paths) != 1 || paths[0] != path {
					t.Fatalf("upload paths = %v", paths)
				}
				closeLog := setupAgentErrorLog(config{})
				defer closeLog()
				if _, err := os.Stat(path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

var (
	errHubTimeout = &url.Error{Op: "Post", URL: "https://hub.example/v1/checkins", Err: context.DeadlineExceeded}
	errHubRefused = &url.Error{Op: "Get", URL: "https://hub.example/v1/jobs/next",
		Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}
	errHubDNS = &url.Error{Op: "Post", URL: "https://hub.example/v1/observations:batch",
		Err: &net.DNSError{Err: "no such host", Name: "hub.example", IsNotFound: true}}
	errHubEOF = &url.Error{Op: "Post", URL: "https://hub.example/v1/checkins", Err: io.ErrUnexpectedEOF}
)

func checkUnansweredRecords(t *testing.T, stored []errlog.Record, calls int) {
	t.Helper()
	if len(stored) != 2 || stored[0].Count != 1 || stored[1].Count != calls-1 ||
		stored[0].Fingerprint != stored[1].Fingerprint {
		t.Fatalf("want the first unanswered call and %d repeats, got %+v", calls-1, stored)
	}
	for _, r := range stored {
		if r.Code != "agent.hub.unreachable" || r.Level != "warn" || r.Msg != "the Hub did not answer" {
			t.Fatalf("record = %+v", r)
		}
	}
}

// An hour without the Hub, as the check-in loop and the job loop meet it:
// every call fails, each a different way. It is one condition. The log says
// when it began, once an hour that it goes on, and when it ended; the error
// log holds one fingerprint.
func TestAHubThatDoesNotAnswerIsOneConditionForEveryCall(t *testing.T) {
	logged, records := captureFailures(t)
	clock := time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC)
	useHubLink(t, func() time.Time { return clock })

	call := func(method, endpoint string, err error, format string) {
		hubLink.Load().observe(method, endpoint, err)
		reportHubCallFailure(err, format, err)
	}
	const hub = "https://hub.example"
	for minute := 0; minute <= 60; minute++ {
		call(http.MethodPost, hub+"/v1/checkins", errHubTimeout, "cannot send check-in (will retry): %v")
		call(http.MethodGet, hub+"/v1/jobs/next", errHubRefused, "failed to fetch next job: %v")
		clock = clock.Add(time.Minute)
	}
	call(http.MethodPost, hub+"/v1/observations:batch", errHubDNS, "cannot send observation (will retry): %v")
	call(http.MethodPost, hub+"/v1/checkins", errHubEOF, "cannot send check-in (will retry): %v")
	if !hubLink.Load().down() {
		t.Fatal("the Hub link is not down after an hour of failures")
	}
	hubLink.Load().observe(http.MethodPost, hub+"/v1/checkins", nil)
	hubLink.Load().observe(http.MethodGet, hub+"/v1/jobs/next", nil)
	if hubLink.Load().down() {
		t.Fatal("the Hub link is still down after an answer")
	}

	want := []string{
		`the Hub did not answer (POST /v1/checkins: Post "https://hub.example/v1/checkins": context deadline exceeded); the Agent keeps trying`,
		`the Hub has not answered for 1h0m0s; failed calls: 121 (last POST /v1/checkins: Post "https://hub.example/v1/checkins": context deadline exceeded)`,
		`the Hub answers again after 1h1m0s; failed calls: 124`,
	}
	got := logLines(logged)
	if len(got) != len(want) {
		t.Fatalf("log has %d lines, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("log line %d\n got %s\nwant %s", i+1, got[i], want[i])
		}
	}

	stored := records()
	checkUnansweredRecords(t, stored, 124)
	if stored[0].Context["call"] != "POST /v1/checkins" || stored[0].Context["reason"] != "timeout" ||
		stored[1].Context["call"] != "GET /v1/jobs/next" || stored[1].Context["reason"] != "connection" {
		t.Fatalf("records = %+v", stored)
	}
}

// The Hub answering with an error is an answer: the call reports its own
// failure, and a Hub that had not been answering is back.
func TestAnAnswerWithAnErrorIsTheCallsOwnFailure(t *testing.T) {
	logged, records := captureFailures(t)
	clock := time.Date(2026, 12, 22, 13, 0, 0, 0, time.UTC)
	useHubLink(t, func() time.Time { return clock })
	const endpoint = "https://hub.example/v1/checkins"

	hubLink.Load().observe(http.MethodPost, endpoint, errHubRefused)
	clock = clock.Add(90 * time.Second)
	denied := &hubHTTPError{StatusCode: http.StatusUnauthorized, Body: []byte("credential revoked")}
	hubLink.Load().observe(http.MethodPost, endpoint, denied)
	reportHubCallFailure(denied, "cannot send check-in (will retry): %v", denied)
	if hubLink.Load().down() {
		t.Fatal("an HTTP answer left the Hub link down")
	}

	got := logLines(logged)
	if len(got) != 3 || !strings.HasPrefix(got[0], "the Hub did not answer (POST /v1/checkins: ") ||
		got[1] != "the Hub answers again after 1m30s; failed calls: 1" ||
		got[2] != "cannot send check-in (will retry): hub 401: credential revoked" {
		t.Fatalf("log:\n%s", strings.Join(got, "\n"))
	}
	codes := map[string]int{}
	for _, r := range records() {
		codes[r.Code] += r.Count
	}
	if len(codes) != 2 || codes["agent.hub.unreachable"] != 1 || codes["agent.hub_call.failed"] != 1 {
		t.Fatalf("recorded %v", codes)
	}
}

// A call the Agent gave up on itself says nothing about the Hub.
func TestACanceledCallLeavesTheHubConditionAlone(t *testing.T) {
	logged, records := captureFailures(t)
	useHubLink(t, time.Now)
	canceled := &url.Error{Op: "Post", URL: "https://hub.example/v1/checkins", Err: context.Canceled}

	hubLink.Load().observe(http.MethodPost, "https://hub.example/v1/checkins", canceled)
	if hubLink.Load().down() {
		t.Fatal("a canceled call marked the Hub as not answering")
	}
	hubLink.Load().observe(http.MethodPost, "https://hub.example/v1/checkins", errHubRefused)
	hubLink.Load().observe(http.MethodPost, "https://hub.example/v1/checkins", canceled)
	if !hubLink.Load().down() {
		t.Fatal("a canceled call ended the condition")
	}
	if got := logLines(logged); len(got) != 1 {
		t.Fatalf("log:\n%s", strings.Join(got, "\n"))
	}
	if got := records(); len(got) != 1 || got[0].Count != 1 {
		t.Fatalf("records = %+v", got)
	}
}

func fastHubRetries(t *testing.T) {
	t.Helper()
	previous := hubRetries
	hubRetries = hubRetryPolicy{time.Now, func(context.Context, time.Duration) error { return nil },
		func(int) time.Duration { return time.Millisecond }}
	t.Cleanup(func() { hubRetries = previous })
}

// A call that gets through on a retry leaves its progress in the log and
// nothing in the error log.
func TestACallThatGetsThroughOnRetryIsNotAFailure(t *testing.T) {
	logged, records := captureFailures(t)
	useHubLink(t, time.Now)
	fastHubRetries(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()

	if _, err := doJSONStatusMode(context.Background(), http.MethodPost, server.URL+"/v1/checkins", "t", map[string]int{"seq": 1}, nil, false); err != nil {
		t.Fatal(err)
	}
	got := logLines(logged)
	if len(got) != 1 || !strings.HasPrefix(got[0], "hub retry method=POST path=/v1/checkins attempt=2 reason=") {
		t.Fatalf("log:\n%s", strings.Join(got, "\n"))
	}
	if hubLink.Load().down() {
		t.Fatal("a call that got through left the Hub link down")
	}
	if stored := records(); len(stored) != 0 {
		t.Fatalf("retry progress was recorded: %+v", stored)
	}
}

// Against a Hub that refuses connections, the first call logs its retries and
// that the Hub did not answer. The calls after it add nothing to the log.
func TestRetryProgressStopsOnceTheHubIsKnownNotToAnswer(t *testing.T) {
	logged, records := captureFailures(t)
	useHubLink(t, time.Now)
	fastHubRetries(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "http://" + listener.Addr().String() + "/v1/checkins"
	listener.Close()

	for i := 0; i < 5; i++ {
		_, err := doJSONStatusMode(context.Background(), http.MethodPost, endpoint, "t", map[string]int{"seq": i}, nil, false)
		if err == nil {
			t.Fatal("a closed port answered")
		}
		reportHubCallFailure(err, "cannot send check-in (will retry): %v", err)
	}
	got := logLines(logged)
	if len(got) != 4 {
		t.Fatalf("log has %d lines, want 3 of retry progress and 1 that the Hub did not answer:\n%s", len(got), strings.Join(got, "\n"))
	}
	for i, attempt := range []string{"attempt=2", "attempt=3", "attempt=4"} {
		if !strings.HasPrefix(got[i], "hub retry method=POST path=/v1/checkins "+attempt+" reason=connection ") {
			t.Errorf("log line %d = %s", i+1, got[i])
		}
	}
	if !strings.HasPrefix(got[3], "the Hub did not answer (POST /v1/checkins: ") {
		t.Errorf("log line 4 = %s", got[3])
	}
	checkUnansweredRecords(t, records(), 5)
}

// Each case runs the Agent's own code up to one failure and reads the record
// it left: the code is the one of what failed, whatever the line says.
func TestEachFailureIsRecordedUnderTheCodeOfWhatFailed(t *testing.T) {
	noop := specDigest([]byte(`{"kind":"noop"}`))
	refuse := func(step hubStep, status int) hubStep {
		step.Status, step.Response, step.Check = status, model.APIError{Code: "REFUSED", Message: "not now"}, nil
		return step
	}
	terminalAttempts := func(t *testing.T, change func(*terminalLinkDeps)) {
		deps := fakeTerminalDeps(t, startFakeTerminalBAT(t))
		deps.goos = agentrelay.TerminalOS
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		deps.sleep = func(context.Context, time.Duration) error { cancel(); return context.Canceled }
		change(&deps)
		runTerminalLinkWithDeps(ctx, config{HubURL: "https://hub.example", AgentToken: "agent-token"}, deps)
	}
	cases := []struct {
		name string
		run  func(t *testing.T)
		code string
		msg  string
	}{
		{"a job the Hub closes as failed", func(t *testing.T) {
			job := testJob("closed-failed", 43, "noop", noop)
			exec := executorFunc(func(context.Context, model.JobResponse) ([]model.JobVerificationRequest, error) {
				return nil, errors.New("the release did not start")
			})
			runScript(t, []hubStep{nextStep(job), claimStep(job.JobID), eventStep(job.JobID, "start", 1),
				verificationStep(job.JobID, nil), eventStep(job.JobID, "finish", 2),
				completeStep(job.JobID, string(deploy.Failed), false), noJobStep()},
				filepath.Join(t.TempDir(), "agent-journal.json"), exec)
		}, "agent.job.failed", "job closed-failed finished as failed; MaxApplied not advanced"},

		{"a job whose start the Hub refuses", func(t *testing.T) {
			job := testJob("start-refused", 44, "noop", noop)
			runScript(t, []hubStep{nextStep(job), claimStep(job.JobID),
				refuse(eventStep(job.JobID, "start", 1), http.StatusForbidden), noJobStep()},
				filepath.Join(t.TempDir(), "agent-journal.json"), nil)
		}, "agent.job.failed", "job start-refused start event failed to send, abandoning job: "},

		{"a job poll the Hub answers with an error", func(t *testing.T) {
			runScript(t, []hubStep{refuse(noJobStep(), http.StatusInternalServerError)},
				filepath.Join(t.TempDir(), "agent-journal.json"), nil)
		}, "agent.hub_call.failed", "failed to fetch next job: "},

		{"a claim the Hub refuses", func(t *testing.T) {
			job := testJob("claim-refused", 45, "noop", noop)
			runScript(t, []hubStep{nextStep(job), refuse(claimStep(job.JobID), http.StatusForbidden), noJobStep()},
				filepath.Join(t.TempDir(), "agent-journal.json"), nil)
		}, "agent.hub_call.failed", "failed to claim job claim-refused: "},

		{"settings the Hub did not bind to their intervals", func(t *testing.T) {
			isolateAgentHome(t)
			current := &appliedSettings{checkin: 5 * time.Minute, observation: 15 * time.Minute, digest: "sha256:kept"}
			var holder atomic.Pointer[appliedSettings]
			holder.Store(current)
			resp := model.CheckinResponse{CheckinIntervalSeconds: 120, ObservationIntervalSeconds: 600,
				SettingsDigest: testSettingsDigest(300, 900)}
			if got := adoptSettings(current, resp, &holder, baseAgentConfig(), &atomic.Int64{}); got != current {
				t.Fatalf("adopted %+v", got)
			}
		}, "agent.hub_call.failed", "rejected Hub settings response not bound to intervals"},

		{"a credential rotation the Hub refuses", func(t *testing.T) {
			resetProcessCredentials(t)
			cfg := writeCredentialTestConfig(t, "http://hub.invalid")
			deps, _ := rotationDepsFor(t, func() (model.AgentCredentialResponse, error) {
				return model.AgentCredentialResponse{}, &hubHTTPError{StatusCode: http.StatusInternalServerError}
			})
			var backoff credentialRotationBackoff
			backoff.rotateWhenDue(context.Background(), cfg, time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC), deps)
		}, "agent.hub_call.failed", "credential rotation did not complete (will retry at the next check-in): "},

		{"a new credential the Agent cannot save", func(t *testing.T) {
			resetProcessCredentials(t)
			cfg := writeCredentialTestConfig(t, "http://hub.invalid")
			deps, _ := rotationDepsFor(t, func() (model.AgentCredentialResponse, error) {
				return model.AgentCredentialResponse{SchemaVersion: model.SchemaVersion, MachineID: "machine-1", AgentToken: testNewCredential}, nil
			})
			deps.save = func(c config) error {
				if c.AgentToken == testNewCredential {
					return errors.New("no space left on device")
				}
				return saveConfig(c)
			}
			var backoff credentialRotationBackoff
			backoff.rotateWhenDue(context.Background(), cfg, time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC), deps)
		}, "agent.runtime.failed", "credential rotation is waiting "},

		{"a terminal link the Hub refuses", func(t *testing.T) {
			terminalAttempts(t, func(deps *terminalLinkDeps) {
				deps.dialHub = func(context.Context, string, *websocket.DialOptions) (*websocket.Conn, *http.Response, error) {
					return nil, &http.Response{StatusCode: http.StatusForbidden}, errors.New("handshake refused")
				}
			})
		}, "agent.hub_call.failed", "Hub terminal link handshake refused; retrying"},

		{"a BAT Server that does not answer", func(t *testing.T) {
			terminalAttempts(t, func(deps *terminalLinkDeps) {
				deps.dialBAT = func(context.Context, batremote.Endpoint, string, string, batremote.ClientInfo) (*batremote.Session, error) {
					return nil, errors.New("connection refused")
				}
			})
		}, "agent.runtime.failed", "terminal link: BAT Server is installed but not answering; retrying"},

		{"a BAT Server token that cannot be read", func(t *testing.T) {
			terminalAttempts(t, func(deps *terminalLinkDeps) {
				deps.loadEndpoint = func(string, string) (batremote.Endpoint, error) {
					return batremote.Endpoint{}, batremote.ErrTokenRead
				}
			})
		}, "agent.runtime.failed", "terminal link: cannot read the BAT Server token or certificate; retrying"},

		{"a panic the Agent recovers from", func(t *testing.T) {
			if !logRecoveredPanic("index out of range") {
				t.Fatal("a recovered panic was not reported")
			}
		}, "agent.runtime.failed", "panic: index out of range\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logged, records := captureFailures(t)
			useHubLink(t, time.Now)
			tc.run(t)
			got := records()
			if len(got) != 1 {
				t.Fatalf("recorded %d failures, want one: %+v\nlog:\n%s", len(got), got, logged.String())
			}
			r := got[0]
			if r.Code != tc.code || !strings.HasPrefix(r.Msg, tc.msg) || r.Count != 1 || !r.Valid() {
				t.Fatalf("record = %+v\nwant code %s and a message starting %q", r, tc.code, tc.msg)
			}
			if !strings.Contains(logged.String(), strings.TrimRight(tc.msg, "\n")) {
				t.Fatalf("the failure is not in the log:\n%s", logged.String())
			}
		})
	}
}

// When the Hub does not answer, the job loop counts each unanswered call
// under the same fingerprint. The poll adds no separate failure.
func TestAJobPollTheHubDoesNotAnswerIsNotAFailureOfItsOwn(t *testing.T) {
	logged, records := captureFailures(t)
	useHubLink(t, time.Now)
	fastHubRetries(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hub := "http://" + listener.Addr().String()
	listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	polls := 0
	runJobs(ctx, jobsOptions{
		HubURL: hub, Token: "agent-token", JournalPath: filepath.Join(t.TempDir(), "agent-journal.json"),
		PollInterval: time.Second, Now: func() time.Time { return jobsTestNow },
		Sleep: func(context.Context, time.Duration) error {
			if polls++; polls == 3 {
				cancel()
				return context.Canceled
			}
			return nil
		},
		RetryBackoff: func(int) time.Duration { return time.Millisecond },
		PollJitter:   func(d time.Duration) time.Duration { return d },
	})

	if polls != 3 || !hubLink.Load().down() {
		t.Fatalf("polls = %d, Hub link down = %t", polls, hubLink.Load().down())
	}
	if text := logged.String(); strings.Contains(text, "failed to fetch next job") ||
		strings.Count(text, "the Hub did not answer (GET /v1/jobs/next: ") != 1 {
		t.Fatalf("log:\n%s", text)
	}
	stored := records()
	checkUnansweredRecords(t, stored, 3)
	for _, r := range stored {
		if r.Context["call"] != "GET /v1/jobs/next" || r.Context["reason"] != "connection" {
			t.Fatalf("record = %+v", r)
		}
	}
}
