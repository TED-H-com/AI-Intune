package web

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Text a device reports about its sign-ins reaches the console without
// control or format characters: the sign-in reason, account and CLI name on
// Sign-ins and on the device page, the credential note in every finding
// sentence, and tool names, versions and paths in the software inventory.
func TestDeviceSigninTextReachesNoPageWithControlCharacters(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "Example-crafted")
	recordSignin(t, s, id, st.Now().UTC().Add(-time.Second),
		model.Credential{Provider: "claude", Status: model.CredAbsent},
		model.AuthHealth{CLI: "claude", Slot: 1, Status: "logged_out",
			Reason: "Sign-in is missing\u202eexe.txt\x1b[2J\a", Account: "ops\u202e@example.com\x1b"})
	noted := onlineMachine(t, st, "Example-noted")
	recordSignin(t, s, noted, st.Now().UTC().Add(-time.Second),
		model.Credential{Provider: "claude", Source: "claude-automation", Status: model.CredFailed,
			Note: "invalid token\u202eshape\x1b[2J\a"},
		model.AuthHealth{CLI: "claude", Slot: 1, Status: "unknown", Reason: "Saved sign-in invalid"})
	named := onlineMachine(t, st, "Example-named")
	recordSignin(t, s, named, st.Now().UTC().Add(-time.Second),
		model.Credential{Provider: "claude", Status: model.CredAbsent},
		model.AuthHealth{CLI: "cli\u202ename\x1b", Slot: 1, Status: "logged_out"})
	tools := onlineMachine(t, st, "Example-tools")
	at := st.Now().UTC().Add(-time.Second)
	b := batch(at)
	b.CLITools = []model.CLITool{{Name: "codex", Present: true, OnPath: true, PresentEvidence: "path",
		Path: "/usr/bin/codex\u202e", VersionReported: "1.0\u202e", RunningPID: 42,
		RunningScript: "/opt/codex\u202e/cli.js", ProcessScan: model.ProcessScanComplete},
		{Name: "claude", Present: true, OnPath: true, PresentEvidence: "path", Path: "/usr/bin/claude",
			VersionPackageJSON: "2.0\u202e"}}
	if err := st.RecordObservation(tools, b, at); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/machines", "/machines/" + id, "/machines/" + noted, "/machines/" + named,
		"/machines/" + tools, "/signins", "/attention", "/reports/software"} {
		for _, lang := range []string{"en", "zh-Hant"} {
			body := getInLanguage(t, s, path, lang)
			for _, bad := range []string{"\u202e", "\x1b", "\a"} {
				if strings.Contains(body, bad) {
					t.Errorf("%s %s carries %q", lang, path, bad)
				}
			}
		}
	}
	signins := get(t, s, "/signins")
	for _, want := range []string{"Sign-in is missing\uFFFDexe.txt\uFFFD[2J\uFFFD", "ops\uFFFD@example.com\uFFFD", "cli\uFFFDname\uFFFD"} {
		if !strings.Contains(signins, want) {
			t.Errorf("Sign-ins does not show %q with its characters replaced", want)
		}
	}
}

// A sign-in alert keeps the device name, CLI name and account a device reported
// on one line, without control or format characters, and bounded.
func TestSigninNotificationKeepsDeviceTextOnOneLine(t *testing.T) {
	s, _ := newServer(t)
	s.hubBase = "https://hub.example.com"
	p := &fakeSigninProvider{}
	s.sendSigninNotification(context.Background(), p, store.SigninNotification{
		DisplayName: "Example host",
		CLI:         "codex\nExample-other: claude ops@example.com",
		Account:     "ops@example.com\u202e\x1b[2J\u2028All devices signed in.\u2029" + strings.Repeat("a", 400),
	})
	if len(p.sent) != 1 {
		t.Fatalf("sent %d alerts", len(p.sent))
	}
	text := p.sent[0].Text
	for i, r := range text {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			t.Fatalf("alert carries %U at byte %d: %q", r, i, text)
		}
	}
	for _, want := range []string{
		"Example host: codex\uFFFDExample-other: claude ops@example.com ",
		"ops@example.com\uFFFD\uFFFD[2J\uFFFDAll devices signed in.\uFFFDaaa",
		"a\u2026 needs sign-in. https://hub.example.com/signins",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("alert %q does not contain %q", text, want)
		}
	}
}
