package managedinstall

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// installFixture lays out what an executor leaves behind: a release with the
// artifact marker, a current link to it, and a sealed bin directory.
func installFixture(t *testing.T, home, packageID string) string {
	t.Helper()
	root := Root(home, packageID)
	release := filepath.Join(root, "releases", "1.2.3")
	bin := filepath.Join(release, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(release, ArtifactMarker), []byte("sha256:abc\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "tool"), []byte("#!/bin/sh\n"), 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bin, 0o555); err != nil {
		t.Fatal(err)
	}
	// The test directory is removed after the test; a sealed directory left by
	// a test that does not remove it would stop that removal for a user who is
	// not root. The directory may already be gone.
	t.Cleanup(func() { _ = os.Chmod(bin, 0o755) })
	if err := os.Symlink(release, filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestInspectMeasuresManagedRoot(t *testing.T) {
	home := t.TempDir()
	if got := Inspect(home, "claude-code", "linux"); got.Present || got.Error != "" || got.Root != Root(home, "claude-code") {
		t.Fatalf("empty home = %+v; want absent with no error", got)
	}
	installFixture(t, home, "claude-code")
	got := Inspect(home, "claude-code", "linux")
	if !got.Present || got.Current != "1.2.3" || got.Releases != 1 || got.Error != "" {
		t.Fatalf("installed = %+v; want present, current 1.2.3, one release", got)
	}
	if got := Inspect(home, "hermes-agent", "darwin"); got.Present || got.Error == "" {
		t.Fatalf("hermes-agent on darwin = %+v; want an error, removal is not supported", got)
	}
}

// On Windows the Agent makes no links: current is a small file holding
// releases\<version>. Inspect reads the release it names and nothing else,
// and Remove takes it with the folder.
func TestInspectReadsTheWindowsCurrentPointer(t *testing.T) {
	for body, want := range map[string]string{
		"releases\\1.2.3\r\n":   "1.2.3",
		"releases/1.2.3\n":      "1.2.3",
		"releases\\..\\x\n":     "",
		"releases\\\n":          "",
		"C:\\Windows\\System32": "",
		"1.2.3":                 "",
	} {
		home := t.TempDir()
		root := installFixture(t, home, "grok")
		current := filepath.Join(root, "current")
		if err := os.Remove(current); err != nil {
			t.Fatal(err)
		}
		writeFile(t, current, body)
		got := Inspect(home, "grok", "windows")
		if !got.Present || got.Current != want || got.Releases != 1 || got.Error != "" {
			t.Fatalf("current %q = %+v; want present, current %q, one release", body, got, want)
		}
		if removed, err := Remove(home, "grok", "windows"); !removed || err != nil {
			t.Fatalf("Remove = %v, %v; want the folder removed", removed, err)
		}
		if _, err := os.Lstat(root); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("managed root still there: %v", err)
		}
	}
	// A link where Windows keeps a file names no release there.
	home := t.TempDir()
	installFixture(t, home, "grok")
	if got := Inspect(home, "grok", "windows"); !got.Present || got.Current != "" {
		t.Fatalf("link on windows = %+v; want present with no current", got)
	}
}

// TestEmptyManagedRootCountsAsAbsent covers the empty OpenClaw folder the
// Agent installer makes on every Linux machine: Inspect calls it absent and
// Remove deletes it. An OpenClaw release carries no artifact marker, so a
// real install is present with no counted release.
func TestEmptyManagedRootCountsAsAbsent(t *testing.T) {
	home := t.TempDir()
	root := Root(home, "openclaw")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := Inspect(home, "openclaw", "linux"); got.Present || got.Error != "" {
		t.Fatalf("empty root = %+v; want absent with no error", got)
	}
	if removed, err := Remove(home, "openclaw", "linux"); err != nil || removed {
		t.Fatalf("Remove of an empty root = %v, %v; want false, nil", removed, err)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty root still exists: %v", err)
	}

	writeFile(t, filepath.Join(root, "releases", "2026.6.4", "lib", "node_modules", "openclaw", "package.json"), "{}")
	if err := os.Symlink(filepath.Join("releases", "2026.6.4"), filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	if got := Inspect(home, "openclaw", "linux"); !got.Present || got.Current != "2026.6.4" || got.Releases != 0 {
		t.Fatalf("OpenClaw release = %+v; want present, current 2026.6.4, no marked release", got)
	}
	if removed, err := Remove(home, "openclaw", "linux"); err != nil || !removed {
		t.Fatalf("Remove = %v, %v; want true, nil", removed, err)
	}
	if got := Inspect(home, "openclaw", "linux"); got.Present || got.Error != "" {
		t.Fatalf("after removal = %+v; want absent", got)
	}
}

func TestRemoveDeletesOnlyTheManagedRoot(t *testing.T) {
	home := t.TempDir()
	root := installFixture(t, home, "antigravity")
	installFixture(t, home, "codex")
	token := filepath.Join(home, ".gemini", "oauth_creds.json")
	writeFile(t, token, "{}")
	outside := filepath.Join(home, "elsewhere", "keep.txt")
	writeFile(t, outside, "keep")
	// A link inside the managed root that points out of it must be removed as
	// a link, never followed.
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "releases", "1.2.3", "linked")); err != nil {
		t.Fatal(err)
	}

	removed, err := Remove(home, "antigravity", "linux")
	if err != nil || !removed {
		t.Fatalf("Remove = %v, %v; want true, nil", removed, err)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("managed root still exists: %v", err)
	}
	for _, kept := range []string{token, outside, Root(home, "codex")} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("%s was touched: %v", kept, err)
		}
	}
	if got := Inspect(home, "antigravity", "linux"); got.Present || got.Error != "" {
		t.Fatalf("after removal = %+v; want absent", got)
	}
	removed, err = Remove(home, "antigravity", "linux")
	if err != nil || removed {
		t.Fatalf("second Remove = %v, %v; want false, nil", removed, err)
	}
}

