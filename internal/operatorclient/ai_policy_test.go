package operatorclient

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestAIPolicyStrictResponses(t *testing.T) {
	for _, raw := range []string{
		`{"machines":[],"extra":true}`,
		`{"machines":[],"machines":[]}`,
		`{"Machines":[]}`,
		`{"machines":[{"machine_id":"m","display_name":"m","effective":{"role":"","revision":0,"digest":"","source":"none","scope_id":"","assignment_revision":0},"delivered":{"state":"other"}}]}`,
		`{"machines":[{"machine_id":"m","display_name":"m","effective":{"role":"","revision":0,"digest":"","source":"none","scope_id":"","assignment_revision":0},"delivered":{"state":"none","extra":true}}]}`,
	} {
		if _, err := complianceClientServer(t, json.RawMessage(raw)).AIPolicyReport(t.Context(), ""); err == nil {
			t.Fatal("invalid policy report accepted")
		}
	}
	if _, err := complianceClientServer(t, json.RawMessage(`{"signing":{"state":"configured","public_key":"invalid"},"roles":[],"assignments":[]}`)).AIRoles(t.Context()); err == nil {
		t.Fatal("invalid signing state accepted")
	}
}

func TestAIFileRestoreStrictResponses(t *testing.T) {
	for _, raw := range []string{
		`{"restores":[],"extra":true}`,
		`{"restores":[],"restores":[]}`,
		`{"Restores":[]}`,
		`{"restores":null}`,
		`{"restores":[{"machine_id":"m","outcome":"bogus"}]}`,
	} {
		if _, err := complianceClientServer(t, json.RawMessage(raw)).AIFileRestores(t.Context(), "m"); err == nil {
			t.Fatal("invalid restore history accepted")
		}
	}
	if _, err := complianceClientServer(t, json.RawMessage(`{"restores":[]}`)).AIFileRestores(t.Context(), "m"); err != nil {
		t.Fatal(err)
	}
}

func aiClientMachine() store.AIMachineReport {
	digest := "sha256:" + strings.Repeat("a", 64)
	return store.AIMachineReport{
		MachineID: "m", DisplayName: "box",
		Effective: store.EffectiveAIRole{Role: "client", Revision: 1, Digest: digest, Source: "machine", ScopeID: "m", AssignmentRevision: 1},
		Delivered: store.AIReceipt{State: "delivered"},
		Applied:   store.AIReceipt{State: "applied"},
		Checked:   store.AIReceipt{State: "problem"},
		Helper:    store.AIHelperReport{State: "applied", Version: "1.2.3", ObservedAt: "2026-12-10T13:15:00Z"},
		Files: []store.AIFileReport{
			{FileID: "claude-code/managed-settings", Result: "applied", Authority: "created",
				PathState: "regular", Content: "drifted", Drift: []string{"mcp_added", "key_missing"},
				Secret: "found", SecretCategories: []string{"private_key", "jwt"}},
			{FileID: "codex/requirements", PathState: "absent", Content: "not_enforced", Secret: "not_checked"},
			{FileID: "clawctl/ai-role", Result: "adopted", Authority: "taken_over", PathState: "regular", Content: "matches", Secret: "none"},
		},
		Latest: &store.AIPolicyIssue{Revision: 1, IssuedAt: "2026-12-10T13:14:00Z", ExpiresAt: "2026-12-17T13:14:00Z", Execution: "managed", Digest: digest},
	}
}

func TestAIPolicyValidReport(t *testing.T) {
	read := func(machine string, m store.AIMachineReport) {
		t.Helper()
		body := store.AIPolicyReport{Machines: []store.AIMachineReport{m}}
		got, err := complianceClientServer(t, body).AIPolicyReport(t.Context(), machine)
		if err != nil || !reflect.DeepEqual(got, body) {
			t.Fatalf("valid AI policy report did not round trip: %v", err)
		}
	}
	m := aiClientMachine()
	read("m", m)
	m.Delivered = store.AIReceipt{State: "rejected", Error: "expired"}
	m.Applied = store.AIReceipt{State: "rejected", Error: "config_invalid"}
	m.Helper.State, m.Helper.Error = "rejected", "config_invalid"
	read("m", m)

	m = aiClientMachine()
	m.Latest, m.Files = nil, nil
	m.Checked.State, m.InEffect = "matches", true
	read("", m)
	m.InEffect = false
	for _, r := range []store.AIReceipt{
		{State: "problem", Error: "partial"}, {State: "problem", Error: "status_unreadable"},
		{State: "rejected", Error: "machine_mismatch"}, {State: "rejected", Error: "inbox_unsafe"}, {State: "helper_not_installed"},
		{State: "disabled"}, {State: "expired"}, {State: "monitor_only"},
	} {
		m.Applied = r
		read("", m)
	}
	m.Delivered, m.Applied, m.Checked = store.AIReceipt{State: "none"}, store.AIReceipt{State: "none"}, store.AIReceipt{State: "none"}
	m.Helper = store.AIHelperReport{State: "unreported"}
	read("m", m)
}

