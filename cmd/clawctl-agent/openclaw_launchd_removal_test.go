package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
)

const openClawMacRemovalSpec = `{"kind":"package-removal","schema_version":1,"package_id":"openclaw","target_os":"darwin"}`

// macOpenClaw stands in for a Mac with OpenClaw: a home under a temporary
// folder, launchd's view of ai.openclaw.gateway, and plutil reading the
// plist that is really on disk.
type macOpenClaw struct {
	t                 *testing.T
	home, root, plist string
	config            string
	loaded            bool
	// jobPath is the file launchd says it loaded the job from; "" is the
	// plist under ~/Library/LaunchAgents.
	jobPath string
	args    []string
	pid     int
	// bootoutFails makes bootout fail and leaves the job loaded; lingers
	// keeps the gateway's process alive after it leaves launchd.
	bootoutFails, lingers bool
	printFails            bool
	calls                 []string
}

func newMacOpenClaw(t *testing.T) *macOpenClaw {
	t.Helper()
	home := t.TempDir()
	m := &macOpenClaw{t: t, home: home, root: managedinstall.Root(home, "openclaw"),
		plist:  probe.OpenClawLaunchdPlist(home),
		config: filepath.Join(home, ".openclaw", "openclaw.json")}
	index := filepath.Join(m.root, "releases", "2026.12.2", "lib", "node_modules", "openclaw", "dist", "index.js")
	m.write(index, "// gateway\n")
	m.write(m.config, `{"gateway":{"mode":"local"}}`)
	if err := os.Symlink("releases/2026.12.2", filepath.Join(m.root, "current")); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *macOpenClaw) write(path, body string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func (m *macOpenClaw) index() string {
	return filepath.Join(m.root, "current", "lib", "node_modules", "openclaw", "dist", "index.js")
}

// ours writes the LaunchAgent the OpenClaw job writes and loads it.
func (m *macOpenClaw) ours(loaded bool) {
	node := filepath.Join(m.home, ".local", "share", "clawctl", "node-runtime", "current", "bin", "node")
	argv := []string{node, m.index(), "gateway", "--port", "18789"}
	env := map[string]string{model.OpenClawLaunchdMarkerKey: model.OpenClawLaunchdMarker, "OPENCLAW_GATEWAY_TOKEN": "never print this"}
	m.write(m.plist, string(launchdPlistContent(argv, env, filepath.Join(m.home, "Library", "Logs", "clawctl", "openclaw-gateway.log"))))
	if loaded {
		m.loaded, m.args, m.pid = true, argv, 812
	}
}

// own writes a LaunchAgent the user's own installer wrote, without the
// marker, running argv.
func (m *macOpenClaw) own(path string, argv []string, loaded bool) {
	m.write(path, string(launchdPlistContent(argv, map[string]string{"HOME": m.home}, "/tmp/openclaw.log")))
	if loaded {
		m.loaded, m.args, m.pid = true, argv, 913
		if path != m.plist {
			m.jobPath = path
		}
	}
}

func (m *macOpenClaw) target() string {
	return fmt.Sprintf("gui/%d/%s", macUID, model.OpenClawLaunchdLabel)
}

func (m *macOpenClaw) launchctl(_ context.Context, args ...string) (string, string, error) {
	m.calls = append(m.calls, "launchctl "+strings.Join(args, " "))
	switch {
	case len(args) == 2 && args[0] == "print" && args[1] == m.target():
		if m.printFails {
			return "", "launchctl: unexpected failure", errors.New("exit status 1")
		}
		if !m.loaded {
			return "", "Could not find service \"" + model.OpenClawLaunchdLabel + "\" in domain for user gui: 501\n",
				errors.New("exit status 113")
		}
		path := m.jobPath
		if path == "" {
			path = m.plist
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s = {\n\tactive count = 1\n\tpath = %s\n\ttype = LaunchAgent\n\tstate = running\n\n\tprogram = %s\n\targuments = {\n",
			m.target(), path, m.args[0])
		for _, arg := range m.args {
			fmt.Fprintf(&b, "\t\t%s\n", arg)
		}
		fmt.Fprintf(&b, "\t}\n\n\tpid = %d\n}\n", m.pid)
		return b.String(), "", nil
	case len(args) == 2 && args[0] == "bootout" && args[1] == m.target():
		if m.bootoutFails {
			return "", "Boot-out failed: 1: Operation not permitted\n", errors.New("exit status 1")
		}
		m.loaded = false
		return "", "", nil
	}
	return "", "", fmt.Errorf("unexpected launchctl %v", args)
}

func (m *macOpenClaw) procArgv(pid int) ([]string, error) {
	if m.lingers && pid == m.pid {
		return m.args, nil
	}
	return nil, errors.New("no such process")
}

// plutil reads the plist on disk the way plutil -extract does.
func (m *macOpenClaw) plutil(_ context.Context, name string, args ...string) (string, string, error) {
	m.calls = append(m.calls, filepath.Base(name)+" "+strings.Join(args, " "))
	if name != probe.PlutilPath || len(args) != 6 || args[0] != "-extract" || args[3] != "-o" || args[4] != "-" {
		return "", "", fmt.Errorf("unexpected command %s %v", name, args)
	}
	body, err := os.ReadFile(args[5])
	if err != nil {
		return "", "", err
	}
	if !strings.Contains(string(body), "<plist") {
		return "", args[5] + ": Property List error: Unexpected character x at line 1\n", errors.New("exit status 1")
	}
	argv, env := parseTestPlist(m.t, body)
	noValue := func() (string, string, error) {
		return "", "Could not extract value, error: No value at that key path or invalid key path: " + args[1] + "\n",
			errors.New("exit status 1")
	}
	switch args[1] {
	case "EnvironmentVariables." + model.OpenClawLaunchdMarkerKey:
		value, ok := env[model.OpenClawLaunchdMarkerKey]
		if !ok {
			return noValue()
		}
		return value, "", nil
	case "ProgramArguments":
		out, _ := json.Marshal(argv)
		return string(out), "", nil
	case "Program":
		return noValue()
	}
	return "", "", fmt.Errorf("unexpected plutil key %s", args[1])
}

func (m *macOpenClaw) removal() packageRemovalExecutor {
	return packageRemovalExecutor{home: m.home, targetOS: "darwin",
		now: func() time.Time { return time.Date(2026, 12, 17, 5, 0, 0, 0, time.UTC) },
		launchd: openClawLaunchdRemoval{uid: macUID, set: true, launchctl: m.launchctl, run: m.plutil,
			procArgv: m.procArgv, stopLimit: 50 * time.Millisecond,
			sleep: func(ctx context.Context, d time.Duration) error {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Millisecond):
					return nil
				}
			}}}
}

func (m *macOpenClaw) run() ([]model.JobVerificationRequest, error) {
	return m.removal().Run(context.Background(), removalJob(openClawMacRemovalSpec, "openclaw", "openclaw"))
}

func wantRemovalPassed(t *testing.T, got []model.JobVerificationRequest, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) != 1 || !got[0].Passed || got[0].RuleID != model.PackageRemovalVerificationRuleID {
		t.Fatalf("evidence = %+v, want one passed %s row", got, model.PackageRemovalVerificationRuleID)
	}
}

