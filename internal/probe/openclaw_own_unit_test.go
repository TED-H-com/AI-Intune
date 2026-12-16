package probe

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
)

const (
	ownUnit   = "/home/test/.config/systemd/user/openclaw-gateway.service"
	ourDropIn = "/home/test/.config/systemd/user/openclaw-gateway.service.d/zz-clawctl-release.conf"
)

// ownStartFixture lays out a user's own OpenClaw: a Node, an OpenClaw
// package and AI-Intune's drop-in pointing at AI-Intune's release.
func ownStartFixture(t *testing.T, unitBody string) *installFixture {
	t.Helper()
	fx := newInstallFixture(t, 0, "/home/test/.local/share/clawctl/openclaw/current/dist/index.js")
	fx.write("/opt/node24/bin/node", "#!/bin/sh\n", 0o755)
	fx.write("/srv/openclaw/dist/index.js", "// openclaw\n", 0o644)
	fx.write("/srv/openclaw/package.json", `{"name":"openclaw","version":"2026.5.20"}`, 0o644)
	fx.write(ownUnit, unitBody, 0o644)
	fx.write(ourDropIn, "[Service]\nExecStart=\nExecStart=/opt/node24/bin/node /home/test/.local/share/clawctl/openclaw/current/dist/index.js gateway --port 18789\n", 0o644)
	return fx
}

const plainOwnUnit = "[Unit]\nDescription=my OpenClaw\n\n[Service]\nExecStart=/opt/node24/bin/node /srv/openclaw/dist/index.js gateway --port 18789\nRestart=always\n\n[Install]\nWantedBy=default.target\n"

func TestReadOpenClawOwnStartLeavesOutAIIntunesDropIn(t *testing.T) {
	fx := ownStartFixture(t, plainOwnUnit)
	own, err := readOpenClawOwnStart(fx.deps(), ownUnit, []string{ourDropIn})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	want := OpenClawOwnStart{
		ExecStart: "/opt/node24/bin/node /srv/openclaw/dist/index.js gateway --port 18789",
		NodePath:  "/opt/node24/bin/node", IndexJS: "/srv/openclaw/dist/index.js", RunningDir: "/srv/openclaw",
		Args: []string{"gateway", "--port", "18789"}, Version: "2026.5.20",
	}
	if !reflect.DeepEqual(own, want) {
		t.Fatalf("own start = %+v, want %+v", own, want)
	}
}

func TestReadOpenClawOwnStartFollowsTheUsersOwnDropInsInOrder(t *testing.T) {
	fx := ownStartFixture(t, plainOwnUnit)
	fx.write("/srv/other/dist/index.js", "// other\n", 0o644)
	fx.write("/srv/other/package.json", `{"version":"2026.6.1"}`, 0o644)
	const override = "/home/test/.config/systemd/user/openclaw-gateway.service.d/override.conf"
	const proxy = "/home/test/.config/systemd/user/openclaw-gateway.service.d/proxy.conf"
	// A reset then a new command in one drop-in; a later drop-in that only
	// sets the environment changes nothing.
	fx.write(override, "[Service]\nExecStart=\nExecStart=-/opt/node24/bin/node \\\n  /srv/other/dist/index.js \\\n  gateway --port 18790\n", 0o644)
	fx.write(proxy, "[Service]\nEnvironment=HTTPS_PROXY=http://proxy:3128\n# ExecStart=/nothing\n", 0o644)
	own, err := readOpenClawOwnStart(fx.deps(), ownUnit, []string{override, proxy, ourDropIn})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if own.ExecStart != "/opt/node24/bin/node /srv/other/dist/index.js gateway --port 18790" ||
		own.RunningDir != "/srv/other" || own.Version != "2026.6.1" {
		t.Fatalf("own start = %+v", own)
	}
}

func TestReadOpenClawOwnStartExpandsHomeAndPlainQuotes(t *testing.T) {
	fx := ownStartFixture(t, "[Service]\nExecStart=\"%h/.local/node/bin/node\" '%h/openclaw/dist/index.js' gateway --name '100%%'\n")
	fx.write("/home/test/.local/node/bin/node", "#!/bin/sh\n", 0o755)
	fx.write("/home/test/openclaw/dist/index.js", "// openclaw\n", 0o644)
	fx.write("/home/test/openclaw/package.json", `{"version":"2026.6.6"}`, 0o644)
	own, err := readOpenClawOwnStart(fx.deps(), ownUnit, nil)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if own.NodePath != "/home/test/.local/node/bin/node" || own.IndexJS != "/home/test/openclaw/dist/index.js" ||
		!reflect.DeepEqual(own.Args, []string{"gateway", "--name", "100%"}) || own.Version != "2026.6.6" {
		t.Fatalf("own start = %+v", own)
	}
}

