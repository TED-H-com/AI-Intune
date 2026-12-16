package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const batServerRemovalSpec = `{"kind":"package-removal","schema_version":1,"package_id":"bat-server","target_os":"linux"}`

// batServerInstalled lays out what the BAT Server install leaves: a release,
// the token and data in AI-Intune's folder, the unit file there, and, when
// linked, systemd's link to it. It also puts the user's own bat-server.service
// next to that link, which removal must leave alone.
func batServerInstalled(t *testing.T, linked bool) (home, root, link, own string) {
	t.Helper()
	home = t.TempDir()
	root = model.BATServerRoot(home)
	release := filepath.Join(root, "releases", "3.2.10")
	for _, dir := range []string{release, model.BATServerDataDir(home), filepath.Dir(model.BATServerTokenFile(home))} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		filepath.Join(release, managedinstall.ArtifactMarker): "sha256:x\n",
		model.BATServerTokenFile(home):                        "token\n",
		filepath.Join(model.BATServerDataDir(home), "state"):  "{}",
		model.BATServerUnitFile(home):                         "[Unit]\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	units := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	own = filepath.Join(units, "bat-server.service")
	if err := os.WriteFile(own, []byte("[Unit]\nDescription=mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link = filepath.Join(units, model.BATServerUnit)
	if linked {
		if err := os.Symlink(model.BATServerUnitFile(home), link); err != nil {
			t.Fatal(err)
		}
	}
	return home, root, link, own
}

// fakeUserSystemd answers like `systemctl --user` for one unit: disable
// removes the link, as the real one does for a linked unit.
type fakeUserSystemd struct {
	link   string
	active string
	fail   string
	keep   bool
	calls  []string
}

func (f *fakeUserSystemd) run(_ context.Context, args ...string) (string, string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if len(args) < 2 || args[0] != "--user" {
		return "", "unexpected call", errors.New("exit status 1")
	}
	if args[1] == f.fail {
		return "", "Failed to " + args[1] + " unit: Access denied", errors.New("exit status 1")
	}
	switch args[1] {
	case "is-active":
		return f.active + "\n", "", nil
	case "stop":
		f.active = "inactive"
	case "disable":
		if !f.keep {
			if err := os.Remove(f.link); err != nil {
				return "", err.Error(), err
			}
		}
	}
	return "", "", nil
}

func runBATServerRemoval(t *testing.T, home string, systemd *fakeUserSystemd) model.JobVerificationRequest {
	t.Helper()
	exec := packageRemovalExecutor{home: home, targetOS: "linux", systemctl: systemd.run,
		now: func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) }}
	got, err := exec.Run(context.Background(), removalJob(batServerRemovalSpec, "bat-server", "bat-server"))
	if err != nil || len(got) != 1 {
		t.Fatalf("Run = %+v, %v; want one verification", got, err)
	}
	if got[0].RuleID != model.PackageRemovalVerificationRuleID || got[0].Command != "test ! -e "+model.BATServerRoot(home) {
		t.Fatalf("evidence names %q %q", got[0].RuleID, got[0].Command)
	}
	return got[0]
}

func TestBATServerRemovalStopsAndDisablesTheUnitThenDeletesTheFolder(t *testing.T) {
	home, root, link, own := batServerInstalled(t, true)
	systemd := &fakeUserSystemd{link: link, active: "active"}
	got := runBATServerRemoval(t, home, systemd)
	if !got.Passed || got.StdoutExcerpt != model.PackageRemovalVerificationStdout {
		t.Fatalf("evidence = %+v; want passed", got)
	}
	want := []string{
		"--user stop clawctl-bat-server.service",
		"--user disable clawctl-bat-server.service",
		"--user daemon-reload",
	}
	if !reflect.DeepEqual(systemd.calls, want) {
		t.Fatalf("systemctl calls = %q; want %q", systemd.calls, want)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("BAT Server folder (token and data included) still exists: %v", err)
	}
	if body, err := os.ReadFile(own); err != nil || !strings.Contains(string(body), "mine") {
		t.Fatalf("the user's own bat-server.service was touched: %q, %v", body, err)
	}

	// Removing again finds nothing to stop and reports the folder absent.
	again := &fakeUserSystemd{link: link, active: "inactive"}
	if got := runBATServerRemoval(t, home, again); !got.Passed {
		t.Fatalf("second removal = %+v; want passed", got)
	}
	if !reflect.DeepEqual(again.calls, []string{"--user is-active clawctl-bat-server.service"}) {
		t.Fatalf("second removal ran %q; want only is-active", again.calls)
	}
}

func TestBATServerRemovalWithoutLinkStopsOnlyARunningUnit(t *testing.T) {
	for _, state := range []string{"inactive", "failed", "unknown", "active"} {
		t.Run(state, func(t *testing.T) {
			home, root, link, _ := batServerInstalled(t, false)
			systemd := &fakeUserSystemd{link: link, active: state}
			if got := runBATServerRemoval(t, home, systemd); !got.Passed {
				t.Fatalf("evidence = %+v; want passed", got)
			}
			want := []string{"--user is-active clawctl-bat-server.service"}
			if state == "active" {
				want = append(want, "--user stop clawctl-bat-server.service")
			}
			if !reflect.DeepEqual(systemd.calls, want) {
				t.Fatalf("systemctl calls = %q; want %q", systemd.calls, want)
			}
			if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("folder still exists: %v", err)
			}
		})
	}
}

