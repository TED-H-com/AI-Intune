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

// The command reads the Sign-ins page's own operator route through the Hub's
// whole HTTP handler, so it sees what the console shows.
func TestSigninsCLIReadsTheSameAccountsAsTheConsole(t *testing.T) {
	f := observedOperatorFixture(t)
	last := time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)
	if err := f.store.RecordSigninHealth(f.machine.id, []model.AuthHealth{
		{CLI: "claude", Slot: 1, Status: "logged_out"},
		{CLI: "codex", Slot: 1, Status: "ok", LastSuccessAt: &last},
		{CLI: "gh", Slot: 1, Status: "unknown", Reason: "GitHub CLI (gh) is not installed", NotInstalled: true},
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	ui, err := web.New(f.store, "")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newHubHTTPHandler(&hub{store: f.store, artifactsDir: f.artifactsDir}, ui, &boundaryAuthorizer{allow: true}, testOperatorAuthority)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		r.Host = testOperatorAuthority
		r.RemoteAddr = boundaryPrincipal(operatorauth.View).SourceAddr + ":1234"
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)

	var out, errOut bytes.Buffer
	if err := runSigninsCommandWithDeps(t.Context(), []string{"--hub-url", base}, &out, &errOut, deps); err != nil {
		t.Fatalf("signins: %v; stderr=%s", err, errOut.String())
	}
	text := out.String()
	for _, want := range []string{
		"HTTP operator API. 1 machine needs a sign-in.",
		"Accounts that need a sign-in or attention:",
		`"claude"  slot 1`, "Signed out", "not yet observed",
		"Not installed (1): the latest check did not find these CLIs",
		`"gh"`,
		"Signed in (1):",
		`"codex"`, "2026-12-16T09:30:00Z",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text output missing %q:\n%s", want, text)
		}
	}
	// Each account is listed once, in its own section.
	attention := text[strings.Index(text, "Accounts that need"):strings.Index(text, "Not installed")]
	if strings.Contains(attention, `"gh"`) || strings.Contains(attention, `"codex"`) {
		t.Errorf("only claude needs attention:\n%s", attention)
	}
	if len(paths) != 1 || paths[0] != "GET /v1/operator/signins" {
		t.Fatalf("requests=%v, want one GET /v1/operator/signins", paths)
	}

	out.Reset()
	if err := runSigninsCommandWithDeps(t.Context(), []string{"--hub-url", base, "--json"}, &out, &errOut, deps); err != nil {
		t.Fatalf("signins --json: %v; stderr=%s", err, errOut.String())
	}
	var groups []store.SigninGroup
	if err := json.Unmarshal(out.Bytes(), &groups); err != nil {
		t.Fatalf("JSON output %q: %v", out.String(), err)
	}
	needs := 0
	for _, g := range groups {
		needs += g.Needs
	}
	if len(groups) != 3 || needs != 1 {
		t.Fatalf("groups=%+v, want claude, codex and gh with one sign-in needed", groups)
	}
}

// The command counts the devices that need a sign-in by the rule the console
// uses: a saved sign-in the agent cannot use and a signed-out CLI both count.
func TestSigninsCLICountsTheDevicesTheConsoleCounts(t *testing.T) {
	f := observedOperatorFixture(t)
	now := time.Now().UTC()
	for _, d := range []struct {
		id, name string
		cred     model.Credential
		health   model.AuthHealth
	}{
		{"example-deb", "Example-deb",
			model.Credential{Provider: "claude", Source: "claude-automation", Status: model.CredFailed, Note: "invalid claude-automation token shape; want a single setup-token line"},
			model.AuthHealth{CLI: "claude", Slot: 1, Status: "unknown", Reason: "Saved sign-in invalid"}},
		{"example-ubu", "Example-ubu",
			model.Credential{Provider: "claude", Status: model.CredAbsent},
			model.AuthHealth{CLI: "claude", Slot: 1, Status: "logged_out", Reason: "Sign-in is missing or expired"}},
	} {
		if err := f.store.UpsertMachine(store.Machine{MachineID: d.id, DisplayName: d.name, OS: "linux", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := f.store.RecordObservation(d.id, model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: now,
			Credentials: []model.Credential{d.cred}, CLITools: []model.CLITool{{Name: "claude", Present: true}},
			AuthHealth: []model.AuthHealth{d.health}}, now); err != nil {
			t.Fatal(err)
		}
	}
	ui, err := web.New(f.store, "")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newHubHTTPHandler(&hub{store: f.store, artifactsDir: f.artifactsDir}, ui, &boundaryAuthorizer{allow: true}, testOperatorAuthority)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = testOperatorAuthority
		r.RemoteAddr = boundaryPrincipal(operatorauth.View).SourceAddr + ":1234"
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	var out, errOut bytes.Buffer
	if err := runSigninsCommandWithDeps(t.Context(), []string{"--hub-url", base}, &out, &errOut, deps); err != nil {
		t.Fatalf("signins: %v; stderr=%s", err, errOut.String())
	}
	text := out.String()
	if !strings.HasPrefix(text, "HTTP operator API. 2 machines need a sign-in.\n") {
		t.Errorf("text output does not count both devices:\n%s", text)
	}
	attention := text[strings.Index(text, "Accounts that need"):strings.Index(text, "Signed in (")]
	for _, want := range []string{`"Example-deb"  Saved sign-in invalid`, `"Example-ubu"  Signed out`} {
		if !strings.Contains(attention, want) {
			t.Errorf("accounts that need a sign-in miss %q:\n%s", want, attention)
		}
	}

	out.Reset()
	if err := runSigninsCommandWithDeps(t.Context(), []string{"--hub-url", base, "--json"}, &out, &errOut, deps); err != nil {
		t.Fatalf("signins --json: %v; stderr=%s", err, errOut.String())
	}
	var groups []store.SigninGroup
	if err := json.Unmarshal(out.Bytes(), &groups); err != nil {
		t.Fatalf("JSON output %q: %v", out.String(), err)
	}
	for _, g := range groups {
		if g.CLI == "claude" && (g.Needs != 2 || len(store.NeedingSignin(g)) != 2) {
			t.Errorf("claude group %+v, want both devices to need a sign-in", g)
		}
	}
}

// Not installed (N) and Signed in (N) count the lines listed under them: one
// per machine of each account.
func TestSigninsCLIHeadingsCountTheRowsListed(t *testing.T) {
	hosts := func(cli, status string, notInstalled bool) []store.SigninHost {
		var out []store.SigninHost
		for _, m := range []string{"example-deb", "example-ubu"} {
			out = append(out, store.SigninHost{MachineID: m, DisplayName: m,
				AuthHealth: model.AuthHealth{CLI: cli, Slot: 1, Status: status, NotInstalled: notInstalled}})
		}
		return out
	}
	var out bytes.Buffer
	if err := writeSignins(&out, []store.SigninGroup{
		{CLI: "codex", Slot: 1, Hosts: hosts("codex", "ok", false)},
		{CLI: "grok", Slot: 1, Hosts: hosts("grok", "logged_out", true)},
	}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"\nNot installed (2): the latest check", "\nSigned in (2):\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("text output missing %q:\n%s", want, text)
		}
	}
}

