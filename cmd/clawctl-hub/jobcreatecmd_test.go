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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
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
	var out, errOut bytes.Buffer
	err := runJobCreateCommandWithDeps(t.Context(), []string{
		"--hub-url", base, "--kind", "noop", "--machine", f.machine.id,
		"--timeout", "60", "--reason", "verify protocol", "--confirm-name", "cnode-operator",
	}, &out, &errOut, deps)
	if err != nil {
		t.Fatalf("auto apply: %v stderr=%s", err, errOut.String())
	}
	for _, want := range []string{"created job=", "request_key=", "preview_digest=", "config_changed=false"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("receipt missing %q: %s", want, out.String())
		}
	}
	if !strings.HasPrefix(errOut.String(), "preview machine=cnode-operator") {
		t.Fatalf("preview output=%q", errOut.String())
	}
}

func TestJobCreateCLIExplicitDBUsesFencedOperatorService(t *testing.T) {
	dbPath, machineID := directDBFixture(t)
	st, err := openExisting(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := st.RecordCheckin(machineID, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: now,
		AgentVersion: "direct-test", BootID: "direct-boot", AgentSeq: 1,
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
	for _, want := range []string{"kind=device-sync", "timeout=60s", "device_sync_v1=true", "blockers=[]", "preview_digest="} {
		if !strings.Contains(previewOut.String(), want) {
			t.Fatalf("preview missing %q: %s", want, previewOut.String())
		}
	}
	if countJobCreateRows(t, f, "jobs") != 0 {
		t.Fatal("preview created a job")
	}

	_, digest, ok := strings.Cut(previewOut.String(), "preview_digest=")
	if !ok {
		t.Fatalf("no digest in %q", previewOut.String())
	}
	digest = strings.TrimSpace(digest)
	args := []string{
		"--hub-url", base, "--kind", "device-sync", "--machine", f.machine.id,
		"--reason", "refresh inventory", "--confirm-name", "cnode-operator",
		"--idempotency-key", "sync-cli-key", "--preview-digest", digest, "--json",
	}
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
	if !strings.Contains(errOut.String(), "blockers=[device_sync_capability_unconfirmed]") {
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
	for _, want := range []string{"kind=collect-diagnostics", "timeout=60s", "collect_diagnostics_v1=true", "blockers=[]", "preview_digest="} {
		if !strings.Contains(previewOut.String(), want) {
			t.Fatalf("preview missing %q: %s", want, previewOut.String())
		}
	}
	if countJobCreateRows(t, f, "jobs") != 0 {
		t.Fatal("preview created a job")
	}

	_, digest, ok := strings.Cut(previewOut.String(), "preview_digest=")
	if !ok {
		t.Fatalf("no digest in %q", previewOut.String())
	}
	digest = strings.TrimSpace(digest)
	args := []string{
		"--hub-url", base, "--kind", "collect-diagnostics", "--machine", f.machine.id,
		"--reason", "agent stopped reporting", "--confirm-name", "cnode-operator",
		"--idempotency-key", "collect-cli-key", "--preview-digest", digest, "--json",
	}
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
	if !strings.Contains(errOut.String(), "blockers=[diagnostics_capability_unconfirmed]") {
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
