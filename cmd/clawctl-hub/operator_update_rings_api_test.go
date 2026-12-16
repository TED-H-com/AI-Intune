package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func TestOperatorUpdateRingsListsBothRingsAndTheMachinesInNoRing(t *testing.T) {
	f := observedOperatorFixture(t)
	rec := operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/update-rings", "", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
	var got operator.UpdateRingsResult
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.SchemaVersion != operator.UpdateRingsSchemaVersion || len(got.Rings) != 2 ||
		got.Rings[0].Ring != "canary" || got.Rings[1].Ring != "stable" ||
		got.Rings[0].SoakBusinessDays != nil || got.Rings[1].SoakBusinessDays == nil || *got.Rings[1].SoakBusinessDays != 1 ||
		len(got.NoRing) != 1 || got.NoRing[0].MachineID != f.machine.id {
		t.Fatalf("got=%+v", got)
	}

	if err := f.store.SetMachineChannel(f.machine.id, "stable"); err != nil {
		t.Fatal(err)
	}
	rec = operatorRequest(t, f.mux, http.MethodGet, "/v1/operator/update-rings/stable", "", "")
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
	var ring operator.UpdateRingResult
	if err := json.Unmarshal(rec.Body.Bytes(), &ring); err != nil {
		t.Fatal(err)
	}
	if ring.Ring.Ring != "stable" || ring.Ring.MemberCount != 1 || len(ring.Members) != 1 ||
		ring.Members[0].MachineID != f.machine.id || ring.NoRingCount != 0 || ring.RecentDeployments == nil {
		t.Fatalf("stable=%+v", ring)
	}
}

func TestOperatorUpdateRingsRefusesUnknownRingsAndQueries(t *testing.T) {
	f := observedOperatorFixture(t)
	for _, path := range []string{"/v1/operator/update-rings/beta", "/v1/operator/update-rings/Stable"} {
		rec := operatorRequest(t, f.mux, http.MethodGet, path, "", "")
		assertAPIError(t, rec, http.StatusNotFound, "UPDATE_RING_NOT_FOUND")
	}
	for _, path := range []string{"/v1/operator/update-rings?", "/v1/operator/update-rings?ring=canary", "/v1/operator/update-rings/canary?limit=5"} {
		rec := operatorRequest(t, f.mux, http.MethodGet, path, "", "")
		assertAPIError(t, rec, http.StatusBadRequest, "BAD_REQUEST")
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: refusal can be cached: %v", path, rec.Header())
		}
	}
}

func TestOperatorUpdateRingsAnswers500WhenTheStoreCannotBeRead(t *testing.T) {
	f := observedOperatorFixture(t)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/operator/update-rings", "/v1/operator/update-rings/canary"} {
		rec := operatorRequest(t, f.mux, http.MethodGet, path, "", "")
		assertAPIError(t, rec, http.StatusInternalServerError, "INTERNAL")
	}
}

func TestRingsCLIReadsTheSameRingsAsTheConsole(t *testing.T) {
	f := observedOperatorFixture(t)
	base, deps := fleetHealthCLIServer(t, f)
	var out, errOut bytes.Buffer
	if err := runRingsCommandWithDeps(t.Context(), []string{"list", "--hub-url", base}, &out, &errOut, deps); err != nil {
		t.Fatalf("rings list: %v; stderr=%s", err, errOut.String())
	}
	for _, want := range []string{
		"HTTP operator API; Hub evaluation time ", "ORDER", "WAITS_AFTER_CANARY",
		"canary", "stable", "1 business day",
		"1 active machine in no ring; no deployment reaches it until it joins Canary or Stable:", f.machine.id,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("rings list output missing %q:\n%s", want, out.String())
		}
	}

	if err := f.store.SetMachineChannel(f.machine.id, "canary"); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runRingsCommandWithDeps(t.Context(), []string{"show", "canary", "--hub-url", base}, &out, &errOut, deps); err != nil {
		t.Fatalf("rings show canary: %v; stderr=%s", err, errOut.String())
	}
	for _, want := range []string{"Ring canary (step 1 of 2): 1 active machine, 0 reporting; goes first; paused: no.", f.machine.id, "Nothing is rolling out to this ring.", "This ring has no deployments yet."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("rings show output missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := runRingsCommandWithDeps(t.Context(), []string{"show", "--json", "--hub-url", base, "stable"}, &out, &errOut, deps); err != nil {
		t.Fatalf("rings show --json stable: %v; stderr=%s", err, errOut.String())
	}
	var result operator.UpdateRingResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("JSON output %q: %v", out.String(), err)
	}
	if result.Ring.Ring != "stable" || result.Ring.MemberCount != 0 || result.NoRingCount != 0 {
		t.Fatalf("result=%+v", result)
	}

	for _, argv := range [][]string{{}, {"remove"}, {"show"}, {"show", "beta"}, {"list", "extra"}} {
		if err := runRingsCommandWithDeps(t.Context(), append(argv, "--hub-url", base), &out, &errOut, deps); err == nil {
			t.Errorf("rings %q succeeded", argv)
		}
	}
}
