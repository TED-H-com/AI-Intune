package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// ownOpenClaw is an OpenClaw the user installed themselves, outside
// AI-Intune's folder, with a unit of their own that runs it.
type ownOpenClaw struct {
	openClawLayout
	node, index, unitBody, dropInBody string
}

// ownOpenClawInstalled lays out the user's own Node and OpenClaw 2026.5.20,
// their unit whose ExecStart is unitExecStart (%s is their Node, %s their
// OpenClaw), and, as chosen, AI-Intune's drop-in and release on top of it.
func ownOpenClawInstalled(t *testing.T, unitExecStart string, dropIn, release bool) ownOpenClaw {
	t.Helper()
	probeHome := t.TempDir()
	node := filepath.Join(probeHome, "opt", "node24", "bin", "node")
	index := filepath.Join(probeHome, "srv", "openclaw", "dist", "index.js")
	files := map[string]string{
		node:  "#!/bin/sh\n",
		index: "// gateway\n",
		filepath.Join(probeHome, "srv", "openclaw", "package.json"): `{"name":"openclaw","version":"2026.5.20"}`,
	}
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	unitBody := "[Unit]\nDescription=my OpenClaw\n[Service]\nExecStart=" +
		fmt.Sprintf(unitExecStart, node, index) + "\nRestart=on-failure\n"
	o := ownOpenClaw{openClawLayout: openClawInstalled(t, unitBody, false, release),
		node: node, index: index, unitBody: unitBody}
	if dropIn {
		o.dropInBody = "[Service]\nExecStart=\nExecStart=" +
			filepath.Join(o.home, ".local", "share", "clawctl", "node-runtime", "current", "bin", "node") + " " +
			filepath.Join(o.root, "current", "lib", "node_modules", "openclaw", "dist", "index.js") +
			" gateway --port 18789\n"
		if err := os.WriteFile(o.dropIn, []byte(o.dropInBody), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

// fakeOwnOpenClawSystemd answers like `systemctl --user` for the user's own
// openclaw-gateway.service: it loads AI-Intune's drop-in, when it is there,
// on daemon-reload, and restart runs whatever it loaded.
type fakeOwnOpenClawSystemd struct {
	o            ownOpenClaw
	active       string
	mainPID      string
	fail         string
	failRestarts int
	// stale keeps systemd starting AI-Intune's copy after a daemon-reload.
	stale    bool
	loaded   string // "release" or "own"
	running  string
	restarts int
	calls    []string
}

func newFakeOwnOpenClawSystemd(o ownOpenClaw, active string) *fakeOwnOpenClawSystemd {
	f := &fakeOwnOpenClawSystemd{o: o, active: active, mainPID: "4242", loaded: "own"}
	if o.dropInBody != "" {
		f.loaded = "release"
	}
	if active == "active" {
		f.running = f.loaded
	}
	return f
}

func (f *fakeOwnOpenClawSystemd) execStart(which string) string {
	node, index := f.o.node, f.o.index
	if which == "release" {
		node = filepath.Join(f.o.home, ".local", "share", "clawctl", "node-runtime", "current", "bin", "node")
		index = filepath.Join(f.o.root, "current", "lib", "node_modules", "openclaw", "dist", "index.js")
	}
	return fmt.Sprintf("{ path=%s ; argv[]=%s %s gateway --port 18789 ; ignore_errors=no ; start_time=[n/a] ; "+
		"stop_time=[n/a] ; pid=0 ; code=(null) ; status=0/0 }", node, node, index)
}

func (f *fakeOwnOpenClawSystemd) run(_ context.Context, args ...string) (string, string, error) {
	call := strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if len(args) < 2 || args[0] != "--user" {
		return "", "unexpected call", errors.New("exit status 1")
	}
	if args[1] == f.fail || (args[1] == "restart" && f.restarts < f.failRestarts) {
		if args[1] == "restart" {
			f.restarts++
		}
		return "", "Failed to " + args[1] + ": Access denied", errors.New("exit status 1")
	}
	switch {
	case call == "--user show "+openClawUnit+" -p FragmentPath":
		return "FragmentPath=" + f.o.unit + "\n", "", nil
	case call == "--user show "+openClawUnit+" -p DropInPaths -p ActiveState -p MainPID":
		dropIns := ""
		if _, err := os.Stat(f.o.dropIn); err == nil {
			dropIns = f.o.dropIn
		}
		return "DropInPaths=" + dropIns + "\nActiveState=" + f.active + "\nMainPID=" + f.mainPID + "\n", "", nil
	case call == "--user show "+openClawUnit+" -p ExecStart":
		return "ExecStart=" + f.execStart(f.loaded) + "\n", "", nil
	case args[1] == "daemon-reload":
		if _, err := os.Stat(f.o.dropIn); err == nil || f.stale {
			f.loaded = "release"
		} else {
			f.loaded = "own"
		}
		return "", "", nil
	case args[1] == "restart":
		f.restarts++
		f.running = f.loaded
		return "", "", nil
	}
	return "", "unexpected call " + call, errors.New("exit status 1")
}

// healthOf answers on 127.0.0.1:18789 for the OpenClaw systemd runs, when
// that one starts.
func healthOf(systemd *fakeOwnOpenClawSystemd, ownStarts, releaseStarts bool) execHTTPGetFunc {
	return func(_ context.Context, rawURL string) (*http.Response, error) {
		if rawURL != "http://127.0.0.1:18789/health" {
			return nil, fmt.Errorf("unexpected URL %s", rawURL)
		}
		up := (systemd.running == "own" && ownStarts) || (systemd.running == "release" && releaseStarts)
		if !up {
			return nil, errors.New("dial tcp 127.0.0.1:18789: connect: connection refused")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	}
}

func runOwnOpenClawRemoval(t *testing.T, o ownOpenClaw, systemd *fakeOwnOpenClawSystemd, get execHTTPGetFunc,
	procDir string) ([]model.JobVerificationRequest, error) {
	t.Helper()
	now := func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) }
	exec := packageRemovalExecutor{home: o.home, targetOS: "linux", systemctl: systemd.run, now: now,
		handBack: openClawHandBack{httpGet: get, now: now, procDir: procDir, healthWait: 50 * time.Millisecond,
			sleep: func(ctx context.Context, _ time.Duration) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Millisecond):
					return nil
				}
			}}}
	return exec.Run(context.Background(), removalJob(openClawRemovalSpec, "openclaw", "openclaw"))
}

