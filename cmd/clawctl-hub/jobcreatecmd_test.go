package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestJobCreateCLIUsesHTTPPreviewApplyAndReplay(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDiagnosticCheckin(t, f)
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		f.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	deps.validateDirectPath = func(string) error {
		t.Fatal("HTTP job create inspected direct DB")
		return nil
	}
	missingDB := filepath.Join(t.TempDir(), "must-not-exist.sqlite")
	t.Setenv("CLAWCTL_DB", missingDB)

	var previewOut, errOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--hub-url", base, "--kind", "noop", "--machine", f.machine.id,
		"--timeout", "90", "--preview", "--json",
	}, &previewOut, &errOut, deps); err != nil {
		t.Fatalf("preview: %v stderr=%s", err, errOut.String())
	}
	var preview operatorclient.DiagnosticNoopPreviewResponse
	if err := json.Unmarshal(previewOut.Bytes(), &preview); err != nil || preview.PreviewDigest == "" ||
		preview.MachineID != f.machine.id || preview.ExecutionTimeoutSeconds != 90 {
		t.Fatalf("preview=%+v err=%v body=%s", preview, err, previewOut.String())
	}
	if countJobCreateRows(t, f, "desired_state") != 0 || countJobCreateRows(t, f, "jobs") != 0 {
		t.Fatal("preview mutated job ledger")
	}

	args := []string{
		"--hub-url", base, "--kind", "noop", "--machine", f.machine.id,
		"--timeout", "90", "--reason", "verify protocol", "--confirm-name", "cnode-operator",
		"--idempotency-key", "job-cli-key", "--preview-digest", preview.PreviewDigest, "--json",
	}
	var createOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), args, &createOut, &errOut, deps); err != nil {
		t.Fatalf("create: %v stderr=%s", err, errOut.String())
	}
	var created operatorclient.DiagnosticNoopResponse
	if err := json.Unmarshal(createOut.Bytes(), &created); err != nil || created.Replayed || created.JobID == "" {
		t.Fatalf("created=%+v err=%v body=%s", created, err, createOut.String())
	}
	var replayOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), args, &replayOut, &errOut, deps); err != nil {
		t.Fatalf("replay: %v stderr=%s", err, errOut.String())
	}
	var replayed operatorclient.DiagnosticNoopResponse
	if err := json.Unmarshal(replayOut.Bytes(), &replayed); err != nil || !replayed.Replayed || replayed.JobID != created.JobID {
		t.Fatalf("replayed=%+v err=%v body=%s", replayed, err, replayOut.String())
	}
	if countJobCreateRows(t, f, "desired_state") != 1 || countJobCreateRows(t, f, "jobs") != 1 {
		t.Fatal("replay duplicated job evidence")
	}
	if _, err := os.Stat(missingDB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("HTTP mode touched direct DB: %v", err)
	}
	mu.Lock()
	gotCalls := append([]string(nil), calls...)
	mu.Unlock()
	basePath := "/v1/operator/machines/" + f.machine.id
	want := []string{
		http.MethodPost + " " + basePath + "/diagnostic-noop-preview",
		http.MethodPost + " " + basePath + "/diagnostic-noop-jobs",
		http.MethodPost + " " + basePath + "/diagnostic-noop-jobs",
	}
	if strings.Join(gotCalls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls=%v want=%v", gotCalls, want)
	}
}