func TestAIPolicyInvalidReport(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*store.AIMachineReport)
	}{
		{"delivered state", func(m *store.AIMachineReport) { m.Delivered.State = "other" }},
		{"delivered error", func(m *store.AIMachineReport) { m.Delivered.Error = "expired" }},
		{"delivery rejection", func(m *store.AIMachineReport) {
			m.Delivered = store.AIReceipt{State: "rejected", Error: "config_invalid"}
		}},
		{"delivery inbox rejection", func(m *store.AIMachineReport) {
			m.Delivered = store.AIReceipt{State: "rejected", Error: "inbox_unsafe"}
		}},
		{"applied state", func(m *store.AIMachineReport) { m.Applied.State = "other" }},
		{"applied error", func(m *store.AIMachineReport) { m.Applied.Error = "partial" }},
		{"rejection without code", func(m *store.AIMachineReport) { m.Applied.State = "rejected" }},
		{"rejection code", func(m *store.AIMachineReport) {
			m.Applied = store.AIReceipt{State: "rejected", Error: "partial"}
		}},
		{"problem without code", func(m *store.AIMachineReport) { m.Applied.State = "problem" }},
		{"problem code", func(m *store.AIMachineReport) {
			m.Applied = store.AIReceipt{State: "problem", Error: "expired"}
		}},
		{"checked state", func(m *store.AIMachineReport) { m.Checked.State = "other" }},
		{"checked error", func(m *store.AIMachineReport) { m.Checked.Error = "partial" }},
		{"effect without delivery", func(m *store.AIMachineReport) {
			m.InEffect, m.Checked.State, m.Delivered.State = true, "matches", "pending"
		}},
		{"effect without apply", func(m *store.AIMachineReport) {
			m.InEffect, m.Checked.State, m.Applied.State = true, "matches", "disabled"
		}},
		{"effect without match", func(m *store.AIMachineReport) { m.InEffect = true }},
		{"helper state", func(m *store.AIMachineReport) { m.Helper.State, m.Helper.Version = "other", "" }},
		{"version without status", func(m *store.AIMachineReport) { m.Helper.State = "status_unavailable" }},
		{"version control", func(m *store.AIMachineReport) { m.Helper.Version = "v\n1" }},
		{"version too long", func(m *store.AIMachineReport) { m.Helper.Version = strings.Repeat("a", 65) }},
		{"helper error", func(m *store.AIMachineReport) { m.Helper.Error = "key_mismatch" }},
		{"unreported with time", func(m *store.AIMachineReport) { m.Helper.State, m.Helper.Version = "unreported", "" }},
		{"missing time", func(m *store.AIMachineReport) { m.Helper.ObservedAt = "" }},
		{"invalid time", func(m *store.AIMachineReport) { m.Helper.ObservedAt = "yesterday" }},
		{"non UTC time", func(m *store.AIMachineReport) { m.Helper.ObservedAt = "2026-12-10T13:15:00+01:00" }},
		{"missing files", func(m *store.AIMachineReport) { m.Files = nil }},
		{"files for none", func(m *store.AIMachineReport) { m.Delivered.State = "none" }},
		{"file count", func(m *store.AIMachineReport) { m.Files = m.Files[:2] }},
		{"file order", func(m *store.AIMachineReport) { m.Files[0], m.Files[2] = m.Files[2], m.Files[0] }},
		{"file id", func(m *store.AIMachineReport) { m.Files[1].FileID = "other" }},
		{"file result", func(m *store.AIMachineReport) { m.Files[0].Result = "other" }},
		{"codex result", func(m *store.AIMachineReport) { m.Files[1].Result = "applied" }},
		{"authority", func(m *store.AIMachineReport) { m.Files[0].Authority = "other" }},
		{"authority without result", func(m *store.AIMachineReport) { m.Files[0].Result = "" }},
		{"path state", func(m *store.AIMachineReport) { m.Files[0].PathState = "other" }},
		{"missing content", func(m *store.AIMachineReport) { m.Files[1].Content = "" }},
		{"content state", func(m *store.AIMachineReport) { m.Files[2].Content = "other" }},
		{"content of another file", func(m *store.AIMachineReport) { m.Files[0].Content = "not_enforced" }},
		{"content of another path state", func(m *store.AIMachineReport) { m.Files[2].Content = "absent" }},
		{"unchecked content of an unknown path state", func(m *store.AIMachineReport) {
			m.Files[2].PathState, m.Files[2].Content, m.Files[2].Secret = "other", "not_checked", "not_checked"
		}},
		{"content without path", func(m *store.AIMachineReport) { m.Files[1].PathState, m.Files[1].Secret = "", "" }},
		{"drift category", func(m *store.AIMachineReport) { m.Files[0].Drift[1] = "other" }},
		{"secret state", func(m *store.AIMachineReport) { m.Files[1].Secret = "other" }},
		{"missing secret", func(m *store.AIMachineReport) { m.Files[1].Secret = "" }},
		{"secret without path", func(m *store.AIMachineReport) { m.Files[1].PathState, m.Files[1].Content = "", "" }},
		{"secret category", func(m *store.AIMachineReport) { m.Files[0].SecretCategories[1] = "other" }},
		{"category without found", func(m *store.AIMachineReport) { m.Files[0].Secret = "none" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := aiClientMachine()
			tc.change(&m)
			body := store.AIPolicyReport{Machines: []store.AIMachineReport{m}}
			if _, err := complianceClientServer(t, body).AIPolicyReport(t.Context(), "m"); err == nil {
				t.Fatal("invalid machine report accepted")
			}
		})
	}
	t.Run("fleet files", func(t *testing.T) {
		m := aiClientMachine()
		m.Latest = nil
		body := store.AIPolicyReport{Machines: []store.AIMachineReport{m}}
		if _, err := complianceClientServer(t, body).AIPolicyReport(t.Context(), ""); err == nil {
			t.Fatal("fleet report with files accepted")
		}
	})
}
