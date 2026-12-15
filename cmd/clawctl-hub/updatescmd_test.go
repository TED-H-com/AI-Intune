package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func TestUpdatesCLIReadsTheSameOverviewAsTheUpdatesPage(t *testing.T) {
	f := newJobsFixture(t, "updates-cli")
	(&hub{store: f.store, artifactsDir: f.artifactsDir}).operatorRoutes(f.mux)
	record := writeJobTestArtifact(t, f.artifactsDir, "2026.9.8", "updates-cli")
	var queries []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		f.mux.ServeHTTP(w, grantedOperatorRequest(r, true, true))
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)

	var out, errOut bytes.Buffer
	if err := runUpdatesCommandWithDeps(t.Context(), []string{"--hub-url", base, "--channel", "canary"}, &out, &errOut, deps); err != nil {
		t.Fatalf("updates: %v; stderr=%s", err, errOut.String())
	}
	for _, want := range []string{
		`HTTP operator API; "live" consistency;`, "1 artifacts matched.",
		`"canary": 0 machines; latest deployment: none`,
		"VERSION", "REACHES", "BLOCKERS", `"2026.9.8"`, `"available_unverified"`, `"no_included_targets"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("text output missing %q:\n%s", want, out.String())
		}
	}
	for _, forbidden := range []string{record.TarballURL, record.FetchedBy, f.artifactsDir} {
		if forbidden != "" && strings.Contains(out.String(), forbidden) {
			t.Errorf("text output disclosed %q:\n%s", forbidden, out.String())
		}
	}
	if len(queries) != 1 || !strings.Contains(queries[0], "channel=canary") {
		t.Fatalf("queries=%v", queries)
	}

	out.Reset()
	if err := runUpdatesCommandWithDeps(t.Context(), []string{"--hub-url", base, "--json"}, &out, &errOut, deps); err != nil {
		t.Fatalf("updates --json: %v; stderr=%s", err, errOut.String())
	}
	var result operator.UpdateReadResult
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("JSON output %q: %v", out.String(), err)
	}
	if result.SchemaVersion != operator.UpdateReadSchemaVersion || result.Artifacts.Total != 1 || len(result.Channels) != 2 {
		t.Fatalf("result=%+v", result)
	}
}

func TestUpdatesCLIRefusesAmbiguousInputBeforeAnyRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("refused input still sent %s %s", r.Method, r.URL)
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	for _, tc := range []struct {
		argv []string
		want string
	}{
		{[]string{"--hub-url", base, "--channel", "beta"}, "--channel must be canary or stable"},
		{[]string{"--hub-url", base, "extra"}, "positional arguments are not accepted"},
	} {
		var out, errOut bytes.Buffer
		err := runUpdatesCommandWithDeps(t.Context(), tc.argv, &out, &errOut, deps)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("argv=%v error=%v, want %q", tc.argv, err, tc.want)
		}
	}
}
