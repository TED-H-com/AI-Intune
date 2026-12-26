package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func machineActionsCLIServer(t *testing.T, f jobsFixture, operate, admin bool) (string, machineCommandDeps) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mux.ServeHTTP(w, grantedOperatorRequest(r, operate, admin))
	}))
	t.Cleanup(server.Close)
	return machineHTTPTestDeps(t, server)
}

func TestMachineActionsCLIPrintsWhatIsAvailableAndWhatIsBlocked(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDiagnosticCheckin(t, f)
	base, deps := machineActionsCLIServer(t, f, true, true)
	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"actions", "--hub-url", base, "--machine", f.machine.id,
	}, &out, &errOut, deps); err != nil {
		t.Fatalf("err=%v errOut=%s", err, errOut.String())
	}
	text := out.String()
	for _, want := range []string{
		"cnode-operator (" + f.machine.id + ") active",
		"ACTION", "STATE", "EFFECT",
		operator.MachineActionLabel(operator.MachineActionDiagnosticNoop),
		operator.MachineActionLabel(operator.MachineActionNotes),
		operator.MachineActionLabel(operator.MachineActionRetire),
		"Revoke enrollment ticket: This device has no unused enrollment ticket.",
		"Sync device data: This device's agent has not said it can sync on request.  Next step: " +
			operator.MachineActionBlockerNextStep(operator.MachineActionBlockerDeviceSyncUnsupported),
		"Collect diagnostics: This device's agent has not said it can collect diagnostics.  Next step: " +
			operator.MachineActionBlockerNextStep(operator.MachineActionBlockerDiagnosticsUnsupported),
		"7 available, 4 blocked.",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("輸出少了 %q：\n%s", want, text)
		}
	}
	if strings.Contains(text, operator.MachineActionLabel(operator.MachineActionRestore)) {
		t.Fatalf("服役中的機器不該印出恢復管理：\n%s", text)
	}
	// 表格那一欄要逐列講對，不能靠底下那句總計裡剛好也有「被擋」兩個字。
	for label, want := range map[string]string{
		operator.MachineActionLabel(operator.MachineActionDiagnosticNoop):    "available",
		operator.MachineActionLabel(operator.MachineActionRevokeEnrollToken): "blocked",
		operator.MachineActionLabel(operator.MachineActionConnect):           "blocked",
	} {
		row := machineActionsTableRow(t, text, label)
		if !strings.Contains(row, want) {
			t.Fatalf("%s 那一列應該是 %s：%q", label, want, row)
		}
	}
}

// machineActionsTableRow 取出表格裡以這個動作名稱開頭的那一列。
func machineActionsTableRow(t *testing.T, text, label string) string {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, label+" ") {
			return line
		}
	}
	t.Fatalf("表格裡沒有 %q 那一列：\n%s", label, text)
	return ""
}

func TestMachineActionsCLIBlockedLinesCarryTheirNextStep(t *testing.T) {
	f := observedOperatorFixture(t)
	base, deps := machineActionsCLIServer(t, f, true, true)
	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"actions", "--hub-url", base, "--machine", f.machine.id,
	}, &out, &errOut, deps); err != nil {
		t.Fatalf("err=%v errOut=%s", err, errOut.String())
	}
	want := operator.MachineActionLabel(operator.MachineActionDiagnosticNoop) + ": This device has never checked in.  Next step: " +
		operator.MachineActionBlockerNextStep(operator.MachineActionBlockerNeverReported)
	if !strings.Contains(out.String(), want) {
		t.Fatalf("輸出少了 %q：\n%s", want, out.String())
	}
}

func TestMachineActionsCLIGivesAViewOnlyOperatorNoList(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDiagnosticCheckin(t, f)
	base, deps := machineActionsCLIServer(t, f, false, false)
	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"actions", "--hub-url", base, "--machine", f.machine.id,
	}, &out, &errOut, deps); err != nil {
		t.Fatalf("err=%v errOut=%s", err, errOut.String())
	}
	if !strings.Contains(out.String(), "This credential does not cover any device actions.") ||
		strings.Contains(out.String(), "ACTION") {
		t.Fatalf("view-only 輸出=%s", out.String())
	}
}

