//go:build unix

package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func TestDecodeStrict(t *testing.T) {
	var doc struct {
		Name string `json:"name"`
	}
	must(t, aipolicy.DecodeStrict([]byte(`{"name":"ok"}`), &doc))
	same(t, doc.Name, "ok")
	for _, input := range []string{`{"extra":1}`, `{"name":"x","name":"x"}`, `{"Name":"x"}`, `{} {}`} {
		if aipolicy.DecodeStrict([]byte(input), &doc) == nil {
			t.Fatal("accepted invalid document")
		}
	}
}

func TestCommands(t *testing.T) {
	f := linux(t)
	const usage = "usage: clawctl-policy-helper install|disable|enable|uninstall|status|run\n"
	f.command(2, "", usage)
	f.command(2, "", usage, "other")
	f.e.goos = "other"
	f.command(2, "", "unsupported_os\n", "run")
	f.e.goos = "linux"
	f.e.privileged = func() bool { return false }
	f.command(2, "", "not_privileged\n", "run")
	f.command(0, "not_installed\n", "", "status")
	f.put(f.status, []byte("{}\n"))
	f.command(0, "{}\n", "", "status")
	must(t, os.Remove(f.status))
	must(t, os.Symlink(f.config, f.status))
	f.command(2, "", "symlink\n", "status")
	must(t, os.Remove(f.status))
	must(t, os.Remove(f.path(f.layout.StatusDir)))
	f.command(0, "not_installed\n", "", "status")

	f.e.privileged = func() bool { return true }
	f.command(1, "", "write_failed\n", "run")
	dir := f.path(f.layout.ConfigDir)
	must(t, os.Chmod(dir, 0o775))
	f.command(2, "", "unsafe_permissions\n", "run")
	must(t, os.Chmod(dir, 0o755))
	lock := f.path(f.layout.ConfigDir, aipolicy.HelperLockName)
	must(t, os.Remove(lock))
	must(t, os.Symlink(f.config, lock))
	f.command(2, "", "unsafe_permissions\n", "run")
	must(t, os.Rename(dir, dir+".saved"))
	f.command(0, "", "", "run")
	f.check(dir, nil)
	f.check(f.state, nil)
	f.check(f.status, nil)
}

func TestLock(t *testing.T) {
	f := linux(t)
	f.initial()
	f.deliver(2, "new")
	state, status := f.read(f.state), f.read(f.status)
	d, st := f.e.fs.OpenDir(f.layout.ConfigDir, safefile.Rule{})
	same(t, st, safefile.OK)
	defer d.Close()
	l, err := d.Lock(aipolicy.HelperLockName, 0)
	must(t, err)
	defer l.Release()
	f.command(0, "", "", "run")
	f.command(0, string(status), "", "status")
	f.check(f.state, state)
	f.check(f.status, status)
}

func TestFailpointError(t *testing.T) {
	f := linux(t)
	f.deliver(1, "old")
	f.hook = func(point string, n int) error {
		if point == "temp" {
			return os.ErrClosed
		}
		return nil
	}
	d, state := f.e.fs.OpenDir(f.layout.ConfigDir, safefile.Rule{})
	same(t, state, safefile.OK)
	defer d.Close()
	r := runner{env: f.e, layout: f.layout}
	if err := r.run(d); err != os.ErrClosed {
		t.Fatal("lost the failpoint error")
	}
	f.check(f.status, nil)
	same(t, f.journal().TempIdentity, "")
	f.e.failpoint = nil
	f.run("applied", "applied", "applied")
	f.clean(claude)
}

func TestInboxPath(t *testing.T) {
	for _, tc := range []struct {
		os, path string
		home     safefile.Path
	}{
		{"linux", "/home/a/.config/clawctl/ai-policy", safefile.Path{"home", "a"}},
		{"linux", "/a/.config/clawctl/ai-policy", safefile.Path{"a"}},
		{"darwin", "/Library/Application Support/clawctl-policy-inbox", safefile.Path{"Library", "Application Support", "clawctl-policy-inbox"}},
		{"darwin", "/home/a/.config/clawctl/ai-policy", nil},
		{"darwin", "/Library/Application Support/clawctl-policy-inbox/other", nil},
		{"windows", "/ProgramData/clawctl-policy-inbox", safefile.Path{"ProgramData", "clawctl-policy-inbox"}},
	} {
		const sid = "S-1-5-32-545"
		path, rule, ok := inboxPath(tc.os, tc.path, sid)
		same(t, ok, tc.home != nil)
		same(t, rule.Home, tc.home)
		if tc.os == "windows" {
			same(t, rule.Owner, sid)
		} else {
			same(t, rule.Owner, "")
		}
		same(t, rule.PrivateGroup, tc.os == "linux")
		if ok {
			same(t, "/"+strings.Join(path, "/"), tc.path)
		}
	}
}

