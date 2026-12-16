package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func fleetHealthCLIServer(t *testing.T, f jobsFixture) (string, machineCommandDeps) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mux.ServeHTTP(w, grantedOperatorRequest(r, true, true))
	}))
	t.Cleanup(server.Close)
	return machineHTTPTestDeps(t, server)
}

func TestFleetHealthCLIReadsTheSameChecksAsTheDashboard(t *testing.T) {
	f := newJobsFixture(t, "fleet-health-cli")
	(&hub{store: f.store, artifactsDir: f.artifactsDir}).operatorRoutes(f.mux)
	if err := f.store.RecordHubEvent(store.HubStarted, "previous run was alive 3m ago", time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	base, deps := fleetHealthCLIServer(t, f)

	var out, errOut bytes.Buffer
	if err := runFleetHealthCommandWithDeps(t.Context(), []string{"--hub-url", base}, &out, &errOut, deps); err != nil {
		t.Fatalf("fleet-health: %v; stderr=%s", err, errOut.String())
	}
	for _, want := range []string{
		"HTTP operator API; Hub evaluation time ",
		"Evidence that stopped arriving (last 6 hours, machines with at least 10 records): none found. This check lists problems only, so this does not mean the evidence is healthy.",
		"More than one Agent on a machine (last 24 hours, overlapping at least 5 minutes): none found.",
		": 1 events.", "AT", "KIND", "DETAIL", `"previous run was alive 3m ago"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := runFleetHealthCommandWithDeps(t.Context(), []string{"--hub-url", base, "--json"}, &out, &errOut, deps); err != nil {
		t.Fatalf("fleet-health --json: %v; stderr=%s", err, errOut.String())
	}
	var result operator.FleetHealthResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("JSON output %q: %v", out.String(), err)
	}
	if result.SchemaVersion != operator.FleetHealthSchemaVersion || result.HubEvents.Total != 1 || !result.DeadSignals.Available {
		t.Fatalf("result=%+v", result)
	}
}

// A check the Hub could not read is printed as unknown, and the command still
// fails, so a script never takes it for a clean fleet.
func TestFleetHealthCLIFailsAfterPrintingWhenACheckCouldNotBeRead(t *testing.T) {
	f := newJobsFixture(t, "fleet-health-cli-closed")
	(&hub{store: f.store, artifactsDir: f.artifactsDir}).operatorRoutes(f.mux)
	base, deps := fleetHealthCLIServer(t, f)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{{"--hub-url", base}, {"--hub-url", base, "--json"}} {
		var out, errOut bytes.Buffer
		err := runFleetHealthCommandWithDeps(t.Context(), argv, &out, &errOut, deps)
		if !errors.Is(err, errFleetHealthIncomplete) {
			t.Fatalf("argv=%v err=%v", argv, err)
		}
		if out.Len() == 0 {
			t.Fatalf("argv=%v printed nothing before failing", argv)
		}
		if len(argv) == 2 && strings.Count(out.String(), "could not be read, so it is unknown whether anything is wrong") != 3 {
			t.Fatalf("text output does not mark all three checks unknown:\n%s", out.String())
		}
	}
}

func TestFleetHealthCLIWritesFindingsAndACutHubLog(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	result := operator.FleetHealthResult{
		SchemaVersion: operator.FleetHealthSchemaVersion, EvaluatedAt: now,
		DeadSignals: operator.FleetDeadSignalSection{Available: true, WindowSeconds: 21600, MinRows: 10,
			Items: []operator.FleetDeadSignal{{MachineID: "m-1", DisplayName: "Studio\x1b[31m Mac", Table: "observations",
				Column: "observation_age_seconds", Rows: 24, Reason: "empty"}}},
		DoubleAgents: operator.FleetDoubleAgentSection{Available: true, WindowSeconds: 86400, MinOverlapSeconds: 300,
			Items: []operator.FleetDoubleAgent{{MachineID: "m-2", DisplayName: "Lab PC", Peak: 2,
				From: now.Add(-2 * time.Hour), Until: now.Add(-time.Hour), OverlapSeconds: 3600, Ongoing: true,
				Runs: make([]operator.FleetAgentRun, 3)}}},
		HubEvents: operator.FleetHubEventSection{Available: true, From: now.Add(-24 * time.Hour), To: now,
			Total: 205, Truncated: true, Items: make([]operator.FleetHubEvent, 200)},
	}
	var out bytes.Buffer
	if err := writeFleetHealth(&out, result); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"machines with at least 10 records): 1 found.", "observations.observation_age_seconds", "24",
		"overlapping at least 5 minutes): 1 found.", "AT_ONCE", "STILL_HAPPENING", "1 hours", "true",
		"205 events, showing the newest 200.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text output missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Fatalf("text output passed a terminal escape through:\n%q", out.String())
	}
}

func TestFleetHealthCLIRefusesArgumentsBeforeAnyRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("refused input still sent %s %s", r.Method, r.URL)
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	var out, errOut bytes.Buffer
	err := runFleetHealthCommandWithDeps(t.Context(), []string{"--hub-url", base, "extra"}, &out, &errOut, deps)
	if err == nil || !strings.Contains(err.Error(), "positional arguments are not accepted") {
		t.Fatalf("error=%v", err)
	}
}