func TestBATServerRemovalKeepsTheFolderWhenTheServiceDoesNotStop(t *testing.T) {
	// A stop that fails changes nothing: the removal is a rejection, so the
	// job reads as not applied. Once the service is stopped, a later failure
	// leaves the device part way and stays failed evidence.
	cases := map[string]struct {
		systemd  *fakeUserSystemd
		detail   string
		rejected bool
		unlinked bool
	}{
		"stop refused": {&fakeUserSystemd{active: "active", fail: "stop"},
			"stop clawctl-bat-server.service: exit status 1: Failed to stop unit: Access denied. " +
				"BAT Server was not removed, and nothing was deleted.", true, false},
		"stop refused without the link": {&fakeUserSystemd{active: "active", fail: "stop"},
			"stop clawctl-bat-server.service: exit status 1: Failed to stop unit: Access denied. " +
				"BAT Server was not removed, and nothing was deleted.", true, true},
		"disable refused": {&fakeUserSystemd{active: "active", fail: "disable"}, "disable clawctl-bat-server.service: exit status 1: Failed to disable unit: Access denied", false, false},
		"reload refused":  {&fakeUserSystemd{active: "active", fail: "daemon-reload"}, "daemon-reload: exit status 1: Failed to daemon-reload unit: Access denied", false, false},
		"link left":       {&fakeUserSystemd{active: "active", keep: true}, "is still there after systemctl --user disable", false, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			home, root, link, _ := batServerInstalled(t, !tc.unlinked)
			tc.systemd.link = link
			if tc.rejected {
				exec := packageRemovalExecutor{home: home, targetOS: "linux", systemctl: tc.systemd.run}
				got, err := exec.Run(context.Background(), removalJob(batServerRemovalSpec, "bat-server", "bat-server"))
				wantRemovalRejected(t, got, err, tc.detail)
			} else {
				got := runBATServerRemoval(t, home, tc.systemd)
				if got.Passed || got.ExitCode != 1 || !strings.Contains(got.StderrExcerpt, tc.detail) {
					t.Fatalf("evidence = %+v; want a failure naming %q", got, tc.detail)
				}
			}
			if _, err := os.Stat(model.BATServerTokenFile(home)); err != nil {
				t.Fatalf("folder was deleted although the service did not stop: %v", err)
			}
			if _, err := os.Stat(root); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBATServerRemovalLeavesAForeignUnitAlone(t *testing.T) {
	for name, place := range map[string]func(link, home string) error{
		"plain file": func(link, _ string) error { return os.WriteFile(link, []byte("[Unit]\n"), 0o644) },
		"other link": func(link, home string) error { return os.Symlink(filepath.Join(home, "elsewhere.service"), link) },
	} {
		t.Run(name, func(t *testing.T) {
			home, root, link, _ := batServerInstalled(t, false)
			if err := place(link, home); err != nil {
				t.Fatal(err)
			}
			systemd := &fakeUserSystemd{link: link, active: "active"}
			exec := packageRemovalExecutor{home: home, targetOS: "linux", systemctl: systemd.run}
			got, err := exec.Run(context.Background(), removalJob(batServerRemovalSpec, "bat-server", "bat-server"))
			wantRemovalRejected(t, got, err, link+" is not a link created by AI-Intune, so BAT Server was not removed. "+
				"Remove that file, then remove BAT Server again. Nothing was deleted.")
			if len(systemd.calls) != 0 {
				t.Fatalf("systemctl ran %q on a unit AI-Intune did not make", systemd.calls)
			}
			if _, err := os.Lstat(link); err != nil {
				t.Fatalf("foreign unit was touched: %v", err)
			}
			if _, err := os.Stat(root); err != nil {
				t.Fatalf("folder was deleted: %v", err)
			}
		})
	}
}

func TestOtherPackagesNeverCallSystemctl(t *testing.T) {
	home := t.TempDir()
	release := filepath.Join(managedinstall.Root(home, "codex"), "releases", "1.0.0")
	if err := os.MkdirAll(release, 0o755); err != nil {
		t.Fatal(err)
	}
	systemd := &fakeUserSystemd{active: "active"}
	exec := packageRemovalExecutor{home: home, targetOS: "linux", systemctl: systemd.run}
	got, err := exec.Run(context.Background(), removalJob(
		`{"kind":"package-removal","schema_version":1,"package_id":"codex","target_os":"linux"}`, "codex", "codex"))
	if err != nil || len(got) != 1 || !got[0].Passed || len(systemd.calls) != 0 {
		t.Fatalf("codex removal = %+v, %v, systemctl %q", got, err, systemd.calls)
	}
}
