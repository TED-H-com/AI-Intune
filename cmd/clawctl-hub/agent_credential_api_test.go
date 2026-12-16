package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/expect"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func credentialCheckin(t *testing.T, f jobsFixture, token string, at time.Time, supports bool) (int, model.CheckinResponse, string) {
	t.Helper()
	uptime := int64(30)
	rec := requestJobAPI(t, f.mux, http.MethodPost, "/v1/checkins", token, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: at, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, CredentialRotationV1: supports,
	})
	var resp model.CheckinResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode check-in response: %v", err)
		}
	}
	return rec.Code, resp, rec.Body.String()
}

func operatorRequestsRotation(t *testing.T, st *store.Store, machineID, key string) {
	t.Helper()
	preview, err := st.PreviewAgentCredentialRotation(machineID)
	if err != nil {
		t.Fatalf("rotation preview: %v", err)
	}
	if _, err := st.ApplyAgentCredentialRotation(store.OperatorAgentCredentialRequest{
		MachineID: machineID, PreviewDigest: preview.PreviewDigest, Reason: "routine rotation",
		IdempotencyKey: key, RequestDigest: "sha256:" + key, Audit: store.AuditEntry{SourceAddr: "test"},
	}); err != nil {
		t.Fatalf("rotation apply: %v", err)
	}
}

