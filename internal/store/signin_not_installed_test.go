package store

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// A fresh machine reports every AI CLI signed out, including the ones the
// probe did not find on it. A sign-in needs the CLI on the machine, so a CLI
// the latest probe did not find asks for nothing: it is not counted in Needs
// and its row says Not installed. A CLI the probe never reported stays as
// before, because the Hub cannot tell whether it is there.
func TestSigninsLeaveOutCLIsTheProbeDidNotFind(t *testing.T) {
	s, m := signinFixture(t)
	now := time.Now().UTC()
	if err := s.RecordSigninHealth(m, []model.AuthHealth{
		{CLI: "claude", Slot: 1, Status: "logged_out"},
		{CLI: "codex", Slot: 1, Status: "logged_out"},
		{CLI: "grok", Slot: 1, Status: "expiring"},
		{CLI: "agy", Slot: 1, Status: "logged_out"},
		{CLI: "gh", Slot: 1, Status: "logged_out"},
	}, now); err != nil {
		t.Fatal(err)
	}
	recordCLITool(t, s, m, model.CLITool{
		Name: "claude", Present: true, OnPath: true, Path: "/usr/local/bin/claude", PresentEvidence: "path",
		Support: model.SupportOK, VersionRaw: "2.1.348 (Claude Code)", VersionReported: "2.1.348",
	}, now)
	recordCLITool(t, s, m, model.CLITool{Name: "codex"}, now)
	recordCLITool(t, s, m, model.CLITool{Name: "grok"}, now)

	groups, err := s.Signins()
	if err != nil {
		t.Fatal(err)
	}
	needs := map[string]int{}
	notInstalled := map[string]bool{}
	for _, g := range groups {
		needs[g.CLI] = g.Needs
		for _, h := range g.Hosts {
			notInstalled[g.CLI] = h.NotInstalled
		}
	}
	// claude is on the machine; agy and gh were never probed.
	for _, cli := range []string{"claude", "agy", "gh"} {
		if needs[cli] != 1 || notInstalled[cli] {
			t.Errorf("%s: needs=%d not_installed=%v, want 1 and false", cli, needs[cli], notInstalled[cli])
		}
	}
	for _, cli := range []string{"codex", "grok"} {
		if needs[cli] != 0 || !notInstalled[cli] {
			t.Errorf("%s: needs=%d not_installed=%v, want 0 and true", cli, needs[cli], notInstalled[cli])
		}
	}

	// Once the CLI is installed, the same signed-out account needs a sign-in.
	later := now.Add(time.Minute)
	recordCLITool(t, s, m, model.CLITool{
		Name: "codex", Present: true, OnPath: true, Path: "/usr/local/bin/codex", PresentEvidence: "path",
		Support: model.SupportOK, VersionRaw: "codex-cli 0.178.0", VersionReported: "0.178.0",
	}, later)
	if groups, err = s.Signins(); err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.CLI == "codex" && (g.Needs != 1 || g.Hosts[0].NotInstalled) {
			t.Errorf("installed codex: needs=%d not_installed=%v, want 1 and false", g.Needs, g.Hosts[0].NotInstalled)
		}
	}
}

// gh and Hermes have no CLI read in the probe, so the Agent itself says when
// gh or Hermes Agent is not on the machine. That row is filed under Not
// installed and asks for no sign-in, even with no CLI read for it.
func TestSigninsTakeNotInstalledFromTheAgent(t *testing.T) {
	s, m := signinFixture(t)
	if err := s.RecordSigninHealth(m, []model.AuthHealth{
		{CLI: "gh", Slot: 1, Status: "unknown", Reason: "GitHub CLI (gh) is not installed", NotInstalled: true},
		{CLI: "hermes-openai-codex", Slot: 1, Status: "unknown", Reason: "Hermes Agent is not installed", NotInstalled: true},
		{CLI: "claude", Slot: 1, Status: "logged_out"},
	}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	groups, err := s.Signins()
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, g := range groups {
		switch g.CLI {
		case "gh", "hermes-openai-codex":
			seen++
			if g.Needs != 0 || len(g.Hosts) != 1 || !g.Hosts[0].NotInstalled {
				t.Errorf("%s: needs=%d hosts=%#v, want 0 and one Not installed row", g.CLI, g.Needs, g.Hosts)
			}
		case "claude":
			seen++
			if g.Needs != 1 || g.Hosts[0].NotInstalled {
				t.Errorf("claude: needs=%d not_installed=%v, want 1 and false", g.Needs, g.Hosts[0].NotInstalled)
			}
		}
	}
	if seen != 3 {
		t.Fatalf("groups %#v, want gh, Hermes and claude", groups)
	}
}
