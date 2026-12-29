//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

func TestAgentDiscoveryLinux(t *testing.T) {
	for _, tc := range []struct {
		name, unit string
		override   bool
		wantUser   string
	}{
		{"service", " [Unit]\nUser=other\n\t[Service] \t\n  User=agent\t\n[Install]\nUser=other\n", false, "agent"},
		{"unit only", "[Unit]\nUser=agent\n[Service]\n", false, ""},
		{"after service", "[Service]\n[Other]\nUser=agent\n", false, ""},
		{"two", "[Service]\nUser=agent\nUser=agent\n", false, ""},
		{"empty", "[Service]\nUser= \t\nUser=agent", false, ""},
		{"unknown", "[Service]\nUser=other", false, ""},
		{"absent", "", false, ""},
		{"unsafe", "[Service]\nUser=agent", false, ""},
		{"override", "[Service]\nUser=agent\nUser=other", true, "agent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := installRoot(t, "linux")
			if tc.unit != "" {
				path := filepath.Join(f.root, linuxUnitsDir, "clawctl-agent.service")
				must(t, os.MkdirAll(filepath.Dir(path), 0o755))
				f.put(path, []byte(tc.unit))
				if tc.name == "unsafe" {
					must(t, os.Chmod(path, 0o664))
				}
			}
			args := f.installArgs()
			if !tc.override {
				args = args[:5]
			}
			if tc.wantUser == "" {
				f.command(2, "", "agent_user_ambiguous\n", args...)
				f.check(f.config, nil)
				f.check(f.path(f.layout.StateDir), nil)
				same(t, len(f.calls), 0)
				return
			}
			f.command(0, "", "", args...)
			f.cfg.AgentUser = tc.wantUser
			f.checkConfig()
		})
	}
}

func TestAgentDiscoveryMac(t *testing.T) {
	for _, name := range []string{"one", "two", "none", "symlink", "unknown uid", "unknown user", "missing Users"} {
		t.Run(name, func(t *testing.T) {
			f := installRoot(t, "darwin")
			plist := func(user string) string {
				return filepath.Join(f.root, "Users", user, "Library/LaunchAgents/com.clawctl.agent.plist")
			}
			// The owner account can have a different name from the directory.
			f.users["operator"] = f.users["agent"]
			delete(f.users, "agent")
			args := f.installArgs()[:5]
			switch name {
			case "none":
			case "symlink":
				f.put(plist("agent")+".file", nil)
				must(t, os.Symlink(plist("agent")+".file", plist("agent")))
			case "missing Users":
				must(t, os.Rename(filepath.Join(f.root, "Users"), filepath.Join(f.root, "saved")))
			default:
				f.put(plist("agent"), nil)
				switch name {
				case "one":
					f.command(0, "", "", args...)
					f.cfg.AgentUser = "operator"
					f.checkConfig()
					return
				case "two":
					must(t, os.MkdirAll(filepath.Dir(plist("second")), 0o755))
					f.put(plist("second"), nil)
				case "unknown uid":
					delete(f.users, "operator")
				case "unknown user":
					f.e.lookupID = func(int) (string, error) { return "missing", nil }
				}
			}
			f.command(2, "", "agent_user_ambiguous\n", args...)
			f.check(f.config, nil)
			f.check(f.path(f.layout.StateDir), nil)
			same(t, len(f.calls), 0)
		})
	}
}

func TestInstallResolve(t *testing.T) {
	f := installRoot(t, "linux")
	f.e.resolve = func(path string) (string, error) {
		same(t, path, "/home/agent")
		return "/users/a.b_+@-1", nil
	}
	f.cfg.Inbox = "/users/a.b_+@-1/.config/clawctl/ai-policy"
	f.install()
	f.checkConfig()
	f.check(filepath.Join(f.root, linuxUnitsDir, "clawctl-policy-helper.path"), []byte(`[Unit]
Description=Apply the assigned AI role when a new one arrives

[Path]
PathChanged=/users/a.b_+@-1/.config/clawctl/ai-policy
Unit=clawctl-policy-helper.service

[Install]
WantedBy=multi-user.target
`))
	f.check(filepath.Join(f.root, "users"), nil)
	f.mode(f.path(f.layout.ConfigDir, aipolicy.HelperLockName), 0o600)
}
