package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func removalJob(spec string, kind, id string) model.JobResponse {
	return model.JobResponse{JobID: "job-1", ResourceKind: kind, ResourceID: id, Spec: []byte(spec)}
}

func TestPackageRemovalExecutorRemovesManagedCopyAndKeepsSignIn(t *testing.T) {
	home := t.TempDir()
	root := managedinstall.Root(home, "claude-code")
	release := filepath.Join(root, "releases", "2.1.0")
	if err := os.MkdirAll(release, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(release, managedinstall.ArtifactMarker), []byte("sha256:x\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	signIn := filepath.Join(home, ".claude", ".credentials.json")
	if err := os.MkdirAll(filepath.Dir(signIn), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(signIn, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 13, 1, 2, 3, 0, time.UTC)
	exec := packageRemovalExecutor{home: home, targetOS: "linux", now: func() time.Time { return at }}

	// Dispatch goes through the kind table, as the job loop does.
	kinds := newKindExecutor(nil, nil, nil, nil, nil).withKind(model.PackageRemovalJobKind, exec)
	got, err := kinds.Run(context.Background(), removalJob(
		`{"kind":"package-removal","schema_version":1,"package_id":"claude-code","target_os":"linux"}`,
		"claude-code", "claude-code"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) != 1 || !got[0].Passed || got[0].RuleID != model.PackageRemovalVerificationRuleID ||
		got[0].Command != "test ! -e "+root || got[0].StdoutExcerpt != "absent" || !got[0].VerifiedAt.Equal(at) {
		t.Fatalf("evidence = %+v", got)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed root still exists: %v", err)
	}
	if _, err := os.Stat(signIn); err != nil {
		t.Fatalf("sign-in state was touched: %v", err)
	}

	// Removing again is not an error: the package is already absent.
	again, err := exec.Run(context.Background(), removalJob(
		`{"kind":"package-removal","schema_version":1,"package_id":"claude-code","target_os":"linux"}`,
		"claude-code", "claude-code"))
	if err != nil || len(again) != 1 || !again[0].Passed {
		t.Fatalf("second run = %+v, %v; want passed evidence", again, err)
	}
}

func TestPackageRemovalExecutorRefusesOtherShapes(t *testing.T) {
	exec := packageRemovalExecutor{home: t.TempDir(), targetOS: "linux"}
	for name, job := range map[string]model.JobResponse{
		"unknown field":     removalJob(`{"kind":"package-removal","schema_version":1,"package_id":"codex","target_os":"linux","path":"/"}`, "codex", "codex"),
		"wrong version":     removalJob(`{"kind":"package-removal","schema_version":2,"package_id":"codex","target_os":"linux"}`, "codex", "codex"),
		"resource mismatch": removalJob(`{"kind":"package-removal","schema_version":1,"package_id":"codex","target_os":"linux"}`, "grok", "grok"),
		"other system":      removalJob(`{"kind":"package-removal","schema_version":1,"package_id":"codex","target_os":"windows"}`, "codex", "codex"),
		"unknown package":   removalJob(`{"kind":"package-removal","schema_version":1,"package_id":"vim","target_os":"linux"}`, "vim", "vim"),
		"trailing document": removalJob(`{"kind":"package-removal","schema_version":1,"package_id":"codex","target_os":"linux"}{}`, "codex", "codex"),
	} {
		_, err := exec.Run(context.Background(), job)
		var reject *rejectError
		if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed {
			t.Errorf("%s: err = %v; want a precondition rejection", name, err)
		}
	}
	// Every package is removable on Linux; on macOS only the AI CLIs are.
	darwin := packageRemovalExecutor{home: t.TempDir(), targetOS: "darwin"}
	_, err := darwin.Run(context.Background(), removalJob(
		`{"kind":"package-removal","schema_version":1,"package_id":"hermes-agent","target_os":"darwin"}`, "hermes-agent", "hermes-agent"))
	var reject *rejectError
	if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed || !strings.Contains(reject.Detail, "not supported on darwin") {
		t.Errorf("not removable: err = %v; want a precondition rejection", err)
	}
}

// wantRemovalRejected checks that a removal stopped as a rejection, which the
// Hub records as not applied, naming each of want.
func wantRemovalRejected(t *testing.T, got []model.JobVerificationRequest, err error, want ...string) {
	t.Helper()
	var reject *rejectError
	if len(got) != 0 || !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed {
		t.Fatalf("Run = %+v, %v; want a precondition rejection and no evidence", got, err)
	}
	for _, part := range want {
		if !strings.Contains(reject.Detail, part) {
			t.Fatalf("rejection %q does not say %q", reject.Detail, part)
		}
	}
}

func TestPackageRemovalRejectsAFolderItDidNotMakeWithoutDeletingIt(t *testing.T) {
	home := t.TempDir()
	// A managed root without a releases directory was not made by AI-Intune.
	// (An empty one counts as absent and is deleted.) Nothing on the device
	// changes, so the removal is a rejection, not failed evidence, which on
	// a removal would read as needing manual intervention.
	root := managedinstall.Root(home, "grok")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	exec := packageRemovalExecutor{home: home, targetOS: "linux"}
	got, err := exec.Run(context.Background(), removalJob(
		`{"kind":"package-removal","schema_version":1,"package_id":"grok","target_os":"linux"}`, "grok", "grok"))
	wantRemovalRejected(t, got, err, root+" has no releases directory, so AI-Intune did not create it. "+
		"Grok was not removed, and nothing was deleted.")
	if _, err := os.Stat(filepath.Join(root, "notes.txt")); err != nil {
		t.Fatalf("refused root was touched: %v", err)
	}
}

func TestPackageRemovalAdvertisedOnlyWhereSupported(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		if !packageRemovalAdvertised(goos) {
			t.Fatalf("%s Agent does not advertise package removal", goos)
		}
	}
	if packageRemovalAdvertised("plan9") {
		t.Fatal("an Agent on another system advertises package removal it cannot do")
	}
}

// A Mac removes the AI CLIs AI-Intune installed the same way Linux does:
// the managed root goes and the sign-in state beside it stays. OpenClaw's
// LaunchAgent has its own tests (openclaw_launchd_removal_test.go); BAT
// Server and Hermes stay Linux only.
func TestPackageRemovalExecutorRemovesAICLIsOnMacOS(t *testing.T) {
	for _, id := range []string{"claude-code", "codex", "grok", "antigravity"} {
		t.Run(id, func(t *testing.T) {
			home := t.TempDir()
			root := managedinstall.Root(home, id)
			release := filepath.Join(root, "releases", "1.2.3")
			if err := os.MkdirAll(filepath.Join(release, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(release, managedinstall.ArtifactMarker), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			// Antigravity seals its bin directory read-only.
			if err := os.Chmod(filepath.Join(release, "bin"), 0o555); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(release, filepath.Join(root, "current")); err != nil {
				t.Fatal(err)
			}
			signIn := filepath.Join(home, ".config", id)
			if err := os.MkdirAll(signIn, 0o700); err != nil {
				t.Fatal(err)
			}
			exec := packageRemovalExecutor{home: home, targetOS: "darwin"}
			got, err := exec.Run(context.Background(), removalJob(
				`{"kind":"package-removal","schema_version":1,"package_id":"`+id+`","target_os":"darwin"}`, id, id))
			if err != nil || len(got) != 1 || !got[0].Passed {
				t.Fatalf("evidence = %+v, %v; want one passed verification", got, err)
			}
			if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("managed root still there: %v", err)
			}
			if _, err := os.Stat(signIn); err != nil {
				t.Fatalf("sign-in state beside the managed root went too: %v", err)
			}
		})
	}
	// The Node runtime and OpenClaw are removable too; the other services
	// stay Linux only.
	if !agentadapter.RemovalSupported("openclaw", "darwin") {
		t.Error("openclaw is not removable on macOS")
	}
	for _, id := range []string{"hermes-agent", "bat-server"} {
		if agentadapter.RemovalSupported(id, "darwin") {
			t.Errorf("%s is removable on macOS; its removal still needs systemd", id)
		}
	}
}

// Windows removes the AI CLIs as Linux and macOS do. Its current is the
// pointer file the Agent writes there, not a link, and it goes with the
// folder. The services stay Linux only.
func TestPackageRemovalExecutorRemovesAICLIsOnWindows(t *testing.T) {
	for _, id := range []string{"claude-code", "codex", "grok", "antigravity"} {
		t.Run(id, func(t *testing.T) {
			home := t.TempDir()
			root := managedinstall.Root(home, id)
			release := filepath.Join(root, "releases", "1.2.3")
			if err := os.MkdirAll(filepath.Join(release, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(release, managedinstall.ArtifactMarker), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "current"), []byte("releases\\1.2.3\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := managedinstall.Inspect(home, id, "windows"); !got.Present || got.Current != "1.2.3" {
				t.Fatalf("measured %+v; want present at 1.2.3", got)
			}
			exec := packageRemovalExecutor{home: home, targetOS: "windows"}
			got, err := exec.Run(context.Background(), removalJob(
				`{"kind":"package-removal","schema_version":1,"package_id":"`+id+`","target_os":"windows"}`, id, id))
			if err != nil || len(got) != 1 || !got[0].Passed {
				t.Fatalf("evidence = %+v, %v; want one passed verification", got, err)
			}
			if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("managed root still there: %v", err)
			}
		})
	}
	// The Node runtime and OpenClaw are removable too; the other services
	// stay Linux only.
	if !agentadapter.RemovalSupported("openclaw", "darwin") {
		t.Error("openclaw is not removable on macOS")
	}
	for _, id := range []string{"hermes-agent", "bat-server"} {
		if agentadapter.RemovalSupported(id, "windows") {
			t.Errorf("%s is removable on Windows; its removal still needs systemd", id)
		}
	}
}
