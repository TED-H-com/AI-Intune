package operatorclient

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func credentialClientDigest() string { return "sha256:" + strings.Repeat("b", 64) }

func credentialClientStatus(state string) AgentCredentialStatus {
	issued := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	return AgentCredentialStatus{MachineID: "machine-1", DisplayName: "cnode-1", State: state,
		IssuedAt: &issued, AgentSupportsRotation: true}
}

func credentialClientPreview(state string) AgentCredentialPreview {
	return AgentCredentialPreview{Credential: credentialClientStatus(state),
		PreviewedAt: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC), PreviewDigest: credentialClientDigest()}
}

func credentialClientResult(action, state string) AgentCredentialResult {
	return AgentCredentialResult{MachineID: "machine-1", DisplayName: "cnode-1", Action: action, State: state,
		AppliedAt: time.Date(2026, 12, 12, 9, 1, 0, 0, time.UTC), PreviewDigest: credentialClientDigest()}
}

func TestAgentCredentialClientReadsPreviewsRotatesAndRevokes(t *testing.T) {
	var rotations, revocations atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" || r.UserAgent() != UserAgent || r.URL.RawQuery != "" {
			t.Errorf("unsafe request=%s headers=%v", r.URL.String(), r.Header)
		}
		raw, _ := io.ReadAll(r.Body)
		reply := func(status int, value any) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			if status == http.StatusOK && r.Header.Get("Idempotency-Key") != "" {
				w.Header().Set("Idempotency-Replayed", "true")
			}
			w.WriteHeader(status)
			writeRenameClientJSON(t, w, value)
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/operator/machines/machine-1/credential":
			reply(http.StatusOK, credentialClientStatus(store.AgentCredentialActive))
		case r.Method == http.MethodPost && (r.URL.Path == "/v1/operator/machines/machine-1/credential-rotation-preview" ||
			r.URL.Path == "/v1/operator/machines/machine-1/credential-revocation-preview"):
			if string(raw) != "{}" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Idempotency-Key") != "" {
				t.Errorf("preview headers=%v body=%s", r.Header, raw)
			}
			reply(http.StatusOK, credentialClientPreview(store.AgentCredentialActive))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/operator/machines/machine-1/credential-rotations":
			if r.Header.Get("Idempotency-Key") != "rotate-key" ||
				string(raw) != `{"preview_digest":"`+credentialClientDigest()+`","reason":"quarterly hygiene"}` {
				t.Errorf("rotate headers=%v body=%s", r.Header, raw)
			}
			result := credentialClientResult(operator.AgentCredentialActionRotate, store.AgentCredentialRotationRequested)
			if rotations.Add(1) > 1 {
				result.Replayed = true
				reply(http.StatusOK, result)
				return
			}
			reply(http.StatusCreated, result)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/operator/machines/machine-1/credential-revocations":
			if r.Header.Get("Idempotency-Key") != "revoke-key" ||
				string(raw) != `{"confirm_display_name":"cnode-1","preview_digest":"`+credentialClientDigest()+`","reason":"laptop lost"}` {
				t.Errorf("revoke headers=%v body=%s", r.Header, raw)
			}
			revocations.Add(1)
			reply(http.StatusCreated, credentialClientResult(operator.AgentCredentialActionRevoke, store.AgentCredentialRevoked))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := operatorClientForServer(t, server)
	status, err := client.AgentCredential(t.Context(), "machine-1")
	if err != nil || status.State != store.AgentCredentialActive || status.IssuedAt == nil {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	for name, preview := range map[string]func() (AgentCredentialPreview, error){
		"rotate": func() (AgentCredentialPreview, error) {
			return client.PreviewAgentCredentialRotation(t.Context(), "machine-1")
		},
		"revoke": func() (AgentCredentialPreview, error) {
			return client.PreviewAgentCredentialRevocation(t.Context(), "machine-1")
		},
	} {
		got, err := preview()
		if err != nil || got.PreviewDigest != credentialClientDigest() {
			t.Fatalf("%s preview=%+v err=%v", name, got, err)
		}
	}
	rotation := AgentCredentialRotationRequest{PreviewDigest: credentialClientDigest(), Reason: "quarterly hygiene"}
	fresh, err := client.RotateAgentCredential(t.Context(), "machine-1", "rotate-key", rotation)
	if err != nil || fresh.Replayed || fresh.State != store.AgentCredentialRotationRequested {
		t.Fatalf("rotate=%+v err=%v", fresh, err)
	}
	replay, err := client.RotateAgentCredential(t.Context(), "machine-1", "rotate-key", rotation)
	if err != nil || !replay.Replayed {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
	revoked, err := client.RevokeAgentCredential(t.Context(), "machine-1", "revoke-key", AgentCredentialRevocationRequest{
		ConfirmDisplayName: "cnode-1", PreviewDigest: credentialClientDigest(), Reason: "laptop lost",
	})
	if err != nil || revoked.State != store.AgentCredentialRevoked || revocations.Load() != 1 {
		t.Fatalf("revoke=%+v err=%v", revoked, err)
	}
}

func TestAgentCredentialClientRefusesIncompleteRequestsBeforeSending(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.NotFound(w, nil)
	}))
	defer server.Close()
	client := operatorClientForServer(t, server)
	for name, call := range map[string]func() error{
		"rotate without digest": func() error {
			_, err := client.RotateAgentCredential(t.Context(), "machine-1", "k", AgentCredentialRotationRequest{Reason: "x"})
			return err
		},
		"rotate without reason": func() error {
			_, err := client.RotateAgentCredential(t.Context(), "machine-1", "k",
				AgentCredentialRotationRequest{PreviewDigest: credentialClientDigest()})
			return err
		},
		"rotate without key": func() error {
			_, err := client.RotateAgentCredential(t.Context(), "machine-1", "",
				AgentCredentialRotationRequest{PreviewDigest: credentialClientDigest(), Reason: "x"})
			return err
		},
		"revoke without name": func() error {
			_, err := client.RevokeAgentCredential(t.Context(), "machine-1", "k",
				AgentCredentialRevocationRequest{PreviewDigest: credentialClientDigest(), Reason: "x"})
			return err
		},
	} {
		if call() == nil {
			t.Errorf("%s was sent", name)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("incomplete requests reached the Hub %d times", calls.Load())
	}
}