func TestJobCreateCLIAutoPreviewReturnsRetryCoordinates(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDiagnosticCheckin(t, f)
	server := httptest.NewServer(f.mux)
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	deps.discoverHubURL = func() (string, error) { return base, nil }
	var out, errOut bytes.Buffer
	err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--kind", "noop", "--machine", f.machine.id,
		"--timeout", "60", "--reason", "verify protocol", "--confirm-name", "cnode-operator",
	}, &out, &errOut, deps)
	if err != nil {
		t.Fatalf("auto apply: %v stderr=%s", err, errOut.String())
	}
	assertPlainJobText(t, out.String()+errOut.String())
	if !strings.Contains(out.String(), " was created for ") || !strings.Contains(errOut.String(), "changes no settings") {
		t.Fatalf("receipt=%s preview=%s", out.String(), errOut.String())
	}
	if strings.Contains(errOut.String(), "REASON") || strings.Contains(errOut.String(), "To create exactly this job") {
		t.Fatalf("automatic preview asked for a step this command already took: %s", errOut.String())
	}
	args := printedCommandArgs(t, errOut.String(), "To repeat this request safely, run:\n  clawctl-hub job create ")
	if i := slices.Index(args, "--reason"); i < 0 || i+1 == len(args) || args[i+1] != "verify protocol" {
		t.Fatalf("printed command does not repeat the reason: %q", args)
	}
	if slices.Contains(args, "--hub-url") || slices.Contains(args, "--db") {
		t.Fatal("preview supplied a target flag the operator did not use")
	}
	var replay bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), args, &replay, &errOut, deps); err != nil ||
		replay.String() != strings.Replace(out.String(), " was created for ", " already exists for ", 1) || countJobCreateRows(t, f, "jobs") != 1 {
		t.Fatalf("automatic preview did not print the same request: %v %s", err, replay.String())
	}
}

func TestJobCreateCLIExplicitDBUsesFencedOperatorService(t *testing.T) {
	dbPath, machineID := directDBFixture(t)
	st, err := openExisting(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	enabled := true
	if err := st.RecordCheckin(machineID, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: now,
		AgentVersion: "direct-test", BootID: "direct-boot", AgentSeq: 1, JobsEnabled: &enabled,
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	deps := productionMachineCommandDeps()
	deps.discoverHubURL = func() (string, error) {
		t.Fatal("explicit --db invoked discovery")
		return "", nil
	}
	deps.newOperatorClient = func(string) (*operatorclient.Client, error) {
		t.Fatal("explicit --db constructed HTTP client")
		return nil, nil
	}
	checks := 0
	deps.verifyHubStopped = func(context.Context, string) error { checks++; return nil }
	var out, errOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--db", dbPath, "--kind", "noop", "--machine", machineID, "--preview", "--json",
	}, &out, &errOut, deps); err != nil {
		t.Fatalf("direct preview: %v stderr=%s", err, errOut.String())
	}
	if checks != 1 || !strings.Contains(out.String(), `"preview_digest"`) {
		t.Fatalf("checks=%d output=%s", checks, out.String())
	}
	out.Reset()
	if err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--db", dbPath, "--kind", "noop", "--machine", "direct-machine", "--preview",
	}, &out, &errOut, deps); err != nil {
		t.Fatal(err)
	}
	args := jobCreateArgs(t, out.String(), "verify job dispatch")
	if !slices.Contains(args, machineID) || !slices.Contains(args, dbPath) || slices.Contains(args, "--timeout") {
		t.Fatalf("direct command lost its machine or database: %q", args)
	}
	out.Reset()
	if err := runJobCreateCommandWithDeps(t.Context(), args, &out, &errOut, deps); err != nil || checks != 3 || !strings.Contains(out.String(), " was created for ") {
		t.Fatalf("direct command: %v checks=%d output=%s", err, checks, out.String())
	}
}

func TestJobCreateCLIRejectsRemovedWriterFlagsBeforeTransport(t *testing.T) {
	deps := productionMachineCommandDeps()
	deps.discoverHubURL = func() (string, error) {
		t.Fatal("removed flag reached transport")
		return "", nil
	}
	var out, errOut bytes.Buffer
	err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--kind", "noop", "--machine", "machine-1", "--preview", "--spec", `{"kind":"noop"}`,
	}, &out, &errOut, deps)
	if err == nil || !strings.Contains(err.Error(), "--spec is not supported") || out.Len() != 0 {
		t.Fatalf("err=%v out=%q", err, out.String())
	}
}