func TestOpenClawMacRemovalBootsOutAIIntunesLaunchAgentAndDeletesIt(t *testing.T) {
	m := newMacOpenClaw(t)
	m.ours(true)
	got, err := m.run()
	wantRemovalPassed(t, got, err)
	if m.loaded {
		t.Fatal("launchd still has the gateway's job")
	}
	assertGone(t, m.plist, "AI-Intune's LaunchAgent")
	assertGone(t, m.root, "AI-Intune's OpenClaw folder")
	assertExists(t, m.config, "the user's ~/.openclaw")
	if !containsCall(m.calls, "launchctl bootout "+m.target()) {
		t.Fatalf("calls = %q, want a bootout", m.calls)
	}
	for _, call := range m.calls {
		if strings.Contains(call, "EnvironmentVariables ") || strings.HasSuffix(call, "EnvironmentVariables") {
			t.Fatalf("removal read the whole environment of the plist: %q", call)
		}
	}
}

func TestOpenClawMacRemovalDeletesAnUnloadedLaunchAgentOfAIIntunes(t *testing.T) {
	m := newMacOpenClaw(t)
	m.ours(false)
	got, err := m.run()
	wantRemovalPassed(t, got, err)
	assertGone(t, m.plist, "AI-Intune's LaunchAgent")
	assertGone(t, m.root, "AI-Intune's OpenClaw folder")
	if containsCall(m.calls, "launchctl bootout "+m.target()) {
		t.Fatalf("calls = %q, want no bootout of a job launchd does not have", m.calls)
	}
}

func TestOpenClawMacRemovalLeavesTheUsersOwnLaunchAgentAlone(t *testing.T) {
	ownArgv := []string{"/opt/homebrew/bin/node", "/opt/homebrew/lib/node_modules/openclaw/dist/index.js", "gateway", "--port", "18789"}
	for _, loaded := range []bool{true, false} {
		t.Run(fmt.Sprintf("loaded=%v", loaded), func(t *testing.T) {
			m := newMacOpenClaw(t)
			m.own(m.plist, ownArgv, loaded)
			before, _ := os.ReadFile(m.plist)
			got, err := m.run()
			wantRemovalPassed(t, got, err)
			after, _ := os.ReadFile(m.plist)
			if string(before) != string(after) {
				t.Fatal("the user's own LaunchAgent was changed")
			}
			if m.loaded != loaded || containsCall(m.calls, "launchctl bootout "+m.target()) {
				t.Fatalf("loaded = %v, calls = %q; the user's own job must stay as it was", m.loaded, m.calls)
			}
			assertGone(t, m.root, "AI-Intune's OpenClaw folder")
			assertExists(t, m.config, "the user's ~/.openclaw")
		})
	}
}

