package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const nodeRuntimeRemovalSpec = `{"kind":"package-removal","schema_version":1,"package_id":"node-runtime","target_os":"linux"}`

// nodeRuntimeInstalled lays out AI-Intune's Node runtime with one release and
// its current link, as the Node runtime executor leaves it.
func nodeRuntimeInstalled(t *testing.T) (home, root string) {
	t.Helper()
	home = t.TempDir()
	root = managedinstall.Root(home, "node-runtime")
	release := filepath.Join(root, "releases", "22.22.3")
	if err := os.MkdirAll(filepath.Join(release, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		filepath.Join(release, managedinstall.ArtifactMarker): "sha256:x\n",
		filepath.Join(release, "bin", "node"):                 "#!/bin/sh\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join("releases", "22.22.3"), filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	return home, root
}

func writeUnitFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNodeRuntimeRemovalDeletesTheRuntimeWhenNoServiceUsesIt(t *testing.T) {
	home, root := nodeRuntimeInstalled(t)
	units := filepath.Join(home, ".config", "systemd", "user")
	// A service on a Node of the user's own, and an unrelated drop-in, do not
	// hold the removal back.
	writeUnitFile(t, filepath.Join(units, "my-app.service"),
		"[Service]\nExecStart=/usr/bin/node /srv/app/index.js\n")
	writeUnitFile(t, filepath.Join(units, "my-app.service.d", "env.conf"), "[Service]\nEnvironment=A=1\n")
	ownNode := filepath.Join(home, ".nvm", "versions", "node", "v22", "bin", "node")
	writeUnitFile(t, ownNode, "#!/bin/sh\n")

	exec := packageRemovalExecutor{home: home, targetOS: "linux"}
	got, err := exec.Run(context.Background(), removalJob(nodeRuntimeRemovalSpec, "node-runtime", "node-runtime"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) != 1 || !got[0].Passed || got[0].Command != model.PackageRemovalVerificationCommand(root) {
		t.Fatalf("evidence = %+v", got)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Node runtime folder still exists: %v", err)
	}
	for _, kept := range []string{ownNode, filepath.Join(units, "my-app.service"),
		filepath.Join(units, "my-app.service.d", "env.conf")} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("%s was touched: %v", kept, err)
		}
	}
}

func TestNodeRuntimeRemovalKeepsTheRuntimeWhileAServiceRunsOnIt(t *testing.T) {
	for name, tc := range map[string]struct {
		file, body, unit string
	}{
		// OpenClaw's gateway after AI-Intune took it over: the drop-in
		// points ExecStart at AI-Intune's Node.
		"OpenClaw drop-in": {
			file: filepath.Join("openclaw-gateway.service.d", openClawDropIn),
			body: "[Service]\nExecStart=\nExecStart={root}/current/bin/node /x/index.js gateway --port 18789\n",
			unit: "openclaw-gateway.service",
		},
		"unit written by hand": {
			file: "worker.service",
			body: "[Service]\nExecStart={root}/current/bin/node /srv/worker.js\n",
			unit: "worker.service",
		},
		"unit with the home specifier": {
			file: "worker.service",
			body: "[Service]\nExecStart=%h/.local/share/clawctl/node-runtime/current/bin/node /srv/worker.js\n",
			unit: "worker.service",
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, root := nodeRuntimeInstalled(t)
			file := filepath.Join(home, ".config", "systemd", "user", tc.file)
			writeUnitFile(t, file, strings.ReplaceAll(tc.body, "{root}", root))

			exec := packageRemovalExecutor{home: home, targetOS: "linux"}
			got, err := exec.Run(context.Background(), removalJob(nodeRuntimeRemovalSpec, "node-runtime", "node-runtime"))
			var reject *rejectError
			if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed || got != nil {
				t.Fatalf("Run = %+v, %v; want a precondition refusal", got, err)
			}
			for _, want := range []string{tc.unit + " still runs on AI-Intune's Node runtime", file,
				"so Node runtime was not removed"} {
				if !strings.Contains(reject.Detail, want) {
					t.Fatalf("detail %q does not contain %q", reject.Detail, want)
				}
			}
			if _, err := os.Stat(filepath.Join(root, "current", "bin", "node")); err != nil {
				t.Fatalf("Node runtime was touched: %v", err)
			}
		})
	}
}

func TestNodeRuntimeRemovalFollowsALinkedUnit(t *testing.T) {
	home, root := nodeRuntimeInstalled(t)
	target := filepath.Join(home, "units", "linked.service")
	writeUnitFile(t, target, "[Service]\nExecStart="+root+"/current/bin/node /srv/linked.js\n")
	units := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(units, "linked.service")); err != nil {
		t.Fatal(err)
	}
	file, err := userServiceOnManagedNode(context.Background(), home, nil)
	if err != nil || file != filepath.Join(units, "linked.service") {
		t.Fatalf("userServiceOnManagedNode = %q, %v; want the linked unit", file, err)
	}
}

