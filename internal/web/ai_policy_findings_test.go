package web

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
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
		{"config.ai-file-takeover", "clawctl/ai-role", "attention.title_ai_file_takeover", "ai_role.file.role_file",
			phrase.P("ai_file_takeover", "clawctl/ai-role")},
		{"config.ai-file-drifted", "claude-code/managed-settings", "attention.title_ai_file_drifted", "ai_role.file.claude_settings",
			phrase.P("ai_file_drifted", "claude-code/managed-settings")},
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

func TestAttentionAIFileRestoreLinks(t *testing.T) {
	now := time.Date(2026, 12, 10, 13, 14, 15, 0, time.UTC)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	operate := operatorauth.CapabilityNames{Operate: admin.Operate}
	id := enroll(t, st, "restore-host", now)
	aiWebSigner(t, st)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	assignAIWebFixture(t, s, "machine", id, "role:client:1")
	c := checkin(now)
	c.AIPolicyV1, c.AIFileRestoreV1, c.DeviceSyncV1 = true, true, true
	answer, err := st.RecordCheckinAnswer(id, c, now)
	if err != nil || answer.AIPolicy == nil {
		t.Fatal("missing AI policy", err)
	}
	const version = "ver:0123456789abcdef0123456789abcdef"
	status := &model.AIHelperStatus{Schema: "ai-policy-status/v2", HelperVersion: "1.2.3", State: "partial", Enabled: true,
		IssueRevision: now.UnixMilli(), EnvelopeDigest: answer.AIPolicy.Digest,
		Files: []model.AIHelperFile{
			{FileID: string(aipolicy.FileClaudeSettings)},
			{FileID: string(aipolicy.FileRole), Result: "applied", Authority: "created"},
		}}
	href := `href="/machines/` + id + `#ai-policy-files"`
	syncLink := FindingActionPath(id, operator.MachineActionDeviceSync)
	for _, tc := range []struct {
		result, authority, version, code, en, zh string
	}{
		{"drifted", "created", version, "ai_file_drifted", "Review restore", "\u6AA2\u8996\u9084\u539F"},
		{"drifted", "created", "absent", "ai_file_drifted", "Review restore", "\u6AA2\u8996\u9084\u539F"},
		{"takeover_required", "none", version, "ai_file_takeover", "Review takeover", "\u6AA2\u8996\u63A5\u7BA1"},
	} {
		now = now.Add(time.Second)
		status.CheckedAt = aipolicy.FormatTime(now)
		status.Files[0].Result, status.Files[0].Authority, status.Files[0].Version = tc.result, tc.authority, tc.version
		b := batch(now)
		b.Identity.Hostname = "restore-host"
		b.AIPolicyApply = &model.AIPolicyApply{Helper: model.AIHelperInstalled, Status: status}
		if err := st.RecordObservation(id, b, now); err != nil {
			t.Fatal(err)
		}
		if err := st.ReconcileFleet(now); err != nil {
			t.Fatal(err)
		}
		now = now.Add(5 * time.Minute)
		c.SentAt = now
		if err := st.RecordCheckin(id, c, now); err != nil {
			t.Fatal(err)
		}
		if err := st.ReconcileFleet(now); err != nil {
			t.Fatal(err)
		}
		for locale, label := range map[navigationLocale]string{navigationLocaleEnglish: tc.en, navigationLocaleTraditionalChinese: tc.zh} {
			message := mustText(t, locale, "judge."+tc.code, mustText(t, locale, "ai_role.file.claude_settings"))
			page := renderWithCapabilitiesInLanguage(t, s, "/attention", admin, string(locale))
			aiWebContains(t, page, message, syncLink, "<a "+href+">"+label+"</a>")
			if strings.Count(page, href) != 1 || strings.Index(page, href) < strings.Index(page, syncLink) {
				t.Errorf("%s %s: expected one review link after sync", tc.result, locale)
			}
			page = renderWithCapabilitiesInLanguage(t, s, "/attention", operate, string(locale))
			aiWebContains(t, page, message, syncLink)
			aiWebExcludes(t, page, "#ai-policy-files", ">"+label+"</a>")
		}
	}
}

func TestAIPolicyFindingSubject(t *testing.T) {
	for id, want := range map[string][2]string{
		"attention.title_ai_file_drifted":  {"AI policy file changed", "AI 政策檔案已變更"},
		"attention.title_ai_file_takeover": {"AI policy file needs takeover", "AI 政策檔案需要接管"},
	} {
		if en, zh := mustText(t, navigationLocaleEnglish, id), mustText(t, navigationLocaleTraditionalChinese, id); en != want[0] || zh != want[1] {
			t.Errorf("%s = %q / %q, want %q / %q", id, en, zh, want[0], want[1])
		}
	}
	for _, tc := range []struct{ subject, title, file string }{
		{"config.ai-file-secret / claude-code/managed-settings@0123456789ab", "attention.title_ai_file_secret", "ai_role.file.claude_settings"},
		{"config.ai-file-drifted / claude-code/managed-settings", "attention.title_ai_file_drifted", "ai_role.file.claude_settings"},
		{"config.ai-file-takeover / clawctl/ai-role", "attention.title_ai_file_takeover", "ai_role.file.role_file"},
	} {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			want := mustText(t, locale, "attention.target", mustText(t, locale, tc.title), mustText(t, locale, tc.file))
			if got := mustTextOf(t, findingSubject(tc.subject), locale); got != want {
				t.Errorf("history subject = %q, want %q", got, want)
			}
		}
	}
}

func TestAIPolicyFindingUnknownTargets(t *testing.T) {
	if _, ok := aiFindingTarget("credential.health", "helper"); ok {
		t.Fatal("unrelated finding has an AI target")
	}
	for _, code := range []string{"config.ai-file-unsafe", "config.ai-file-unreadable", "config.ai-file-takeover", "config.ai-file-drifted", "config.ai-file-secret", "config.ai-policy-rejected"} {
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
	if count != 30 {
		t.Errorf("got %d AI sentences, want 30", count)
	}
}