func TestMachineActionsCLIJSONIsTheOperatorCatalogue(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDiagnosticCheckin(t, f)
	base, deps := machineActionsCLIServer(t, f, true, true)
	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"actions", "--hub-url", base, "--machine", f.machine.id, "--json",
	}, &out, &errOut, deps); err != nil {
		t.Fatalf("err=%v errOut=%s", err, errOut.String())
	}
	var catalogue operator.MachineActionCatalogue
	if err := json.Unmarshal(out.Bytes(), &catalogue); err != nil {
		t.Fatalf("decode: %v body=%s", err, out.String())
	}
	if catalogue.MachineID != f.machine.id || len(catalogue.Actions) != 11 ||
		catalogue.SchemaVersion != operator.MachineActionsSchemaVersion {
		t.Fatalf("catalogue=%+v", catalogue)
	}
}

func TestMachineActionsCLIShowsOpenTerminalBlockedUntilTheLinkIsUp(t *testing.T) {
	f := observedOperatorFixture(t)
	if _, err := f.store.DB().Exec(`UPDATE machine_registry SET assigned_user_id=? WHERE machine_id=?`,
		"42", f.machine.id); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecordObservation(f.machine.id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: jobsTestNow.Add(time.Minute),
		Identity: model.Identity{Hostname: "cnode-operator", OS: "linux", Arch: "amd64", UnixUser: "example-user"},
	}, jobsTestNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	base, deps := machineActionsCLIServer(t, f, true, true)
	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"actions", "--hub-url", base, "--machine", f.machine.id,
	}, &out, &errOut, deps); err != nil {
		t.Fatalf("err=%v errOut=%s", err, errOut.String())
	}
	text := out.String()
	row := machineActionsTableRow(t, text, "Open terminal")
	if !strings.Contains(row, "blocked") {
		t.Fatalf("開啟終端那一列應該被擋：%q", row)
	}
	want := "Open terminal: This device's terminal connection is not linked to the Hub.  Next step: Check that the agent and bat-server are running on this device."
	if !strings.Contains(text, want) {
		t.Fatalf("輸出少了 %q：\n%s", want, text)
	}
}

// A monitor-only device blocks credential rotation with its own reason. The
// CLI lists the catalogue with that reason and its next step.
func TestMachineActionsCLIReadsAMonitorOnlyDevice(t *testing.T) {
	f := observedOperatorFixture(t)
	recordDiagnosticCheckin(t, f)
	if _, err := f.store.DB().Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?`,
		f.machine.id); err != nil {
		t.Fatal(err)
	}
	base, deps := machineActionsCLIServer(t, f, true, true)
	for _, format := range [][]string{nil, {"--json"}} {
		var out, errOut bytes.Buffer
		args := append([]string{"actions", "--hub-url", base, "--machine", f.machine.id}, format...)
		if err := runMachineCommandWithDeps(t.Context(), args, &out, &errOut, deps); err != nil {
			t.Fatalf("%v: err=%v errOut=%s", format, err, errOut.String())
		}
		if format != nil {
			if !strings.Contains(out.String(), `"blocker":"machine_monitor_only"`) {
				t.Fatalf("JSON lacks the monitor-only reason:\n%s", out.String())
			}
			continue
		}
		want := operator.MachineActionLabel(operator.MachineActionRotateCredential) + ": This device is monitor only.  Next step: " +
			operator.MachineActionBlockerNextStep(operator.MachineActionBlockerMonitorOnly)
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestMachineActionsCLINeedsAMachine(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{"actions"},
		&out, &errOut, productionMachineCommandDeps())
	if err == nil || !strings.Contains(err.Error(), "--machine is required") {
		t.Fatalf("err=%v", err)
	}
}
