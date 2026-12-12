package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/artifact/standardfixture"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

func writeDefaultProfileCLIArtifacts(t *testing.T, dir string) {
	t.Helper()
	for name, version := range defaultProfileFixtureVersions {
		standardfixture.Write(t, dir, name, version)
	}
}

func TestCatalogCLIDefaultProfilesPreviewAndPublish(t *testing.T) {
	f, _, _, _, deps := catalogCLIFixture(t)
	writeDefaultProfileCLIArtifacts(t, f.artifactsDir)
	const reason = "PRIVATE_DEFAULT_PROFILE_REASON"

	preview, _ := runCatalogCLI(t, deps, "profile", "default", "--preview")
	for _, want := range []string{
		"profile_set default-ai-clis", "missing none",
		"profile default-ai-clis-linux@1 os linux packages antigravity@1.2.14,bat-server@3.2.10,claude-code@2.0.10,codex@0.155.1,grok@1.0.40 already_published false",
		"profile default-ai-clis-darwin@1 os darwin packages antigravity@1.2.14,claude-code@2.0.10,codex@0.155.1,grok@1.0.40 already_published false",
		"profile default-ai-clis-windows@1 os windows packages antigravity@1.2.14,claude-code@2.0.10,codex@0.155.1,grok@1.0.40 already_published false",
	} {
		if !strings.Contains(preview, want) {
			t.Errorf("preview missing %q:\n%s", want, preview)
		}
	}
	jsonPreview, _ := runCatalogCLI(t, deps, "profile", "default", "--preview", "--json")
	var decoded operator.DefaultProfilePreviewResult
	if err := json.Unmarshal([]byte(jsonPreview), &decoded); err != nil || len(decoded.Profiles) != 3 || decoded.PreviewDigest == "" {
		t.Fatalf("JSON preview=%s err=%v", jsonPreview, err)
	}

	var out, errOut bytes.Buffer
	err := runCatalogCommandWithDeps(t.Context(), []string{"profile", "default", "--confirm", "default-ai-clis-linux",
		"--reason", reason}, &out, &errOut, deps)
	if err == nil || !strings.Contains(err.Error(), "--confirm must be default-ai-clis") {
		t.Fatalf("wrong confirmation err=%v", err)
	}
	published, stderr := runCatalogCLI(t, deps, "profile", "default", "--confirm", "default-ai-clis", "--reason", reason)
	for _, want := range []string{
		"published default-ai-clis-linux@1", "published default-ai-clis-darwin@1", "published default-ai-clis-windows@1",
		"next clawctl-hub catalog assign",
	} {
		if !strings.Contains(published, want) {
			t.Errorf("publish output missing %q:\n%s", want, published)
		}
	}
	if strings.Contains(published+stderr, reason) {
		t.Fatalf("publish output echoed the reason: %q %q", published, stderr)
	}
	again, _ := runCatalogCLI(t, deps, "profile", "default", "--preview")
	if !strings.Contains(again, "default-ai-clis-linux@1 os linux") || !strings.Contains(again, "already_published true") ||
		strings.Contains(again, "already_published false") {
		t.Fatalf("second preview=%s", again)
	}
	listed, _ := runCatalogCLI(t, deps, "profile", "list")
	if !strings.Contains(listed, "default-ai-clis-windows@1") {
		t.Fatalf("profile list=%s", listed)
	}
}

func TestCatalogCLIDefaultProfilesRecoveryReplaysTheCommittedRequest(t *testing.T) {
	f := newJobsFixture(t, "catalog-cli-default-recovery")
	(&hub{store: f.store, artifactsDir: f.artifactsDir}).operatorRoutes(f.mux)
	if err := os.MkdirAll(f.artifactsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeDefaultProfileCLIArtifacts(t, f.artifactsDir)
	mutations := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/operator/machine-profiles/defaults" {
			mutations++
			if mutations == 1 {
				recorder := httptest.NewRecorder()
				f.mux.ServeHTTP(recorder, verifiedOperatorRequest(r, operatorauth.Admin))
				if recorder.Code != http.StatusCreated {
					t.Fatalf("hidden commit status=%d body=%s", recorder.Code, recorder.Body.String())
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"code": "INTERNAL", "message": "request outcome available by replay"})
				return
			}
		}
		f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.Admin))
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	deps.discoverHubURL = func() (string, error) { return base, nil }
	stateRoot := t.TempDir()
	if err := os.Chmod(stateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", stateRoot)

	var out, errOut bytes.Buffer
	err := runCatalogCommandWithDeps(t.Context(), []string{"profile", "default", "--confirm", "default-ai-clis",
		"--reason", "pin the default AI CLIs"}, &out, &errOut, deps)
	if err == nil || !strings.Contains(errOut.String(), "recovery_file ") {
		t.Fatalf("ambiguous mutation err=%v stdout=%q stderr=%q", err, out.String(), errOut.String())
	}
	line := strings.Split(strings.TrimSpace(errOut.String()), "\n")[0]
	path, unquoteErr := strconv.Unquote(strings.TrimPrefix(line, "recovery_file "))
	if unquoteErr != nil {
		t.Fatalf("recovery line %q: %v", line, unquoteErr)
	}
	out.Reset()
	errOut.Reset()
	if err := runCatalogCommandWithDeps(t.Context(), []string{"recover", "--recovery-file", path},
		&out, &errOut, deps); err != nil {
		t.Fatalf("catalog recover: %v stderr=%s", err, errOut.String())
	}
	if !strings.Contains(out.String(), "published default-ai-clis-linux@1") ||
		!strings.Contains(out.String(), "replayed=true") || strings.Contains(out.String(), "replayed=false") || mutations != 2 {
		t.Fatalf("recovery output=%q mutations=%d", out.String(), mutations)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("completed recovery receipt remains: %v", err)
	}
}

func TestCatalogCLIDefaultProfilesNamesMissingArtifacts(t *testing.T) {
	f, _, _, _, deps := catalogCLIFixture(t)
	standardfixture.ClaudeCode(t, f.artifactsDir, "2.0.10")
	preview, _ := runCatalogCLI(t, deps, "profile", "default", "--preview")
	if !strings.Contains(preview, "missing codex,grok,antigravity,bat-server") || strings.Contains(preview, "profile default-ai-clis") {
		t.Fatalf("preview=%s", preview)
	}
	var out, errOut bytes.Buffer
	err := runCatalogCommandWithDeps(t.Context(), []string{"profile", "default", "--confirm", "default-ai-clis",
		"--reason", "pin the default AI CLIs"}, &out, &errOut, deps)
	if err == nil || !strings.Contains(err.Error(), "codex,grok,antigravity,bat-server") ||
		!strings.Contains(err.Error(), "clawctl-hub artifact fetch") {
		t.Fatalf("missing artifacts err=%v", err)
	}
	if profiles, err := f.store.MachineProfiles(); err != nil || len(profiles) != 0 {
		t.Fatalf("profiles=%d err=%v", len(profiles), err)
	}
}
