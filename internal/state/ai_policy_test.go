package state

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/phrase"
)

func TestAIFileSentencesMatchFindings(t *testing.T) {
	check := func(managed bool, f AIFileFacts) {
		if f.Secret == "found" {
			f.Token = "0123456789ab"
		}
		findings := aiPolicyFindings(&AIPolicyFacts{Managed: managed, Files: []AIFileFacts{f}})
		codes := AIFileSentences(managed, f)
		if len(findings) != len(codes) {
			t.Fatalf("managed=%t file=%+v: findings=%+v sentences=%v", managed, f, findings, codes)
		}
		for i, code := range codes {
			if want := say(phrase.P(code, f.FileID)); findings[i].Message != want {
				t.Fatalf("managed=%t file=%+v: finding %d = %q, want %q", managed, f, i, findings[i].Message, want)
			}
		}
	}
	for _, managed := range []bool{false, true} {
		for _, id := range model.AIFileIDs {
			for _, path := range append([]string{""}, model.AIPathStates...) {
				for _, content := range []string{"", "matches", "drifted", "parse_failed"} {
					for _, result := range []string{"", "applied", "symlink", "unreadable", "parse_failed", "write_failed", "concurrent_change", "takeover_required", "drifted"} {
						for _, secret := range []string{"", "none", "found"} {
							check(managed, AIFileFacts{FileID: id, PathState: path, Content: content, Result: result, Secret: secret})
						}
					}
				}
			}
		}
	}
}

func TestAIFileRestoreFindings(t *testing.T) {
	for _, tc := range []struct {
		file AIFileFacts
		code string
		part phrase.Code
	}{
		{AIFileFacts{PathState: "symlink", Result: "takeover_required"}, "config.ai-file-unsafe", "ai_file_symlink"},
		{AIFileFacts{PathState: "unreadable", Result: "drifted"}, "config.ai-file-unreadable", "ai_file_unreadable"},
		{AIFileFacts{Content: "parse_failed", Result: "takeover_required"}, "config.ai-file-unreadable", "ai_file_parse_failed"},
		{AIFileFacts{Content: "drifted", Result: "write_failed"}, "config.ai-file-unreadable", "ai_file_write_failed"},
		{AIFileFacts{Content: "drifted", Result: "takeover_required"}, "config.ai-file-takeover", "ai_file_takeover"},
		{AIFileFacts{Result: "takeover_required"}, "config.ai-file-takeover", "ai_file_takeover"},
		{AIFileFacts{Result: "drifted"}, "config.ai-file-drifted", "ai_file_drifted"},
		{AIFileFacts{Content: "drifted"}, "config.ai-file-drifted", "ai_file_drifted"},
	} {
		for _, id := range model.AIFileIDs {
			file := tc.file
			file.FileID = id
			for _, managed := range []bool{true, false} {
				got := aiPolicyFindings(&AIPolicyFacts{Managed: managed, Files: []AIFileFacts{file}})
				if !managed || id == "codex/requirements" {
					if len(got) != 0 {
						t.Errorf("managed=%t file=%+v: unexpected findings %+v", managed, file, got)
					}
					continue
				}
				want := "config|" + tc.code + "|" + id
				if len(got) != 1 || got[0].Key() != want || got[0].Message != say(phrase.P(tc.part, id)) ||
					got[0].Severity != 2 || got[0].Advisory {
					t.Errorf("file=%+v: got %+v, want %s with %s", file, got, want, tc.part)
				}
			}
		}
	}
}

func TestAIFileSentencesWithoutToken(t *testing.T) {
	file := AIFileFacts{FileID: "claude-code/managed-settings", PathState: "symlink", Secret: "found"}
	if got := AIFileSentences(true, file); !reflect.DeepEqual(got, []phrase.Code{sayAIFileSymlink, sayAIFileSecret}) {
		t.Errorf("managed sentences = %v, want path then credential", got)
	}
	if got := AIFileSentences(false, file); !reflect.DeepEqual(got, []phrase.Code{sayAIFileSecret}) {
		t.Errorf("monitor-only sentences = %v, want credential only", got)
	}
}

// Equal outputs alone would also pass with two copies of the path rule.
func TestAIFileSentencesSharedRule(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "ai_policy.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || (fn.Name.Name != "aiPolicyFindings" && fn.Name.Name != "AIFileSentences") {
			continue
		}
		shared := false
		for node := range ast.Preorder(fn.Body) {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				continue
			}
			if method, ok := call.Fun.(*ast.SelectorExpr); ok {
				switch method.Sel.Name {
				case "pathOrReadSentence":
					shared = true
				case "unsafeSentence", "unreadableSentence":
					t.Errorf("%s bypasses the shared path rule", fn.Name)
				}
			}
		}
		if !shared {
			t.Errorf("%s does not call the shared path rule", fn.Name)
		}
	}
}

func TestAIFileSentencesRejection(t *testing.T) {
	for code, sentences := range aiRejectionSentences {
		if got := AIRejectionSentence(false, code); got != sentences.agent {
			t.Errorf("agent %s = %q, want %q", code, got, sentences.agent)
		}
		if got := AIRejectionSentence(true, code); got != sentences.helper {
			t.Errorf("helper %s = %q, want %q", code, got, sentences.helper)
		}
	}
	if AIRejectionSentence(false, "config_invalid") != "" || AIRejectionSentence(true, "config_invalid") != sayAIHelperRejectedConfigInvalid {
		t.Error("config_invalid must have only the helper sentence")
	}
	if AIRejectionSentence(false, "inbox_unsafe") != "" || AIRejectionSentence(true, "inbox_unsafe") != sayAIHelperRejectedInboxUnsafe {
		t.Error("inbox_unsafe must have only the helper sentence")
	}
	if AIRejectionSentence(false, "unknown") != "" || AIRejectionSentence(true, "unknown") != "" {
		t.Error("unknown rejection code has a sentence")
	}
}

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
	check("drift and credential", &AIPolicyFacts{Managed: true, Files: []AIFileFacts{
		{FileID: claude, Content: "drifted", Secret: "found", Token: token},
	}},
		wantFinding{"config|config.ai-file-drifted|claude-code/managed-settings", phrase.P("ai_file_drifted", claude)},
		wantFinding{secret + claude + "@" + token, phrase.P("ai_file_secret", claude)},
	)
	check("takeover", &AIPolicyFacts{Managed: true, Files: []AIFileFacts{{FileID: role, Result: "takeover_required"}}},
		wantFinding{"config|config.ai-file-takeover|clawctl/ai-role", phrase.P("ai_file_takeover", role)})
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
	check("helper inbox", &AIPolicyFacts{HelperRejected: "inbox_unsafe"},
		wantFinding{rejected + "helper", phrase.P("ai_helper_rejected_inbox_unsafe")})
	check("agent inbox", &AIPolicyFacts{EnvelopeRejected: "inbox_unsafe"})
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