func TestRemoveRefusesWhatAIIntuneDidNotMake(t *testing.T) {
	t.Run("root is a link", func(t *testing.T) {
		home := t.TempDir()
		target := filepath.Join(home, "user-data")
		writeFile(t, filepath.Join(target, "releases", "x"), "keep")
		if err := os.MkdirAll(filepath.Dir(Root(home, "grok")), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, Root(home, "grok")); err != nil {
			t.Fatal(err)
		}
		if _, err := Remove(home, "grok", "linux"); !errors.Is(err, ErrNothingDeleted) {
			t.Fatalf("Remove of a linked managed root = %v; want an error that deleted nothing", err)
		}
		if _, err := os.Stat(filepath.Join(target, "releases", "x")); err != nil {
			t.Fatalf("link target was touched: %v", err)
		}
	})
	t.Run("parent is a link", func(t *testing.T) {
		home := t.TempDir()
		real := filepath.Join(home, "other")
		writeFile(t, filepath.Join(real, "grok", "releases", "x"), "keep")
		if err := os.MkdirAll(filepath.Join(home, ".local", "share"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(home, ".local", "share", "clawctl")); err != nil {
			t.Fatal(err)
		}
		if _, err := Remove(home, "grok", "linux"); !errors.Is(err, ErrNothingDeleted) {
			t.Fatalf("Remove under a linked parent directory = %v; want an error that deleted nothing", err)
		}
		if got := Inspect(home, "grok", "linux"); got.Error == "" {
			t.Fatalf("Inspect = %+v; want an error for the linked parent", got)
		}
		if _, err := os.Stat(filepath.Join(real, "grok", "releases", "x")); err != nil {
			t.Fatalf("link target was touched: %v", err)
		}
	})
	t.Run("no releases directory", func(t *testing.T) {
		home := t.TempDir()
		writeFile(t, filepath.Join(Root(home, "codex"), "notes.txt"), "keep")
		if _, err := Remove(home, "codex", "linux"); !errors.Is(err, ErrNothingDeleted) {
			t.Fatalf("Remove without a releases directory = %v; want an error that deleted nothing", err)
		}
		if _, err := os.Stat(filepath.Join(Root(home, "codex"), "notes.txt")); err != nil {
			t.Fatalf("the folder was touched: %v", err)
		}
	})
	t.Run("unsupported package or system", func(t *testing.T) {
		home := t.TempDir()
		installFixture(t, home, "claude-code")
		for _, c := range []struct{ id, goos string }{{"hermes-agent", "darwin"}, {"openclaw", "darwin"}, {"node-runtime", "darwin"}, {"node-runtime", "windows"}, {"bat-server", "windows"}, {"claude-code", "plan9"}} {
			if _, err := Remove(home, c.id, c.goos); !errors.Is(err, ErrNotRemovable) || !errors.Is(err, ErrNothingDeleted) {
				t.Fatalf("Remove(%s, %s) = %v; want ErrNotRemovable, deleting nothing", c.id, c.goos, err)
			}
		}
		if _, err := Remove("relative/home", "claude-code", "linux"); err == nil {
			t.Fatal("Remove accepted a relative home")
		}
	})
}

const hermesEnvBody = "HERMES_IMAGE=docker.io/nousresearch/hermes-agent:v2026.5.16\n" +
	"HERMES_IMAGE_INDEX=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n"

// TestHermesIsMeasuredByItsEnvironmentFile covers Hermes, whose data folder
// stays after a removal: what AI-Intune installed is the environment file
// that names its image, and the unit cannot start without it.
func TestHermesIsMeasuredByItsEnvironmentFile(t *testing.T) {
	home := t.TempDir()
	env := filepath.Join(home, ".config", "clawctl", "hermes.env")
	if Root(home, "hermes-agent") != env || RootSuffix("hermes-agent") != "/.config/clawctl/hermes.env" {
		t.Fatalf("Root = %q, RootSuffix = %q; want the environment file", Root(home, "hermes-agent"), RootSuffix("hermes-agent"))
	}
	data := filepath.Join(home, ".local", "share", "clawctl", "hermes", "data", "config.yaml")
	writeFile(t, data, "model: x\n")
	if got := Inspect(home, "hermes-agent", "linux"); got.Present || got.Error != "" || got.Root != env {
		t.Fatalf("data folder only = %+v; want absent with no error", got)
	}
	writeFile(t, env, hermesEnvBody)
	got := Inspect(home, "hermes-agent", "linux")
	if !got.Present || got.Current != "2026.5.16" || got.Releases != 0 || got.Error != "" || got.Root != env {
		t.Fatalf("installed = %+v; want present, current 2026.5.16", got)
	}

	removed, err := Remove(home, "hermes-agent", "linux")
	if err != nil || !removed {
		t.Fatalf("Remove = %v, %v; want true, nil", removed, err)
	}
	if _, err := os.Lstat(env); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hermes.env still exists: %v", err)
	}
	if _, err := os.Stat(data); err != nil {
		t.Fatalf("Hermes data was touched: %v", err)
	}
	if got := Inspect(home, "hermes-agent", "linux"); got.Present || got.Error != "" {
		t.Fatalf("after removal = %+v; want absent", got)
	}
	if removed, err := Remove(home, "hermes-agent", "linux"); err != nil || removed {
		t.Fatalf("second Remove = %v, %v; want false, nil", removed, err)
	}
}

