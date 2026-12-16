package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
		"other system":      removalJob(`{"kind":"package-removal","schema_version":1,"package_id":"codex","target_os":"darwin"}`, "codex", "codex"),
		"unknown package":   removalJob(`{"kind":"package-removal","schema_version":1,"package_id":"vim","target_os":"linux"}`, "vim", "vim"),
		"trailing document": removalJob(`{"kind":"package-removal","schema_version":1,"package_id":"codex","target_os":"linux"}{}`, "codex", "codex"),
	} {
		_, err := exec.Run(context.Background(), job)
		var reject *rejectError
		if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed {
			t.Errorf("%s: err = %v; want a precondition rejection", name, err)
		}
	}
	// Every package is removable on Linux; none is anywhere else yet.
	darwin := packageRemovalExecutor{home: t.TempDir(), targetOS: "darwin"}
	_, err := darwin.Run(context.Background(), removalJob(
		`{"kind":"package-removal","schema_version":1,"package_id":"hermes-agent","target_os":"darwin"}`, "hermes-agent", "hermes-agent"))
	var reject *rejectError
	if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed || !strings.Contains(reject.Detail, "not supported on darwin") {
		t.Errorf("not removable: err = %v; want a precondition rejection", err)
	}
}

func TestPackageRemovalExecutorReportsFailureAsEvidence(t *testing.T) {
	home := t.TempDir()
	// A managed root without a releases directory was not made by AI-Intune.
	// (An empty one counts as absent and is deleted.)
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
	if err != nil || len(got) != 1 || got[0].Passed || got[0].ExitCode == 0 || got[0].StderrExcerpt == "" {
		t.Fatalf("evidence = %+v, %v; want one failed verification", got, err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("refused root was removed: %v", err)
	}
}

func TestPackageRemovalAdvertisedOnlyWhereSupported(t *testing.T) {
	if !packageRemovalAdvertised("linux") {
		t.Fatal("Linux Agent does not advertise package removal")
	}
	for _, goos := range []string{"darwin", "windows"} {
		if packageRemovalAdvertised(goos) {
			t.Fatalf("%s Agent advertises package removal it cannot do", goos)
		}
	}
}
