package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func TestOperatorOpenClawInstallsListsEveryActiveMachine(t *testing.T) {
	f := observedOperatorFixture(t)
	rec := operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/openclaw-installs", "", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
	var got operator.OpenClawInstallsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != operator.OpenClawInstallsSchemaVersion || got.ActiveMachines != 1 || len(got.Items) != 1 ||
		got.Items[0].MachineID != f.machine.id || got.Items[0].State != operator.OpenClawInstallNotMeasured ||
		got.Versions == nil || got.VersionKnown != 0 {
		t.Fatalf("got=%+v", got)
	}
}

func TestOperatorOpenClawInstallsRefusesAQuery(t *testing.T) {
	f := observedOperatorFixture(t)
	for _, query := range []string{"?", "?machine=m-1", "?limit=5"} {
		rec := operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/openclaw-installs"+query, "", "")
		assertAPIError(t, rec, http.StatusBadRequest, "BAD_REQUEST")
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: refusal can be cached: %v", query, rec.Header())
		}
	}
}

func TestOperatorOpenClawInstallsAnswers500WhenTheStoreCannotBeRead(t *testing.T) {
	f := observedOperatorFixture(t)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	rec := operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/openclaw-installs", "", "")
	assertAPIError(t, rec, http.StatusInternalServerError, "INTERNAL")
}

func TestOpenClawInstallsCLIReadsTheSameMachinesAsTheConsole(t *testing.T) {
	f := observedOperatorFixture(t)
	base, deps := fleetHealthCLIServer(t, f)
	var out, errOut bytes.Buffer
	if err := runOpenClawInstallsCommandWithDeps(t.Context(), []string{"--hub-url", base}, &out, &errOut, deps); err != nil {
		t.Fatalf("openclaw-installs: %v; stderr=%s", err, errOut.String())
	}
	for _, want := range []string{
		"HTTP operator API; Hub evaluation time ",
		"1 active machine; the OpenClaw version is known on 0, and 0 run a release AI-Intune installed.",
		"MACHINE", "AI_INTUNE_RELEASE", f.machine.id, "Agent does not measure OpenClaw",
		"No machine reported an OpenClaw version.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text output missing %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := runOpenClawInstallsCommandWithDeps(t.Context(), []string{"--hub-url", base, "--json"}, &out, &errOut, deps); err != nil {
		t.Fatalf("openclaw-installs --json: %v; stderr=%s", err, errOut.String())
	}
	var result operator.OpenClawInstallsResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("JSON output %q: %v", out.String(), err)
	}
	if result.ActiveMachines != 1 || result.Items[0].State != operator.OpenClawInstallNotMeasured {
		t.Fatalf("result=%+v", result)
	}
}

func TestOpenClawInstallsCLIWritesVersionsAndHidesTerminalEscapes(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	version, node, channel, found, notFound := "2026.9.8", "24.15.0", "canary", true, false
	received, finished := now.Add(-time.Minute), now.Add(-time.Hour)
	result := operator.OpenClawInstallsResult{
		SchemaVersion: operator.OpenClawInstallsSchemaVersion, EvaluatedAt: now,
		ActiveMachines: 3, VersionKnown: 1, ManagedReleases: 1,
		Versions: []operator.OpenClawVersionCount{{Version: version, Machines: 1}},
		Items: []operator.OpenClawInstallRecord{
			{MachineID: "m-1", DisplayName: "Studio\x1b[31m Mac", Channel: &channel, State: operator.OpenClawInstallReported,
				GatewayUnitFound: &found, Version: &version, Release: operator.OpenClawReleaseAIIntune, NodeVersion: &node, ReceivedAt: &received,
				LastSucceededJob: &operator.OpenClawSucceededJob{JobID: "job-1", FinishedAt: &finished}},
			{MachineID: "m-2", DisplayName: "Lab PC", State: operator.OpenClawInstallNoReport, Release: operator.OpenClawReleaseUnknown},
			{MachineID: "m-3", DisplayName: "Spare", State: operator.OpenClawInstallReported, GatewayUnitFound: &notFound,
				Release: operator.OpenClawReleaseUnknown, ReceivedAt: &received},
		},
	}
	var out bytes.Buffer
	if err := writeOpenClawInstalls(&out, result); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"3 active machines; the OpenClaw version is known on 1, and 1 run a release AI-Intune installed.", "no gateway",
		"2026.9.8", "yes", "24.15.0", "canary", `"job-1" 2026-12-16T11:00:00Z`, "2026-12-16T11:59:00Z",
		"unassigned", "never", "Machines per OpenClaw version:", "VERSION", "MACHINES",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text output missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Fatalf("text output passed a terminal escape through:\n%q", out.String())
	}
	out.Reset()
	if err := writeOpenClawInstalls(&out, operator.OpenClawInstallsResult{EvaluatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "The registry has no active machines.") {
		t.Fatalf("empty fleet output:\n%s", out.String())
	}
}

func TestOpenClawInstallsCLIRefusesArgumentsBeforeAnyRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("refused input still sent %s %s", r.Method, r.URL)
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	var out, errOut bytes.Buffer
	err := runOpenClawInstallsCommandWithDeps(t.Context(), []string{"--hub-url", base, "extra"}, &out, &errOut, deps)
	if err == nil || !strings.Contains(err.Error(), "positional arguments are not accepted") {
		t.Fatalf("error=%v", err)
	}
}