func countJobCreateRows(t *testing.T, f jobsFixture, table string) int {
	t.Helper()
	var count int
	if err := f.store.DB().QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestJobCreateCLISyncsADeviceOverHTTPWithTheDefaultTimeout(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDeviceSyncCheckin(t, f, true)
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		// A device sync replay binds the original request's audit provenance,
		// which in production is the operator's host without a port. Each CLI
		// run opens a new connection, so pin the host a real operator keeps.
		r.RemoteAddr = "100.64.0.7:41234"
		f.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	deps.validateDirectPath = func(string) error {
		t.Fatal("HTTP job create inspected direct DB")
		return nil
	}

	var previewOut, errOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--hub-url", base, "--kind", "device-sync", "--machine", f.machine.id, "--preview",
	}, &previewOut, &errOut, deps); err != nil {
		t.Fatalf("preview: %v stderr=%s", err, errOut.String())
	}
	args := jobCreateArgs(t, previewOut.String(), "refresh inventory")
	if !strings.Contains(previewOut.String(), "collects a full report of the device and sends it") || !strings.Contains(previewOut.String(), "60s") || slices.Contains(args, "--timeout") {
		t.Fatalf("wrong effect or default timeout: %s", previewOut.String())
	}
	if countJobCreateRows(t, f, "jobs") != 0 {
		t.Fatal("preview created a job")
	}
	args = append(args, "--json")
	var createOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), args, &createOut, &errOut, deps); err != nil {
		t.Fatalf("create: %v stderr=%s", err, errOut.String())
	}
	var created operatorclient.DeviceSyncResponse
	if err := json.Unmarshal(createOut.Bytes(), &created); err != nil || created.Replayed || created.JobID == "" ||
		created.Kind != model.DeviceSyncJobKind || created.ExecutionTimeoutSeconds != model.DeviceSyncDefaultTimeoutSeconds {
		t.Fatalf("created=%+v err=%v body=%s", created, err, createOut.String())
	}
	var replayOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), args, &replayOut, &errOut, deps); err != nil {
		t.Fatalf("replay: %v stderr=%s", err, errOut.String())
	}
	var replayed operatorclient.DeviceSyncResponse
	if err := json.Unmarshal(replayOut.Bytes(), &replayed); err != nil || !replayed.Replayed || replayed.JobID != created.JobID {
		t.Fatalf("replayed=%+v err=%v body=%s", replayed, err, replayOut.String())
	}
	if countJobCreateRows(t, f, "jobs") != 1 {
		t.Fatal("replay duplicated the job")
	}
	mu.Lock()
	gotCalls := append([]string(nil), calls...)
	mu.Unlock()
	basePath := "/v1/operator/machines/" + f.machine.id
	want := []string{
		http.MethodPost + " " + basePath + "/device-sync-preview",
		http.MethodPost + " " + basePath + "/device-sync-jobs",
		http.MethodPost + " " + basePath + "/device-sync-jobs",
	}
	if strings.Join(gotCalls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls=%v want=%v", gotCalls, want)
	}
}

func TestJobCreateCLIDeviceSyncNamesTheBlockerForAnOldAgent(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDeviceSyncCheckin(t, f, false)
	server := httptest.NewServer(f.mux)
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	var out, errOut bytes.Buffer
	err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--hub-url", base, "--kind", "device-sync", "--machine", f.machine.id,
		"--reason", "refresh inventory", "--confirm-name", "cnode-operator",
	}, &out, &errOut, deps)
	if err == nil {
		t.Fatalf("an Agent that cannot sync got a job: %s", out.String())
	}
	assertPlainJobText(t, errOut.String()+err.Error())
	if !strings.Contains(errOut.String(), "has not said it can sync on request") ||
		!strings.Contains(errOut.String(), "Update the agent") || strings.Contains(errOut.String(), "clawctl-hub job create") {
		t.Fatalf("preview did not name the blocker: err=%v stderr=%s", err, errOut.String())
	}
	if countJobCreateRows(t, f, "jobs") != 0 {
		t.Fatal("a refused sync created a job")
	}
}

