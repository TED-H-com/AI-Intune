//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

func installed(t *testing.T, goos string) *fixture {
	t.Helper()
	f := installRoot(t, goos)
	f.install()
	f.calls = nil
	if goos == "linux" {
		must(t, os.MkdirAll(filepath.Dir(f.inbox), 0o755))
	}
	return f
}

func (f *fixture) checkUninstalled() {
	f.t.Helper()
	if f.e.goos == "linux" {
		same(f.t, f.calls, []string{"/usr/bin/systemctl" + disableUnits, "/usr/bin/systemctl daemon-reload"})
		for name := range wantUnits {
			f.check(filepath.Join(f.root, linuxUnitsDir, name), nil)
		}
	} else {
		same(f.t, f.calls, []string{bootoutCall})
		f.check(filepath.Join(f.root, macPlist), nil)
	}
	f.check(f.path(f.layout.Binary), nil)
	f.mode(f.path(f.layout.ConfigDir, aipolicy.HelperLockName), 0o600)
	f.mode(filepath.Dir(f.path(f.layout.Binary)), os.ModeDir|0o755)
}

func TestUninstall(t *testing.T) {
	f := installed(t, "linux")
	old := f.initial()
	f.deliver(2, "new")
	state, token, status := f.read(f.state), f.read(f.key), f.mode(f.status, 0o644)
	f.command(0, "", "", "uninstall")
	f.checkUninstalled()
	f.checkConfig()
	f.check(f.state, state)
	f.check(f.key, token)
	same(t, os.SameFile(status, f.mode(f.status, 0o644)), true)
	for _, id := range ids {
		f.check(f.target(id), old.files[id])
	}
}

func TestPurge(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			f := installed(t, goos)
			f.initial()
			a := f.deliver(2, "new")
			f.run("applied", "applied", "applied")
			lock := f.path(f.layout.ConfigDir, aipolicy.HelperLockName)
			before := f.mode(lock, 0o600)
			codex := f.target(string(aipolicy.FileCodexRequirements))
			must(t, os.MkdirAll(filepath.Dir(codex), 0o755))
			f.put(codex, []byte("kept"))
			restore := f.path(f.layout.StatusDir, aipolicy.HelperRestoreName)
			f.put(restore, nil)
			for _, path := range []string{f.config, f.state, f.key, f.log, f.status, restore} {
				f.put(path+".new", nil)
			}
			for _, id := range ids {
				for slot := range 5 {
					f.put(f.slot(id, slot), []byte("backup"))
					f.put(f.slot(id, slot)+".new", nil)
				}
			}
			if goos == "darwin" {
				f.put(f.path(f.layout.Inbox, aipolicy.InboxGrantName), nil)
				f.fails[bootoutCall] = true
			}
			f.command(0, "", "", "uninstall", "--purge")
			f.checkUninstalled()
			f.check(f.config, nil)
			f.check(f.config+".new", nil)
			f.check(f.path(f.layout.StateDir), nil)
			f.check(f.path(f.layout.StatusDir), nil)
			if goos == "darwin" {
				f.check(filepath.Dir(f.inbox), nil)
			} else {
				f.check(f.inbox, a.raw)
			}
			for _, id := range ids {
				f.check(f.target(id), a.files[id])
			}
			f.check(codex, []byte("kept"))
			same(t, os.SameFile(before, f.mode(lock, 0o600)), true)
			f.calls = nil
			f.unchanged(0, "", "uninstall", "--purge")
		})
	}
}

func TestPurgeForeign(t *testing.T) {
	f := installed(t, "darwin")
	f.initial()
	f.deliver(2, "new")
	f.run("applied", "applied", "applied")
	extra := []string{
		f.path(f.layout.StatusDir, "foreign"), f.slot(claude, 5),
		f.path(f.layout.StateDir, aipolicy.HelperBackupsName, "codex_requirements.0"),
		f.inbox + ".new", f.config + ".other",
	}
	for _, path := range extra {
		f.put(path, []byte("kept"))
	}
	f.command(0, "", "", "uninstall", "--purge")
	f.checkUninstalled()
	for _, path := range extra {
		f.check(path, []byte("kept"))
	}
	for _, path := range []string{f.status, f.state, f.key, f.slot(claude, 0), f.inbox, f.config} {
		f.check(path, nil)
	}
}