func TestNodeRuntimeRemovalWithoutUnitDirectory(t *testing.T) {
	home, _ := nodeRuntimeInstalled(t)
	if file, err := userServiceOnManagedNode(context.Background(), home, nil); err != nil || file != "" {
		t.Fatalf("userServiceOnManagedNode = %q, %v; want nothing", file, err)
	}
}

// installerOpenClawUnit is ops/openclaw-gateway.service, which the Agent
// installer writes, disabled, on every Linux machine.
func installerOpenClawUnit(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "ops", "openclaw-gateway.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "%h/.local/share/clawctl/node-runtime/current/bin/node") ||
		!model.IsManagedOpenClawUnit(body) {
		t.Fatalf("ops/openclaw-gateway.service no longer looks like the installer's unit:\n%s", body)
	}
	return string(body)
}

// unitStateSystemctl answers `systemctl --user is-active` and `is-enabled`
// with fixed words, and exits non-zero for anything but active and enabled,
// as the real one does.
func unitStateSystemctl(active, enabled string, calls *[]string) execSystemctlFunc {
	return func(_ context.Context, args ...string) (string, string, error) {
		*calls = append(*calls, strings.Join(args, " "))
		if len(args) != 3 || args[0] != "--user" || args[2] != openClawUnit {
			return "", "unexpected call", errors.New("exit status 1")
		}
		answer := ""
		switch args[1] {
		case "is-active":
			answer = active
		case "is-enabled":
			answer = enabled
		}
		if answer == "" {
			return "", "Failed to connect to bus", errors.New("exit status 1")
		}
		if answer == "active" || answer == "enabled" {
			return answer + "\n", "", nil
		}
		return answer + "\n", "", errors.New("exit status 3")
	}
}

func TestNodeRuntimeRemovalPassesOverTheInstallersStoppedOpenClawUnit(t *testing.T) {
	home, root := nodeRuntimeInstalled(t)
	unit := filepath.Join(home, ".config", "systemd", "user", openClawUnit)
	writeUnitFile(t, unit, installerOpenClawUnit(t))
	var calls []string
	exec := packageRemovalExecutor{home: home, targetOS: "linux",
		systemctl: unitStateSystemctl("inactive", "disabled", &calls)}
	got, err := exec.Run(context.Background(), removalJob(nodeRuntimeRemovalSpec, "node-runtime", "node-runtime"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got) != 1 || !got[0].Passed {
		t.Fatalf("evidence = %+v", got)
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Node runtime folder still exists: %v", err)
	}
	if _, err := os.Stat(unit); err != nil {
		t.Fatalf("the installer's unit was touched: %v", err)
	}
	want := []string{"--user is-active " + openClawUnit, "--user is-enabled " + openClawUnit}
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Fatalf("systemctl calls = %q, want %q", calls, want)
	}
}

func TestNodeRuntimeRemovalKeepsTheRuntimeForTheOpenClawUnitInUse(t *testing.T) {
	for name, tc := range map[string]struct {
		active, enabled, body string
		dropIn                bool
	}{
		"installer's unit running":          {active: "active", enabled: "enabled"},
		"installer's unit enabled, stopped": {active: "inactive", enabled: "enabled"},
		"installer's unit starting":         {active: "activating", enabled: "disabled"},
		"systemd cannot be asked":           {},
		"installer's unit stopped, drop-in": {active: "inactive", enabled: "disabled", dropIn: true},
		"user's own unit on AI-Intune's Node": {active: "inactive", enabled: "disabled",
			body: "[Service]\nExecStart=%h/.local/share/clawctl/node-runtime/current/bin/node /srv/gw.js\n"},
	} {
		t.Run(name, func(t *testing.T) {
			home, root := nodeRuntimeInstalled(t)
			units := filepath.Join(home, ".config", "systemd", "user")
			body := tc.body
			if body == "" {
				body = installerOpenClawUnit(t)
			}
			file := filepath.Join(units, openClawUnit)
			writeUnitFile(t, file, body)
			if tc.dropIn {
				file = filepath.Join(units, openClawUnit+".d", openClawDropIn)
				writeUnitFile(t, file, "[Service]\nExecStart=\nExecStart="+root+
					"/current/bin/node /x/index.js gateway --port 18789\n")
			}
			var calls []string
			exec := packageRemovalExecutor{home: home, targetOS: "linux",
				systemctl: unitStateSystemctl(tc.active, tc.enabled, &calls)}
			got, err := exec.Run(context.Background(), removalJob(nodeRuntimeRemovalSpec, "node-runtime", "node-runtime"))
			var reject *rejectError
			if !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed || got != nil {
				t.Fatalf("Run = %+v, %v; want a precondition refusal", got, err)
			}
			if !strings.Contains(reject.Detail, openClawUnit+" still runs on AI-Intune's Node runtime ("+file+")") {
				t.Fatalf("detail %q does not name %s", reject.Detail, file)
			}
			if _, err := os.Stat(filepath.Join(root, "current", "bin", "node")); err != nil {
				t.Fatalf("Node runtime was touched: %v", err)
			}
		})
	}
}