func TestJobCreateCLICollectsDiagnosticsOverHTTPWithTheDefaultTimeout(t *testing.T) {
	f := observedOperatorFixture(t)
	recordCollectDiagnosticsCheckin(t, f, true)
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		// A collect diagnostics replay binds the original request's audit provenance,
		// which in production is the operator's host without a port. Each CLI
		// run opens a new connection, so pin the host a real operator keeps.
		r.RemoteAddr = "100.64.0.7:41234"
		f.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	deps.validateDirectPath = func(string) error {
		t.Fatal("HTTP job create inspected direct DB")
		return nil
	}

	var previewOut, errOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--hub-url", base, "--kind", "collect-diagnostics", "--machine", f.machine.id, "--preview",
	}, &previewOut, &errOut, deps); err != nil {
		t.Fatalf("preview: %v stderr=%s", err, errOut.String())
	}
	args := jobCreateArgs(t, previewOut.String(), "agent stopped reporting")
	if !strings.Contains(previewOut.String(), "small, redacted bundle") || !strings.Contains(previewOut.String(), "60s") || slices.Contains(args, "--timeout") {
		t.Fatalf("wrong effect or default timeout: %s", previewOut.String())
	}
	if countJobCreateRows(t, f, "jobs") != 0 {
		t.Fatal("preview created a job")
	}
	args = append(args, "--json")
	var createOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), args, &createOut, &errOut, deps); err != nil {
		t.Fatalf("create: %v stderr=%s", err, errOut.String())
	}
	var created operatorclient.CollectDiagnosticsResponse
	if err := json.Unmarshal(createOut.Bytes(), &created); err != nil || created.Replayed || created.JobID == "" ||
		created.Kind != model.CollectDiagnosticsJobKind || created.ExecutionTimeoutSeconds != model.CollectDiagnosticsDefaultTimeoutSeconds {
		t.Fatalf("created=%+v err=%v body=%s", created, err, createOut.String())
	}
	var replayOut bytes.Buffer
	if err := runJobCreateCommandWithDeps(t.Context(), args, &replayOut, &errOut, deps); err != nil {
		t.Fatalf("replay: %v stderr=%s", err, errOut.String())
	}
	var replayed operatorclient.CollectDiagnosticsResponse
	if err := json.Unmarshal(replayOut.Bytes(), &replayed); err != nil || !replayed.Replayed || replayed.JobID != created.JobID {
		t.Fatalf("replayed=%+v err=%v body=%s", replayed, err, replayOut.String())
	}
	if countJobCreateRows(t, f, "jobs") != 1 {
		t.Fatal("replay duplicated the job")
	}
	mu.Lock()
	gotCalls := append([]string(nil), calls...)
	mu.Unlock()
	basePath := "/v1/operator/machines/" + f.machine.id
	want := []string{
		http.MethodPost + " " + basePath + "/collect-diagnostics-preview",
		http.MethodPost + " " + basePath + "/collect-diagnostics-jobs",
		http.MethodPost + " " + basePath + "/collect-diagnostics-jobs",
	}
	if strings.Join(gotCalls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls=%v want=%v", gotCalls, want)
	}
}

func TestJobCreateCLICollectDiagnosticsNamesTheBlockerForAnOldAgent(t *testing.T) {
	f := observedOperatorFixture(t)
	recordCollectDiagnosticsCheckin(t, f, false)
	server := httptest.NewServer(f.mux)
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	var out, errOut bytes.Buffer
	err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--hub-url", base, "--kind", "collect-diagnostics", "--machine", f.machine.id,
		"--reason", "agent stopped reporting", "--confirm-name", "cnode-operator",
	}, &out, &errOut, deps)
	if err == nil {
		t.Fatalf("an Agent that cannot collect diagnostics got a job: %s", out.String())
	}
	assertPlainJobText(t, errOut.String()+err.Error())
	if !strings.Contains(errOut.String(), "has not said it can collect diagnostics") ||
		!strings.Contains(errOut.String(), "Update the agent") || strings.Contains(errOut.String(), "clawctl-hub job create") {
		t.Fatalf("preview did not name the blocker: err=%v stderr=%s", err, errOut.String())
	}
	if countJobCreateRows(t, f, "jobs") != 0 {
		t.Fatal("a refused diagnostics request created a job")
	}
}

func TestJobCreateCLIRefusesAnUnknownKind(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--hub-url", "http://127.0.0.1:1", "--kind", "reboot", "--machine", "m", "--preview",
	}, &out, &errOut, productionMachineCommandDeps())
	if err == nil || !strings.Contains(err.Error(), "--kind accepts noop, device-sync or collect-diagnostics") {
		t.Fatalf("err=%v", err)
	}
}

