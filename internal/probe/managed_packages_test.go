package probe

import (
	"os"
	"path/filepath"
	"reflect"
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
	// On a Mac and on Windows the AI CLIs, the Node runtime and OpenClaw are
	// measured: they are the packages the Agent removes there.
	for _, c := range []struct {
		goos string
		want map[string]bool
	}{
		{"darwin", map[string]bool{"claude-code": false, "codex": true, "grok": false, "antigravity": false, "node-runtime": false, "openclaw": false}},
		{"windows", map[string]bool{"claude-code": false, "codex": true, "grok": false, "antigravity": false, "node-runtime": false, "openclaw": false}},
	} {
		measured := map[string]bool{}
		for _, m := range ManagedPackages(home, c.goos) {
			if m.Error != "" {
				t.Fatalf("%s %s: unexpected error %q", c.goos, m.PackageID, m.Error)
			}
			measured[m.PackageID] = m.Present
		}
		if !reflect.DeepEqual(measured, c.want) {
			t.Fatalf("%s measured %v; want %v", c.goos, measured, c.want)
		}
	}
}
