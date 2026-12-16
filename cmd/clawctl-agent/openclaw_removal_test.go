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

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const openClawRemovalSpec = `{"kind":"package-removal","schema_version":1,"package_id":"openclaw","target_os":"linux"}`

const ownOpenClawUnit = "[Unit]\nDescription=my OpenClaw\n[Service]\n" +
	"ExecStart=/usr/bin/node /srv/openclaw/dist/index.js gateway --port 18789\n"

// openClawLayout is what an OpenClaw install leaves on a Linux machine.
type openClawLayout struct {
	home, root, unit, dropIn, config, hermesUnit string
}

// openClawInstalled lays out the unit file, AI-Intune's drop-in and release
// (each optional), the user's ~/.openclaw configuration and the Hermes unit
// the installer writes; removal must leave the last two alone.
func openClawInstalled(t *testing.T, unitBody string, dropIn, release bool) openClawLayout {
	t.Helper()
	home := t.TempDir()
	units := filepath.Join(home, ".config", "systemd", "user")
	l := openClawLayout{
		home:       home,
		root:       managedinstall.Root(home, "openclaw"),
		unit:       filepath.Join(units, openClawUnit),
		dropIn:     filepath.Join(units, openClawUnit+".d", openClawDropIn),
		config:     filepath.Join(home, ".openclaw", "openclaw.json"),
		hermesUnit: filepath.Join(units, "clawctl-hermes.service"),
	}
	for _, dir := range []string{l.root, filepath.Dir(l.dropIn), filepath.Dir(l.config)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		l.unit:       unitBody,
		l.config:     `{"gateway":{"mode":"local"}}`,
		l.hermesUnit: "[Unit]\nDescription=Hermes\n",
	}
	if dropIn {
		files[l.dropIn] = "[Service]\nExecStart=\nExecStart=/node /index.js gateway\n"
	}
	if release {
		index := filepath.Join(l.root, "releases", "2026.6.4", "lib", "node_modules", "openclaw", "dist", "index.js")
		files[index] = "// gateway\n"
		files[filepath.Join(l.root, "snapshots", "job-1", "previous.json")] = "{}"
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if release {
		if err := os.Symlink("releases/2026.6.4", filepath.Join(l.root, "current")); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

// fakeOpenClawSystemd answers like `systemctl --user` for openclaw-gateway.
type fakeOpenClawSystemd struct {
	fragment string
	fail     string
	calls    []string
}

func (f *fakeOpenClawSystemd) run(_ context.Context, args ...string) (string, string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if len(args) < 2 || args[0] != "--user" {
		return "", "unexpected call", errors.New("exit status 1")
	}
	if args[1] == f.fail {
		return "", "Failed to " + args[1] + ": Access denied", errors.New("exit status 1")
	}
	if args[1] == "show" {
		return "FragmentPath=" + f.fragment + "\n", "", nil
	}
	return "", "", nil
}

func runOpenClawRemoval(t *testing.T, l openClawLayout, systemd *fakeOpenClawSystemd) ([]model.JobVerificationRequest, error) {
	t.Helper()
	exec := packageRemovalExecutor{home: l.home, targetOS: "linux", systemctl: systemd.run,
		now: func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) }}
	return exec.Run(context.Background(), removalJob(openClawRemovalSpec, "openclaw", "openclaw"))
}

func assertExists(t *testing.T, path, what string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("%s is gone: %v", what, err)
	}
}

func assertGone(t *testing.T, path, what string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s is still there: %v", what, err)
	}
}

func TestOpenClawRemovalOnTheInstallersUnitStopsDisablesAndDeletes(t *testing.T) {
	l := openClawInstalled(t, installerOpenClawUnit(t), true, true)
	systemd := &fakeOpenClawSystemd{fragment: l.unit}
	got, err := runOpenClawRemoval(t, l, systemd)
	if err != nil || len(got) != 1 || !got[0].Passed || got[0].StdoutExcerpt != model.PackageRemovalVerificationStdout {
		t.Fatalf("Run = %+v, %v; want passed evidence", got, err)
	}
	if got[0].Command != "test ! -e "+l.root {
		t.Fatalf("evidence command = %q", got[0].Command)
	}
	want := []string{
		"--user show openclaw-gateway.service -p FragmentPath",
		"--user stop openclaw-gateway.service",
		"--user disable openclaw-gateway.service",
		"--user daemon-reload",
	}
	if !reflect.DeepEqual(systemd.calls, want) {
		t.Fatalf("systemctl calls = %q; want %q", systemd.calls, want)
	}
	assertGone(t, l.root, "AI-Intune's OpenClaw folder")
	assertGone(t, l.dropIn, "AI-Intune's drop-in")
	assertExists(t, l.unit, "the installer's unit file")
	assertExists(t, l.config, "the user's ~/.openclaw configuration")
	assertExists(t, l.hermesUnit, "the Hermes unit")
}

