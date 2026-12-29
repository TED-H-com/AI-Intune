package scriptcatalog

import (
	"encoding/json"
	"testing"
)

func storedSpecForTest(t *testing.T, e Entry, mode string) Spec {
	t.Helper()
	return Spec{Kind: Kind, ExecutionMode: mode, ScriptID: e.ID, ScriptSHA256: e.SHA256, Args: json.RawMessage(`{}`)}
}

func agentJobForTest(t *testing.T, e Entry, spec Spec) AgentJob {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	return AgentJob{ResourceKind: Kind, ResourceID: e.ID, Spec: raw, ExecutionTimeout: e.DefaultTimeout,
		Irreversible: e.ID == "disk-approved-delete-v1" || e.ID == "disk-quarantine-expire-v1"}
}

// Every catalog script, stored the way the Hub stores it (with the approved
// mode), must pass the Agent check after the Hub's wire projection.
func TestAgentWireSpecPassesAgentCheckForEveryScript(t *testing.T) {
	entries := List()
	if len(entries) == 0 {
		t.Fatal("empty catalog")
	}
	disk := 0
	for _, e := range entries {
		if IsDisk(e.ID) {
			disk++
		}
		wire := AgentWireSpec(storedSpecForTest(t, e, e.Mode))
		if IsDisk(e.ID) && wire.ExecutionMode != e.Mode {
			t.Fatalf("%s: disk script lost execution_mode %q on the wire", e.ID, e.Mode)
		}
		if !IsDisk(e.ID) && wire.ExecutionMode != "" {
			t.Fatalf("%s: non-disk script keeps execution_mode on the wire", e.ID)
		}
		if len(e.AllowedOS) == 0 {
			t.Fatalf("%s: no allowed OS", e.ID)
		}
		for _, goos := range e.AllowedOS {
			got, entry, ok := CheckAgentJob(agentJobForTest(t, e, wire), goos)
			if !ok || got.ScriptID != e.ID || entry.ID != e.ID {
				t.Fatalf("%s on %s: Agent refuses the delivered spec", e.ID, goos)
			}
		}
	}
	if disk < 7 {
		t.Fatalf("disk scripts in catalog = %d, want at least 7", disk)
	}
}

func TestCheckAgentJobRefusesDiskScriptWithoutApprovedMode(t *testing.T) {
	for _, e := range List() {
		if !IsDisk(e.ID) {
			continue
		}
		other := "read"
		if e.Mode == "read" {
			other = "write"
		}
		for _, mode := range []string{"", other} {
			if _, _, ok := CheckAgentJob(agentJobForTest(t, e, storedSpecForTest(t, e, mode)), "linux"); ok {
				t.Fatalf("%s: Agent accepts execution_mode %q, catalog mode is %q", e.ID, mode, e.Mode)
			}
		}
	}
}

func TestCheckAgentJobRefusesIdentityMismatch(t *testing.T) {
	e, ok := Lookup("fleet-probe-v1")
	if !ok {
		t.Fatal("missing fleet-probe-v1")
	}
	base := agentJobForTest(t, e, AgentWireSpec(storedSpecForTest(t, e, e.Mode)))
	if _, _, ok := CheckAgentJob(base, "linux"); !ok {
		t.Fatal("base job refused")
	}
	cases := map[string]func(j *AgentJob){
		"resource kind":     func(j *AgentJob) { j.ResourceKind = "openclaw" },
		"resource id":       func(j *AgentJob) { j.ResourceID = "disk-safe-preview-v2" },
		"timeout zero":      func(j *AgentJob) { j.ExecutionTimeout = 0 },
		"timeout above max": func(j *AgentJob) { j.ExecutionTimeout = e.MaxTimeout + 1 },
		"irreversible":      func(j *AgentJob) { j.Irreversible = true },
		"unknown field": func(j *AgentJob) {
			j.Spec = []byte(`{"kind":"script_v1","script_id":"fleet-probe-v1","script_sha256":"` + e.SHA256 + `","args":{},"extra":1}`)
		},
		"script hash": func(j *AgentJob) {
			j.Spec = []byte(`{"kind":"script_v1","script_id":"fleet-probe-v1","script_sha256":"` + Digest(nil) + `","args":{}}`)
		},
	}
	for name, mutate := range cases {
		j := base
		mutate(&j)
		if _, _, ok := CheckAgentJob(j, "linux"); ok {
			t.Fatalf("%s: mismatch accepted", name)
		}
	}
	if _, _, ok := CheckAgentJob(base, "windows"); ok {
		t.Fatal("linux-only script accepted on windows")
	}
}