func TestAgentCredentialClientRejectsContradictoryResponses(t *testing.T) {
	type answer struct {
		status   int
		replayed bool
		value    any
	}
	rotateResult := func(edit func(*AgentCredentialResult)) any {
		value := credentialClientResult(operator.AgentCredentialActionRotate, store.AgentCredentialRotationRequested)
		edit(&value)
		return value
	}
	for name, response := range map[string]answer{
		"wrong machine": {http.StatusCreated, false, rotateResult(func(v *AgentCredentialResult) { v.MachineID = "machine-2" })},
		"wrong action":  {http.StatusCreated, false, rotateResult(func(v *AgentCredentialResult) { v.Action = "revoke" })},
		"revoked state": {http.StatusCreated, false, rotateResult(func(v *AgentCredentialResult) { v.State = store.AgentCredentialRevoked })},
		"wrong digest": {http.StatusCreated, false, rotateResult(func(v *AgentCredentialResult) {
			v.PreviewDigest = "sha256:" + strings.Repeat("c", 64)
		})},
		"replay without header": {http.StatusOK, false, rotateResult(func(v *AgentCredentialResult) { v.Replayed = true })},
		"created but replayed":  {http.StatusCreated, true, rotateResult(func(v *AgentCredentialResult) { v.Replayed = true })},
		"unknown field":         {http.StatusCreated, false, map[string]any{"machine_id": "machine-1", "agent_token": "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				if response.replayed {
					w.Header().Set("Idempotency-Replayed", "true")
				}
				w.WriteHeader(response.status)
				writeRenameClientJSON(t, w, response.value)
			}))
			defer server.Close()
			if _, err := operatorClientForServer(t, server).RotateAgentCredential(t.Context(), "machine-1", "k",
				AgentCredentialRotationRequest{PreviewDigest: credentialClientDigest(), Reason: "x"}); err == nil {
				t.Fatal("contradictory result was accepted")
			}
		})
	}
	t.Run("status names another machine", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			value := credentialClientStatus(store.AgentCredentialActive)
			value.MachineID = "machine-2"
			writeRenameClientJSON(t, w, value)
		}))
		defer server.Close()
		if _, err := operatorClientForServer(t, server).AgentCredential(t.Context(), "machine-1"); err == nil {
			t.Fatal("status for another machine was accepted")
		}
	})
}
