package state

import (
	"reflect"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/phrase"
)

func TestAIPolicyFindingRules(t *testing.T) {
	const (
		claude     = "claude-code/managed-settings"
		codex      = "codex/requirements"
		role       = "clawctl/ai-role"
		token      = "0123456789ab"
		unsafe     = "config|config.ai-file-unsafe|"
		unreadable = "config|config.ai-file-unreadable|"
		secret     = "config|config.ai-file-secret|"
		rejected   = "config|config.ai-policy-rejected|"
	)
	type wantFinding struct {
		key  string
		part phrase.Part
	}
	check := func(name string, a *AIPolicyFacts, want ...wantFinding) {
		t.Run(name, func(t *testing.T) {
			f := healthy()
			f.AIPolicy = a
			j := Derive(f)
			wantState := Online
			if len(want) > 0 {
				wantState = Degraded
			}
			if j.State != wantState {
				t.Errorf("state = %s, want %s", j.State, wantState)
			}
			var got []Finding
			for _, finding := range j.Findings {
				if finding.Kind == "config" && finding.Advisory {
					t.Errorf("advisory config finding %q", finding.Key())
				}
				if !finding.Advisory {
					got = append(got, finding)
				}
			}
			if len(got) != len(want) {
				t.Fatalf("findings = %+v, want %+v", got, want)
			}
			for i, finding := range got {
				if finding.Key() != want[i].key || finding.Severity != 2 || finding.Advisory {
					t.Errorf("finding %d = %+v, want non-advisory %q at severity 2", i, finding, want[i].key)
				}
				if parts, ok := ParseSentence(finding.Message); !ok || !reflect.DeepEqual(parts, []phrase.Part{want[i].part}) {
					t.Errorf("message %q parsed as %#v, want %#v", finding.Message, parts, want[i].part)
				}
			}
			if len(got) > 0 && j.Reason != got[0].Message {
				t.Errorf("reason = %q, want first AI message %q", j.Reason, got[0].Message)
			}
		})
	}

	check("nil", nil)
	for _, tc := range []struct {
		name    string
		managed bool
		file    AIFileFacts
		key     string
		code    phrase.Code
	}{
		{"symlink", true, AIFileFacts{FileID: claude, PathState: "symlink"}, unsafe + claude, "ai_file_symlink"},
		{"alias", true, AIFileFacts{FileID: claude, PathState: "alias"}, unsafe + claude, "ai_file_alias"},
		{"not regular", true, AIFileFacts{FileID: claude, PathState: "not_regular"}, unsafe + claude, "ai_file_not_regular"},
		{"too large", true, AIFileFacts{FileID: claude, PathState: "too_large"}, unsafe + claude, "ai_file_too_large"},
		{"unsafe permissions", true, AIFileFacts{FileID: claude, PathState: "unsafe_permissions"}, unsafe + claude, "ai_file_unsafe_permissions"},
		{"helper symlink", true, AIFileFacts{FileID: claude, PathState: "regular", Result: "symlink"}, unsafe + claude, "ai_file_symlink"},
		{"unsafe before unreadable", true, AIFileFacts{FileID: claude, PathState: "alias", Result: "write_failed"}, unsafe + claude, "ai_file_alias"},
		{"check before helper", true, AIFileFacts{FileID: claude, PathState: "alias", Result: "symlink"}, unsafe + claude, "ai_file_alias"},
		{"unsafe helper before read error", true, AIFileFacts{FileID: claude, PathState: "unreadable", Result: "alias"}, unsafe + claude, "ai_file_alias"},
		{"unreadable", true, AIFileFacts{FileID: claude, PathState: "unreadable"}, unreadable + claude, "ai_file_unreadable"},
		{"parse failed", true, AIFileFacts{FileID: claude, Content: "parse_failed"}, unreadable + claude, "ai_file_parse_failed"},
		{"helper unreadable", true, AIFileFacts{FileID: claude, Result: "unreadable"}, unreadable + claude, "ai_file_helper_unreadable"},
		{"helper parse failed", true, AIFileFacts{FileID: claude, Result: "parse_failed"}, unreadable + claude, "ai_file_parse_failed"},
		{"write failed", true, AIFileFacts{FileID: claude, Result: "write_failed"}, unreadable + claude, "ai_file_write_failed"},
		{"concurrent change", true, AIFileFacts{FileID: claude, Result: "concurrent_change"}, unreadable + claude, "ai_file_concurrent_change"},
		{"read before write", true, AIFileFacts{FileID: claude, PathState: "unreadable", Result: "write_failed"}, unreadable + claude, "ai_file_unreadable"},
		{"content before result", true, AIFileFacts{FileID: claude, Content: "parse_failed", Result: "unreadable"}, unreadable + claude, "ai_file_parse_failed"},
		{"role symlink", true, AIFileFacts{FileID: role, PathState: "symlink"}, unsafe + role, "ai_file_symlink"},
		{"codex symlink", true, AIFileFacts{FileID: codex, PathState: "symlink"}, "", ""},
		{"codex parse failed", true, AIFileFacts{FileID: codex, Content: "parse_failed"}, "", ""},
		{"codex credential", true, AIFileFacts{FileID: codex, Secret: "found", Token: token}, secret + codex + "@" + token, "ai_file_secret"},
		{"monitor symlink", false, AIFileFacts{FileID: claude, PathState: "symlink"}, "", ""},
		{"monitor credential", false, AIFileFacts{FileID: claude, Secret: "found", Token: token}, secret + claude + "@" + token, "ai_file_secret"},
		{"empty token", true, AIFileFacts{FileID: claude, Secret: "found"}, "", ""},
		{"unknown state", true, AIFileFacts{FileID: claude, PathState: "other", Result: "other"}, "", ""},
	} {
		a := &AIPolicyFacts{Managed: tc.managed, Files: []AIFileFacts{tc.file}}
		if tc.key == "" {
			check(tc.name, a)
		} else {
			check(tc.name, a, wantFinding{tc.key, phrase.P(tc.code, tc.file.FileID)})
		}
	}
	for _, reason := range model.AIPolicyRejectCodes {
		check("agent "+reason, &AIPolicyFacts{EnvelopeRejected: reason},
			wantFinding{rejected + "envelope", phrase.P(phrase.Code("ai_agent_rejected_" + reason))})
		check("helper "+reason, &AIPolicyFacts{HelperRejected: reason},
			wantFinding{rejected + "helper", phrase.P(phrase.Code("ai_helper_rejected_" + reason))})
	}
	check("helper config", &AIPolicyFacts{HelperRejected: "config_invalid"},
		wantFinding{rejected + "helper", phrase.P("ai_helper_rejected_config_invalid")})
	check("unknown agent code", &AIPolicyFacts{EnvelopeRejected: "other"})
	check("agent config", &AIPolicyFacts{EnvelopeRejected: "config_invalid"})
	check("unknown helper code", &AIPolicyFacts{HelperRejected: "other"})
	check("order", &AIPolicyFacts{
		Managed: true, EnvelopeRejected: "key_mismatch", HelperRejected: "expired",
		Files: []AIFileFacts{{FileID: claude, PathState: "symlink", Secret: "found", Token: token}},
	},
		wantFinding{rejected + "envelope", phrase.P("ai_agent_rejected_key_mismatch")},
		wantFinding{rejected + "helper", phrase.P("ai_helper_rejected_expired")},
		wantFinding{unsafe + claude, phrase.P("ai_file_symlink", claude)},
		wantFinding{secret + claude + "@" + token, phrase.P("ai_file_secret", claude)},
	)
}

func TestAIPolicyFindingLead(t *testing.T) {
	f := healthy()
	f.AIPolicy = &AIPolicyFacts{EnvelopeRejected: "key_mismatch"}
	check := func(want ...string) {
		t.Helper()
		j := Derive(f)
		var findings []Finding
		for _, finding := range j.Findings {
			if !finding.Advisory {
				findings = append(findings, finding)
			}
		}
		if len(findings) != len(want) {
			t.Fatalf("findings = %+v, want %v", findings, want)
		}
		for i, key := range want {
			if findings[i].Key() != key {
				t.Errorf("finding %d = %q, want %q", i, findings[i].Key(), key)
			}
		}
		if j.Reason != findings[0].Message {
			t.Errorf("reason = %q, want first finding %q", j.Reason, findings[0].Message)
		}
	}
	const ai = "config|config.ai-policy-rejected|envelope"
	check(ai)
	f.Credentials = []CredFact{{Provider: "sample", Status: "expired", Source: "agy"}}
	check("credential|credential.health|sample", ai)
	// Same severity: the credential finding comes first and keeps the reason.
	f.Credentials = []CredFact{{Provider: "sample", Status: "expires_soon"}}
	check("credential|credential.health|sample", ai)
}
