package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
)

// `job diagnostics` reads the bundle over the operator API: it says plainly
// when nothing has arrived, prints the redacted bundle once it has, and its
// JSON is the API's answer.
func TestJobDiagnosticsCLIReadsTheBundleOverHTTP(t *testing.T) {
	f := observedOperatorFixture(t)
	jobID := createCollectDiagnosticsJob(t, f)
	base := "http://100.64.0.9:8787"
	client, _ := operatorClientForMuxWithoutListener(t, f.mux, base)
	deps := productionMachineCommandDeps()
	deps.discoverHubURL = func() (string, error) { return base, nil }
	deps.newOperatorClient = func(got string) (*operatorclient.Client, error) {
		if got != base {
			return nil, errors.New("unexpected diagnostics operator authority")
		}
		return client, nil
	}
	deps.validateDirectPath = func(string) error {
		t.Fatal("HTTP job diagnostics inspected a direct DB")
		return nil
	}

	var waiting, errOut bytes.Buffer
	if err := runJobReadCommandWithDeps(t.Context(), []string{"diagnostics", jobID}, &waiting, &errOut, deps); err != nil {
		t.Fatalf("waiting: %v stderr=%s", err, errOut.String())
	}
	for _, want := range []string{"HTTP operator API.\n", `job: "` + jobID + `"`, `machine: "cnode-operator" ("` + f.machine.id + `")`, "bundle: not received yet"} {
		if !strings.Contains(waiting.String(), want) {
			t.Fatalf("waiting output missing %q:\n%s", want, waiting.String())
		}
	}

	sendDiagnosticsBundle(t, f.store, jobID, f.machine.id)
	var text bytes.Buffer
	if err := runJobReadCommandWithDeps(t.Context(), []string{"diagnostics", jobID}, &text, &errOut, deps); err != nil {
		t.Fatalf("text: %v stderr=%s", err, errOut.String())
	}
	for _, want := range []string{
		"bundle: received_at ", `agent: version "v0.1.0"; platform "linux/amd64"; go "go1.27.5";`,
		"host: uptime 7200s; root disk free 1073741824 of 4294967296 bytes",
		"journal: 1 resource(s), 0 omitted", `  "device/diagnostics": seen 1, applied 0`,
		"recent log: 2 line(s), 3 older omitted, 1 redacted", `  "agent: job started"`,
	} {
		if !strings.Contains(text.String(), want) {
			t.Fatalf("bundle output missing %q:\n%s", want, text.String())
		}
	}

	var jsonOut bytes.Buffer
	if err := runJobReadCommandWithDeps(t.Context(), []string{"diagnostics", "--json", jobID}, &jsonOut, &errOut, deps); err != nil {
		t.Fatalf("json: %v stderr=%s", err, errOut.String())
	}
	var got operator.JobDiagnosticsResult
	if err := json.Unmarshal(jsonOut.Bytes(), &got); err != nil || got.JobID != jobID || !got.Received ||
		got.Bundle == nil || len(got.Bundle.RecentLog.Lines) != 2 {
		t.Fatalf("json=%+v err=%v body=%s", got, err, jsonOut.String())
	}

	other := f.newJob(t, "sha256:"+strings.Repeat("c", 64))
	var refusedOut bytes.Buffer
	if err := runJobReadCommandWithDeps(t.Context(), []string{"diagnostics", other}, &refusedOut, &errOut, deps); err == nil ||
		!strings.Contains(err.Error(), "collect diagnostics job not found") || refusedOut.Len() != 0 {
		t.Fatalf("another kind of job: err=%v stdout=%q", err, refusedOut.String())
	}
	for _, args := range [][]string{
		{"diagnostics", "--limit", "1", jobID},
		{"diagnostics", "--machine", f.machine.id, jobID},
		{"diagnostics"},
	} {
		var out bytes.Buffer
		if err := runJobReadCommandWithDeps(t.Context(), args, &out, &errOut, deps); err == nil || out.Len() != 0 {
			t.Fatalf("%v: err=%v stdout=%q", args, err, out.String())
		}
	}
}

// An explicit --db read goes through the fenced direct service, which refuses
// while the Hub unit is running.
func TestJobDiagnosticsCLIDirectDBIsFenced(t *testing.T) {
	dbPath, _ := directDBFixture(t)
	deps := productionMachineCommandDeps()
	deps.discoverHubURL = func() (string, error) {
		t.Fatal("explicit diagnostics --db invoked discovery")
		return "", nil
	}
	deps.newOperatorClient = func(string) (*operatorclient.Client, error) {
		t.Fatal("explicit diagnostics --db constructed an HTTP client")
		return nil, nil
	}
	deps.verifyHubStopped = func(context.Context, string) error {
		return errors.New("clawctl-hub.service is active")
	}
	var out, errOut bytes.Buffer
	err := runJobReadCommandWithDeps(t.Context(), []string{"diagnostics", "--db", dbPath, "job-1"}, &out, &errOut, deps)
	if err == nil || !strings.Contains(err.Error(), "clawctl-hub.service is active") || out.Len() != 0 {
		t.Fatalf("live-Hub diagnostics fence error=%v stdout=%q", err, out.String())
	}
}