func TestOpenClawMacRemovalRefusesWhenTheUsersLaunchAgentStartsAIIntunesCopy(t *testing.T) {
	for _, loaded := range []bool{true, false} {
		t.Run(fmt.Sprintf("loaded=%v", loaded), func(t *testing.T) {
			m := newMacOpenClaw(t)
			m.own(m.plist, []string{"/usr/local/bin/node", m.index(), "gateway", "--port", "18789"}, loaded)
			got, err := m.run()
			wantRemovalRejected(t, got, err, "your own LaunchAgent "+m.plist, "starts AI-Intune's copy in "+m.root,
				"nothing was deleted")
			assertExists(t, m.plist, "the user's own LaunchAgent")
			assertExists(t, filepath.Join(m.root, "releases"), "AI-Intune's OpenClaw folder")
		})
	}
}

func TestOpenClawMacRemovalDeletesItsOwnPlistBesideAJobLoadedFromElsewhere(t *testing.T) {
	m := newMacOpenClaw(t)
	m.ours(false)
	elsewhere := filepath.Join(m.home, "Library", "LaunchAgents", "Other", "gateway.plist")
	m.own(elsewhere, []string{"/opt/homebrew/bin/node", "/opt/homebrew/lib/node_modules/openclaw/dist/index.js", "gateway"}, true)
	got, err := m.run()
	wantRemovalPassed(t, got, err)
	assertGone(t, m.plist, "AI-Intune's unloaded LaunchAgent")
	assertExists(t, elsewhere, "the user's own LaunchAgent")
	if !m.loaded {
		t.Fatal("the user's own job was booted out")
	}
}

func TestOpenClawMacRemovalChangesNothingWhenLaunchdWillNotLetGo(t *testing.T) {
	m := newMacOpenClaw(t)
	m.ours(true)
	m.bootoutFails = true
	got, err := m.run()
	wantRemovalRejected(t, got, err, "launchctl bootout", "nothing was deleted")
	assertExists(t, m.plist, "AI-Intune's LaunchAgent")
	assertExists(t, filepath.Join(m.root, "releases"), "AI-Intune's OpenClaw folder")
}

func TestOpenClawMacRemovalKeepsTheFolderWhenTheGatewayDoesNotExit(t *testing.T) {
	m := newMacOpenClaw(t)
	m.ours(true)
	m.lingers = true
	got, err := m.run()
	if err != nil {
		t.Fatalf("Run: %v, want failed evidence for a removal that stopped part way", err)
	}
	if len(got) != 1 || got[0].Passed || !strings.Contains(got[0].StderrExcerpt, "did not exit") {
		t.Fatalf("evidence = %+v, want one failed row saying the gateway did not exit", got)
	}
	assertExists(t, m.plist, "AI-Intune's LaunchAgent")
	assertExists(t, filepath.Join(m.root, "releases"), "AI-Intune's OpenClaw folder")
}

func TestOpenClawMacRemovalRefusesWhatItCannotRead(t *testing.T) {
	t.Run("launchd", func(t *testing.T) {
		m := newMacOpenClaw(t)
		m.ours(true)
		m.printFails = true
		got, err := m.run()
		wantRemovalRejected(t, got, err, "could not ask launchd", "OpenClaw was not removed")
		assertExists(t, m.plist, "AI-Intune's LaunchAgent")
	})
	t.Run("plist", func(t *testing.T) {
		m := newMacOpenClaw(t)
		m.write(m.plist, "not a plist")
		got, err := m.run()
		wantRemovalRejected(t, got, err, "could not read "+m.plist, "OpenClaw was not removed")
		assertExists(t, filepath.Join(m.root, "releases"), "AI-Intune's OpenClaw folder")
	})
	t.Run("not a file", func(t *testing.T) {
		m := newMacOpenClaw(t)
		if err := os.MkdirAll(m.plist, 0o700); err != nil {
			t.Fatal(err)
		}
		got, err := m.run()
		wantRemovalRejected(t, got, err, m.plist+" is not a file AI-Intune wrote")
	})
}

func TestOpenClawMacRemovalWithNothingThereIsRejected(t *testing.T) {
	m := newMacOpenClaw(t)
	if err := os.RemoveAll(filepath.Join(m.root, "releases")); err != nil {
		t.Fatal(err)
	}
	// A folder with something in it but no releases is not AI-Intune's, and
	// with no LaunchAgent to take out nothing changes.
	got, err := m.run()
	wantRemovalRejected(t, got, err, "nothing was deleted")
}

func containsCall(calls []string, want string) bool {
	for _, call := range calls {
		if call == want {
			return true
		}
	}
	return false
}
