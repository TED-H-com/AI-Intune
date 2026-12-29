//go:build unix

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

const (
	linuxUnitsDir = "etc/systemd/system"
	macPlist      = "Library/LaunchDaemons/com.clawctl.policy-helper.plist"
	enableUnits   = " enable --now clawctl-policy-helper.path clawctl-policy-helper.timer"
	disableUnits  = " disable --now clawctl-policy-helper.path clawctl-policy-helper.timer"
	bootoutCall   = "/bin/launchctl bootout system/com.clawctl.policy-helper"
	bootstrapCall = "/bin/launchctl bootstrap system /" + macPlist
)

var wantUnits = map[string]string{
	"clawctl-policy-helper.service": `[Unit]
Description=Apply the assigned AI role

[Service]
Type=oneshot
ExecStart=/usr/local/libexec/clawctl/clawctl-policy-helper run
ProtectSystem=strict
ReadWritePaths=-/etc/claude-code -/etc/clawctl -/var/lib/clawctl-policy -/var/lib/clawctl-policy-status
ProtectHome=read-only
PrivateNetwork=yes
PrivateTmp=yes
NoNewPrivileges=yes
UMask=0022
`,
	"clawctl-policy-helper.path": `[Unit]
Description=Apply the assigned AI role when a new one arrives

[Path]
PathChanged=/home/agent/.config/clawctl/ai-policy
Unit=clawctl-policy-helper.service

[Install]
WantedBy=multi-user.target
`,
	"clawctl-policy-helper.timer": `[Unit]
Description=Check the assigned AI role every minute

[Timer]
OnBootSec=1min
OnUnitActiveSec=1min
Unit=clawctl-policy-helper.service

[Install]
WantedBy=timers.target
`,
}

const wantPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>com.clawctl.policy-helper</string>
	<key>ProgramArguments</key>
	<array>
		<string>/usr/local/libexec/clawctl/clawctl-policy-helper</string>
		<string>run</string>
	</array>
	<key>WatchPaths</key>
	<array>
		<string>/Library/Application Support/clawctl-policy-inbox</string>
	</array>
	<key>StartInterval</key>
	<integer>60</integer>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`

func (f *fixture) checkInstallation() {
	f.t.Helper()
	f.mode(f.path(f.layout.StateDir), os.ModeDir|0o700)
	for _, dir := range []string{
		f.path(f.layout.ConfigDir), f.path(f.layout.StatusDir), filepath.Dir(f.target(claude)),
		filepath.Join(f.root, "usr/local/libexec"), filepath.Dir(f.path(f.layout.Binary)),
	} {
		f.mode(dir, os.ModeDir|0o755)
	}
	f.mode(f.path(f.layout.ConfigDir, aipolicy.HelperLockName), 0o600)
	f.mode(f.key, 0o600)
	same(f.t, len(f.read(f.key)), 32)
	data, err := f.e.self()
	must(f.t, err)
	f.check(f.path(f.layout.Binary), data)
	f.mode(f.path(f.layout.Binary), 0o755)
	f.checkConfig()
	f.checkStatus("no_bundle")
}

func TestInstallLinux(t *testing.T) {
	f := installRoot(t, "linux")
	key := bytes.Repeat([]byte{42}, 32)
	f.e.random = bytes.NewReader(key)
	f.install()
	f.checkInstallation()
	f.check(f.key, key)
	f.check(filepath.Join(f.root, "home/agent/.config"), nil)
	f.check(filepath.Join(f.root, "etc/codex"), nil)
	f.mode(filepath.Join(f.root, "etc/systemd"), os.ModeDir|0o755)
	f.mode(filepath.Join(f.root, linuxUnitsDir), os.ModeDir|0o755)
	for name, content := range wantUnits {
		path := filepath.Join(f.root, linuxUnitsDir, name)
		f.check(path, []byte(content))
		f.mode(path, 0o644)
	}
	same(t, f.calls, []string{"/usr/bin/systemctl daemon-reload", "/usr/bin/systemctl" + enableUnits})
}

func TestInstallSystemctl(t *testing.T) {
	for _, tc := range []struct {
		name, fail string
		calls      []string
	}{
		{"bin", "", []string{"/bin/systemctl daemon-reload", "/bin/systemctl" + enableUnits}},
		{"both", "", []string{"/usr/bin/systemctl daemon-reload", "/usr/bin/systemctl" + enableUnits}},
		{"neither", "", nil},
		{"directory", "", nil},
		{"reload", "/usr/bin/systemctl daemon-reload", []string{"/usr/bin/systemctl daemon-reload"}},
		{"enable", "/usr/bin/systemctl" + enableUnits, []string{"/usr/bin/systemctl daemon-reload", "/usr/bin/systemctl" + enableUnits}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := installRoot(t, "linux")
			tool := filepath.Join(f.root, "usr/bin/systemctl")
			switch tc.name {
			case "bin", "both":
				must(t, os.Mkdir(filepath.Join(f.root, "bin"), 0o755))
				f.put(filepath.Join(f.root, "bin/systemctl"), nil)
				if tc.name == "bin" {
					must(t, os.Remove(tool))
				}
			case "neither", "directory":
				must(t, os.Remove(tool))
				if tc.name == "directory" {
					must(t, os.Mkdir(tool, 0o755))
				}
			default:
				f.fails[tc.fail] = true
			}
			if tc.fail == "" && tc.calls != nil {
				f.install()
				f.checkStatus("no_bundle")
			} else {
				f.command(1, "", "trigger_failed\n", f.installArgs()...)
				f.check(f.status, nil)
			}
			same(t, f.calls, tc.calls)
			f.checkConfig()
		})
	}
}

func TestInstallMac(t *testing.T) {
	for _, tc := range []struct{ name, fail string }{
		{"clean", ""}, {"bootout", bootoutCall}, {"bootstrap", bootstrapCall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := installRoot(t, "darwin")
			if tc.fail != "" {
				f.fails[tc.fail] = true
			}
			if tc.fail == bootstrapCall {
				f.command(1, "", "trigger_failed\n", f.installArgs()...)
				f.checkConfig()
				f.check(f.status, nil)
			} else {
				f.install()
				f.checkInstallation()
			}
			info := f.mode(filepath.Dir(f.inbox), os.ModeDir|0o700)
			stat := info.Sys().(*syscall.Stat_t)
			same(t, int(stat.Uid), os.Getuid())
			same(t, int(stat.Gid), os.Getgid())
			plist := filepath.Join(f.root, macPlist)
			f.mode(plist, 0o644)
			f.check(plist, []byte(wantPlist))
			same(t, f.calls, []string{bootoutCall, bootstrapCall})
		})
	}
}

func TestInstallMacForeignInbox(t *testing.T) {
	f := installRoot(t, "darwin")
	inbox := filepath.Dir(f.inbox)
	must(t, os.Mkdir(inbox, 0o700))
	user := f.users["agent"]
	user.uid++
	f.users["agent"] = user
	f.command(2, "", "unsafe_permissions\n", f.installArgs()...)
	info := f.mode(inbox, os.ModeDir|0o700)
	same(t, int(info.Sys().(*syscall.Stat_t).Uid), os.Getuid())
	f.check(f.key, nil)
	f.check(f.config, nil)
	f.check(f.path(f.layout.Binary), nil)
	f.check(filepath.Join(f.root, macPlist), nil)
	same(t, len(f.calls), 0)
}

func TestReinstall(t *testing.T) {
	for _, change := range []string{"same", "machine", "key"} {
		t.Run(change, func(t *testing.T) {
			f := installRoot(t, "linux")
			f.install()
			token := f.mode(f.key, 0o600)
			data := f.read(f.key)
			must(t, os.MkdirAll(filepath.Dir(f.inbox), 0o755))
			f.initial()
			f.cfg.MachineID = "m2"
			must(t, os.Remove(f.inbox))
			f.install()
			f.deliver(5, "new")
			f.run("applied", "applied", "applied")
			must(t, os.Remove(f.inbox))
			want := f.load()
			same(t, len(want.Floors), 2)
			same(t, want.Bundle != "", true)
			f.command(0, "", "", "disable")
			f.cfg.Enabled = false
			switch change {
			case "machine":
				f.cfg.MachineID = "m3"
				want.Bundle = ""
			case "key":
				pub, _, err := ed25519.GenerateKey(rand.Reader)
				must(t, err)
				f.cfg.PublicKey, f.cfg.KeyID = aipolicy.FormatPublicKey(pub), aipolicy.KeyID(pub)
				want.Bundle = ""
			}
			f.install()
			f.checkConfig()
			f.checkStatus("disabled")
			same(t, f.load(), want)
			same(t, os.SameFile(token, f.mode(f.key, 0o600)), true)
			f.check(f.key, data)
		})
	}
}

func TestReinstallWriteOrder(t *testing.T) {
	f := installed(t, "linux")
	f.initial()
	before := f.load()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	args := f.installArgs()
	args[4] = aipolicy.FormatPublicKey(pub)

	// The old config stays in place if clearing the bundle fails.
	must(t, os.Mkdir(f.state+".new", 0o700))
	f.command(1, "", "write_failed\n", args...)
	f.checkConfig()
	same(t, f.load(), before)
	must(t, os.Remove(f.state+".new"))

	// A failure writing the new config leaves the bundle already cleared.
	must(t, os.Mkdir(f.config+".new", 0o700))
	f.command(1, "", "write_failed\n", args...)
	f.checkConfig()
	before.Bundle = ""
	same(t, f.load(), before)
	same(t, len(f.calls), 0)
}
