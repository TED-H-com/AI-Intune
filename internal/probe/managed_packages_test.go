package probe

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
)

func TestManagedPackagesMeasuresEveryRemovablePackage(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(managedinstall.Root(home, "codex"), "releases"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := ManagedPackages(home, "linux")
	present := map[string]bool{}
	for _, m := range got {
		if m.Error != "" {
			t.Fatalf("%s: unexpected error %q", m.PackageID, m.Error)
		}
		present[m.PackageID] = m.Present
	}
	want := map[string]bool{"claude-code": false, "codex": true, "grok": false, "antigravity": false, "bat-server": false, "node-runtime": false, "openclaw": false, "hermes-agent": false}
	if len(present) != len(want) {
		t.Fatalf("measured %v; want %v", present, want)
	}
	for id, p := range want {
		if present[id] != p {
			t.Fatalf("%s present = %v; want %v", id, present[id], p)
		}
	}
	// On a Mac and on Windows the AI CLIs and the Node runtime are measured:
	// they are the packages the Agent removes there.
	for _, goos := range []string{"darwin", "windows"} {
		measured := map[string]bool{}
		for _, m := range ManagedPackages(home, goos) {
			if m.Error != "" {
				t.Fatalf("%s %s: unexpected error %q", goos, m.PackageID, m.Error)
			}
			measured[m.PackageID] = m.Present
		}
		if want := map[string]bool{"claude-code": false, "codex": true, "grok": false, "antigravity": false, "node-runtime": false}; len(measured) != len(want) ||
			measured["codex"] != true || measured["claude-code"] || measured["grok"] || measured["antigravity"] || measured["node-runtime"] {
			t.Fatalf("%s measured %v; want %v", goos, measured, want)
		}
	}
}
