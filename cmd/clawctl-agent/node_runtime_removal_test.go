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
	file, err := userServiceOnManagedNode(home)
	if err != nil || file != filepath.Join(units, "linked.service") {
		t.Fatalf("userServiceOnManagedNode = %q, %v; want the linked unit", file, err)
	}
}

func TestNodeRuntimeRemovalWithoutUnitDirectory(t *testing.T) {
	home, _ := nodeRuntimeInstalled(t)
	if file, err := userServiceOnManagedNode(home); err != nil || file != "" {
		t.Fatalf("userServiceOnManagedNode = %q, %v; want nothing", file, err)
	}
}
