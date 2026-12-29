package main

import (
	"context"
	"net/http"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// An agent's sign-in result carries the CLI's exit status to the Hub; a
// result from an older agent without the field keeps the status unknown.
func TestAgentSigninResultCarriesTheExitStatus(t *testing.T) {
	f := newJobsFixture(t, "signin-exit-machine")
	sessions := map[string]string{}
	for _, cli := range []string{"claude", "codex"} {
		v, err := f.store.StartSignin(context.Background(), f.machine.id, cli, 1, store.AuditEntry{})
		if err != nil {
			t.Fatal(err)
		}
		sessions[cli] = v.ID
	}
	f.store.SigninCommands(f.machine.id)
	for cli, body := range map[string]map[string]any{
		"claude": {"id": sessions["claude"], "state": "failed", "reason": "exit_failed", "exit_status": 3},
		"codex":  {"id": sessions["codex"], "state": "failed", "reason": "exit_failed"},
	} {
		if result := requestJobAPI(t, f.mux, "POST", "/v1/agent/signins", f.machine.token, body); result.Code != http.StatusNoContent {
			t.Fatalf("%s: status=%d %s", cli, result.Code, result.Body.String())
		}
	}
	got, err := f.store.SigninSessions()
	if err != nil || len(got) != 2 {
		t.Fatalf("sessions %#v: %v", got, err)
	}
	for _, v := range got {
		switch v.CLI {
		case "claude":
			if v.ExitStatus == nil || *v.ExitStatus != 3 || v.Reason != store.SigninExitFailedReason {
				t.Fatalf("claude session %#v, exit status %v", v, v.ExitStatus)
			}
		case "codex":
			if v.ExitStatus != nil || v.Reason != store.SigninExitFailedReason {
				t.Fatalf("codex session %#v", v)
			}
		}
	}
}