func TestJobCreateTimeoutBeforeTransport(t *testing.T) {
	for _, kind := range []string{"noop", "device-sync", "collect-diagnostics"} {
		maximum, tooLong := "300", "301"
		if kind == "noop" {
			maximum, tooLong = "3600", "3601"
		}
		for _, value := range []string{"", "0", "-1", tooLong, "text", "9999999999999999999999"} {
			t.Run(kind+"/"+value, func(t *testing.T) {
				deps := productionMachineCommandDeps()
				deps.discoverHubURL = func() (string, error) {
					t.Fatal("invalid timeout reached transport")
					return "", nil
				}
				var out, errOut bytes.Buffer
				args := []string{"--timeout", value, "--kind", kind, "--machine", "sample-host-1", "--preview"}
				err := runJobCreateCommandWithDeps(t.Context(), args, &out, &errOut, deps)
				want := "Set --timeout to 1 through " + maximum + " seconds."
				if err == nil || err.Error() != want || out.Len() != 0 || errOut.Len() != 0 {
					t.Fatalf("want one returned %q, got %v and %d output bytes", want, err, out.Len()+errOut.Len())
				}
			})
		}
	}
}

func TestJobCreateTimeoutInvalidBeforeRepeatedFlag(t *testing.T) {
	deps := productionMachineCommandDeps()
	deps.discoverHubURL = func() (string, error) {
		t.Fatal("invalid timeout reached transport")
		return "", nil
	}
	args := []string{"--kind", "device-sync", "--machine", "sample-host-1", "--preview", "--timeout", "invalid", "--timeout", "30"}
	var out, errOut bytes.Buffer
	err := runJobCreateCommandWithDeps(t.Context(), args, &out, &errOut, deps)
	if err == nil || err.Error() != "Set --timeout to 1 through 300 seconds." || out.Len()+errOut.Len() != 0 {
		t.Fatalf("want one timeout error, got %v and %d output bytes", err, out.Len()+errOut.Len())
	}
}

func TestJobCreateTimeoutHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runJobCreateCommand(t.Context(), []string{"--help"}, &out, &errOut)
	if !errors.Is(err, flag.ErrHelp) || strings.Count(errOut.String(), "600") != 1 || !strings.Contains(errOut.String(), "60 for device-sync") {
		t.Fatal("help must show each timeout default once")
	}
	usage, _, _ := strings.Cut(errOut.String(), "\n")
	if !strings.Contains(usage, "--machine <machine-id>") ||
		!strings.Contains(errOut.String(), "machine ID from clawctl-hub machines list (--db also accepts a display name)") {
		t.Fatalf("help must identify the machine ID and the direct-mode exception: %s", errOut.String())
	}
	if !strings.Contains(usage, "[--idempotency-key KEY --preview-digest DIGEST]") ||
		!strings.Contains(errOut.String(), "create exactly the previewed job") ||
		!strings.Contains(errOut.String(), "repeat the same command safely") || strings.Contains(errOut.String(), "for retry") {
		t.Fatalf("help must explain both preview flags: %s", errOut.String())
	}
}

func TestJobTimeoutAndReportPeriodMessages(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"job", "create", "--machine", "sample-host-1", "--kind", "collect-diagnostics", "--preview", "--timeout", ""}, "Set --timeout to 1 through 300 seconds."},
		{[]string{"job", "create", "--machine", "sample-host-1", "--kind", "noop", "--timeout"}, "Set --timeout to 1 through 3600 seconds."},
		{[]string{"report", "errors", "top", "--since"}, "Set --since to 24h, 7d or 30d."},
		{[]string{"report", "errors", "devices", "--since", "1d"}, "Set --since to 24h, 7d or 30d."},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			args, err := json.Marshal(tc.args)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUnknownCommandProcessHelper$")
			cmd.Env = dispatchHelperEnv(filepath.Join(t.TempDir(), "unused.sqlite"), string(args))
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || string(output) != tc.want+"\n" {
				t.Errorf("exit %v, output %q, want exactly %q", err, output, tc.want)
			}
		})
	}
}

