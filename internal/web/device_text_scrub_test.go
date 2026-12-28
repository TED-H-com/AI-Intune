package web

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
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
