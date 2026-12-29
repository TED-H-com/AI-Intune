//go:build windows

package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"golang.org/x/sys/windows"
)

func TestWindowsInstall(t *testing.T) {
	f := newWindowsFixture(t)
	f.install()
	cfg, _, ok := aipolicy.ParseHelperConfig("windows", f.read(f.config))
	same(t, ok, true)
	same(t, cfg, f.cfg)
	same(t, cfg.Inbox, "/ProgramData/clawctl-policy-inbox")
	same(t, cfg.AgentUser, agentSID)
	same(t, len(f.lookups), 0)
	for _, dir := range []string{
		f.path(f.layout.StateDir), f.path(f.layout.StatusDir), f.path(f.layout.ConfigDir),
		f.path(f.layout.Inbox), filepath.Dir(f.target(claude)), filepath.Dir(f.target(roleID)),
	} {
		info, err := os.Stat(dir)
		must(t, err)
		same(t, info.IsDir(), true)
	}
	// The Users modify grant cannot pass the root rule on its own.
	inbox, state := f.e.fs.OpenDir(f.layout.Inbox, safefile.Rule{})
	if inbox != nil {
		inbox.Close()
	}
	same(t, state, safefile.UnsafePermissions)
	same(t, len(f.read(f.key)), 32)
	f.check(f.path(f.layout.Binary), []byte("fixture executable"))
	same(t, f.calls, []string{f.registerScript()})
	f.checkStatus("no_bundle")
}

func TestWindowsDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		explicit     bool
		err          error
		lookup       string
		ok           bool
	}{
		{"SID", agentSID + "\r\n", false, nil, "", true},
		{"name", "DOMAIN\\agent\n", false, nil, `DOMAIN\agent`, true},
		{"explicit name", `DOMAIN\agent`, true, nil, `DOMAIN\agent`, true},
		{"unknown", "other", true, nil, "other", false},
		{"empty", "", false, nil, "", false},
		{"empty line", "\r\n", false, nil, "", false},
		{"two lines", agentSID + "\r\n" + agentSID + "\r\n", false, nil, "", false},
		{"extra newline", agentSID + "\n\n", false, nil, "", false},
		{"lone CR", agentSID + "\r", false, nil, "", false},
		{"failed", agentSID, false, os.ErrClosed, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWindowsFixture(t)
			args := f.installArgs()
			var scripts []string
			if tc.explicit {
				args[6] = tc.output
			} else {
				args = args[:5]
				f.principal, f.scriptErr = tc.output, tc.err
				scripts = append(scripts, agentPrincipalScript)
			}
			if tc.ok {
				f.command(0, "", "", args...)
				cfg, _, ok := aipolicy.ParseHelperConfig("windows", f.read(f.config))
				same(t, ok, true)
				same(t, cfg.AgentUser, agentSID)
				scripts = append(scripts, f.registerScript())
			} else {
				f.command(2, "", "agent_user_ambiguous\n", args...)
				f.check(f.config, nil)
			}
			same(t, f.calls, scripts)
			if tc.lookup == "" {
				same(t, len(f.lookups), 0)
			} else {
				same(t, f.lookups, []string{tc.lookup})
			}
		})
	}
}

func TestWindowsForeignInbox(t *testing.T) {
	f := newWindowsFixture(t)
	parent, name := splitPath(f.layout.Inbox)
	d, state := f.e.fs.OpenDir(parent, safefile.Rule{})
	same(t, state, safefile.OK)
	defer d.Close()
	must(t, d.MkdirDelegated(name, "S-1-5-32-546"))
	f.command(2, "", "unsafe_permissions\n", f.installArgs()...)
	f.check(f.key, nil)
	f.check(f.path(f.layout.Binary), nil)
	f.check(f.config, nil)
	same(t, len(f.calls), 0)
}

func TestWindowsRun(t *testing.T) {
	f := newWindowsFixture(t)
	f.install()
	f.calls = nil
	a := f.initial()
	f.check(f.root+`\ProgramFiles\ClaudeCode\managed-settings.json`, a.files[claude])
	f.check(f.root+`\ProgramData\clawctl\ai-role.json`, a.files[roleID])
	same(t, len(f.calls), 0)
}

func TestWindowsHelperProcess(t *testing.T) {
	if os.Getenv("CLAWCTL_POLICY_TEST_CHILD") != "1" {
		return
	}
	_, err := os.Stdout.WriteString("ready")
	must(t, err)
	_, err = io.Copy(io.Discard, os.Stdin)
	must(t, err)
}

func runningWindowsHelper(t *testing.T) *windowsFixture {
	t.Helper()
	f := newWindowsFixture(t)
	f.e.self = executableBytes
	f.install()
	cmd := exec.Command(f.path(f.layout.Binary), "-test.run=^TestWindowsHelperProcess$")
	cmd.Env = append(os.Environ(), "CLAWCTL_POLICY_TEST_CHILD=1")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	t.Cleanup(func() {
		in.Close()
		must(t, cmd.Wait())
	})
	var ready [5]byte
	_, err = io.ReadFull(out, ready[:])
	must(t, err)
	same(t, string(ready[:]), "ready")
	return f
}

