package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
)

func seedWindowsRelease(t *testing.T, home, id string) string {
	t.Helper()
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
	return root
}

func TestWindowsRemovalRefusesWhileAProgramRunsFromTheFolder(t *testing.T) {
	home := t.TempDir()
	root := seedWindowsRelease(t, home, "grok")
	// Windows reports program files with backslashes and its own letter case.
	inside := strings.ToUpper(strings.ReplaceAll(filepath.Join(root, "releases", "1.2.3", "bin", "grok.exe"), "/", `\`))
	exec := packageRemovalExecutor{home: home, targetOS: "windows", runningPrograms: func() ([]runningProgram, error) {
		return []runningProgram{
			{pid: 812, path: `C:\Windows\explorer.exe`},
			{pid: 4416, path: inside},
			{pid: 990, path: root + "-other\\grok.exe"},
		}, nil
	}}
	got, err := exec.Run(context.Background(), removalJob(
		`{"kind":"package-removal","schema_version":1,"package_id":"grok","target_os":"windows"}`, "grok", "grok"))
	wantRemovalRejected(t, got, err, "GROK.EXE (process 4416) is running from AI-Intune's Grok folder, "+
		"so Grok was not removed and nothing was deleted. Close it, then remove Grok again.")
	if _, err := os.Stat(filepath.Join(root, "releases", "1.2.3", managedinstall.ArtifactMarker)); err != nil {
		t.Fatalf("refused root was touched: %v", err)
	}

	// Once nothing runs from the folder, the same removal goes through.
	exec.runningPrograms = func() ([]runningProgram, error) {
		return []runningProgram{{pid: 812, path: `C:\Windows\explorer.exe`}}, nil
	}
	evidence, err := exec.Run(context.Background(), removalJob(
		`{"kind":"package-removal","schema_version":1,"package_id":"grok","target_os":"windows"}`, "grok", "grok"))
	if err != nil || len(evidence) != 1 || !evidence[0].Passed {
		t.Fatalf("evidence = %+v, %v; want one passed verification", evidence, err)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed root still there: %v", err)
	}
}

func TestWindowsRemovalThatCannotListProgramsDeletesNothing(t *testing.T) {
	home := t.TempDir()
	root := seedWindowsRelease(t, home, "codex")
	exec := packageRemovalExecutor{home: home, targetOS: "windows", runningPrograms: func() ([]runningProgram, error) {
		return nil, errors.New("could not list running programs: Access is denied.")
	}}
	got, err := exec.Run(context.Background(), removalJob(
		`{"kind":"package-removal","schema_version":1,"package_id":"codex","target_os":"windows"}`, "codex", "codex"))
	wantRemovalRejected(t, got, err, "could not list running programs: Access is denied. "+
		"Codex was not removed, and nothing was deleted.")
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("refused root was touched: %v", err)
	}
}

func TestRunningProgramsDetailNamesAFewAndCountsTheRest(t *testing.T) {
	found := []runningProgram{
		{pid: 1, path: `C:\a\node.exe`}, {pid: 2, path: `C:\a\npm.exe`},
		{pid: 3, path: `C:/a/npx.exe`}, {pid: 4, path: `C:\a\b.exe`}, {pid: 5, path: `C:\a\c.exe`},
	}
	got := runningProgramsDetail("Node runtime", found)
	want := "node.exe (process 1), npm.exe (process 2), npx.exe (process 3) and 2 more are running from " +
		"AI-Intune's Node runtime folder, so Node runtime was not removed and nothing was deleted. " +
		"Close it, then remove Node runtime again."
	if got != want {
		t.Fatalf("detail\n got %q\nwant %q", got, want)
	}
	if got := runningProgramsDetail("Grok", found[:2]); !strings.HasPrefix(got, "node.exe (process 1) and npm.exe (process 2) are running") {
		t.Fatalf("two programs: %q", got)
	}
}

func TestRunningFromFolderMatchesOnlyInsideTheFolder(t *testing.T) {
	root := `C:\Users\Ana\.local\share\clawctl\grok`
	programs := []runningProgram{
		{pid: 30, path: `c:\users\ana\.local\share\clawctl\grok\releases\1\bin\grok.exe`},
		{pid: 10, path: `C:/Users/Ana/.local/share/clawctl/grok/current-tool.exe`},
		{pid: 20, path: `C:\Users\Ana\.local\share\clawctl\grok-beta\grok.exe`},
		{pid: 40, path: `C:\Users\Ana\.local\share\clawctl\grok`},
		{pid: 50, path: ``},
	}
	got := runningFromFolder(programs, root+`\`)
	if len(got) != 2 || got[0].pid != 10 || got[1].pid != 30 {
		t.Fatalf("found %+v; want processes 10 and 30", got)
	}
	if got := runningFromFolder(programs, ""); got != nil {
		t.Fatalf("empty folder matched %+v", got)
	}
}
