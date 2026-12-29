//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
	"golang.org/x/sys/unix"
)

// Capture names, identities and change times, including those of directories.
func (f *fixture) tree() map[string][2]uint64 {
	f.t.Helper()
	tree := make(map[string][2]uint64)
	must(f.t, filepath.WalkDir(f.root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		var st unix.Stat_t
		if err := unix.Lstat(path, &st); err != nil {
			return err
		}
		tree[path] = [2]uint64{st.Ino, uint64(st.Ctim.Nano())}
		return nil
	}))
	return tree
}

func (f *fixture) unchanged(code int, diagnostic string, args ...string) {
	f.t.Helper()
	before := f.tree()
	calls := len(f.calls)
	f.command(code, "", diagnostic, args...)
	same(f.t, len(f.calls), calls)
	if !reflect.DeepEqual(before, f.tree()) {
		f.t.Fatal("command changed the filesystem")
	}
}

func TestLifecycleUsage(t *testing.T) {
	const usage = "usage: clawctl-policy-helper install|disable|enable|uninstall|status|run\n"
	f := installRoot(t, "linux")
	for _, args := range [][]string{
		{"install"}, {"install", "--machine", "m1"}, {"install", "--key", f.cfg.PublicKey},
		{"install", "--machine", "m1", "--key"}, append(f.installArgs(), "extra"),
		append(f.installArgs(), "--purge"), {"uninstall", "--purge=wrong"}, {"uninstall", "uninstall"},
		{"enable", "disable"}, {"disable", "--agent-user", "agent"}, {"run", "--extra"}, {"status", "run"},
	} {
		f.unchanged(2, usage, args...)
	}
}

func TestInstallInvalidFlags(t *testing.T) {
	f := installRoot(t, "linux")
	for _, change := range []struct {
		index int
		value string
	}{
		{2, "-bad"}, {2, ""}, {4, "invalid"}, {4, ""}, {6, ""}, {6, "a\tb"}, {6, strings.Repeat("x", 257)},
	} {
		args := f.installArgs()
		args[change.index] = change.value
		f.unchanged(2, "config_invalid\n", args...)
	}
}

func TestLifecyclePrivilege(t *testing.T) {
	f := installRoot(t, "linux")
	f.e.privileged = func() bool { return false }
	for _, args := range [][]string{f.installArgs(), {"disable"}, {"enable"}, {"uninstall"}, {"uninstall", "--purge"}, {"run"}} {
		f.unchanged(2, "not_privileged\n", args...)
	}
	f.command(0, "not_installed\n", "", "status")
}

func TestLifecycleLock(t *testing.T) {
	f := installRoot(t, "linux")
	f.e.lockWait = 5 * time.Millisecond
	must(t, os.Mkdir(f.path(f.layout.ConfigDir), 0o755))
	dir, state := f.e.fs.OpenDir(f.layout.ConfigDir, safefile.Rule{})
	same(t, state, safefile.OK)
	defer dir.Close()
	lock, err := dir.Lock(aipolicy.HelperLockName, 0)
	must(t, err)
	defer lock.Release()
	for _, args := range [][]string{f.installArgs(), {"disable"}, {"enable"}, {"uninstall"}, {"uninstall", "--purge"}} {
		f.unchanged(3, "lock_timeout\n", args...)
	}
	f.unchanged(0, "", "run")
}

func TestLifecycleRunLocked(t *testing.T) {
	f := installRoot(t, "linux")
	// An empty inbox calls now only when writing the final status.
	checks := 0
	f.e.now = func() time.Time {
		dir, state := f.e.fs.OpenDir(f.layout.ConfigDir, safefile.Rule{})
		same(t, state, safefile.OK)
		defer dir.Close()
		lock, err := dir.Lock(aipolicy.HelperLockName, 0)
		if lock != nil {
			lock.Release()
			t.Fatal("lifecycle lock released before status write")
		}
		same(t, err, safefile.ErrLockTimeout)
		checks++
		return f.now
	}
	f.install()
	f.command(0, "", "", "disable")
	f.command(0, "", "", "enable")
	same(t, checks, 3)
	must(t, os.Mkdir(f.status+".new", 0o700))
	for _, args := range [][]string{f.installArgs(), {"disable"}, {"enable"}} {
		f.command(1, "", "write_failed\n", args...)
	}
}