func TestWindowsReinstallRunning(t *testing.T) {
	f := runningWindowsHelper(t)
	binary := f.path(f.layout.Binary)
	f.e.self = func() ([]byte, error) { return []byte("new version"), nil }
	f.install()
	f.check(binary, []byte("new version"))
	same(t, f.deletions, []string{binary + ".old"})
	_, err := os.Stat(binary + ".old")
	must(t, err)
	// A second update cannot take the running image's .old name.
	f.e.self = func() ([]byte, error) { return []byte("next version"), nil }
	f.command(1, "", "write_failed\n", f.installArgs()...)
	f.check(binary, []byte("new version"))
}

func TestWindowsReinstallRollback(t *testing.T) {
	f := newWindowsFixture(t)
	f.install()
	binary := f.path(f.layout.Binary)
	f.put(binary+".old", []byte("leftover"))
	must(t, os.Mkdir(binary+".new", 0o700))
	f.e.self = func() ([]byte, error) { return []byte("new version"), nil }
	f.command(1, "", "write_failed\n", f.installArgs()...)
	f.check(binary, []byte("fixture executable"))
	f.check(binary+".old", nil)
	same(t, len(f.deletions), 0)
}

func TestWindowsUninstallRunning(t *testing.T) {
	f := runningWindowsHelper(t)
	f.calls = nil
	f.command(0, "", "", "uninstall")
	binary := f.path(f.layout.Binary)
	f.check(binary, nil)
	same(t, f.calls, []string{removeTaskScript})
	same(t, f.deletions, []string{binary + ".old"})
	_, err := os.Stat(binary + ".old")
	must(t, err)
}

func TestWindowsPurge(t *testing.T) {
	f := newWindowsFixture(t)
	f.install()
	f.initial()
	next := f.deliver(2, "new")
	f.run("applied", "applied", "applied")
	binary := f.path(f.layout.Binary)
	f.put(binary+".old", []byte("leftover"))
	f.put(f.path(f.layout.Inbox, aipolicy.InboxGrantName), []byte("grant"))
	f.put(f.path(f.layout.StatusDir, aipolicy.HelperRestoreName), []byte("restore"))
	lock := f.path(f.layout.ConfigDir, aipolicy.HelperLockName)
	before, err := os.Stat(lock)
	must(t, err)
	f.calls = nil
	f.command(0, "", "", "uninstall", "--purge")
	same(t, f.calls, []string{removeTaskScript})
	for _, path := range []string{
		binary, binary + ".old", f.config, f.state, f.key, f.status, f.inbox,
		f.path(f.layout.StateDir), f.path(f.layout.StatusDir), f.path(f.layout.Inbox),
	} {
		f.check(path, nil)
	}
	after, err := os.Stat(lock)
	must(t, err)
	same(t, os.SameFile(before, after), true)
	for _, id := range ids {
		f.check(f.target(id), next.files[id])
	}
}

func TestWindowsPurgeWithoutConfig(t *testing.T) {
	for _, name := range []string{"absent", "invalid"} {
		t.Run(name, func(t *testing.T) {
			f := newWindowsFixture(t)
			f.install()
			f.put(f.inbox, []byte("keep"))
			if name == "absent" {
				must(t, os.Remove(f.config))
			} else {
				f.put(f.config, []byte("{"))
			}
			f.command(0, "", "", "uninstall", "--purge")
			f.check(f.inbox, []byte("keep"))
		})
	}
}

func TestWindowsNotPrivileged(t *testing.T) {
	f := newWindowsFixture(t)
	f.e.privileged = func() bool { return false }
	f.command(2, "", "not_privileged\n", f.installArgs()...)
	same(t, len(f.calls), 0)
	f.check(f.path(f.layout.ConfigDir), nil)
}

func TestWindowsTriggerFailure(t *testing.T) {
	f := newWindowsFixture(t)
	f.scriptErr = os.ErrClosed
	f.command(1, "", "trigger_failed\n", f.installArgs()...)
	f.check(f.status, nil)
	f.command(1, "", "trigger_failed\n", "uninstall", "--purge")
	same(t, f.calls, []string{f.registerScript(), removeTaskScript})
	f.check(f.path(f.layout.Binary), []byte("fixture executable"))
	f.check(f.config, append(encode(t, f.cfg), '\n'))
}

func TestWindowsPowerShellLimit(t *testing.T) {
	var out powerShellOutput
	n, err := out.Write(make([]byte, 64<<10))
	must(t, err)
	same(t, n, 64<<10)
	if _, err := out.Write([]byte("x")); err == nil {
		t.Fatal("accepted more than 64 KiB of output")
	}
	same(t, len(out), 64<<10)
}

func TestWindowsBusyCommit(t *testing.T) {
	f := newWindowsFixture(t)
	f.install()
	before := f.initial()
	name, err := windows.UTF16PtrFromString(f.target(claude))
	must(t, err)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	must(t, err)
	defer windows.CloseHandle(h)
	f.deliver(2, "new")
	f.run("partial", "write_failed", "applied")
	const delay = 200 * time.Millisecond
	same(t, f.sleeps, []time.Duration{delay, delay, delay, delay})
	f.check(f.target(claude), before.files[claude])
	f.clean(claude)
}
