package aipolicy

import (
	"reflect"
	"strings"
	"testing"
)

func TestTargets(t *testing.T) {
	want := []struct {
		id                     FileID
		mode                   Mode
		linux, darwin, windows string
	}{
		{FileClaudeSettings, ModeOwnedKeys, "/etc/claude-code/managed-settings.json", "/Library/Application Support/ClaudeCode/managed-settings.json", `%ProgramFiles%\ClaudeCode\managed-settings.json`},
		{FileCodexRequirements, ModeVerifyOnly, "/etc/codex/requirements.toml", "/private/etc/codex/requirements.toml", `%ProgramData%\OpenAI\Codex\requirements.toml`},
		{FileRole, ModeOwnedFile, "/etc/clawctl/ai-role.json", "/Library/Application Support/clawctl/ai-role.json", `%ProgramData%\clawctl\ai-role.json`},
	}
	targets := Targets()
	if len(targets) != len(want) {
		t.Fatal("wrong target count")
	}
	for i, target := range targets {
		w := want[i]
		if target.ID != w.id || target.Mode != w.mode || target.Writable() != (w.id != FileCodexRequirements) {
			t.Fatalf("wrong target or mode at index %d", i)
		}
		got, ok := TargetByID(w.id)
		if !ok || !reflect.DeepEqual(got, target) {
			t.Fatalf("lookup failed at index %d", i)
		}
		if target.DisplayPath("linux") != w.linux || target.DisplayPath("darwin") != w.darwin ||
			target.DisplayPath("windows") != w.windows || target.DisplayPath("other") != "" {
			t.Fatalf("wrong display path at index %d", i)
		}
		for _, parts := range [][]string{target.Linux, target.Darwin, target.Windows} {
			for _, part := range parts {
				if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\`) {
					t.Fatalf("invalid path component at index %d", i)
				}
			}
			parts[0] = "changed"
		}
		targets[i].ID = ""
		if !reflect.DeepEqual(Targets()[i], got) || got.Linux[0] == "changed" {
			t.Fatal("target table shares mutable state")
		}
	}
	if _, ok := TargetByID("other"); ok {
		t.Fatal("unknown target accepted")
	}
}
