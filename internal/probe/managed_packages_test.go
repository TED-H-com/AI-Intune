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
	if got := ManagedPackages(home, "darwin"); len(got) != 0 {
		t.Fatalf("darwin measured %v; removal is Linux only", got)
	}
}