func assertOwnUnitUntouched(t *testing.T, o ownOpenClaw) {
	t.Helper()
	if body, err := os.ReadFile(o.unit); err != nil || string(body) != o.unitBody {
		t.Fatalf("the user's unit was touched: %q, %v", body, err)
	}
	assertExists(t, o.config, "the user's ~/.openclaw configuration")
	assertExists(t, o.hermesUnit, "the Hermes unit")
	assertExists(t, o.node, "the user's own Node")
	assertExists(t, o.index, "the user's own OpenClaw")
}

const ownPortStart = "%s %s gateway --port 18789"

func TestOpenClawRemovalHandsARunningOpenClawBackToTheUsersOwnUnit(t *testing.T) {
	o := ownOpenClawInstalled(t, ownPortStart, true, true)
	systemd := newFakeOwnOpenClawSystemd(o, "active")
	got, err := runOwnOpenClawRemoval(t, o, systemd, healthOf(systemd, true, true), "")
	if err != nil || len(got) != 3 {
		t.Fatalf("Run = %+v, %v; want three evidence rows", got, err)
	}
	for i, rule := range []string{openClawHandBackExecStartRule, openClawHandBackHealthRule,
		model.PackageRemovalVerificationRuleID} {
		if got[i].RuleID != rule || !got[i].Passed || got[i].ExitCode != 0 {
			t.Fatalf("evidence %d = %+v; want passed %s", i, got[i], rule)
		}
	}
	if !strings.Contains(got[0].StdoutExcerpt, o.node) || got[1].Command != "GET http://127.0.0.1:18789/health" {
		t.Fatalf("hand-back evidence = %+v", got[:2])
	}
	want := []string{
		"--user show openclaw-gateway.service -p FragmentPath",
		"--user show openclaw-gateway.service -p DropInPaths -p ActiveState -p MainPID",
		"--user daemon-reload",
		"--user show openclaw-gateway.service -p ExecStart",
		"--user restart openclaw-gateway.service",
	}
	if !reflect.DeepEqual(systemd.calls, want) {
		t.Fatalf("systemctl calls = %q; want %q", systemd.calls, want)
	}
	if systemd.running != "own" {
		t.Fatalf("systemd runs %q; want the user's own OpenClaw", systemd.running)
	}
	assertGone(t, o.dropIn, "AI-Intune's drop-in")
	assertGone(t, o.root, "AI-Intune's OpenClaw folder")
	assertOwnUnitUntouched(t, o)
}