func assertPlainJobText(t *testing.T, text string) {
	t.Helper()
	for _, field := range []string{"device_sync_v1", "collect_diagnostics_v1", "config_changed=", "revision=", "blockers=[", "jobs_enabled=", "preview_digest=", "_capability_unconfirmed", "true", "false"} {
		if strings.Contains(text, field) {
			t.Fatalf("text contains protocol field %q", field)
		}
	}
}

func jobCreateArgs(t *testing.T, preview, reason string) []string {
	t.Helper()
	assertPlainJobText(t, preview)
	args := printedCommandArgs(t, preview, "To create exactly this job, run:\n  clawctl-hub job create ")
	for _, flag := range []string{"--idempotency-key", "--preview-digest"} {
		if i := slices.Index(args, flag); i < 0 || i+1 == len(args) || args[i+1] == "" {
			t.Fatalf("printed command missing %s", flag)
		}
	}
	i := slices.Index(args, "--reason")
	if i < 0 || i+1 == len(args) || args[i+1] != "REASON" {
		t.Fatal("printed command missing --reason REASON")
	}
	args[i+1] = reason
	return args
}

func TestJobPreviewCommand(t *testing.T) {
	for _, tc := range []struct {
		kind, effect, staleCode string
	}{
		{model.DeviceSyncJobKind, "collects a full report of the device and sends it", store.OperatorCodeDeviceSyncPreviewStale},
		{model.CollectDiagnosticsJobKind, "redacted bundle", store.OperatorCodeCollectDiagnosticsPreviewStale},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			// Include shell metacharacters and a prefix that resembles a removed flag.
			const name = "--spec=Pat's lab $HOME"
			f := newJobsFixture(t, name)
			(&hub{store: f.store, artifactsDir: f.artifactsDir}).operatorRoutes(f.mux)
			enabled := true
			if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
				SchemaVersion: model.SchemaVersion, SentAt: jobsTestNow,
				AgentVersion: "test", BootID: "boot", AgentSeq: 1,
				JobsEnabled: &enabled, DeviceSyncV1: true, CollectDiagnosticsV1: true,
			}, jobsTestNow); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// Keep the audit source stable across separate CLI connections.
				r.RemoteAddr = "127.0.0.1:1234"
				f.mux.ServeHTTP(w, r)
			}))
			t.Cleanup(server.Close)
			base, deps := machineHTTPTestDeps(t, server)
			run := func(args []string) string {
				t.Helper()
				var out, stderr bytes.Buffer
				if err := runJobCreateCommandWithDeps(t.Context(), args, &out, &stderr, deps); err != nil || stderr.Len() != 0 {
					t.Fatalf("command failed or unexpectedly previewed again: %v %s", err, stderr.String())
				}
				return out.String()
			}
			preview := []string{"--kind", tc.kind, "--machine", f.machine.id, "--timeout", "75", "--preview", "--hub-url", base}
			var facts struct {
				Digest      string   `json:"preview_digest"`
				Blockers    []string `json:"blockers"`
				JobsEnabled bool     `json:"jobs_enabled"`
			}
			raw := run(append(preview, "--json"))
			if err := json.Unmarshal([]byte(raw), &facts); err != nil || !facts.JobsEnabled || facts.Blockers == nil ||
				!validLifecycleRetryDigest(facts.Digest) || strings.Contains(raw, "idempotency_key") {
				t.Fatalf("unexpected JSON preview: %v %s", err, raw)
			}

			text := run(preview)
			first, _, _ := strings.Cut(text, "\n")
			for _, want := range []string{name, f.machine.id, "75s", tc.effect, "settings do not change"} {
				if !strings.Contains(first, want) {
					t.Errorf("first line missing %q: %s", want, first)
				}
			}
			args := jobCreateArgs(t, text, "review device")
			key := args[slices.Index(args, "--idempotency-key")+1]
			want := []string{"--kind", tc.kind, "--machine", f.machine.id, "--timeout", "75", "--reason", "review device",
				"--confirm-name", name, "--idempotency-key", key, "--preview-digest", facts.Digest, "--hub-url", base}
			if !slices.Equal(args, want) {
				t.Fatalf("printed arguments %q, want %q", args, want)
			}

			// A second review sees the same state but must get a fresh key.
			stale := jobCreateArgs(t, run(preview), "review device")
			if slices.Contains(stale, key) || !slices.Contains(stale, facts.Digest) || countJobCreateRows(t, f, "jobs") != 0 {
				t.Fatal("second preview changed the device or reused the key")
			}

			created := run(args)
			var jobID, digest string
			err := f.store.DB().QueryRow(`SELECT json_extract(response_json,'$.job_id'), json_extract(response_json,'$.preview_digest')
				FROM operator_idempotency WHERE idempotency_key=? AND outcome='ok'`, key).Scan(&jobID, &digest)
			if err != nil || jobID == "" || digest != facts.Digest || !strings.Contains(created, "Job "+jobID+" was created") ||
				countJobCreateRows(t, f, "jobs") != 1 {
				t.Fatalf("expected one job with the reviewed digest: %v %s", err, created)
			}
			replay := run(args)
			assertPlainJobText(t, created+replay)
			if !strings.Contains(replay, "Job "+jobID+" already exists") || countJobCreateRows(t, f, "jobs") != 1 {
				t.Fatalf("repeat did not return the same job: %s", replay)
			}

			// The first command queued a job after the second preview.
			var out, stderr bytes.Buffer
			err = runJobCreateCommandWithDeps(t.Context(), stale, &out, &stderr, deps)
			var api *operatorclient.APIError
			if !errors.As(err, &api) || api.Code != tc.staleCode || out.Len()+stderr.Len() != 0 ||
				countJobCreateRows(t, f, "jobs") != 1 || countJobCreateRows(t, f, "desired_state") != 1 {
				t.Fatalf("expected stale preview rejection without another job: %v %s %s", err, out.String(), stderr.String())
			}
			assertPlainJobText(t, err.Error())
			if !strings.Contains(err.Error(), "The preview is stale.") || !strings.Contains(err.Error(), "--timeout 75 --preview --hub-url") {
				t.Fatalf("missing next preview command: %v", err)
			}
		})
	}
}