func TestInstallRefusal(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"parent", "unsafe_permissions"}, {"config", "unsafe_permissions"}, {"state", "unsafe_permissions"},
		{"target", "unsafe_permissions"}, {"trigger", "unsafe_permissions"}, {"token", "unsafe_permissions"},
		{"home space", "config_invalid"}, {"resolve error", "config_invalid"}, {"unknown user", "agent_user_ambiguous"},
		{"random", "write_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := installRoot(t, "linux")
			state := f.path(f.layout.StateDir)
			unsafeDir := func(path string) {
				t.Helper()
				must(t, os.MkdirAll(path, 0o755))
				must(t, os.Chmod(path, 0o775))
			}
			switch tc.name {
			case "parent":
				unsafeDir(filepath.Join(f.root, "etc"))
			case "config":
				unsafeDir(filepath.Dir(f.config))
			case "state":
				unsafeDir(state)
			case "target":
				unsafeDir(filepath.Dir(f.target(claude)))
			case "trigger":
				unsafeDir(filepath.Join(f.root, linuxUnitsDir))
			case "token":
				must(t, os.Mkdir(state, 0o700))
				f.put(f.key, make([]byte, 31))
			case "home space":
				user := f.users["agent"]
				user.home = "/home/agent name"
				f.users["agent"] = user
			case "resolve error":
				f.e.resolve = func(string) (string, error) { return "/home/agent", os.ErrNotExist }
			case "unknown user":
				delete(f.users, "agent")
			case "random":
				f.e.random = bytes.NewReader(make([]byte, 31))
			}
			exit := 2
			if tc.code == "write_failed" {
				exit = 1
			}
			f.command(exit, "", tc.code+"\n", f.installArgs()...)
			f.check(f.config, nil)
			f.check(f.config+".new", nil)
			f.check(f.path(f.layout.Binary), nil)
			f.check(f.status, nil)
			same(t, len(f.calls), 0)
			for name := range wantUnits {
				f.check(filepath.Join(f.root, linuxUnitsDir, name), nil)
			}
			if tc.name == "token" {
				f.check(f.key, make([]byte, 31))
			} else {
				f.check(f.key, nil)
			}
			switch tc.name {
			case "parent", "config":
				f.check(f.path(f.layout.ConfigDir, aipolicy.HelperLockName), nil)
			case "home space", "resolve error", "unknown user":
				f.mode(f.path(f.layout.ConfigDir, aipolicy.HelperLockName), 0o600)
				f.check(state, nil)
			case "state":
				f.check(f.path(f.layout.StatusDir), nil)
			case "target":
				f.check(filepath.Join(f.root, "usr/local/libexec"), nil)
			}
		})
	}
}

func TestDisableEnable(t *testing.T) {
	f := linux(t)
	a := f.initial()
	next := f.deliver(2, "new")
	f.crash("journal2")
	f.check(filepath.Join(filepath.Dir(f.target(claude)), f.journal().Temp), next.files[claude])
	f.command(0, "", "", "disable")
	f.cfg.Enabled = false
	f.checkConfig()
	f.checkStatus("disabled")
	f.clean(claude)
	for _, id := range ids {
		f.check(f.target(id), a.files[id])
	}
	f.command(0, "", "", "enable")
	f.cfg.Enabled = true
	f.checkConfig()
	f.checkStatus("applied")
	for _, id := range ids {
		f.check(f.target(id), next.files[id])
	}
	same(t, len(f.calls), 0)
}

func TestToggleRefusals(t *testing.T) {
	for _, command := range []string{"disable", "enable"} {
		t.Run(command, func(t *testing.T) {
			f := installRoot(t, "linux")
			f.unchanged(2, "not_installed\n", command)
			must(t, os.Mkdir(filepath.Dir(f.config), 0o755))
			f.command(2, "", "not_installed\n", command)
			f.put(f.config, []byte("{"))
			f.unchanged(2, "config_invalid\n", command)
			f.put(f.config, encode(t, f.cfg))
			must(t, os.Chmod(f.config, 0o664))
			f.unchanged(2, "config_invalid\n", command)
			must(t, os.Chmod(filepath.Dir(f.config), 0o775))
			f.unchanged(2, "unsafe_permissions\n", command)
		})
	}
}