func TestOpenClawRemovalLeavesAStoppedOpenClawStopped(t *testing.T) {
	for _, state := range []string{"inactive", "failed"} {
		t.Run(state, func(t *testing.T) {
			o := ownOpenClawInstalled(t, "%s %s gateway", true, true)
			systemd := newFakeOwnOpenClawSystemd(o, state)
			asked := false
			get := func(context.Context, string) (*http.Response, error) {
				asked = true
				return nil, errors.New("not expected")
			}
			got, err := runOwnOpenClawRemoval(t, o, systemd, get, "")
			if err != nil || len(got) != 2 || !got[0].Passed || !got[1].Passed ||
				got[0].RuleID != openClawHandBackExecStartRule {
				t.Fatalf("Run = %+v, %v; want the ExecStart row and the removal row, both passed", got, err)
			}
			if systemd.restarts != 0 || asked {
				t.Fatalf("restarts = %d, health asked = %v; a stopped OpenClaw must stay stopped", systemd.restarts, asked)
			}
			assertGone(t, o.dropIn, "AI-Intune's drop-in")
			assertGone(t, o.root, "AI-Intune's OpenClaw folder")
			assertOwnUnitUntouched(t, o)
		})
	}
}

func TestOpenClawRemovalPutsItsReleaseBackWhenTheUsersOwnDoesNotStart(t *testing.T) {
	// When AI-Intune's release answers again, OpenClaw is as it was before:
	// the removal is a rejection (not applied) with the reason. When it does
	// not, the device is part way and the failure is evidence.
	for name, tc := range map[string]struct {
		releaseStarts bool
		stale         bool
		failRestarts  int
		problem, back string
	}{
		"own does not answer": {releaseStarts: true,
			problem: "your own OpenClaw 2026.5.20 did not answer on port 18789",
			back:    "AI-Intune put its drop-in back, and its release answers on port 18789 again"},
		"neither answers": {
			problem: "your own OpenClaw 2026.5.20 did not answer on port 18789",
			back:    "but its release did not answer on port 18789 either"},
		"systemd keeps AI-Intune's copy": {releaseStarts: true, stale: true,
			problem: "without AI-Intune's drop-in, systemd does not start your own OpenClaw",
			back:    "its release answers on port 18789 again"},
		"restart fails": {releaseStarts: true, failRestarts: 1,
			problem: "restart openclaw-gateway.service: exit status 1: Failed to restart: Access denied",
			back:    "its release answers on port 18789 again"},
	} {
		t.Run(name, func(t *testing.T) {
			o := ownOpenClawInstalled(t, ownPortStart, true, true)
			systemd := newFakeOwnOpenClawSystemd(o, "active")
			systemd.stale, systemd.failRestarts = tc.stale, tc.failRestarts
			got, err := runOwnOpenClawRemoval(t, o, systemd, healthOf(systemd, false, tc.releaseStarts), "")
			if tc.releaseStarts {
				wantRemovalRejected(t, got, err, tc.problem, tc.back,
					". OpenClaw was not removed, and its folder was kept.")
			} else {
				if err != nil || len(got) == 0 {
					t.Fatalf("Run = %+v, %v; want failed evidence", got, err)
				}
				last := got[len(got)-1]
				if last.RuleID != model.PackageRemovalVerificationRuleID || last.Passed || last.ExitCode == 0 {
					t.Fatalf("removal evidence = %+v; want it failed", last)
				}
				for _, part := range []string{tc.problem, tc.back, "OpenClaw's folder was kept"} {
					if !strings.Contains(last.StderrExcerpt, part) {
						t.Fatalf("evidence %q does not say %q", last.StderrExcerpt, part)
					}
				}
			}
			if body, err := os.ReadFile(o.dropIn); err != nil || string(body) != o.dropInBody {
				t.Fatalf("AI-Intune's drop-in was not put back as it was: %q, %v", body, err)
			}
			if info, err := os.Stat(o.dropIn); err != nil || info.Mode().Perm() != 0o644 {
				t.Fatalf("drop-in mode = %v, %v; want 0644", info, err)
			}
			if systemd.loaded != "release" || (tc.releaseStarts && systemd.running != "release") {
				t.Fatalf("systemd loaded %q and runs %q; want AI-Intune's release back", systemd.loaded, systemd.running)
			}
			assertExists(t, o.root, "AI-Intune's OpenClaw folder")
			assertOwnUnitUntouched(t, o)
		})
	}
}