func TestOpenClawRemovalTurnsDownTheUsersOwnUnitAndChangesNothing(t *testing.T) {
	for name, layout := range map[string]struct{ dropIn, release bool }{
		"drop-in and release": {true, true},
		"release only":        {false, true},
		"drop-in only":        {true, false},
	} {
		t.Run(name, func(t *testing.T) {
			l := openClawInstalled(t, ownOpenClawUnit, layout.dropIn, layout.release)
			systemd := &fakeOpenClawSystemd{fragment: l.unit}
			got, err := runOpenClawRemoval(t, l, systemd)
			var reject *rejectError
			if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed || got != nil {
				t.Fatalf("Run = %+v, %v; want a precondition rejection", got, err)
			}
			if !strings.Contains(reject.Detail, l.unit) || !strings.Contains(reject.Detail, "Nothing was changed") {
				t.Fatalf("rejection does not name the unit: %q", reject.Detail)
			}
			if want := []string{"--user show openclaw-gateway.service -p FragmentPath"}; !reflect.DeepEqual(systemd.calls, want) {
				t.Fatalf("systemctl calls = %q; want only the question", systemd.calls)
			}
			assertExists(t, l.root, "AI-Intune's OpenClaw folder")
			if layout.dropIn {
				assertExists(t, l.dropIn, "AI-Intune's drop-in")
			}
			if body, err := os.ReadFile(l.unit); err != nil || string(body) != ownOpenClawUnit {
				t.Fatalf("the user's unit was touched: %q, %v", body, err)
			}
		})
	}
}

func TestOpenClawRemovalKeepsTheFolderWhenSystemdRefuses(t *testing.T) {
	for _, step := range []string{"stop", "disable", "daemon-reload"} {
		t.Run(step, func(t *testing.T) {
			l := openClawInstalled(t, installerOpenClawUnit(t), true, true)
			systemd := &fakeOpenClawSystemd{fragment: l.unit, fail: step}
			got, err := runOpenClawRemoval(t, l, systemd)
			if err != nil || len(got) != 1 || got[0].Passed || got[0].ExitCode == 0 {
				t.Fatalf("Run = %+v, %v; want failed evidence", got, err)
			}
			if !strings.Contains(got[0].StderrExcerpt, "Access denied") || !strings.Contains(got[0].StderrExcerpt, "folder was kept") {
				t.Fatalf("evidence does not say why: %q", got[0].StderrExcerpt)
			}
			assertExists(t, l.root, "AI-Intune's OpenClaw folder")
			assertExists(t, l.config, "the user's ~/.openclaw configuration")
		})
	}
}

func TestOpenClawRemovalWithoutTheUnitDeletesALeftoverDropIn(t *testing.T) {
	l := openClawInstalled(t, installerOpenClawUnit(t), true, true)
	if err := os.Remove(l.unit); err != nil {
		t.Fatal(err)
	}
	systemd := &fakeOpenClawSystemd{fragment: ""}
	got, err := runOpenClawRemoval(t, l, systemd)
	if err != nil || len(got) != 1 || !got[0].Passed {
		t.Fatalf("Run = %+v, %v; want passed evidence", got, err)
	}
	want := []string{"--user show openclaw-gateway.service -p FragmentPath", "--user daemon-reload"}
	if !reflect.DeepEqual(systemd.calls, want) {
		t.Fatalf("systemctl calls = %q; want %q", systemd.calls, want)
	}
	assertGone(t, l.dropIn, "AI-Intune's drop-in")
	assertGone(t, l.root, "AI-Intune's OpenClaw folder")
}

func TestOpenClawRemovalOfTheEmptyInstallerFolder(t *testing.T) {
	l := openClawInstalled(t, installerOpenClawUnit(t), false, false)
	got, err := runOpenClawRemoval(t, l, &fakeOpenClawSystemd{fragment: l.unit})
	if err != nil || len(got) != 1 || !got[0].Passed {
		t.Fatalf("Run = %+v, %v; want passed evidence", got, err)
	}
	assertGone(t, l.root, "the installer's empty OpenClaw folder")
	assertExists(t, l.unit, "the installer's unit file")
}

func TestOpenClawRemovalRefusesWhatItCannotRead(t *testing.T) {
	t.Run("drop-in path is not a file", func(t *testing.T) {
		l := openClawInstalled(t, installerOpenClawUnit(t), false, true)
		if err := os.Mkdir(l.dropIn, 0o700); err != nil {
			t.Fatal(err)
		}
		systemd := &fakeOpenClawSystemd{fragment: l.unit}
		_, err := runOpenClawRemoval(t, l, systemd)
		var reject *rejectError
		if !errors.As(err, &reject) || !strings.Contains(reject.Detail, "not a file AI-Intune wrote") || len(systemd.calls) != 0 {
			t.Fatalf("err = %v, calls %q; want a rejection before any systemctl call", err, systemd.calls)
		}
		assertExists(t, l.root, "AI-Intune's OpenClaw folder")
	})
	t.Run("systemd does not answer", func(t *testing.T) {
		l := openClawInstalled(t, installerOpenClawUnit(t), true, true)
		_, err := runOpenClawRemoval(t, l, &fakeOpenClawSystemd{fragment: l.unit, fail: "show"})
		var reject *rejectError
		if !errors.As(err, &reject) || !strings.Contains(reject.Detail, "could not ask systemd") {
			t.Fatalf("err = %v; want a rejection", err)
		}
		assertExists(t, l.root, "AI-Intune's OpenClaw folder")
		assertExists(t, l.dropIn, "AI-Intune's drop-in")
	})
	t.Run("unit file cannot be read", func(t *testing.T) {
		l := openClawInstalled(t, installerOpenClawUnit(t), true, true)
		_, err := runOpenClawRemoval(t, l, &fakeOpenClawSystemd{fragment: filepath.Join(l.home, "missing.service")})
		var reject *rejectError
		if !errors.As(err, &reject) || !strings.Contains(reject.Detail, "could not read") {
			t.Fatalf("err = %v; want a rejection", err)
		}
		assertExists(t, l.root, "AI-Intune's OpenClaw folder")
	})
}
