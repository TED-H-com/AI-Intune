package main

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A retired device the Hub received an observation from keeps that time in the
// operator API. The CLI lists the fleet, shows the device and previews its
// restore by name over the API, as for a retired device that never reported.
func TestCLIReadsARetiredDeviceThatReported(t *testing.T) {
	f := observedOperatorFixture(t)
	if err := f.store.RetireMachine(f.machine.id, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(f.mux)
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)

	var list, listErr bytes.Buffer
	if err := runMachinesCommandWithDeps(t.Context(), []string{"--hub-url", base}, &list, &listErr, deps); err != nil {
		t.Fatalf("machines: %v; stderr=%s", err, listErr.String())
	}
	if !strings.Contains(list.String(), "cnode-operator") ||
		!strings.Contains(list.String(), "Retired (health status not evaluated)") {
		t.Fatalf("machines list does not show the retired device:\n%s", list.String())
	}

	var show, showErr bytes.Buffer
	if err := runMachinesCommandWithDeps(t.Context(), []string{"show", "--hub-url", base, f.machine.id},
		&show, &showErr, deps); err != nil {
		t.Fatalf("machines show: %v; stderr=%s", err, showErr.String())
	}
	if want := "last observation: " + jobsTestNow.Format(time.RFC3339Nano) + "\n"; !strings.Contains(show.String(), want) {
		t.Fatalf("machines show does not give the last observation %q:\n%s", want, show.String())
	}

	var restore, restoreErr bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{
		"lifecycle", "--hub-url", base, "--machine", "cnode-operator", "--set", "active", "--preview",
	}, &restore, &restoreErr, deps); err != nil {
		t.Fatalf("restore preview by name: %v; stderr=%s", err, restoreErr.String())
	}
	if !strings.HasPrefix(restore.String(), "Device cnode-operator ("+f.machine.id+")\nIt returns to the device total.\n") {
		t.Fatalf("restore preview:\n%s", restore.String())
	}
}
