package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// recordCLITool stores one probe reading of a CLI the way an Agent check-in does.
func recordCLITool(t *testing.T, s *Store, machine string, tool model.CLITool, at time.Time) {
	t.Helper()
	b := model.ObservationBatch{MeasuredAt: at, CLITools: []model.CLITool{tool}}
	if err := s.RecordObservation(machine, b, at); err != nil {
		t.Fatal(err)
	}
}

// SPEC 6.2: a CLI at a version the probe cannot read keeps its reads, and the
// Hub starts no write for it. A Hub-started sign-in writes the CLI's own
// credential files, so it is refused until the probe reads the version again.
func TestSigninRefusedForCLIWhoseVersionTheProbeCouldNotRead(t *testing.T) {
	s, m := signinFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := s.RecordSigninHealth(m, []model.AuthHealth{
		{CLI: "claude", Slot: 1, Status: "logged_out"},
		{CLI: "codex", Slot: 1, Status: "logged_out"},
	}, now); err != nil {
		t.Fatal(err)
	}
	recordCLITool(t, s, m, model.CLITool{
		Name: "claude", Present: true, OnPath: true, Path: "/usr/local/bin/claude", PresentEvidence: "path",
		Support: model.SupportUnsupported, VersionRaw: "Claude Code (build 7f3c)",
	}, now)
	recordCLITool(t, s, m, model.CLITool{
		Name: "codex", Present: true, OnPath: true, Path: "/usr/local/bin/codex", PresentEvidence: "path",
		Support: model.SupportOK, VersionRaw: "codex-cli 0.178.0", VersionReported: "0.178.0",
	}, now)

	groups, err := s.Signins()
	if err != nil {
		t.Fatal(err)
	}
	unread := map[string]bool{}
	for _, g := range groups {
		for _, h := range g.Hosts {
			unread[h.CLI] = h.VersionUnread
		}
	}
	if !unread["claude"] || unread["codex"] {
		t.Fatalf("version_unread claude=%v codex=%v, want true and false", unread["claude"], unread["codex"])
	}

	before := countRows(t, s, `SELECT COUNT(*) FROM audit_log`)
	if _, err := s.StartSignin(ctx, m, "claude", 1, AuditEntry{}); !errors.Is(err, ErrSigninVersionUnread) {
		t.Fatalf("claude sign-in error = %v, want ErrSigninVersionUnread", err)
	}
	if n := countRows(t, s, `SELECT COUNT(*) FROM signin_sessions WHERE cli='claude'`); n != 0 {
		t.Fatalf("refused sign-in left %d session rows", n)
	}
	if after := countRows(t, s, `SELECT COUNT(*) FROM audit_log`); after != before {
		t.Fatalf("refused sign-in wrote %d audit rows", after-before)
	}
	if len(s.SigninCommands(m)) != 0 {
		t.Fatal("refused sign-in queued a command for the Agent")
	}
	// The same machine's other CLI is unaffected.
	if _, err := s.StartSignin(ctx, m, "codex", 1, AuditEntry{}); err != nil {
		t.Fatalf("codex sign-in: %v", err)
	}

	// Once the probe reads the version again, the sign-in is allowed.
	later := now.Add(time.Minute)
	recordCLITool(t, s, m, model.CLITool{
		Name: "claude", Present: true, OnPath: true, Path: "/usr/local/bin/claude", PresentEvidence: "path",
		Support: model.SupportOK, VersionRaw: "2.1.348 (Claude Code)", VersionReported: "2.1.348",
	}, later)
	if _, err := s.StartSignin(ctx, m, "claude", 1, AuditEntry{}); err != nil {
		t.Fatalf("claude sign-in after the probe read the version: %v", err)
	}
	groups, err = s.Signins()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		for _, h := range g.Hosts {
			if h.VersionUnread {
				t.Fatalf("%s still marked version_unread", h.CLI)
			}
		}
	}
}

// gh is not probed, and a CLI the probe has not reported yet is not refused:
// only a reading that found the command and could not parse its version is.
func TestSigninNotRefusedWithoutAnUnreadVersion(t *testing.T) {
	s, m := signinFixture(t)
	ctx := context.Background()
	for _, cli := range []string{"gh", "grok"} {
		if _, err := s.StartSignin(ctx, m, cli, 1, AuditEntry{}); err != nil {
			t.Fatalf("%s sign-in: %v", cli, err)
		}
	}
}