func TestReadOpenClawOwnStartRefusesWhatItCannotReadForCertain(t *testing.T) {
	cases := []struct {
		name  string
		unit  string
		setup func(*installFixture)
		want  string
	}{
		{"no command of its own", "[Service]\nRestart=always\n", nil, "has no ExecStart of its own"},
		{"a command outside [Service]", "[Unit]\nExecStart=/opt/node24/bin/node /srv/openclaw/dist/index.js\n", nil, "has no ExecStart of its own"},
		{"two commands", "[Service]\nExecStart=/opt/node24/bin/node /srv/openclaw/dist/index.js\nExecStart=/opt/node24/bin/node /srv/openclaw/dist/index.js\n", nil, "2 ExecStart commands"},
		{"a variable", "[Service]\nExecStart=/opt/node24/bin/node $OPENCLAW/dist/index.js\n", nil, "$ variable"},
		{"an escape", "[Service]\nExecStart=/opt/node24/bin/node /srv/open\\x20claw/dist/index.js\n", nil, "backslash"},
		{"another specifier", "[Service]\nExecStart=/opt/node24/bin/node /home/%u/dist/index.js\n", nil, "specifier %u"},
		{"an unclosed quote", "[Service]\nExecStart=\"/opt/node24/bin/node /srv/openclaw/dist/index.js\n", nil, "unclosed quote"},
		{"a second command", "[Service]\nExecStart=/opt/node24/bin/node /srv/openclaw/dist/index.js ; /bin/true\n", nil, "more than one command"},
		{"another prefix", "[Service]\nExecStart=@/opt/node24/bin/node node /srv/openclaw/dist/index.js\n", nil, `starts with '@'`},
		{"a relative Node", "[Service]\nExecStart=node /srv/openclaw/dist/index.js\n", nil, "not an absolute path"},
		{"no OpenClaw", "[Service]\nExecStart=/opt/node24/bin/node /srv/openclaw/server.js\n", nil, "does not run an OpenClaw"},
		{"the Node is gone", plainOwnUnit, func(fx *installFixture) {
			if err := os.Remove(fx.path("/opt/node24/bin/node")); err != nil {
				t.Fatal(err)
			}
		}, "the Node its ExecStart names, /opt/node24/bin/node, is not there"},
		{"OpenClaw is gone", plainOwnUnit, func(fx *installFixture) {
			if err := os.Remove(fx.path("/srv/openclaw/dist/index.js")); err != nil {
				t.Fatal(err)
			}
		}, "the OpenClaw its ExecStart names, /srv/openclaw/dist/index.js, is not there"},
		{"no version", plainOwnUnit, func(fx *installFixture) {
			if err := os.Remove(fx.path("/srv/openclaw/package.json")); err != nil {
				t.Fatal(err)
			}
		}, "cannot read the version of /srv/openclaw"},
		{"AI-Intune's Node runtime", "[Service]\nExecStart=%h/.local/share/clawctl/node-runtime/current/bin/node /srv/openclaw/dist/index.js\n", nil, "runs AI-Intune's Node runtime"},
		{"a link into AI-Intune's Node runtime", "[Service]\nExecStart=/usr/local/bin/node /srv/openclaw/dist/index.js\n", func(fx *installFixture) {
			fx.write("/home/test/.local/share/clawctl/node-runtime/bin/node", "#!/bin/sh\n", 0o755)
			fx.mkdir("/usr/local/bin", 0o755)
			if err := os.Symlink(fx.path("/home/test/.local/share/clawctl/node-runtime/bin/node"), fx.path("/usr/local/bin/node")); err != nil {
				t.Fatal(err)
			}
		}, "runs AI-Intune's Node runtime"},
		{"AI-Intune's own OpenClaw", "[Service]\nExecStart=/opt/node24/bin/node %h/.local/share/clawctl/openclaw/current/dist/index.js\n", nil, "runs AI-Intune's own copy of OpenClaw"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := ownStartFixture(t, tc.unit)
			if tc.setup != nil {
				tc.setup(fx)
			}
			_, err := readOpenClawOwnStart(fx.deps(), ownUnit, []string{ourDropIn})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to say %q", err, tc.want)
			}
		})
	}
	t.Run("an unreadable unit file", func(t *testing.T) {
		fx := ownStartFixture(t, plainOwnUnit)
		_, err := readOpenClawOwnStart(fx.deps(), "/etc/systemd/user/missing.service", nil)
		if err == nil || !strings.Contains(err.Error(), "cannot read /etc/systemd/user/missing.service") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestDiscoverInstallReportsTheUsersOwnStartOnlyForTheirOwnUnit(t *testing.T) {
	fx := ownStartFixture(t, plainOwnUnit)
	fx.systemctlOut = strings.Replace(fx.systemctlOut, "DropInPaths=/one.conf /two.conf", "DropInPaths="+ourDropIn, 1)
	got := discoverInstall(context.Background(), fx.deps())
	if got.UnitManaged || got.OwnReason != "" || got.OwnVersion != "2026.5.20" || got.OwnNodePath != "/opt/node24/bin/node" ||
		got.OwnRunningDir != "/srv/openclaw" || got.OwnExecStart != "/opt/node24/bin/node /srv/openclaw/dist/index.js gateway --port 18789" {
		t.Fatalf("own unit: %+v", got)
	}
	// The effective command is still AI-Intune's release.
	if got.RunningDir != "/home/test/.local/share/clawctl/openclaw/current" {
		t.Fatalf("running dir = %q", got.RunningDir)
	}

	fx.write(ownUnit, "# AI-Intune managed OpenClaw unit v1\n"+plainOwnUnit, 0o644)
	got = discoverInstall(context.Background(), fx.deps())
	if !got.UnitManaged || got.OwnReason != "" || got.OwnExecStart != "" || got.OwnVersion != "" {
		t.Fatalf("installer's unit reports an own start: %+v", got)
	}

	fx.write(ownUnit, "[Service]\nExecStart=/opt/node24/bin/node $DIR/dist/index.js\n", 0o644)
	got = discoverInstall(context.Background(), fx.deps())
	if got.OwnReason == "" || got.OwnExecStart != "" {
		t.Fatalf("an own unit it cannot read has no reason: %+v", got)
	}
}
