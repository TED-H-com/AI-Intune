package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func operatorCredentialRequest(t *testing.T, f jobsFixture, method, path, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	req = verifiedOperatorRequest(req, operatorauth.Admin)
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%s %s Cache-Control=%q", method, path, rec.Header().Get("Cache-Control"))
	}
	return rec
}

func assertNoCredentialMaterial(t *testing.T, f jobsFixture, body string) {
	t.Helper()
	if strings.Contains(body, f.machine.token) || strings.Contains(body, "agent_token") || strings.Contains(body, "_hash") {
		t.Fatal("operator response carries credential material")
	}
}

func TestOperatorAgentCredentialAPIPreviewRotateReplayAndRevoke(t *testing.T) {
	f := observedOperatorFixture(t)
	base := "/v1/operator/machines/" + f.machine.id

	rec := operatorCredentialRequest(t, f, http.MethodGet, base+"/credential", "", "")
	var status store.AgentCredentialStatus
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &status) != nil ||
		status.State != store.AgentCredentialActive || status.IssuedAt == nil {
		t.Fatalf("read status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoCredentialMaterial(t, f, rec.Body.String())

	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-rotation-preview", "", "{}")
	var preview store.OperatorAgentCredentialPreview
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &preview) != nil || preview.PreviewDigest == "" {
		t.Fatalf("rotation preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	rotateBody := `{"preview_digest":"` + preview.PreviewDigest + `","reason":"quarterly hygiene"}`
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-rotations", "api-rotate", rotateBody)
	var rotated store.OperatorAgentCredentialResult
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &rotated) != nil ||
		rotated.State != store.AgentCredentialRotationWaitingAgent || rotated.Replayed {
		t.Fatalf("rotate status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoCredentialMaterial(t, f, rec.Body.String())
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-rotations", "api-rotate", rotateBody)
	if rec.Code != http.StatusOK || rec.Header().Get("Idempotency-Replayed") != "true" ||
		!strings.Contains(rec.Body.String(), `"replayed":true`) {
		t.Fatalf("replay status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}

	// A second rotation while one waits is refused, and the refusal is audited.
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-rotation-preview", "", "{}")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), store.OperatorCodeAgentCredentialRotationPending) {
		t.Fatalf("waiting preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-rotations", "api-rotate-2",
		`{"preview_digest":"`+preview.PreviewDigest+`","reason":"again"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), store.OperatorCodeAgentCredentialRotationPending) {
		t.Fatalf("second rotation status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-revocation-preview", "", "{}")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &preview) != nil {
		t.Fatalf("revocation preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-revocations", "api-revoke-wrong",
		`{"confirm_display_name":"someone-else","preview_digest":"`+preview.PreviewDigest+`","reason":"lost laptop"}`)
	if rec.Code != http.StatusPreconditionRequired ||
		!strings.Contains(rec.Body.String(), store.OperatorCodeAgentCredentialConfirmationMismatch) {
		t.Fatalf("wrong name status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-revocations", "api-revoke",
		`{"confirm_display_name":"cnode-operator","preview_digest":"`+preview.PreviewDigest+`","reason":"lost laptop"}`)
	var revoked store.OperatorAgentCredentialResult
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &revoked) != nil ||
		revoked.State != store.AgentCredentialRevoked {
		t.Fatalf("revoke status=%d body=%s", rec.Code, rec.Body.String())
	}
	if code := requestJobAPI(t, f.mux, http.MethodPost, "/v1/checkins", f.machine.token, map[string]any{}).Code; code != http.StatusUnauthorized {
		t.Fatalf("revoked Agent check-in status=%d; want 401", code)
	}
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-rotation-preview", "", "{}")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), store.OperatorCodeAgentCredentialUnavailable) {
		t.Fatalf("rotation after revoke status=%d body=%s", rec.Code, rec.Body.String())
	}

	entries, err := f.store.Audit(f.machine.id, 20)
	if err != nil {
		t.Fatal(err)
	}
	counts, replays := map[string]int{}, 0
	for _, entry := range entries {
		counts[fmt.Sprintf("%s:%t", entry.Action, entry.OK)]++
		if entry.IsOperatorReplay() {
			replays++
		}
		if strings.Contains(entry.Detail, f.machine.token) {
			t.Fatal("audit detail carries the credential")
		}
	}
	key := func(action store.AuditAction, ok bool) string { return fmt.Sprintf("%s:%t", action, ok) }
	// The rotation is recorded once and its replay once more, marked as one.
	if replays != 1 || counts[key(store.AuditAgentCredentialRotate, true)] != 2 || counts[key(store.AuditAgentCredentialRevoke, true)] != 1 ||
		counts[key(store.AuditAgentCredentialRotate, false)] != 1 || counts[key(store.AuditAgentCredentialRevoke, false)] != 1 {
		t.Fatalf("audit counts=%v", counts)
	}
}

func TestOperatorAgentCredentialAPIRefusesBadTransportAndAuditsIt(t *testing.T) {
	f := observedOperatorFixture(t)
	base := "/v1/operator/machines/" + f.machine.id
	for name, tc := range map[string]struct {
		method, path, key, body string
		want                    int
	}{
		"read with query":         {http.MethodGet, base + "/credential?x=1", "", "", http.StatusBadRequest},
		"preview not JSON":        {http.MethodPost, base + "/credential-rotation-preview", "", "", http.StatusUnsupportedMediaType},
		"rotate unknown field":    {http.MethodPost, base + "/credential-rotations", "k1", `{"agent_token":"x"}`, http.StatusBadRequest},
		"rotate without key":      {http.MethodPost, base + "/credential-rotations", "", `{"preview_digest":"","reason":"x"}`, http.StatusBadRequest},
		"revoke without digest":   {http.MethodPost, base + "/credential-revocations", "k2", `{"confirm_display_name":"cnode-operator","reason":"x"}`, http.StatusPreconditionRequired},
		"unknown machine":         {http.MethodGet, "/v1/operator/machines/no-such-machine/credential", "", "", http.StatusNotFound},
		"revoke unknown machine":  {http.MethodPost, "/v1/operator/machines/no-such-machine/credential-revocations", "k3", `{"confirm_display_name":"x","preview_digest":"sha256:x","reason":"x"}`, http.StatusNotFound},
		"rotate without a reason": {http.MethodPost, base + "/credential-rotations", "k4", `{"preview_digest":"sha256:x","reason":""}`, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			rec := operatorCredentialRequest(t, f, tc.method, tc.path, tc.key, tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
	status, err := f.store.AgentCredentialStatus(f.machine.id)
	if err != nil || status.State != store.AgentCredentialActive {
		t.Fatalf("refused requests changed the credential: %+v err=%v", status, err)
	}
	entries, err := f.store.Audit(f.machine.id, 20)
	if err != nil {
		t.Fatal(err)
	}
	rejected := 0
	for _, entry := range entries {
		if strings.HasPrefix(string(entry.Action), "agent-credential-") && !entry.OK {
			rejected++
		}
	}
	if rejected < 3 {
		t.Fatalf("refused writes were not audited: %d rows", rejected)
	}
}

func TestMachineCredentialCLIShowsRotatesAndRevokesOverHTTP(t *testing.T) {
	f := observedOperatorFixture(t)
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		f.mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	missingDB := filepath.Join(t.TempDir(), "must-not-be-created.sqlite")
	t.Setenv("CLAWCTL_DB", missingDB)
	run := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := runMachineCommandWithDeps(t.Context(), append([]string{"credential", "--hub-url", base, "--machine", f.machine.id}, args...),
			&out, &errOut, deps)
		if strings.Contains(out.String()+errOut.String(), f.machine.token) {
			t.Fatal("CLI output carries the credential")
		}
		return out.String(), err
	}

	out, err := run()
	if err != nil || !strings.Contains(out, "state: Active") || !strings.Contains(out, "issued: ") {
		t.Fatalf("status out=%q err=%v", out, err)
	}
	out, err = run("--rotate", "--preview")
	if err != nil || !strings.Contains(out, "cannot rotate yet") || !strings.Contains(out, "preview digest sha256:") {
		t.Fatalf("rotate preview out=%q err=%v", out, err)
	}
	out, err = run("--rotate", "--reason", "quarterly hygiene")
	if err != nil || !strings.Contains(out, "rotation requested") || !strings.Contains(out, "update the Agent") {
		t.Fatalf("rotate out=%q err=%v", out, err)
	}
	if _, err := run("--revoke", "--reason", "lost laptop"); err == nil || !strings.Contains(err.Error(), "--confirm-name") {
		t.Fatalf("revoke without name err=%v", err)
	}
	if _, err := run("--revoke", "--reason", "lost laptop", "--confirm-name", "wrong"); err == nil ||
		!strings.Contains(err.Error(), store.OperatorCodeAgentCredentialConfirmationMismatch) {
		t.Fatalf("revoke wrong name err=%v", err)
	}
	out, err = run("--revoke", "--reason", "lost laptop", "--confirm-name", "cnode-operator", "--json")
	var result operatorclient.AgentCredentialResult
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.State != store.AgentCredentialRevoked {
		t.Fatalf("revoke out=%q err=%v", out, err)
	}
	out, err = run()
	if err != nil || !strings.Contains(out, "state: Credential revoked") || !strings.Contains(out, "revoked: ") {
		t.Fatalf("status after revoke out=%q err=%v", out, err)
	}
	if _, err := os.Stat(missingDB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credential CLI touched direct DB: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, call := range calls {
		if !strings.HasPrefix(call, "GET /v1/operator/machines/"+f.machine.id+"/credential") &&
			!strings.HasPrefix(call, "POST /v1/operator/machines/"+f.machine.id+"/credential-") {
			t.Fatalf("unexpected call %s", call)
		}
	}
}

func TestMachineCredentialCLIRefusesContradictoryFlagsBeforeNetwork(t *testing.T) {
	deps := productionMachineCommandDeps()
	deps.newOperatorClient = func(string) (*operatorclient.Client, error) {
		t.Fatal("network was used")
		return nil, nil
	}
	for name, args := range map[string][]string{
		"no machine":          {"credential"},
		"both actions":        {"credential", "--machine", "m", "--rotate", "--revoke"},
		"reason without verb": {"credential", "--machine", "m", "--reason", "x"},
		"preview with reason": {"credential", "--machine", "m", "--rotate", "--preview", "--reason", "x"},
		"rotate no reason":    {"credential", "--machine", "m", "--rotate"},
		"rotate with name":    {"credential", "--machine", "m", "--rotate", "--reason", "x", "--confirm-name", "n"},
		"half replay":         {"credential", "--machine", "m", "--rotate", "--reason", "x", "--idempotency-key", "k"},
	} {
		var out, errOut bytes.Buffer
		if err := runMachineCommandWithDeps(t.Context(), args, &out, &errOut, deps); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// On a monitor-only device the operator API and the CLI refuse rotation with
// the monitor-only reason and its next step, and still revoke.
func TestMonitorOnlyDeviceRevokesButDoesNotRotateOverAPIAndCLI(t *testing.T) {
	f := observedOperatorFixture(t)
	if _, err := f.store.DB().Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?`,
		f.machine.id); err != nil {
		t.Fatal(err)
	}
	base := "/v1/operator/machines/" + f.machine.id
	rec := operatorCredentialRequest(t, f, http.MethodPost, base+"/credential-rotation-preview", "", "{}")
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "MACHINE_MONITOR_ONLY") ||
		!strings.Contains(rec.Body.String(), "monitor only") || !strings.Contains(rec.Body.String(), "Managed") {
		t.Fatalf("API rotation preview status=%d body=%s", rec.Code, rec.Body.String())
	}

	server := httptest.NewServer(f.mux)
	defer server.Close()
	hubURL, deps := machineHTTPTestDeps(t, server)
	run := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := runMachineCommandWithDeps(t.Context(), append([]string{"credential", "--hub-url", hubURL, "--machine", f.machine.id}, args...),
			&out, &errOut, deps)
		return out.String(), err
	}
	if _, err := run("--rotate", "--preview"); err == nil || !strings.Contains(err.Error(), "MACHINE_MONITOR_ONLY") ||
		!strings.Contains(err.Error(), "monitor only") {
		t.Fatalf("CLI rotation preview err=%v", err)
	}
	if _, err := run("--rotate", "--reason", "quarterly hygiene"); err == nil || !strings.Contains(err.Error(), "MACHINE_MONITOR_ONLY") {
		t.Fatalf("CLI rotation err=%v", err)
	}
	out, err := run("--revoke", "--reason", "lost laptop", "--confirm-name", "cnode-operator", "--json")
	var result operatorclient.AgentCredentialResult
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.State != store.AgentCredentialRevoked {
		t.Fatalf("CLI revoke out=%q err=%v", out, err)
	}
}