func TestUninstallAbsent(t *testing.T) {
	f := installRoot(t, "linux")
	f.unchanged(0, "", "uninstall")
	f.unchanged(0, "", "uninstall", "--purge")
	must(t, os.Mkdir(filepath.Dir(f.config), 0o700))
	must(t, os.Chmod(filepath.Dir(f.config), 0o775))
	f.unchanged(2, "unsafe_permissions\n", "uninstall")
	f.unchanged(2, "unsafe_permissions\n", "uninstall", "--purge")
}

func TestPurgePartialInstall(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			f := installRoot(t, goos)
			f.e.self = func() ([]byte, error) { return nil, os.ErrClosed }
			f.command(1, "", "write_failed\n", f.installArgs()...)
			f.check(f.config, nil)
			f.mode(f.key, 0o600)
			f.mode(f.path(f.layout.StatusDir), os.ModeDir|0o755)
			f.command(0, "", "", "uninstall", "--purge")
			same(t, len(f.calls), 0)
			f.check(f.key, nil)
			f.check(f.path(f.layout.StateDir), nil)
			f.check(f.path(f.layout.StatusDir), nil)
			if goos == "darwin" {
				f.check(filepath.Dir(f.inbox), nil)
			}
			for _, path := range []string{
				filepath.Dir(f.target(claude)), filepath.Dir(f.target(roleID)),
				filepath.Dir(f.path(f.layout.Binary)), f.path(triggerDir(goos)),
			} {
				f.mode(path, os.ModeDir|0o755)
			}
			f.mode(f.path(f.layout.ConfigDir, aipolicy.HelperLockName), 0o600)
		})
	}
}

func TestPurgeRecovery(t *testing.T) {
	f := installed(t, "linux")
	old := f.initial()
	next := f.deliver(2, "new")
	f.crash("journal2")
	j := f.journal()
	f.check(filepath.Join(filepath.Dir(f.target(claude)), j.Temp), next.files[claude])
	f.command(0, "", "", "uninstall", "--purge")
	f.checkUninstalled()
	f.clean(claude)
	f.check(f.path(f.layout.StateDir), nil)
	for _, id := range ids {
		f.check(f.target(id), old.files[id])
	}
}

func TestPurgeRecoveryFailure(t *testing.T) {
	f := installed(t, "linux")
	f.initial()
	f.deliver(2, "new")
	f.crash("committed")
	must(t, os.Mkdir(f.state+".new", 0o700))
	f.unchanged(1, "write_failed\n", "uninstall", "--purge")
}

func TestUninstallTriggerFailure(t *testing.T) {
	for _, fail := range []string{"disable", "reload"} {
		t.Run(fail, func(t *testing.T) {
			f := installed(t, "linux")
			disable := "/usr/bin/systemctl" + disableUnits
			reload := "/usr/bin/systemctl daemon-reload"
			timer := filepath.Join(f.root, linuxUnitsDir, "clawctl-policy-helper.timer")
			for name := range wantUnits {
				path := filepath.Join(f.root, linuxUnitsDir, name)
				if path != timer {
					must(t, os.Remove(path))
				}
			}
			want := []string{disable, reload}
			if fail == "disable" {
				want = want[:1]
			}
			f.fails[want[len(want)-1]] = true
			f.command(1, "", "trigger_failed\n", "uninstall", "--purge")
			same(t, f.calls, want)
			if fail == "disable" {
				f.mode(timer, 0o644)
			} else {
				f.check(timer, nil)
			}
			f.mode(f.path(f.layout.Binary), 0o755)
			f.checkConfig()
			f.mode(f.key, 0o600)
		})
	}
}

// Without the token the helper cannot finish the interrupted write, so purge
// must not remove the journal that names its scratch file.
func TestPurgeJournalWithoutToken(t *testing.T) {
	f := installed(t, "linux")
	f.initial()
	f.deliver(2, "new")
	f.crash("journal2")
	must(t, os.Remove(f.key))
	f.unchanged(1, "write_failed\n", "uninstall", "--purge")
}

func TestPurgeRecoveryUnsafeTarget(t *testing.T) {
	f := installed(t, "linux")
	f.initial()
	f.deliver(2, "new")
	f.crash("journal2")
	must(t, os.Chmod(filepath.Dir(f.target(claude)), 0o775))
	f.unchanged(1, "write_failed\n", "uninstall", "--purge")
}

func TestUninstallUnsafeTriggerDir(t *testing.T) {
	f := installed(t, "linux")
	must(t, os.Chmod(filepath.Join(f.root, linuxUnitsDir), 0o775))
	f.unchanged(2, "unsafe_permissions\n", "uninstall")
	f.unchanged(2, "unsafe_permissions\n", "uninstall", "--purge")
}