func TestOpenClawRemovalOfAStoppedOpenClawPutsTheDropInBackAsItWas(t *testing.T) {
	// A stopped OpenClaw is not restarted, so putting the drop-in back and
	// reloading systemd is all it takes for OpenClaw to be as it was.
	o := ownOpenClawInstalled(t, ownPortStart, true, true)
	systemd := newFakeOwnOpenClawSystemd(o, "inactive")
	systemd.stale = true
	got, err := runOwnOpenClawRemoval(t, o, systemd, healthOf(systemd, false, true), "")
	wantRemovalRejected(t, got, err, "without AI-Intune's drop-in, systemd does not start your own OpenClaw",
		"; AI-Intune put its drop-in back. OpenClaw was not removed, and its folder was kept.")
	if systemd.restarts != 0 {
		t.Fatalf("restarts = %d; a stopped OpenClaw must stay stopped", systemd.restarts)
	}
	if body, err := os.ReadFile(o.dropIn); err != nil || string(body) != o.dropInBody {
		t.Fatalf("AI-Intune's drop-in was not put back as it was: %q, %v", body, err)
	}
	assertExists(t, o.root, "AI-Intune's OpenClaw folder")
	assertOwnUnitUntouched(t, o)
}

func TestOpenClawRemovalTurnsDownAHandBackItCannotCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		execStart, active, detail string
	}{
		"running without --port": {"%s %s gateway", "active",
			"names no --port, so AI-Intune could not check that your own OpenClaw answers"},
		"start command uses a variable": {"%s %s gateway --port $PORT", "inactive",
			"could not read how it starts OpenClaw without AI-Intune's drop-in"},
		"start command runs AI-Intune's Node": {"", "inactive", "runs AI-Intune's Node runtime"},
	} {
		t.Run(name, func(t *testing.T) {
			execStart := tc.execStart
			if execStart == "" {
				// The user's own unit starts OpenClaw on AI-Intune's Node.
				execStart = "/HOME/.local/share/clawctl/node-runtime/current/bin/node %[2]s gateway"
			}
			o := ownOpenClawInstalled(t, execStart, true, true)
			if strings.Contains(o.unitBody, "/HOME/") {
				o.unitBody = strings.ReplaceAll(o.unitBody, "/HOME", o.home)
				nodeDir := filepath.Join(o.home, ".local", "share", "clawctl", "node-runtime", "current", "bin")
				if err := os.MkdirAll(nodeDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(nodeDir, "node"), []byte("#!/bin/sh\n"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(o.unit, []byte(o.unitBody), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			systemd := newFakeOwnOpenClawSystemd(o, tc.active)
			got, err := runOwnOpenClawRemoval(t, o, systemd, healthOf(systemd, true, true), "")
			var reject *rejectError
			if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed || got != nil {
				t.Fatalf("Run = %+v, %v; want a precondition rejection", got, err)
			}
			if !strings.Contains(reject.Detail, tc.detail) || !strings.Contains(reject.Detail, "nothing was changed") {
				t.Fatalf("rejection %q does not say %q and that nothing changed", reject.Detail, tc.detail)
			}
			want := []string{
				"--user show openclaw-gateway.service -p FragmentPath",
				"--user show openclaw-gateway.service -p DropInPaths -p ActiveState -p MainPID",
			}
			if !reflect.DeepEqual(systemd.calls, want) {
				t.Fatalf("systemctl calls = %q; want only the questions", systemd.calls)
			}
			if body, err := os.ReadFile(o.dropIn); err != nil || string(body) != o.dropInBody {
				t.Fatalf("AI-Intune's drop-in changed: %q, %v", body, err)
			}
			assertExists(t, o.root, "AI-Intune's OpenClaw folder")
			assertOwnUnitUntouched(t, o)
		})
	}
}

func TestOpenClawRemovalWithoutTheDropInChecksWhatIsRunning(t *testing.T) {
	writeCmdline := func(t *testing.T, cmdline string) string {
		t.Helper()
		proc := t.TempDir()
		if err := os.MkdirAll(filepath.Join(proc, "4242"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(proc, "4242", "cmdline"), []byte(cmdline), 0o600); err != nil {
			t.Fatal(err)
		}
		return proc
	}
	t.Run("running the user's own", func(t *testing.T) {
		o := ownOpenClawInstalled(t, ownPortStart, false, true)
		systemd := newFakeOwnOpenClawSystemd(o, "active")
		proc := writeCmdline(t, o.node+"\x00"+o.index+"\x00gateway\x00--port\x0018789\x00")
		got, err := runOwnOpenClawRemoval(t, o, systemd, healthOf(systemd, true, true), proc)
		if err != nil || len(got) != 2 || !got[0].Passed || !got[1].Passed ||
			!strings.Contains(got[0].StdoutExcerpt, "already gone") {
			t.Fatalf("Run = %+v, %v; want passed evidence", got, err)
		}
		want := []string{
			"--user show openclaw-gateway.service -p FragmentPath",
			"--user show openclaw-gateway.service -p DropInPaths -p ActiveState -p MainPID",
		}
		if !reflect.DeepEqual(systemd.calls, want) {
			t.Fatalf("systemctl calls = %q; want only the questions", systemd.calls)
		}
		assertGone(t, o.root, "AI-Intune's OpenClaw folder")
		assertOwnUnitUntouched(t, o)
	})
	for name, tc := range map[string]struct{ cmdline, mainPID, detail string }{
		"still running AI-Intune's copy": {cmdline: "RELEASE", mainPID: "4242",
			detail: "still runs AI-Intune's copy of OpenClaw"},
		"no process named": {mainPID: "0", detail: "did not say which process runs it"},
		"process gone":     {mainPID: "999", detail: "could not read what process 999 runs"},
	} {
		t.Run(name, func(t *testing.T) {
			o := ownOpenClawInstalled(t, ownPortStart, false, true)
			systemd := newFakeOwnOpenClawSystemd(o, "active")
			systemd.mainPID = tc.mainPID
			cmdline := strings.ReplaceAll(tc.cmdline, "RELEASE", filepath.Join(o.root, "current", "lib",
				"node_modules", "openclaw", "dist", "index.js")+"\x00gateway\x00")
			proc := writeCmdline(t, cmdline)
			got, err := runOwnOpenClawRemoval(t, o, systemd, healthOf(systemd, true, true), proc)
			var reject *rejectError
			if !errors.As(err, &reject) || got != nil || !strings.Contains(reject.Detail, tc.detail) ||
				!strings.Contains(reject.Detail, "Nothing was changed") {
				t.Fatalf("Run = %+v, %v; want a rejection saying %q", got, err, tc.detail)
			}
			assertExists(t, o.root, "AI-Intune's OpenClaw folder")
		})
	}
}

func TestOpenClawRemovalOfTheUsersOwnUnitWithNothingOfAIIntunesLeft(t *testing.T) {
	o := ownOpenClawInstalled(t, ownPortStart, false, false)
	if err := os.RemoveAll(o.root); err != nil {
		t.Fatal(err)
	}
	systemd := newFakeOwnOpenClawSystemd(o, "active")
	got, err := runOwnOpenClawRemoval(t, o, systemd, healthOf(systemd, true, true), "")
	if err != nil || len(got) != 1 || !got[0].Passed {
		t.Fatalf("Run = %+v, %v; want passed evidence", got, err)
	}
	if want := []string{"--user show openclaw-gateway.service -p FragmentPath"}; !reflect.DeepEqual(systemd.calls, want) {
		t.Fatalf("systemctl calls = %q; want only the first question", systemd.calls)
	}
	assertOwnUnitUntouched(t, o)
}