func TestJobPreviewBlocked(t *testing.T) {
	f := observedOperatorFixture(t)
	enabled := false
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: jobsTestNow,
		AgentVersion: "old", BootID: "boot", AgentSeq: 1, JobsEnabled: &enabled,
	}, jobsTestNow); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(f.mux)
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	for _, kind := range []string{model.DeviceSyncJobKind, model.CollectDiagnosticsJobKind} {
		t.Run(kind, func(t *testing.T) {
			args := []string{"--hub-url", base, "--kind", kind, "--machine", f.machine.id}
			var preview, stderr bytes.Buffer
			if err := runJobCreateCommandWithDeps(t.Context(), append(args, "--preview"), &preview, &stderr, deps); err != nil || stderr.Len() != 0 {
				t.Fatalf("blocked preview: %v %s", err, stderr.String())
			}
			text := preview.String()
			assertPlainJobText(t, text)
			for _, want := range []string{"agent has not said it can", "Update the agent", "Job execution is turned off", "Turn on job execution"} {
				if !strings.Contains(text, want) {
					t.Errorf("missing blocker or next step %q: %s", want, text)
				}
			}
			if strings.Contains(text, "To create") || strings.Contains(text, "clawctl-hub job create") || strings.Contains(text, "--preview-digest") {
				t.Fatal("blocked preview printed a create command")
			}
			var out bytes.Buffer
			err := runJobCreateCommandWithDeps(t.Context(), append(args, "--reason", "review device", "--confirm-name", "cnode-operator"), &out, &stderr, deps)
			if err == nil || out.Len() != 0 || stderr.String() != text || countJobCreateRows(t, f, "jobs") != 0 {
				t.Fatalf("blocked create: %v %s %s", err, out.String(), stderr.String())
			}
			assertPlainJobText(t, err.Error())
		})
	}
}
