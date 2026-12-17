package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// updateCLIFixture has the report fixture's device, which is in no ring, and
// one Canary device whose ring asks for 2026.9.8 while it still runs 2026.9.5.
func updateCLIFixture(t *testing.T) (string, machineCommandDeps) {
	t.Helper()
	f, now := reportFixture(t)
	canary, _, err := f.store.CreateEnrollTokenFor("canary-box", 0)
	if err != nil {
		t.Fatal(err)
	}
	matched := true
	if err := f.store.RecordObservation(canary, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		OpenClaw: model.OpenClaw{Present: true, Install: &model.OpenClawInstall{
			UnitFound: true, MainPID: 42, ProcessMatchesUnit: &matched, RunningDirVersion: "2026.9.5",
		}},
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetMachineChannel(canary, "canary"); err != nil {
		t.Fatal(err)
	}
	// The Store keeps managed OpenClaw writes for deployments; the install CLI
	// fixture writes the ring's intent the same way, through a spec kind the
	// direct write accepts. The report reads only its version.
	if _, _, err := f.store.CreateDesiredState("channel", "canary", "openclaw", "openclaw",
		`{"kind":"claude-cli","version":"2026.9.8"}`, "operator@test"); err != nil {
		t.Fatal(err)
	}
	return reportCLIServer(t, f)
}

func runUpdateCLI(t *testing.T, argv ...string) string {
	t.Helper()
	base, deps := updateCLIFixture(t)
	var out, errOut bytes.Buffer
	if err := runUpdateReportCommandWithDeps(t.Context(),
		append([]string{"--hub-url", base}, argv...), &out, &errOut, deps); err != nil {
		t.Fatalf("err=%v errOut=%s", err, errOut.String())
	}
	return out.String()
}

func TestUpdateCLIPrintsEachDeviceAndWhatHoldsIt(t *testing.T) {
	text := runUpdateCLI(t)
	for _, want := range []string{
		"1 of 2 devices held back from the next OpenClaw update.",
		operator.UpdateReportCaveat,
		"DEVICE", "RING", "ASKED FOR", "RUNNING", "LAST DEPLOYMENT", "HELD BY",
		"canary-box", "Canary", "2026.9.8", "2026.9.5", "no_ring",
		"What holds each device:", "In no ring, so no deployment reaches this device.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("output lacks %q:\n%s", want, text)
		}
	}
	// Held devices come first: the device in no ring is listed before canary-box.
	lines := strings.Split(text, "\n")
	held, canary := -1, -1
	for index, line := range lines {
		if strings.Contains(line, "no_ring") && held < 0 {
			held = index
		}
		if strings.HasPrefix(line, "canary-box") {
			canary = index
		}
	}
	if held < 0 || canary < 0 || held > canary {
		t.Fatalf("held device is not listed first:\n%s", text)
	}
}

func TestUpdateCLIFiltersAndExportsWhatItPrints(t *testing.T) {
	text := runUpdateCLI(t, "--held")
	if !strings.Contains(text, "Showing 1 held devices.") || strings.Contains(text, "canary-box") {
		t.Fatalf("--held output:\n%s", text)
	}
	text = runUpdateCLI(t, "--ring", "canary")
	if !strings.Contains(text, "Showing 1 devices in the Canary ring.") || !strings.Contains(text, "canary-box") ||
		strings.Contains(text, "no_ring") {
		t.Fatalf("--ring canary output:\n%s", text)
	}

	var report operator.UpdateReport
	if err := json.Unmarshal([]byte(runUpdateCLI(t, "--json")), &report); err != nil {
		t.Fatal(err)
	}
	if report.SchemaVersion != operator.UpdateReportSchemaVersion || report.Machines != 2 || report.Held != 1 ||
		len(report.Rows) != 2 || report.Caveat != operator.UpdateReportCaveat {
		t.Fatalf("report = %+v", report)
	}
	rows := reportCLIExportRows(t, runUpdateCLI(t, "--csv", "--ring", "canary"))
	if len(rows) != 2 || rows[1][0] != "canary-box" {
		t.Fatalf("csv rows = %q", rows)
	}
}

func TestUpdateCLIRefusesWhatItCannotAsk(t *testing.T) {
	base, deps := updateCLIFixture(t)
	for _, argv := range [][]string{
		{"--ring", "beta"}, {"--ring", ""}, {"--json", "--csv"}, {"extra"},
	} {
		var out, errOut bytes.Buffer
		err := runUpdateReportCommandWithDeps(t.Context(), append([]string{"--hub-url", base}, argv...), &out, &errOut, deps)
		if err == nil || !strings.Contains(err.Error(), "report updates") {
			t.Fatalf("%q: err = %v", argv, err)
		}
	}
}

// A Stable deployment that skipped the wait says so in the table, as the
// console's badge does.
func TestUpdateReportDeploymentCellMarksAnExpeditedDeployment(t *testing.T) {
	job := "running"
	plain := &operator.UpdateReportDeployment{DeploymentID: "dep-1", State: "running", JobState: &job}
	if got := updateReportDeploymentCell(plain); got != "dep-1 running, job running" {
		t.Fatalf("plain cell = %q", got)
	}
	plain.Expedited = true
	if got := updateReportDeploymentCell(plain); got != "dep-1 running (expedited), job running" {
		t.Fatalf("expedited cell = %q", got)
	}
	if got := updateReportDeploymentCell(nil); got != "none" {
		t.Fatalf("no deployment cell = %q", got)
	}
}

func TestUpdateReportTextQuotesOnlyWhatATerminalWouldAct(t *testing.T) {
	for in, want := range map[string]string{
		"canary-box":      "canary-box",
		"Studio Mac":      "Studio Mac",
		"evil\x1b[2Jname": `"evil\x1b[2Jname"`,
		"tab\there":       `"tab\there"`,
		`quote"inside`:    `"quote\"inside"`,
	} {
		if got := updateReportText(in); got != want {
			t.Fatalf("updateReportText(%q) = %s, want %s", in, got, want)
		}
	}
}
