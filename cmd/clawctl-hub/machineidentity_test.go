package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

func identityReport(t *testing.T, f jobsFixture, hint string) {
	t.Helper()
	rec := requestJobAPI(t, f.mux, http.MethodPost, "/v1/observations:batch", f.machine.token, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: time.Now().UTC(),
		Identity: model.Identity{Hostname: "sample-host-1", OS: "linux", Arch: "amd64", MachineIDHint: hint},
	})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("report HTTP %d", rec.Code)
	}
}

func identityHub(t *testing.T) jobsFixture {
	t.Helper()
	f := newJobsFixture(t, "sample-host-1")
	(&hub{store: f.store, artifactsDir: f.artifactsDir}).operatorRoutes(f.mux)
	f.store.SetExpectations(nil)
	if err := f.store.PublishExpectationsPolicy(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	postCheckin(t, f.mux, f.machine.token, http.StatusOK)
	identityReport(t, f, "aaaaaaaaaaaa")
	identityReport(t, f, "bbbbbbbbbbbb")
	return f
}

func TestIdentityAcceptanceHTTP(t *testing.T) {
	f := identityHub(t)
	path := "/v1/operator/machines/" + f.machine.id
	check := func(want bool) {
		t.Helper()
		rec := operatorRequest(t, f.mux, http.MethodGet, path, "", "")
		var d operator.MachineDetailResult
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &d) != nil || d.Item.State == nil || (*d.Item.State == state.IdentityConflict) != want {
			t.Fatalf("detail HTTP %d, want conflict=%t", rec.Code, want)
		}
	}
	check(true)
	rec := operatorRequest(t, f.mux, http.MethodPost, path+"/identity-preview", "", `{"kept_hint":"bbbbbbbbbbbb"}`)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("identity preview HTTP %d", rec.Code)
	}
	var p struct {
		Digest string `json:"preview_digest"`
		Hints  []struct {
			Active bool `json:"active"`
		} `json:"hints"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || !strings.HasPrefix(p.Digest, "sha256:") || len(p.Hints) != 2 || !p.Hints[0].Active || !p.Hints[1].Active {
		t.Fatal("missing preview evidence")
	}
	body := fmt.Sprintf(`{"kept_hint":"bbbbbbbbbbbb","confirm_display_name":"sample-host-1","reason":"Device rebuilt","preview_digest":%q}`, p.Digest)
	apply := func(replayed bool) {
		t.Helper()
		rec := operatorRequest(t, f.mux, http.MethodPut, path+"/identity", "sample-request", body)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || (rec.Header().Get("Idempotency-Replayed") == "true") != replayed {
			t.Fatalf("identity apply HTTP %d, want replay=%t", rec.Code, replayed)
		}
	}
	apply(false)
	check(false)
	identityReport(t, f, "aaaaaaaaaaaa")
	check(true)
	apply(true)
	check(true)
}

func TestIdentityAcceptanceCLI(t *testing.T) {
	f := identityHub(t)
	// The full list is longer than an ordinary audit detail.
	for i := range 10 {
		identityReport(t, f, strings.Repeat(string(rune('c'+i)), 240))
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.Admin))
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := runMachineCommandWithDeps(t.Context(), append([]string{"identity", "--hub-url", base, "--machine", "sample-host-1", "--keep", "bbbbbbbbbbbb"}, args...), &out, io.Discard, deps)
		return out.String(), err
	}
	out, err := run("--preview")
	if err != nil || !strings.Contains(out, "aaaaaaaaaaaa") || !strings.Contains(out, "bbbbbbbbbbbb") || !strings.Contains(out, "conflict") {
		t.Fatalf("identity CLI preview failed: %v", err)
	}
	if _, err = run("--reason", "Rebuilt", "--confirm-name", "sample-host-2"); err == nil {
		t.Fatal("wrong name accepted")
	}
	if _, err = run("--reason", "Rebuilt", "--confirm-name", "sample-host-1"); err != nil {
		t.Fatal(err)
	}
	var show bytes.Buffer
	if err := runMachineCommandWithDeps(t.Context(), []string{"show", "--hub-url", base, f.machine.id}, &show, io.Discard, deps); err != nil || !strings.Contains(show.String(), "active=false") || !strings.Contains(show.String(), `kept="bbbbbbbbbbbb"`) {
		t.Fatalf("machine show missing decision or status: %v", err)
	}
	rows, err := f.store.Audit(f.machine.id, 1)
	if err != nil || len(rows) != 1 || rows[0].Action != "identity-accept" || len(rows[0].Detail) <= 2048 || !strings.Contains(rows[0].Detail, "(1 report, kept)") {
		t.Fatalf("missing identity audit evidence: %v", err)
	}
	evidence := rows[0].Detail
	for _, args := range [][]string{
		{"timeline", "--machine", f.machine.id},
		{"timeline", "--machine", f.machine.id, "--csv"},
		{"list", "--action", "identity-accept"},
	} {
		var out bytes.Buffer
		run := runMachineCommandWithDeps
		if args[0] == "list" {
			run = runAuditCommandWithDeps
		}
		if err := run(t.Context(), append(args, "--hub-url", base), &out, io.Discard, deps); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		_, acceptance, found := strings.Cut(out.String(), "identity-accept")
		if !found || !strings.Contains(acceptance, evidence) {
			t.Errorf("%v missing the full identity evidence", args)
		}
	}
	ui, err := web.New(f.store, "")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	ui.Routes(mux)
	device := "/machines/" + f.machine.id
	for lang, label := range map[string]string{"en": "Accept device identity", "zh-Hant": "接受裝置身分"} {
		for _, path := range []string{device + "?section=properties", device + "/timeline", "/audit?machine_id=" + f.machine.id} {
			req := verifiedOperatorRequest(httptest.NewRequest("GET", path, nil), operatorauth.Admin)
			p, _ := operatorauth.PrincipalFromContext(req.Context())
			req.Header.Set("Accept-Language", lang)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			want := []string{"bbbbbbbbbbbb", label, p.TailnetUserLogin, "Rebuilt"}
			if strings.Contains(path, "section=properties") {
				want = []string{"bbbbbbbbbbbb", p.StableSubject()}
			}
			for i, text := range want {
				if rec.Code != 200 || !strings.Contains(rec.Body.String(), text) {
					t.Errorf("%s %s HTTP %d missing identity field %d", lang, path, rec.Code, i)
				}
			}
		}
	}
}

func TestIdentityAcceptanceDirectCLI(t *testing.T) {
	path, id := directDBFixture(t)
	st, err := openExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	// The last check-in is an hour old, so the preview states the offline impact.
	stale := time.Now().UTC().Add(-time.Hour)
	if err := st.RecordCheckin(id, model.Checkin{SentAt: stale}, stale); err != nil {
		t.Fatal(err)
	}
	for i, h := range []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"} {
		at := time.Now().UTC().Add(time.Duration(i-2) * time.Minute)
		if err := st.RecordObservation(id, model.ObservationBatch{MeasuredAt: at, Identity: model.Identity{MachineIDHint: h}}, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	deps := productionMachineCommandDeps()
	deps.discoverHubURL = func() (string, error) { t.Fatal("unexpected URL discovery"); return "", nil }
	checks := 0
	deps.verifyHubStopped = func(_ context.Context, got string) error {
		if got != path {
			t.Fatal("wrong ledger")
		}
		checks++
		return nil
	}
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := runMachineCommandWithDeps(t.Context(), append([]string{"identity", "--db", path, "--machine", id}, args...), &out, io.Discard, deps); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	page := run("--preview")
	if !strings.Contains(page, `Keep "bbbbbbbbbbbb"`) || !strings.Contains(page, "Unreachable") {
		t.Fatal("missing offline impact or default identity")
	}
	// The review prints the command that accepts exactly what it showed.
	_, command, found := strings.Cut(page, "To accept exactly this review, run:\n  clawctl-hub machine ")
	command = strings.TrimSpace(command)
	if !found || !strings.HasPrefix(command, "identity --machine '"+id+"' --keep 'bbbbbbbbbbbb' --preview-digest ") || !strings.HasSuffix(command, " --reason REASON --confirm-name 'direct-machine'") {
		t.Fatalf("review does not print its confirm command: %q", command)
	}
	// Accepting without naming the identity is refused before anything is read.
	var refused bytes.Buffer
	err = runMachineCommandWithDeps(t.Context(), []string{"identity", "--db", path, "--machine", id, "--reason", "Rebuilt", "--confirm-name", "direct-machine"}, &refused, io.Discard, deps)
	if err == nil || !strings.Contains(err.Error(), "--keep") || checks != 1 {
		t.Fatalf("acceptance without --keep: err=%v, stopped-Hub checks=%d", err, checks)
	}
	digest := strings.Fields(strings.TrimPrefix(command, "identity --machine '"+id+"' --keep 'bbbbbbbbbbbb' --preview-digest "))[0]
	run("--keep", "bbbbbbbbbbbb", "--preview-digest", digest, "--reason", "Rebuilt", "--confirm-name", "direct-machine")
	if checks != 2 {
		t.Fatal("missing stopped Hub check")
	}
	st, err = openExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d, err := st.Detail(id, time.Now().UTC())
	if err != nil || d.Facts.Conflict || d.IdentityDecision == nil || d.IdentityDecision.Actor != operator.SourceKindDirectDBCLI {
		t.Fatalf("direct acceptance: %v", err)
	}
}

func TestMachineIdentityNoConflict(t *testing.T) {
	f := newJobsFixture(t, "sample-host-1")
	(&hub{store: f.store, artifactsDir: f.artifactsDir}).operatorRoutes(f.mux)
	base, deps := reportCLIServer(t, f)
	path, id := directDBFixture(t)
	deps.verifyHubStopped = func(context.Context, string) error { return nil }
	apply := []string{"--keep", "aaaaaaaaaaaa", "--reason", "Device rebuilt", "--confirm-name", "sample-host-1"}
	for _, tc := range []struct {
		name, target, want string
		flags              []string
	}{
		{"preview", "sample-host-1", "sample-host-1", []string{"--preview"}},
		{"apply", "sample-host-1", "sample-host-1", apply},
		{"apply with digest", f.machine.id, f.machine.id, append(apply, "--preview-digest", "sha256:"+strings.Repeat("a", 64))},
		{"direct preview", id, "direct-machine", []string{"--preview"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"identity", "--machine", tc.target}
			if tc.target == id {
				args = append(args, "--db", path)
			} else {
				args = append(args, "--hub-url", base)
			}
			var out bytes.Buffer
			err := runMachineCommandWithDeps(t.Context(), append(args, tc.flags...), &out, &out, deps)
			if err == nil || err.Error() != tc.want+" has no identity conflict. Nothing changed." || out.Len() != 0 {
				t.Errorf("unexpected identity refusal: %v, output %q", err, out.String())
			}
		})
	}
}

func TestIdentityAcceptanceCLIByID(t *testing.T) {
	f := identityHub(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/operator/machines" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.Admin))
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	var p operator.MachineIdentityPreviewResult
	var out bytes.Buffer
	err := runMachineCommandWithDeps(t.Context(), []string{"identity", "--hub-url", base, "--machine", f.machine.id, "--preview", "--json"}, &out, io.Discard, deps)
	if err != nil || json.Unmarshal(out.Bytes(), &p) != nil || p.KeptHint != "bbbbbbbbbbbb" || p.UnreachableAfter {
		t.Fatalf("preview by ID without list permission: %v", err)
	}
}

func TestIdentityAcceptanceHTTPRefusals(t *testing.T) {
	f := identityHub(t)
	path := "/v1/operator/machines/" + f.machine.id + "/identity"
	rec := operatorRequest(t, f.mux, http.MethodPost, path+"-preview", "", `{"kept_hint":"bbbbbbbbbbbb"}`)
	var p operator.MachineIdentityPreviewResult
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &p) != nil {
		t.Fatalf("preview HTTP %d", rec.Code)
	}
	body := fmt.Sprintf(`{"kept_hint":"bbbbbbbbbbbb","confirm_display_name":"sample-host-1","reason":"Device rebuilt","preview_digest":%q}`, p.PreviewDigest)
	reject := func(input string, status int, code string) {
		t.Helper()
		rec := operatorRequest(t, f.mux, http.MethodPut, path, "sample-request", input)
		var e model.APIError
		if rec.Code != status || rec.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(rec.Body.Bytes(), &e) != nil || e.Code != code {
			t.Fatalf("refusal HTTP %d %s, want %d %s", rec.Code, e.Code, status, code)
		}
	}
	reject(strings.Replace(body, "bbbbbbbbbbbb", "", 1), 400, "IDENTITY_HINT_INVALID")
	identityReport(t, f, "aaaaaaaaaaaa")
	reject(body, 412, "PREVIEW_STALE")
}

func TestIdentityShellWords(t *testing.T) {
	words, ok := identityShellWords("sample-host-1", "it's $(id) `id`", "名稱")
	if !ok || words[0] != "'sample-host-1'" || words[1] != `'it'\''s $(id) `+"`id`'" || words[2] != "'名稱'" {
		t.Fatalf("words = %q, ok = %v", words, ok)
	}
	for _, v := range []string{"", "a\nb", "a\x1b[2Jb", "a‮b", "a​b"} {
		if words, ok := identityShellWords("sample-host-1", v); ok {
			t.Fatalf("a command was built from %q: %q", v, words)
		}
	}
}

func TestMachineIdentityOutcomeFirst(t *testing.T) {
	for _, tc := range []struct {
		name, confirm, reason, first string
		retry                        bool
	}{
		{"accepted", "sample-host-1", "Rebuilt", "Identity accepted", false},
		{"wrong name", "sample-host-2", "Rebuilt", "Identity refused. Nothing changed.", false},
		{"long reason", "sample-host-1", strings.Repeat("界", 501), "Identity refused. Nothing changed.", false},
		{"busy", "sample-host-1", "Rebuilt", "Identity refused. Nothing changed.", true},
		{"busy preview", "sample-host-1", "Rebuilt", "Identity refused. Nothing changed.", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := identityHub(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.name == "long reason" {
					t.Error("invalid reason reached the Hub")
				}
				if tc.name == "busy" && r.Method == http.MethodPut || tc.name == "busy preview" && r.Method == http.MethodPost {
					writeErr(w, http.StatusServiceUnavailable, model.ErrHubBusy, "Hub busy.")
					return
				}
				f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.Admin))
			}))
			defer server.Close()
			base, deps := machineHTTPTestDeps(t, server)
			var result bytes.Buffer
			err := runMachineCommandWithDeps(t.Context(), []string{"identity", "--machine", f.machine.id, "--hub-url", base, "--keep", "bbbbbbbbbbbb", "--reason", tc.reason, "--confirm-name", tc.confirm}, &result, &result, deps)
			if (err == nil) != (tc.name == "accepted") {
				t.Fatal("wrong exit status")
			}
			if err != nil {
				fmt.Fprintln(&result, err)
			}
			first, rest, _ := strings.Cut(result.String(), "\n")
			if !strings.HasPrefix(first, tc.first) {
				t.Errorf("first line should start with %q", tc.first)
			}
			if strings.Contains(first, "Retry") || strings.Contains(rest, "Retry") != tc.retry {
				t.Error("retry advice out of order or inapplicable")
			}
			switch tc.name {
			case "accepted":
				for _, want := range []string{"sample-host-1", f.machine.id, "bbbbbbbbbbbb"} {
					if !strings.Contains(first, want) {
						t.Errorf("missing %s on acceptance", want)
					}
				}
			case "wrong name":
				if !strings.Contains(first, "--confirm-name") || !strings.Contains(first, "exact") {
					t.Error("missing exact-name rule")
				}
			case "long reason":
				if !strings.Contains(first, "--reason") || !strings.Contains(first, "500") {
					t.Error("missing reason limit")
				}
			case "busy preview":
				if strings.Contains(rest, "--idempotency-key") || !strings.Contains(rest, "Retry this command") {
					t.Error("preview retry should repeat the command")
				}
			case "busy":
				if !strings.Contains(rest, "--idempotency-key") || !strings.Contains(rest, "--preview-digest") {
					t.Error("missing retry parameters")
				}
			}
		})
	}
}

func TestMachineIdentityRefusalAtProcessBoundary(t *testing.T) {
	args, err := json.Marshal([]string{"machine", "identity", "--machine", "sample-host-1", "--keep", "bbbbbbbbbbbb",
		"--confirm-name", "sample-host-1", "--reason", strings.Repeat("界", 501)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestUnknownCommandProcessHelper$")
	cmd.Env = dispatchHelperEnv(filepath.Join(t.TempDir(), "unused.sqlite"), string(args))
	output, err := cmd.CombinedOutput()
	if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("identity refusal exit: %v", err)
	}
	if !bytes.HasPrefix(output, []byte("Identity refused. Nothing changed.")) {
		t.Error("the process printed text before the refusal")
	}
}