func TestConfig(t *testing.T) {
	t.Run("absent", func(t *testing.T) {
		f := linux(t)
		must(t, os.Remove(f.config))
		f.command(0, "", "", "run")
		f.check(f.status, nil)
	})
	edits := map[string]func(*fixture){
		"schema":       func(f *fixture) { f.cfg.Schema = "wrong" },
		"machine":      func(f *fixture) { f.cfg.MachineID = "-bad" },
		"machine size": func(f *fixture) { f.cfg.MachineID = strings.Repeat("a", 65) },
		"machine char": func(f *fixture) { f.cfg.MachineID = "a:b" },
		"pub":          func(f *fixture) { f.cfg.PublicKey = "bad" },
		"key":          func(f *fixture) { f.cfg.KeyID = "aip1-0000000000000000" },
		"user empty":   func(f *fixture) { f.cfg.AgentUser = "" },
		"user size":    func(f *fixture) { f.cfg.AgentUser = strings.Repeat("u", 257) },
		"user control": func(f *fixture) { f.cfg.AgentUser = "u\n" },
		"user ascii":   func(f *fixture) { f.cfg.AgentUser = "u\u00e9" },
		"relative":     func(f *fixture) { f.cfg.Inbox = f.cfg.Inbox[1:] },
		"trailing":     func(f *fixture) { f.cfg.Inbox += "/" },
		"empty":        func(f *fixture) { f.cfg.Inbox = "/" + f.cfg.Inbox },
		"dot":          func(f *fixture) { f.cfg.Inbox = "/." + f.cfg.Inbox },
		"dot dot":      func(f *fixture) { f.cfg.Inbox = "/.." + f.cfg.Inbox },
		"suffix":       func(f *fixture) { f.cfg.Inbox += "x" },
		"home":         func(f *fixture) { f.cfg.Inbox = "/.config/clawctl/ai-policy" },
		"short token":  func(f *fixture) { f.put(f.key, make([]byte, 31)) },
		"long token":   func(f *fixture) { f.put(f.key, make([]byte, 33)) },
		"no token":     func(f *fixture) { must(f.t, os.Remove(f.key)) },
		"linked token": func(f *fixture) { must(f.t, os.Link(f.key, f.key+".alias")) },
		"state dir":    func(f *fixture) { must(f.t, os.Chmod(f.path(f.layout.StateDir), 0o770)) },
		"config mode":  func(f *fixture) { must(f.t, os.Chmod(f.config, 0o660)) },
	}
	for _, name := range []string{"large", "extra", "duplicate"} {
		edits[name] = nil
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			f := linux(t)
			if edit != nil {
				edit(f)
			}
			b := encode(t, f.cfg)
			switch name {
			case "large":
				b = append(b, bytes.Repeat([]byte(" "), 4097-len(b))...)
			case "extra":
				b = append([]byte(`{"extra":1,`), b[1:]...)
			case "duplicate":
				b = append([]byte(`{"enabled":true,`), b[1:]...)
			}
			f.put(f.config, b)
			s := f.run("rejected")
			same(t, s, helperStatus{
				Schema: "ai-policy-status/v2", HelperVersion: "test.1", State: "rejected",
				Error: "config_invalid", CheckedAt: aipolicy.FormatTime(f.now), Files: []fileStatus{},
			})
			f.check(f.state, nil)
		})
	}
}

func TestDurableFailures(t *testing.T) {
	for _, name := range []string{aipolicy.HelperStateName, aipolicy.HelperJournalName, aipolicy.HelperStatusName} {
		t.Run(name, func(t *testing.T) {
			f := linux(t)
			f.deliver(1, "a")
			dir := f.layout.StateDir
			if name == aipolicy.HelperStatusName {
				dir = f.layout.StatusDir
			}
			must(t, os.Symlink(f.config, f.path(dir, name+".new")))
			f.command(1, "", "write_failed\n", "run")
		})
	}
	f := linux(t)
	must(t, os.Mkdir(f.log, 0o700))
	f.command(1, "", "write_failed\n", "run")
}