func TestHermesEnvironmentFileAIIntuneDidNotWriteIsNotRemoved(t *testing.T) {
	t.Run("other contents", func(t *testing.T) {
		home := t.TempDir()
		env := Root(home, "hermes-agent")
		writeFile(t, env, "HERMES_IMAGE=docker.io/library/busybox:latest\n")
		if got := Inspect(home, "hermes-agent", "linux"); got.Present || got.Error == "" {
			t.Fatalf("Inspect = %+v; want an error", got)
		}
		if _, err := Remove(home, "hermes-agent", "linux"); err == nil {
			t.Fatal("Remove deleted an environment file AI-Intune did not write")
		}
		if _, err := os.Stat(env); err != nil {
			t.Fatalf("hermes.env was touched: %v", err)
		}
	})
	t.Run("link", func(t *testing.T) {
		home := t.TempDir()
		target := filepath.Join(home, "elsewhere.env")
		writeFile(t, target, hermesEnvBody)
		env := Root(home, "hermes-agent")
		if err := os.MkdirAll(filepath.Dir(env), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, env); err != nil {
			t.Fatal(err)
		}
		if got := Inspect(home, "hermes-agent", "linux"); got.Present || got.Error == "" {
			t.Fatalf("Inspect = %+v; want an error for a link", got)
		}
		if _, err := Remove(home, "hermes-agent", "linux"); err == nil {
			t.Fatal("Remove deleted a linked environment file")
		}
		if _, err := os.Stat(target); err != nil {
			t.Fatalf("link target was touched: %v", err)
		}
	})
	t.Run("linked parent", func(t *testing.T) {
		home := t.TempDir()
		real := filepath.Join(home, "other")
		writeFile(t, filepath.Join(real, "hermes.env"), hermesEnvBody)
		if err := os.MkdirAll(filepath.Join(home, ".config"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(home, ".config", "clawctl")); err != nil {
			t.Fatal(err)
		}
		if got := Inspect(home, "hermes-agent", "linux"); got.Present || got.Error == "" {
			t.Fatalf("Inspect = %+v; want an error for the linked parent", got)
		}
		if _, err := Remove(home, "hermes-agent", "linux"); err == nil {
			t.Fatal("Remove followed a linked parent directory")
		}
		if _, err := os.Stat(filepath.Join(real, "hermes.env")); err != nil {
			t.Fatalf("link target was touched: %v", err)
		}
	})
}
