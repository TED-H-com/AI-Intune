package aipolicy

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestHelperLayout(t *testing.T) {
	for _, tc := range []struct {
		goos, binary, config, state, status, inbox string
	}{
		{"linux", "usr/local/libexec/clawctl/clawctl-policy-helper", "etc/clawctl",
			"var/lib/clawctl-policy", "var/lib/clawctl-policy-status", ""},
		{"darwin", "usr/local/libexec/clawctl/clawctl-policy-helper", "Library/Application Support/clawctl",
			"Library/Application Support/clawctl-policy", "Library/Application Support/clawctl-policy-status",
			"Library/Application Support/clawctl-policy-inbox"},
		{"windows", "ProgramFiles/clawctl/clawctl-policy-helper.exe", "ProgramData/clawctl",
			"ProgramData/clawctl-policy", "ProgramData/clawctl-policy-status", "ProgramData/clawctl-policy-inbox"},
	} {
		t.Run(tc.goos, func(t *testing.T) {
			want := Layout{
				Binary:    strings.Split(tc.binary, "/"),
				ConfigDir: strings.Split(tc.config, "/"),
				StateDir:  strings.Split(tc.state, "/"),
				StatusDir: strings.Split(tc.status, "/"),
			}
			if tc.inbox != "" {
				want.Inbox = strings.Split(tc.inbox, "/")
			}
			got, ok := HelperLayout(tc.goos)
			if !ok || !reflect.DeepEqual(got, want) {
				t.Fatalf("unexpected layout: %+v", got)
			}
			for _, parts := range [][]string{got.Binary, got.ConfigDir, got.StateDir, got.StatusDir, got.Inbox} {
				clear(parts)
			}
			if again, ok := HelperLayout(tc.goos); !ok || !reflect.DeepEqual(again, want) {
				t.Fatal("layout shares mutable state")
			}
		})
	}
	if _, ok := HelperLayout("other"); ok {
		t.Fatal("unknown OS accepted")
	}
	want := []string{".config", "clawctl", "ai-policy"}
	suffix := LinuxInboxSuffix()
	if !slices.Equal(suffix, want) {
		t.Fatal("wrong Linux inbox suffix")
	}
	clear(suffix)
	if !slices.Equal(LinuxInboxSuffix(), want) {
		t.Fatal("Linux inbox suffix shares mutable state")
	}
}

func TestTargetPath(t *testing.T) {
	for _, target := range Targets() {
		for goos, want := range map[string][]string{
			"linux":   slices.Clone(target.Linux),
			"darwin":  slices.Clone(target.Darwin),
			"windows": append([]string{string(target.WindowsRoot)}, target.Windows...),
		} {
			path, ok := target.Path(goos)
			if !ok || !slices.Equal(path, want) {
				t.Fatalf("wrong path for %s on %s", target.ID, goos)
			}
			if target.ID == FileRole {
				layout, ok := HelperLayout(goos)
				if !ok || !slices.Equal(layout.ConfigDir, path[:len(path)-1]) {
					t.Fatalf("role and helper config parents differ on %s", goos)
				}
			}
			clear(path)
			if again, ok := target.Path(goos); !ok || !slices.Equal(again, want) {
				t.Fatalf("shared path for %s on %s", target.ID, goos)
			}
		}
		if _, ok := target.Path("other"); ok {
			t.Fatal("unknown OS accepted")
		}
	}
}