// A device that needs two sign-ins is one machine that needs a sign-in.
func TestSigninsCLICountsEachMachineOnce(t *testing.T) {
	host := func(cli string) store.SigninHost {
		return store.SigninHost{MachineID: "example-deb", DisplayName: "Example-deb", NeedsSignin: true,
			AuthHealth: model.AuthHealth{CLI: cli, Slot: 1, Status: "logged_out"}}
	}
	var out bytes.Buffer
	if err := writeSignins(&out, []store.SigninGroup{
		{CLI: "claude", Slot: 1, Needs: 1, Hosts: []store.SigninHost{host("claude")}},
		{CLI: "codex", Slot: 1, Needs: 1, Hosts: []store.SigninHost{host("codex")}},
	}); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.HasPrefix(text, "HTTP operator API. 1 machine needs a sign-in.\n") {
		t.Errorf("text output:\n%s", text)
	}
}

func TestSigninsCLISaysWhyAnAccountGetsNoSignInAndHidesTerminalEscapes(t *testing.T) {
	groups := []store.SigninGroup{{
		CLI: "grok", Slot: 1, Needs: 0,
		Hosts: []store.SigninHost{
			{MachineID: "m-1", DisplayName: "lab\x1b[2Jbox", MonitorOnly: true,
				AuthHealth: model.AuthHealth{CLI: "grok", Slot: 1, Status: "expiring", Reason: "token \x1b]8;;evil\x07ends"}},
			{MachineID: "m-2", DisplayName: "desk", VersionUnread: true,
				AuthHealth: model.AuthHealth{CLI: "grok", Slot: 1, Status: "logged_out"}},
		},
	}}
	var out bytes.Buffer
	if err := writeSignins(&out, groups); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{
		"HTTP operator API. 0 machines need a sign-in.",
		"Expires soon", "monitor only, so the Hub starts no sign-in",
		"Signed out", "version not read, so the Hub starts no sign-in",
		`"lab\x1b[2Jbox"`,
		"Signed in (0):", "No signed-in accounts reported.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text output missing %q:\n%s", want, text)
		}
	}
	if strings.ContainsRune(text, '\x1b') || strings.ContainsRune(text, '\x07') {
		t.Fatalf("output carries a raw terminal escape:\n%q", text)
	}

	out.Reset()
	if err := writeSignins(&out, nil); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "HTTP operator API. 0 machines need a sign-in.\nNo machine has reported an AI CLI account yet.\n" {
		t.Fatalf("empty fleet:\n%s", got)
	}
}

func TestSigninsCLIRejectsArguments(t *testing.T) {
	var out, errOut bytes.Buffer
	err := runSigninsCommandWithDeps(t.Context(), []string{"list"}, &out, &errOut, productionMachineCommandDeps())
	if err == nil || !strings.Contains(err.Error(), "positional arguments are not accepted") {
		t.Fatalf("err=%v", err)
	}
}

func TestSigninsCLIExpiredWithoutCLI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(`[{"cli":"agy","slot":1,"needs":1,"saved_signin_issue":"expired","hosts":[{"machine_id":"sample-1","display_name":"sample-host-1","needs_signin":true,"cli":"agy","slot":1,"status":"logged_out","reason":"","not_installed":true}]}]`))
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	var out, errOut bytes.Buffer
	if err := runSigninsCommandWithDeps(t.Context(), []string{"--hub-url", base}, &out, &errOut, deps); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1 machine needs a sign-in", "sample-host-1", "The saved sign-in has expired. The CLI is not installed.", "Install the CLI on the device and sign in again, or remove the saved sign-in from the device."} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out.String(), "need no sign-in") || strings.Contains(out.String(), "No reported accounts") {
		t.Error("incorrect empty state")
	}
}
