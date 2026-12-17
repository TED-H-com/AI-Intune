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
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

// readinessCLIServer serves the Hub's whole HTTP handler, operator API and
// console together, so the command reads the Readiness page's own route as a
// View operator.
func readinessCLIServer(t *testing.T, f jobsFixture, paths *[]string) (string, machineCommandDeps) {
	t.Helper()
	ui, err := web.New(f.store, "")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newHubHTTPHandler(&hub{store: f.store, artifactsDir: f.artifactsDir}, ui, &boundaryAuthorizer{allow: true}, testOperatorAuthority)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*paths = append(*paths, r.Method+" "+r.URL.RequestURI())
		r.Host = testOperatorAuthority
		r.RemoteAddr = boundaryPrincipal(operatorauth.View).SourceAddr + ":1234"
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return machineHTTPTestDeps(t, server)
}

func TestMachineReadinessCLIShowsTheConsoleChecklist(t *testing.T) {
	f := observedOperatorFixture(t)
	id := f.machine.id
	if err := f.store.SaveHostReadinessConfig(id, model.ReadinessConfig{Path: "tailscale", SudoersPath: "/etc/sudoers.d/agent-scoped", BackupUnit: "backup.service"}); err != nil {
		t.Fatal(err)
	}
	effective, err := f.store.EffectiveReadinessConfig(id)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	yes, no := true, false
	backup := now.Add(-time.Hour)
	if err := f.store.RecordObservation(id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion,
		MeasuredAt:    now,
		Readiness: &model.ReadinessFacts{
			Config: effective, ServiceUser: "agent", Tailscale: &yes, Sudoers: &no,
			BackupPresent: &yes, BackupLastSuccess: &backup,
		},
	}, now); err != nil {
		t.Fatal(err)
	}
	var paths []string
	base, deps := readinessCLIServer(t, f, &paths)

	var out, errOut bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{"readiness", "--machine", id, "--hub-url", base}, &out, &errOut, deps); err != nil {
		t.Fatalf("machine readiness: %v; stderr=%s", err, errOut.String())
	}
	text := out.String()
	for _, want := range []string{
		"HTTP operator API. Host readiness of \"cnode-operator\" (machine \"" + id + "\").",
		`Agent service user: "agent". Last report: ` + now.Format(time.RFC3339) + ".",
		"Disks ready to set up: 0",
		"Needs you (",
		"  - Scoped sudoers: Fail. Configure the expected drop-in below; install the reviewed scoped policy on the host.",
		"    Instructions: https://github.com/TED-H-com/AI-Intune/blob/main/docs/runbooks/NEW-HOST.md",
		"Done (",
		"  - Reachability (tailscale): Pass",
		"  - Backup job: Pass",
		"  - Backup last completed OK: Pass",
		"Backup last completed OK: " + backup.Format(time.RFC3339),
		"on the console's Readiness page",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text output missing %q:\n%s", want, text)
		}
	}
	// What needs a person comes before what is done, as on the page.
	if strings.Index(text, "Needs you (") > strings.Index(text, "Fixing itself (") || strings.Index(text, "Fixing itself (") > strings.Index(text, "Done (") {
		t.Errorf("sections are out of the page's order:\n%s", text)
	}
	if want := "GET /v1/operator/machines/" + id + "/readiness"; len(paths) != 1 || paths[0] != want {
		t.Fatalf("requests=%v, want one %s", paths, want)
	}

	out.Reset()
	if err := runMachineCommandWithDeps(t.Context(), []string{"readiness", "--machine", id, "--hub-url", base, "--json"}, &out, &errOut, deps); err != nil {
		t.Fatalf("machine readiness --json: %v; stderr=%s", err, errOut.String())
	}
	var doc store.HostChecklist
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("JSON output %q: %v", out.String(), err)
	}
	if doc.MachineID != id || len(doc.Items) < 7 || doc.Facts == nil || doc.Facts.ServiceUser != "agent" || doc.NeedsYou == 0 {
		t.Fatalf("JSON checklist=%+v", doc)
	}

	out.Reset()
	err = runMachineCommandWithDeps(t.Context(), []string{"readiness", "--machine", "no-such-machine", "--hub-url", base}, &out, &errOut, deps)
	if err == nil || !strings.Contains(err.Error(), "failed to read host readiness") || out.Len() != 0 {
		t.Fatalf("unknown machine: err=%v out=%q", err, out.String())
	}
}

func TestMachineReadinessCLIWithoutReportsAndUnsafeNames(t *testing.T) {
	c := store.HostChecklist{
		MachineID:   "m-1",
		DisplayName: "Box\x1b[31m",
		Auto:        1,
		Done:        1,
		Items: []store.ReadinessItem{
			{Key: "checkin", Name: "Agent check-in", Bucket: "done", Status: "pass", Doc: "https://example.invalid/doc"},
			{Key: "unit:evil\u202e.timer", Name: "evil\u202e.timer on", Bucket: "auto", Status: "fail", NextAction: "Could not turn on the unit: bad\x07thing"},
			{Key: "signin:grok", Name: "grok signed in", Bucket: "other", Status: "not_assigned", NextAction: "No profile assigned to this machine installs this CLI."},
			{Key: "sudoers", Name: "Scoped sudoers", Bucket: "other", Status: "unknown"},
		},
	}
	var out bytes.Buffer
	if err := writeMachineReadiness(&out, c); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if strings.ContainsAny(text, "\x1b\x07\u202e") {
		t.Fatalf("a control or direction character reached the output: %q", text)
	}
	for _, want := range []string{
		`Host readiness of "Box\x1b[31m" (machine "m-1").`,
		"Agent service user: unknown. Waiting for the first report.",
		"Needs you (0):\n  (none)\n",
		`  - "evil\u202e.timer" on: Fail. "Could not turn on the unit: bad\athing"`,
		"  - Agent check-in: Pass\n",
		"Nothing needs you right now.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("output missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Instructions: https://example.invalid/doc") {
		t.Errorf("a done item should not repeat its instructions:\n%s", text)
	}
	if strings.Contains(text, "readiness targets") {
		t.Errorf("nothing needs a person, so the targets note is out of place:\n%s", text)
	}
	if got := readinessItemStatus(c.Items[2]); got != "Not assigned. No profile assigned to this machine installs this CLI." {
		t.Errorf("not assigned reads %q", got)
	}
	if got := readinessItemStatus(c.Items[3]); got != "Unknown" {
		t.Errorf("unknown reads %q", got)
	}
	if got := readinessItemLabel(store.ReadinessItem{Key: "reachability", Name: "Reachability"}); got != "Reachability" {
		t.Errorf("reachability without a path reads %q", got)
	}
}

func TestMachineReadinessCLINeedsAMachine(t *testing.T) {
	var out, errOut bytes.Buffer
	for _, argv := range [][]string{{"readiness"}, {"readiness", "--machine", "m", "extra"}} {
		err := runMachineCommandWithDeps(t.Context(), argv, &out, &errOut, machineCommandDeps{})
		if err == nil || !strings.Contains(err.Error(), "machine readiness:") {
			t.Fatalf("%v: err=%v", argv, err)
		}
	}
}
