//go:build unix

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

const (
	serviceUnit = "clawctl-policy-helper.service"
	pathUnit    = "clawctl-policy-helper.path"
	timerUnit   = "clawctl-policy-helper.timer"
	plistName   = "com.clawctl.policy-helper.plist"
	launchctl   = "/bin/launchctl"
	launchJob   = "system/com.clawctl.policy-helper"
)

const serviceContent = `[Unit]
Description=Apply the assigned AI role

[Service]
Type=oneshot
ExecStart=%s run
ProtectSystem=strict
ReadWritePaths=-/etc/claude-code -/etc/clawctl -/var/lib/clawctl-policy -/var/lib/clawctl-policy-status
ProtectHome=read-only
PrivateNetwork=yes
PrivateTmp=yes
NoNewPrivileges=yes
UMask=0022
`

const pathContent = `[Unit]
Description=Apply the assigned AI role when a new one arrives

[Path]
PathChanged=%s
Unit=clawctl-policy-helper.service

[Install]
WantedBy=multi-user.target
`

const timerContent = `[Unit]
Description=Check the assigned AI role every minute

[Timer]
OnBootSec=1min
OnUnitActiveSec=1min
Unit=clawctl-policy-helper.service

[Install]
WantedBy=timers.target
`

const plistContent = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>com.clawctl.policy-helper</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>run</string>
	</array>
	<key>WatchPaths</key>
	<array>
		<string>%s</string>
	</array>
	<key>StartInterval</key>
	<integer>60</integer>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`

func triggerDir(goos string) safefile.Path {
	if goos == "linux" {
		return safefile.Path{"etc", "systemd", "system"}
	}
	return safefile.Path{"Library", "LaunchDaemons"}
}

func (e *env) systemctl() string {
	for _, path := range []string{"/usr/bin/systemctl", "/bin/systemctl"} {
		if info, err := os.Stat(filepath.Join(e.root, path)); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

func (e *env) installTrigger(dir *safefile.Dir, layout aipolicy.Layout, inbox string) error {
	binary := "/" + strings.Join(layout.Binary, "/")
	if e.goos == "darwin" {
		data := fmt.Sprintf(plistContent, binary, inbox)
		if dir.WriteDurable(plistName, []byte(data), 0o644) != nil {
			return errWrite
		}
		_ = e.command(launchctl, "bootout", launchJob)
		if e.command(launchctl, "bootstrap", "system", "/Library/LaunchDaemons/"+plistName) != nil {
			return errTrigger
		}
		return nil
	}

	if dir.WriteDurable(serviceUnit, []byte(fmt.Sprintf(serviceContent, binary)), 0o644) != nil ||
		dir.WriteDurable(pathUnit, []byte(fmt.Sprintf(pathContent, inbox)), 0o644) != nil ||
		dir.WriteDurable(timerUnit, []byte(timerContent), 0o644) != nil {
		return errWrite
	}
	tool := e.systemctl()
	if tool == "" || e.command(tool, "daemon-reload") != nil ||
		e.command(tool, "enable", "--now", pathUnit, timerUnit) != nil {
		return errTrigger
	}
	return nil
}

func (e *env) removeTrigger() error {
	dir, state := e.fs.OpenDir(triggerDir(e.goos), safefile.Rule{})
	if state == safefile.Absent {
		return nil
	}
	if state != safefile.OK {
		return errUnsafe
	}
	defer dir.Close()
	exists := func(name string) bool {
		f, _ := dir.Inspect(name)
		f.Close()
		return f.State != safefile.Absent
	}
	if e.goos == "darwin" {
		if exists(plistName) {
			_ = e.command(launchctl, "bootout", launchJob)
			if dir.RemoveDurable(plistName) != nil {
				return errWrite
			}
		}
		return nil
	}

	if !exists(serviceUnit) && !exists(pathUnit) && !exists(timerUnit) {
		return nil
	}
	tool := e.systemctl()
	if tool == "" || e.command(tool, "disable", "--now", pathUnit, timerUnit) != nil {
		return errTrigger
	}
	for _, name := range []string{serviceUnit, pathUnit, timerUnit} {
		if dir.RemoveDurable(name) != nil {
			return errWrite
		}
	}
	if e.command(tool, "daemon-reload") != nil {
		return errTrigger
	}
	return nil
}