// The machine plane end to end: the check-in carries the request, the Agent
// exchanges its current credential, the first request on the new one
// switches, and a revocation refuses every later request.
func TestAgentCredentialExchangeOverTheMachinePlane(t *testing.T) {
	f := newJobsFixture(t, "credential-machine")
	f.store.SetExpectations(&expect.Set{Configured: true})
	if err := f.store.PublishExpectationsPolicy(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	oldTok := f.machine.token
	now := time.Now().UTC().Truncate(time.Second)

	code, resp, body := credentialCheckin(t, f, oldTok, now, true)
	if code != http.StatusOK || resp.CredentialRotationRequested || strings.Contains(body, "credential_rotation_requested") {
		t.Fatalf("plain check-in status=%d flag=%v", code, resp.CredentialRotationRequested)
	}
	refused := requestJobAPI(t, f.mux, http.MethodPost, "/v1/agent/credential", oldTok,
		model.AgentCredentialRequest{SchemaVersion: model.SchemaVersion})
	assertAPIError(t, refused, http.StatusConflict, model.ErrCredentialRotationNotRequested)

	operatorRequestsRotation(t, f.store, f.machine.id, "hub-rotate-1")
	code, resp, _ = credentialCheckin(t, f, oldTok, now.Add(time.Minute), true)
	if code != http.StatusOK || !resp.CredentialRotationRequested {
		t.Fatalf("rotation check-in status=%d flag=%v", code, resp.CredentialRotationRequested)
	}
	badSchema := requestJobAPI(t, f.mux, http.MethodPost, "/v1/agent/credential", oldTok,
		model.AgentCredentialRequest{SchemaVersion: 99})
	assertAPIError(t, badSchema, http.StatusBadRequest, model.ErrBadSchemaVersion)

	exchanged := requestJobAPI(t, f.mux, http.MethodPost, "/v1/agent/credential", oldTok,
		model.AgentCredentialRequest{SchemaVersion: model.SchemaVersion})
	if exchanged.Code != http.StatusOK || exchanged.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("exchange status=%d cache=%q", exchanged.Code, exchanged.Header().Get("Cache-Control"))
	}
	var issued model.AgentCredentialResponse
	if err := json.Unmarshal(exchanged.Body.Bytes(), &issued); err != nil || issued.SchemaVersion != model.SchemaVersion ||
		issued.MachineID != f.machine.id || issued.AgentToken == "" || issued.AgentToken == oldTok {
		t.Fatalf("exchange receipt is wrong (schema=%d machine match=%v err=%v)",
			issued.SchemaVersion, issued.MachineID == f.machine.id, err)
	}
	newTok := issued.AgentToken

	// Still on the old credential until the Agent uses the new one.
	if code, resp, _ = credentialCheckin(t, f, oldTok, now.Add(2*time.Minute), true); code != http.StatusOK || !resp.CredentialRotationRequested {
		t.Fatalf("old credential check-in status=%d flag=%v", code, resp.CredentialRotationRequested)
	}
	if code, resp, _ = credentialCheckin(t, f, newTok, now.Add(3*time.Minute), true); code != http.StatusOK || resp.CredentialRotationRequested {
		t.Fatalf("new credential check-in status=%d flag=%v", code, resp.CredentialRotationRequested)
	}
	again := requestJobAPI(t, f.mux, http.MethodPost, "/v1/agent/credential", newTok,
		model.AgentCredentialRequest{SchemaVersion: model.SchemaVersion})
	assertAPIError(t, again, http.StatusConflict, model.ErrCredentialRotationNotRequested)
	if strings.Contains(again.Body.String(), newTok) || strings.Contains(refused.Body.String(), oldTok) {
		t.Fatal("an error body echoed a credential")
	}

	preview, err := f.store.PreviewAgentCredentialRevocation(f.machine.id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ApplyAgentCredentialRevocation(store.OperatorAgentCredentialRequest{
		MachineID: f.machine.id, ConfirmDisplayName: "credential-machine", PreviewDigest: preview.PreviewDigest,
		Reason: "lost laptop", IdempotencyKey: "hub-revoke-1", RequestDigest: "sha256:revoke",
		Audit: store.AuditEntry{SourceAddr: "test"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{oldTok, newTok} {
		code, _, body := credentialCheckin(t, f, tok, now.Add(4*time.Minute), true)
		if code != http.StatusUnauthorized || !strings.Contains(body, model.ErrUnauthorized) {
			t.Fatalf("revoked check-in status=%d", code)
		}
	}
}

// An older Agent that cannot write agent.json exchanges its current
// credential at every check-in. The Hub logs the first issue, stays quiet
// for an hour, then says how many it left out.
func TestAgentCredentialIssueLogsOneLinePerMachinePerHour(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })

	f := newJobsFixture(t, "credential-log")
	clock := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	hubNow = func() time.Time { return clock }
	operatorRequestsRotation(t, f.store, f.machine.id, "hub-rotate-log")
	exchange := func() {
		t.Helper()
		rec := requestJobAPI(t, f.mux, http.MethodPost, "/v1/agent/credential", f.machine.token,
			model.AgentCredentialRequest{SchemaVersion: model.SchemaVersion})
		if rec.Code != http.StatusOK {
			t.Fatalf("exchange status=%d body=%s", rec.Code, rec.Body.String())
		}
	}
	prefix := "issued a new agent credential machine=" + f.machine.id + ";"
	lines := func() []string {
		var out []string
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, prefix) {
				out = append(out, line)
			}
		}
		return out
	}

	exchange()
	for i := 1; i <= 3; i++ { // the Agent's next check-ins, a minute apart
		clock = clock.Add(time.Minute)
		exchange()
	}
	if got := lines(); len(got) != 1 || strings.Contains(got[0], "not logged") {
		t.Fatalf("four exchanges in an hour logged %d lines, want one plain line: %q", len(got), got)
	}

	clock = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	exchange()
	got := lines()
	if len(got) != 2 {
		t.Fatalf("an exchange an hour later logged %d lines in all, want 2: %q", len(got), got)
	}
	for _, want := range []string{"3 more issued since 2026-12-16T09:00:00Z were not logged",
		"usually cannot write agent.json"} {
		if !strings.Contains(got[1], want) {
			t.Fatalf("second line %q lacks %q", got[1], want)
		}
	}
	if strings.Contains(logs.String(), f.machine.token) {
		t.Fatal("the log carries the machine credential")
	}
}

func TestAgentCredentialIssueLogKeepsMachinesApart(t *testing.T) {
	var l agentCredentialIssueLog
	at := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	if l.line("m-a", at) == "" || l.line("m-b", at) == "" {
		t.Fatal("each machine's first issue gets a line")
	}
	if l.line("m-a", at.Add(59*time.Minute)) != "" {
		t.Fatal("a second issue within the hour got a line")
	}
	if line := l.line("m-b", at.Add(time.Hour)); line == "" || strings.Contains(line, "not logged") {
		t.Fatalf("m-b an hour later with nothing skipped = %q", line)
	}
	if line := l.line("m-a", at.Add(2*time.Hour)); !strings.Contains(line, "machine=m-a;") ||
		!strings.Contains(line, "1 more issued since 2026-12-16T09:00:00Z") {
		t.Fatalf("m-a two hours later = %q", line)
	}

	// The map forgets machines with nothing to report once it is large.
	for i := 0; i < 300; i++ {
		l.line(fmt.Sprintf("old-%d", i), at)
	}
	l.line("new", at.Add(3*time.Hour))
	if n := len(l.entries); n > 4 {
		t.Fatalf("after pruning the map still holds %d machines", n)
	}
}
