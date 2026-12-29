package web

import (
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestAIPolicyFindingAttention(t *testing.T) {
	for _, tc := range []struct {
		code, subject, title, label string
		part                        phrase.Part
	}{
		{"config.ai-file-unsafe", "clawctl/ai-role", "attention.title_ai_file_unsafe", "ai_role.file.role_file",
			phrase.P("ai_file_symlink", "clawctl/ai-role")},
		{"config.ai-file-unreadable", "claude-code/managed-settings", "attention.title_ai_file_unreadable", "ai_role.file.claude_settings",
			phrase.P("ai_file_unreadable", "claude-code/managed-settings")},
		{"config.ai-file-secret", "codex/requirements@0123456789ab", "attention.title_ai_file_secret", "ai_role.file.codex_requirements",
			phrase.P("ai_file_secret", "codex/requirements")},
		{"config.ai-policy-rejected", "envelope", "attention.title_ai_policy_rejected", "attention.ai_side.envelope",
			phrase.P("ai_agent_rejected_key_mismatch")},
		{"config.ai-policy-rejected", "helper", "attention.title_ai_policy_rejected", "attention.ai_side.helper",
			phrase.P("ai_helper_rejected_machine_mismatch")},
	} {
		message := state.Sentences().Format(tc.part)
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			label := mustText(t, locale, tc.label)
			for _, msg := range []string{"", message, "unknown message " + tc.subject} {
				item := store.FindingItem{Code: tc.code, Subject: tc.subject, Message: msg}
				want := mustText(t, locale, "attention.target", mustText(t, locale, tc.title), label)
				if msg == message {
					var args []any
					if len(tc.part.Args) != 0 {
						args = []any{label}
					}
					want = mustText(t, locale, "judge."+string(tc.part.Code), args...)
				}
				got := mustTextOf(t, attentionFinding(item), locale)
				if got != want || !strings.Contains(strings.ToLower(got), strings.ToLower(label)) ||
					strings.Contains(got, "@") || strings.Contains(got, "0123456789ab") {
					t.Errorf("%s for %q = %q, want %q", tc.code, tc.subject, got, want)
				}
				if locale == navigationLocaleEnglish && FindingNameEnglish(item) != got {
					t.Errorf("English finding name differs from Attention for %s", tc.code)
				}
			}
		}
	}
}

func TestAIPolicyFindingSubject(t *testing.T) {
	subject := findingSubject("config.ai-file-secret / claude-code/managed-settings@0123456789ab")
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		want := mustText(t, locale, "attention.target", mustText(t, locale, "attention.title_ai_file_secret"),
			mustText(t, locale, "ai_role.file.claude_settings"))
		if got := mustTextOf(t, subject, locale); got != want {
			t.Errorf("history subject = %q, want %q", got, want)
		}
	}
}

func TestAIPolicyFindingUnknownTargets(t *testing.T) {
	if _, ok := aiFindingTarget("credential.health", "helper"); ok {
		t.Fatal("unrelated finding has an AI target")
	}
	for _, code := range []string{"config.ai-file-unsafe", "config.ai-file-unreadable", "config.ai-file-secret", "config.ai-policy-rejected"} {
		const unknown = "unknown@0123456789ab"
		if label, ok := aiFindingTarget(code, unknown); !ok || label != nil {
			t.Errorf("%s should have no label for an unknown target", code)
		}
		item := store.FindingItem{Code: code, Subject: unknown}
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			want := mustTextOf(t, attentionTitle(code), locale)
			for _, text := range []displayText{attentionFinding(item), findingSubject(code + " / " + unknown)} {
				if got := mustTextOf(t, text, locale); got != want {
					t.Errorf("%s = %q, want title alone %q", code, got, want)
				}
			}
		}
	}
}

func TestAIPolicyFindingSentences(t *testing.T) {
	count := 0
	for id := range messages {
		code, ok := strings.CutPrefix(id, "judge.")
		if !ok || !strings.HasPrefix(code, "ai_") {
			continue
		}
		count++
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			part := phrase.P(phrase.Code(code))
			var args []any
			if strings.HasPrefix(code, "ai_file_") {
				part.Args = []any{"claude-code/managed-settings"}
				args = []any{mustText(t, locale, "ai_role.file.claude_settings")}
			}
			want := mustText(t, locale, id, args...)
			if got := mustTextOf(t, judgeParts{part}, locale); got == "" || got != want {
				t.Errorf("%s = %q, want %q", id, got, want)
			}
		}
	}
	if count != 28 {
		t.Errorf("got %d AI sentences, want 28", count)
	}
}
