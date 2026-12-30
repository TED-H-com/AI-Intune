package model

import (
	"encoding/json"
	"strings"
	"testing"
)

func aiTestStatus() AIHelperStatus {
	return AIHelperStatus{
		Schema: "ai-policy-status/v2", HelperVersion: "v0.3.0", State: "applied", Enabled: true,
		KeyID: "aip1-0123456789abcdef", MachineID: "m1", IssueRevision: 1767000000000,
		EnvelopeDigest: "sha256:" + strings.Repeat("a", 64), CheckedAt: "2026-12-29T10:00:00Z",
		Files: []AIHelperFile{
			{FileID: "claude-code/managed-settings", Result: "applied", Authority: "created", Version: "ver:" + strings.Repeat("0", 32)},
			{FileID: "clawctl/ai-role", Result: "applied", Authority: "taken_over", Version: "absent"},
		},
	}
}

func TestAIPolicyApplyValid(t *testing.T) {
	status := aiTestStatus()
	cases := []struct {
		name string
		a    AIPolicyApply
		want bool
	}{
		{"not installed", AIPolicyApply{Helper: AIHelperNotInstalled}, true},
		{"installed with status", AIPolicyApply{Helper: AIHelperInstalled, Status: &status}, true},
		{"unusable config with status", AIPolicyApply{Helper: AIHelperConfigUnusable, Status: &status}, true},
		{"installed without status file", AIPolicyApply{Helper: AIHelperInstalled, StatusState: "absent"}, true},
		{"unsafe status file", AIPolicyApply{Helper: AIHelperInstalled, StatusState: "unsafe_permissions"}, true},
		{"undecodable status", AIPolicyApply{Helper: AIHelperConfigUnusable, StatusState: "invalid"}, true},
		{"unknown helper", AIPolicyApply{Helper: "missing"}, false},
		{"empty", AIPolicyApply{}, false},
		{"not installed with status", AIPolicyApply{Helper: AIHelperNotInstalled, Status: &status}, false},
		{"not installed with state", AIPolicyApply{Helper: AIHelperNotInstalled, StatusState: "absent"}, false},
		{"installed with neither", AIPolicyApply{Helper: AIHelperInstalled}, false},
		{"installed with both", AIPolicyApply{Helper: AIHelperInstalled, Status: &status, StatusState: "absent"}, false},
		{"regular is not a failure state", AIPolicyApply{Helper: AIHelperInstalled, StatusState: "regular"}, false},
		{"unknown status state", AIPolicyApply{Helper: AIHelperInstalled, StatusState: "gone"}, false},
	}
	for _, c := range cases {
		if got := c.a.Valid(); got != c.want {
			t.Errorf("%s: Valid() = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestAIHelperStatusValid(t *testing.T) {
	other := "sha256:" + strings.Repeat("b", 64)
	cases := []struct {
		name   string
		change func(*AIHelperStatus)
		want   bool
	}{
		{"applied", func(*AIHelperStatus) {}, true},
		{"partial", func(s *AIHelperStatus) { s.State = "partial"; s.Files[0].Result = "takeover_required" }, true},
		{"no bundle", func(s *AIHelperStatus) { s.State, s.IssueRevision, s.EnvelopeDigest, s.Files = "no_bundle", 0, "", nil }, true},
		{"rejected", func(s *AIHelperStatus) {
			s.State, s.Error, s.RejectedDigest, s.Files = "rejected", "signature_invalid", other, nil
		}, true},
		{"rejected config", func(s *AIHelperStatus) {
			s.State, s.Error, s.KeyID, s.MachineID, s.IssueRevision, s.EnvelopeDigest, s.Files = "rejected", "config_invalid", "", "", 0, "", nil
		}, true},
		{"rejected inbox", func(s *AIHelperStatus) { s.State, s.Error, s.Files = "rejected", "inbox_unsafe", nil }, true},
		{"disabled", func(s *AIHelperStatus) { s.State, s.Enabled, s.Files = "disabled", false, []AIHelperFile{} }, true},
		{"no authority", func(s *AIHelperStatus) { s.Files[0].Authority, s.Files[0].Result = "", "out_of_date" }, true},
		{"schema", func(s *AIHelperStatus) { s.Schema = "ai-policy-status/v1" }, false},
		{"no version", func(s *AIHelperStatus) { s.HelperVersion = "" }, false},
		{"version control byte", func(s *AIHelperStatus) { s.HelperVersion = "v1\n" }, false},
		{"long version", func(s *AIHelperStatus) { s.HelperVersion = strings.Repeat("1", 65) }, false},
		{"unknown state", func(s *AIHelperStatus) { s.State = "done" }, false},
		{"error when applied", func(s *AIHelperStatus) { s.Error = "expired" }, false},
		{"rejected digest when applied", func(s *AIHelperStatus) { s.RejectedDigest = other }, false},
		{"rejected without code", func(s *AIHelperStatus) { s.State, s.Files = "rejected", nil }, false},
		{"rejected unknown code", func(s *AIHelperStatus) { s.State, s.Error, s.Files = "rejected", "boom", nil }, false},
		{"rejected with files", func(s *AIHelperStatus) { s.State, s.Error = "rejected", "role_invalid" }, false},
		{"disabled with files", func(s *AIHelperStatus) { s.State = "disabled" }, false},
		{"no bundle with files", func(s *AIHelperStatus) { s.State, s.IssueRevision, s.EnvelopeDigest = "no_bundle", 0, "" }, false},
		{"key id", func(s *AIHelperStatus) { s.KeyID = "aip1-XYZ" }, false},
		{"machine id", func(s *AIHelperStatus) { s.MachineID = "-m" }, false},
		{"revision without digest", func(s *AIHelperStatus) { s.EnvelopeDigest = "" }, false},
		{"digest without revision", func(s *AIHelperStatus) { s.IssueRevision = 0 }, false},
		{"negative revision", func(s *AIHelperStatus) { s.IssueRevision = -1 }, false},
		{"digest form", func(s *AIHelperStatus) { s.EnvelopeDigest = "sha256:abc" }, false},
		{"rejected digest form", func(s *AIHelperStatus) {
			s.State, s.Error, s.RejectedDigest, s.Files = "rejected", "role_invalid", "x", nil
		}, false},
		{"time zone", func(s *AIHelperStatus) { s.CheckedAt = "2026-12-29T10:00:00+01:00" }, false},
		{"fractional time", func(s *AIHelperStatus) { s.CheckedAt = "2026-12-29T10:00:00.5Z" }, false},
		{"no time", func(s *AIHelperStatus) { s.CheckedAt = "" }, false},
		{"verify-only file", func(s *AIHelperStatus) { s.Files[0].FileID = "codex/requirements" }, false},
		{"unknown file", func(s *AIHelperStatus) { s.Files[0].FileID = "x/y" }, false},
		{"repeated file", func(s *AIHelperStatus) { s.Files[1].FileID = s.Files[0].FileID }, false},
		{"unknown result", func(s *AIHelperStatus) { s.Files[0].Result = "created" }, false},
		{"unknown authority", func(s *AIHelperStatus) { s.Files[0].Authority = "owner" }, false},
		{"version form", func(s *AIHelperStatus) { s.Files[0].Version = "ver:00" }, false},
	}
	for _, c := range cases {
		s := aiTestStatus()
		c.change(&s)
		if got := s.Valid(); got != c.want {
			t.Errorf("%s: Valid() = %v, want %v", c.name, got, c.want)
		}
	}
}

func aiTestCheck() AIFileCheck {
	token := "ct:" + strings.Repeat("c", 24)
	return AIFileCheck{
		Schema: "ai-file-check/v1", RulesetVersion: "ai-file-rules/1", IssueRevision: 1767000000000,
		EnvelopeDigest: "sha256:" + strings.Repeat("a", 64),
		Files: []AIFileCheckFile{
			{FileID: "claude-code/managed-settings", PathState: "regular", CheckToken: token, Content: "drifted",
				Drift:  &AIFileDrift{Categories: []string{"mcp_added", "key_missing"}, Count: 3},
				Secret: AIFileSecret{Status: "found", Categories: []string{"token_prefix", "jwt"}, Count: 2}},
			{FileID: "codex/requirements", PathState: "absent", Content: "not_enforced", Secret: AIFileSecret{Status: "not_checked"}},
			{FileID: "clawctl/ai-role", PathState: "regular", CheckToken: token, Content: "format_only", Secret: AIFileSecret{Status: "none"}},
		},
	}
}

func TestAIFileCheckValid(t *testing.T) {
	cases := []struct {
		name   string
		change func(*AIFileCheck)
		want   bool
	}{
		{"report", func(*AIFileCheck) {}, true},
		{"absent owned file", func(c *AIFileCheck) {
			c.Files[0] = AIFileCheckFile{FileID: c.Files[0].FileID, PathState: "absent", Content: "absent", Secret: AIFileSecret{Status: "not_checked"}}
		}, true},
		{"revoked and absent", func(c *AIFileCheck) {
			c.Files[2] = AIFileCheckFile{FileID: c.Files[2].FileID, PathState: "absent", Content: "matches", Secret: AIFileSecret{Status: "not_checked"}}
		}, true},
		{"symlink", func(c *AIFileCheck) {
			c.Files[0] = AIFileCheckFile{FileID: c.Files[0].FileID, PathState: "symlink", Content: "not_checked", Secret: AIFileSecret{Status: "not_checked"}}
		}, true},
		{"codex unsupported", func(c *AIFileCheck) { c.Files[1].Content = "unsupported" }, true},
		{"codex syntax", func(c *AIFileCheck) {
			c.Files[1].PathState, c.Files[1].CheckToken, c.Files[1].Content, c.Files[1].Secret.Status = "regular", c.Files[0].CheckToken, "unsupported_syntax", "none"
		}, true},
		{"schema", func(c *AIFileCheck) { c.Schema = "ai-file-check/v2" }, false},
		{"ruleset", func(c *AIFileCheck) { c.RulesetVersion = "ai-file-rules/2" }, false},
		{"no revision", func(c *AIFileCheck) { c.IssueRevision = 0 }, false},
		{"digest", func(c *AIFileCheck) { c.EnvelopeDigest = "" }, false},
		{"missing file", func(c *AIFileCheck) { c.Files = c.Files[:2] }, false},
		{"order", func(c *AIFileCheck) { c.Files[0], c.Files[2] = c.Files[2], c.Files[0] }, false},
		{"path state", func(c *AIFileCheck) { c.Files[1].PathState = "missing" }, false},
		{"token for absent", func(c *AIFileCheck) { c.Files[1].CheckToken = c.Files[0].CheckToken }, false},
		{"no token for regular", func(c *AIFileCheck) { c.Files[2].CheckToken = "" }, false},
		{"token form", func(c *AIFileCheck) { c.Files[2].CheckToken = "ct:abc" }, false},
		{"absent content for regular", func(c *AIFileCheck) { c.Files[2].Content = "absent" }, false},
		{"format only for owned keys", func(c *AIFileCheck) { c.Files[0].Content, c.Files[0].Drift = "format_only", nil }, false},
		{"not enforced for role", func(c *AIFileCheck) { c.Files[2].Content = "not_enforced" }, false},
		{"absent codex matches", func(c *AIFileCheck) { c.Files[1].Content = "matches" }, false},
		{"absent not checked", func(c *AIFileCheck) {
			c.Files[0] = AIFileCheckFile{FileID: c.Files[0].FileID, PathState: "absent", Content: "not_checked", Secret: AIFileSecret{Status: "not_checked"}}
		}, false},
		{"checked symlink", func(c *AIFileCheck) {
			c.Files[0] = AIFileCheckFile{FileID: c.Files[0].FileID, PathState: "symlink", Content: "absent", Secret: AIFileSecret{Status: "not_checked"}}
		}, false},
		{"drift missing", func(c *AIFileCheck) { c.Files[0].Drift = nil }, false},
		{"drift on role file", func(c *AIFileCheck) {
			c.Files[2].Content, c.Files[2].Drift = "drifted", &AIFileDrift{Categories: []string{"mcp_added"}, Count: 1}
		}, false},
		{"drift when matching", func(c *AIFileCheck) { c.Files[0].Content = "matches" }, false},
		{"drift order", func(c *AIFileCheck) { c.Files[0].Drift.Categories = []string{"key_missing", "mcp_added"} }, false},
		{"drift repeat", func(c *AIFileCheck) { c.Files[0].Drift.Categories = []string{"mcp_added", "mcp_added"} }, false},
		{"drift empty", func(c *AIFileCheck) { c.Files[0].Drift.Categories = []string{} }, false},
		{"drift count", func(c *AIFileCheck) { c.Files[0].Drift.Count = 1 }, false},
		{"drift category", func(c *AIFileCheck) { c.Files[0].Drift.Categories = []string{"renamed"} }, false},
		{"secret status", func(c *AIFileCheck) { c.Files[0].Secret.Status = "failed" }, false},
		{"secret order", func(c *AIFileCheck) { c.Files[0].Secret.Categories = []string{"jwt", "token_prefix"} }, false},
		{"secret count", func(c *AIFileCheck) { c.Files[0].Secret.Count = 1 }, false},
		{"secret none with count", func(c *AIFileCheck) { c.Files[2].Secret.Count = 1 }, false},
		{"secret none with categories", func(c *AIFileCheck) { c.Files[2].Secret.Categories = []string{"jwt"} }, false},
		{"secret found when absent", func(c *AIFileCheck) {
			c.Files[1].Secret = AIFileSecret{Status: "found", Categories: []string{"jwt"}, Count: 1}
		}, false},
		{"secret checked when absent", func(c *AIFileCheck) { c.Files[1].Secret.Status = "none" }, false},
		{"secret not checked when regular", func(c *AIFileCheck) { c.Files[2].Secret.Status = "not_checked" }, false},
	}
	for _, c := range cases {
		check := aiTestCheck()
		c.change(&check)
		if got := check.Valid(); got != c.want {
			t.Errorf("%s: Valid() = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestAIObservationWire(t *testing.T) {
	b, err := json.Marshal(ObservationBatch{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "ai_policy_apply") || strings.Contains(string(b), "ai_file_check") {
		t.Fatalf("a batch without AI policy observations carries them: %s", b)
	}
	b, err = json.Marshal(AIPolicyApply{Helper: AIHelperNotInstalled})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"helper":"not_installed"}` {
		t.Fatalf("not installed: %s", b)
	}
	b, err = json.Marshal(AIFileSecret{Status: "none"})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"status":"none"}` {
		t.Fatalf("secret none: %s", b)
	}
	// The helper writes every top-level field; the relay keeps them all.
	b, err = json.Marshal(AIHelperStatus{Files: []AIHelperFile{}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema":"","helper_version":"","state":"","error":"","enabled":false,"key_id":"","machine_id":"",` +
		`"issue_revision":0,"envelope_digest":"","rejected_digest":"","checked_at":"","files":[]}`
	if string(b) != want {
		t.Fatalf("status fields:\n got %s\nwant %s", b, want)
	}
}
