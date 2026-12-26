package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFindingsCLI(t *testing.T) {
	base, deps := reportCLIServer(t, findingsHub(t))
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := runFindingsCommandWithDeps(t.Context(), append(args, "--hub-url", base), &out, &out, deps); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if out := run("list", "--machine", "sample-host-1"); !strings.Contains(out, "sample-host-1") || strings.Contains(out, "sample-host-2") {
		t.Fatalf("list %q", out)
	}
	ack := []string{"acknowledge", "--item", "1,2", "--until", "24h", "--reason", "review"}
	if out := run(append(ack, "--preview")...); !strings.Contains(out, "Preview") || !strings.Contains(out, "review") {
		t.Fatalf("preview %q", out)
	}
	check := func(n int) {
		t.Helper()
		var page struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal([]byte(run("list", "--status", "quiet", "--json")), &page); err != nil || len(page.Items) != n {
			t.Fatalf("quiet count=%d, want %d: %v", len(page.Items), n, err)
		}
	}
	check(0)
	run(append(ack, "--confirm")...)
	check(2)
	run("reopen", "--item", "1,2", "--reason", "verify", "--preview")
	check(2)
	run("reopen", "--item", "1,2", "--reason", "verify", "--confirm")
	check(0)
	run("defer", "--item", "3", "--until", "7d", "--reason", "review", "--confirm")
	check(1)
	run("acknowledge", "--item", "1", "--until", time.Now().Add(24*time.Hour).UTC().Format(time.RFC3339), "--reason", "review", "--preview")
	for _, args := range [][]string{{"list", "--db", "ignored"}, {"reopen", "--item", "1", "--reason", "review"}, {"defer", "--item", "1", "--until", "bad", "--confirm", "--reason", "review"}, {"reopen", "--item", "1", "--reason", "review", "--preview", "--confirm"}} {
		var out bytes.Buffer
		if err := runFindingsCommandWithDeps(t.Context(), append(args, "--hub-url", base), &out, &out, deps); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestFindingsCLIDuration(t *testing.T) {
	f := findingsHub(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(data))
		if strings.HasSuffix(r.URL.Path, "preview") && (!bytes.Contains(data, []byte(`"for_seconds":3600`)) || bytes.Contains(data, []byte(`"until"`))) {
			t.Error("relative deadline sent as absolute")
		}
		f.mux.ServeHTTP(w, grantedOperatorRequest(r, true, true))
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	if err := runFindingsCommandWithDeps(t.Context(), []string{"acknowledge", "--until", "1h", "--reason", "review", "--item", "1", "--confirm", "--hub-url", base}, io.Discard, io.Discard, deps); err != nil {
		t.Fatal(err)
	}
}
