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

const (
	hermesRemovalSpec = `{"kind":"package-removal","schema_version":1,"package_id":"hermes-agent","target_os":"linux"}`
	hermesTestImage   = "docker.io/nousresearch/hermes-agent:v2026.5.16"
	hermesTestEnv     = "HERMES_IMAGE=" + hermesTestImage + "\n" +
		"HERMES_IMAGE_INDEX=sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" + "\n"
)

// hermesLayout is what a Hermes install leaves on a Linux machine.
type hermesLayout struct {
	home, env, data, unit, openClawUnit, staging string
}

// hermesInstalled lays out the environment file the Hermes job writes (when
// env is not empty), the user's Hermes data, the units the installer writes
// and a staging folder an interrupted install left.
func hermesInstalled(t *testing.T, env string) hermesLayout {
	t.Helper()
	home := t.TempDir()
	units := filepath.Join(home, ".config", "systemd", "user")
	hermes := filepath.Join(home, ".local", "share", "clawctl", "hermes")
	l := hermesLayout{
		home:         home,
		env:          managedinstall.Root(home, "hermes-agent"),
		data:         filepath.Join(hermes, "data", "config.yaml"),
		unit:         filepath.Join(units, hermesUnit),
		openClawUnit: filepath.Join(units, openClawUnit),
		staging:      filepath.Join(hermes, ".staging-job-0", "hermes-oci.tgz"),
	}
	files := map[string]string{
		l.data:         "model: local\n",
		l.unit:         "[Unit]\nDescription=AI-Intune managed Hermes Agent\n",
		l.openClawUnit: "[Unit]\nDescription=OpenClaw\n",
		l.staging:      "partial bundle",
	}
	if env != "" {
		files[l.env] = env
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

// fakeHermesSystemd answers like `systemctl --user` for clawctl-hermes.
type fakeHermesSystemd struct {
	loaded, active, enabled bool
	fail                    string // a verb that fails
	stuck                   bool   // stop leaves the unit running
	calls                   []string
}

func (f *fakeHermesSystemd) run(_ context.Context, args ...string) (string, string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if len(args) < 3 || args[0] != "--user" || args[2] != hermesUnit {
		return "", "unexpected call", errors.New("exit status 1")
	}
	if args[1] == f.fail {
		return "", "Failed to " + args[1] + ": Access denied", errors.New("exit status 1")
	}
	switch args[1] {
	case "show":
		load, active, file := "not-found", "inactive", ""
		if f.loaded {
			load, file = "loaded", "disabled"
		}
		if f.active {
			active = "active"
		}
		if f.enabled {
			file = "enabled"
		}
		return "LoadState=" + load + "\nActiveState=" + active + "\nUnitFileState=" + file + "\n", "", nil
	case "stop":
		f.active = f.active && f.stuck
	case "disable":
		f.enabled = false
	default:
		return "", "unexpected verb", errors.New("exit status 1")
	}
	return "", "", nil
}

// fakeHermesPodman answers like `systemd-run --user ... -- podman` for
// rootless Podman holding the images in images.
type fakeHermesPodman struct {
	images     map[string]bool
	container  bool
	askFails   bool // systemd-run cannot reach the user's session
	rmiFails   bool
	calls      []string
	unitsSeen  map[string]bool
	reusedUnit bool
}

func (f *fakeHermesPodman) run(_ context.Context, name string, args ...string) (string, string, error) {
	if name != "systemd-run" {
		return "", "unexpected program " + name, errors.New("exit status 1")
	}
	sep := -1
	unit := ""
	for i, arg := range args {
		if u, ok := strings.CutPrefix(arg, "--unit="); ok && sep < 0 {
			unit = u
		}
		if arg == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+1 >= len(args) || args[sep+1] != hermesPodmanPath || args[0] != "--user" {
		return "", "unexpected systemd-run call", errors.New("exit status 1")
	}
	if f.unitsSeen == nil {
		f.unitsSeen = map[string]bool{}
	}
	if f.unitsSeen[unit] {
		f.reusedUnit = true
	}
	f.unitsSeen[unit] = true
	podman := args[sep+2:]
	f.calls = append(f.calls, strings.Join(podman, " "))
	if f.askFails {
		return "", "Failed to connect to bus: No medium found", errors.New("exit status 1")
	}
	switch {
	case reflect.DeepEqual(podman, []string{"rm", "--force", "--ignore", hermesContainer}):
		f.container = false
	case len(podman) == 3 && podman[0] == "image" && podman[1] == "exists":
		if !f.images[podman[2]] {
			return "", "", errors.New("exit status 1")
		}
	case len(podman) == 2 && podman[0] == "rmi":
		if f.rmiFails {
			return "", "Error: image used by container", errors.New("exit status 2")
		}
		delete(f.images, podman[1])
	default:
		return "", "unexpected podman call", errors.New("exit status 125")
	}
	return "", "", nil
}

func runHermesRemoval(t *testing.T, l hermesLayout, systemd *fakeHermesSystemd, podman *fakeHermesPodman) ([]model.JobVerificationRequest, error) {
	t.Helper()
	exec := packageRemovalExecutor{home: l.home, targetOS: "linux", systemctl: systemd.run, run: podman.run,
		now: func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) }}
	return exec.Run(context.Background(), removalJob(hermesRemovalSpec, "hermes-agent", "hermes-agent"))
}

func TestHermesRemovalStopsDisablesDeletesImageAndSettingsKeepsData(t *testing.T) {
	l := hermesInstalled(t, hermesTestEnv)
	systemd := &fakeHermesSystemd{loaded: true, active: true, enabled: true}
	podman := &fakeHermesPodman{images: map[string]bool{hermesTestImage: true, "docker.io/library/other:1": true}, container: true}
	checks, err := runHermesRemoval(t, l, systemd, podman)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 1 || !checks[0].Passed || checks[0].RuleID != model.PackageRemovalVerificationRuleID ||
		checks[0].Command != "test ! -e "+l.env || checks[0].StdoutExcerpt != model.PackageRemovalVerificationStdout {
		t.Fatalf("evidence=%+v", checks)
	}
	wantSystemd := []string{
		"--user show " + hermesUnit + " -p LoadState -p ActiveState -p UnitFileState",
		"--user stop " + hermesUnit,
		"--user disable " + hermesUnit,
		"--user show " + hermesUnit + " -p LoadState -p ActiveState -p UnitFileState",
	}
	if !reflect.DeepEqual(systemd.calls, wantSystemd) {
		t.Fatalf("systemctl calls=%q want %q", systemd.calls, wantSystemd)
	}
	wantPodman := []string{
		"image exists " + hermesTestImage,
		"rm --force --ignore " + hermesContainer,
		"rmi " + hermesTestImage,
		"image exists " + hermesTestImage,
	}
	if !reflect.DeepEqual(podman.calls, wantPodman) {
		t.Fatalf("podman calls=%q want %q", podman.calls, wantPodman)
	}
	if podman.reusedUnit {
		t.Fatal("two podman steps ran under one transient unit name")
	}
	if podman.images[hermesTestImage] || !podman.images["docker.io/library/other:1"] || podman.container {
		t.Fatalf("images=%v container=%v", podman.images, podman.container)
	}
	assertGone(t, l.env, "Hermes settings")
	assertGone(t, filepath.Dir(l.staging), "the leftover staging folder")
	assertExists(t, l.data, "the user's Hermes data")
	assertExists(t, l.unit, "the installer's Hermes unit file")
	assertExists(t, l.openClawUnit, "OpenClaw's unit file")
	if measured := managedinstall.Inspect(l.home, "hermes-agent", "linux"); measured.Present || measured.Error != "" {
		t.Fatalf("Hermes still measured: %+v", measured)
	}
}

func TestHermesRemovalWithImageAlreadyGoneDeletesSettings(t *testing.T) {
	l := hermesInstalled(t, hermesTestEnv)
	systemd := &fakeHermesSystemd{loaded: true}
	podman := &fakeHermesPodman{images: map[string]bool{}}
	checks, err := runHermesRemoval(t, l, systemd, podman)
	if err != nil || len(checks) != 1 || !checks[0].Passed {
		t.Fatalf("checks=%+v err=%v", checks, err)
	}
	for _, call := range podman.calls {
		if strings.HasPrefix(call, "rmi") {
			t.Fatalf("removed an image Podman does not hold: %q", podman.calls)
		}
	}
	assertGone(t, l.env, "Hermes settings")
	assertExists(t, l.data, "the user's Hermes data")
}

func TestHermesRemovalWithNothingLeftPassesWithoutPodman(t *testing.T) {
	l := hermesInstalled(t, "")
	systemd := &fakeHermesSystemd{}
	podman := &fakeHermesPodman{}
	checks, err := runHermesRemoval(t, l, systemd, podman)
	if err != nil || len(checks) != 1 || !checks[0].Passed {
		t.Fatalf("checks=%+v err=%v", checks, err)
	}
	if len(systemd.calls) != 1 || len(podman.calls) != 0 {
		t.Fatalf("systemctl=%q podman=%q", systemd.calls, podman.calls)
	}
	assertExists(t, l.data, "the user's Hermes data")
}

func TestHermesRemovalKeepsSettingsAndImageWhenSystemdFails(t *testing.T) {
	// A stop that fails changes nothing, so it is a rejection (not applied);
	// a disable that fails leaves Hermes stopped, which is failed evidence.
	for _, verb := range []string{"stop", "disable"} {
		t.Run(verb, func(t *testing.T) {
			l := hermesInstalled(t, hermesTestEnv)
			systemd := &fakeHermesSystemd{loaded: true, active: true, enabled: true, fail: verb}
			podman := &fakeHermesPodman{images: map[string]bool{hermesTestImage: true}}
			checks, err := runHermesRemoval(t, l, systemd, podman)
			if verb == "stop" {
				wantRemovalRejected(t, checks, err, "stop clawctl-hermes.service: ",
					". Hermes Agent was not removed, and nothing was deleted.")
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if len(checks) != 1 || checks[0].Passed || !strings.Contains(checks[0].StderrExcerpt, verb) ||
					!strings.Contains(checks[0].StderrExcerpt, "settings were kept") {
					t.Fatalf("evidence=%+v", checks)
				}
			}
			if !podman.images[hermesTestImage] {
				t.Fatal("image deleted although Hermes could not be stopped")
			}
			assertExists(t, l.env, "Hermes settings")
			assertExists(t, l.data, "the user's Hermes data")
		})
	}
}

func TestHermesRemovalKeepsSettingsWhenTheUnitStillRuns(t *testing.T) {
	l := hermesInstalled(t, hermesTestEnv)
	systemd := &fakeHermesSystemd{loaded: true, active: true, enabled: true, stuck: true}
	podman := &fakeHermesPodman{images: map[string]bool{hermesTestImage: true}}
	checks, err := runHermesRemoval(t, l, systemd, podman)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 1 || checks[0].Passed || !strings.Contains(checks[0].StderrExcerpt, "still running") {
		t.Fatalf("evidence=%+v", checks)
	}
	if !podman.images[hermesTestImage] {
		t.Fatal("image deleted while Hermes still runs")
	}
	assertExists(t, l.env, "Hermes settings")
}

func TestHermesRemovalKeepsSettingsWhenTheImageCannotBeDeleted(t *testing.T) {
	l := hermesInstalled(t, hermesTestEnv)
	systemd := &fakeHermesSystemd{loaded: true, active: true, enabled: true}
	podman := &fakeHermesPodman{images: map[string]bool{hermesTestImage: true}, rmiFails: true}
	checks, err := runHermesRemoval(t, l, systemd, podman)
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 1 || checks[0].Passed || !strings.Contains(checks[0].StderrExcerpt, "image used by container") ||
		!strings.Contains(checks[0].StderrExcerpt, "settings were kept") {
		t.Fatalf("evidence=%+v", checks)
	}
	assertExists(t, l.env, "Hermes settings")
	assertExists(t, l.data, "the user's Hermes data")
}

func TestHermesRemovalRefusesBeforeAnyChange(t *testing.T) {
	foreign := strings.Replace(hermesTestEnv, "nousresearch/hermes-agent", "someone/else", 1)
	cases := map[string]struct {
		env     string
		systemd *fakeHermesSystemd
		podman  *fakeHermesPodman
		want    string
	}{
		"settings AI-Intune did not write": {foreign, &fakeHermesSystemd{loaded: true, active: true},
			&fakeHermesPodman{images: map[string]bool{hermesTestImage: true}}, "AI-Intune did not write it"},
		"systemd cannot be asked": {hermesTestEnv, &fakeHermesSystemd{loaded: true, active: true, fail: "show"},
			&fakeHermesPodman{images: map[string]bool{hermesTestImage: true}}, "could not ask systemd"},
		"podman cannot be asked": {hermesTestEnv, &fakeHermesSystemd{loaded: true, active: true},
			&fakeHermesPodman{images: map[string]bool{hermesTestImage: true}, askFails: true}, "could not ask Podman"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			l := hermesInstalled(t, tc.env)
			checks, err := runHermesRemoval(t, l, tc.systemd, tc.podman)
			var rejected *rejectError
			if !errors.As(err, &rejected) || checks != nil || !strings.Contains(rejected.Detail, tc.want) ||
				!strings.Contains(rejected.Detail, "not removed") {
				t.Fatalf("checks=%+v err=%v", checks, err)
			}
			for _, call := range tc.systemd.calls {
				if !strings.HasPrefix(call, "--user show ") {
					t.Fatalf("changed systemd before refusing: %q", tc.systemd.calls)
				}
			}
			for _, call := range tc.podman.calls {
				if !strings.HasPrefix(call, "image exists ") {
					t.Fatalf("changed Podman before refusing: %q", tc.podman.calls)
				}
			}
			if !tc.systemd.active || !tc.podman.images[hermesTestImage] {
				t.Fatal("Hermes changed before refusing")
			}
			assertExists(t, l.env, "Hermes settings")
			assertExists(t, l.staging, "the staging folder")
		})
	}
}
