package probe

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

const launchdTestHome = "/Users/ann"

// launchctlPrintRunning is shaped like `launchctl print` for an AI-Intune
// gateway on macOS 15, environment block included, so the test can show
// that nothing from it reaches the observation.
const launchctlPrintRunning = `gui/501/ai.openclaw.gateway = {
	active count = 1
	path = /Users/ann/Library/LaunchAgents/ai.openclaw.gateway.plist
	type = LaunchAgent
	state = running

	program = /Users/ann/.local/share/clawctl/node-runtime/current/bin/node
	arguments = {
		/Users/ann/.local/share/clawctl/node-runtime/current/bin/node
		/Users/ann/.local/share/clawctl/openclaw/current/lib/node_modules/openclaw/dist/index.js
		gateway
		--port
		18789
	}

	stdout path = /Users/ann/Library/Logs/clawctl/openclaw-gateway.log
	inherited environment = {
		SSH_AUTH_SOCK => /private/tmp/com.apple.launchd.x/Listeners
	}

	default environment = {
		PATH => /usr/bin:/bin:/usr/sbin:/sbin
	}

	environment = {
		CLAWCTL_MANAGED => openclaw-v1
		OPENCLAW_GATEWAY_TOKEN => do-not-copy-this-token
	}

	domain = gui/501 [100005]
	runs = 2
	pid = 4242
	immediate reason = speculative
	forks = 0
	execs = 1
	last exit code = (never exited)

	spawn type = daemon (3)
	properties = keepalive | runatload | inferred program
}
`

const launchdNode = "/Users/ann/.local/share/clawctl/node-runtime/current/bin/node"
const launchdIndex = "/Users/ann/.local/share/clawctl/openclaw/current/lib/node_modules/openclaw/dist/index.js"

type launchdFake struct {
	print     string
	printErr  error
	printOut  string
	marker    string
	markerErr error
	calls     []string
}

func (f *launchdFake) run(_ context.Context, _ time.Duration, name string, args ...string) (string, string, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch {
	case name == launchctlPath:
		if f.printErr != nil {
			return f.printOut, "", f.printErr
		}
		return f.print, "", nil
	case name == plutilPath:
		if f.markerErr != nil {
			return "", "Could not extract value", f.markerErr
		}
		return f.marker + "\n", "", nil
	case strings.HasSuffix(name, "/node") && len(args) == 1 && args[0] == "--version":
		return "v24.11.1\n", "", nil
	case strings.HasSuffix(name, "/npm") && len(args) == 1 && args[0] == "--version":
		return "11.6.2\n", "", nil
	}
	return "", "", errors.New("unexpected command " + name)
}

// launchdRoot lays out an AI-Intune gateway under a fake root: the plist, the
// release with its package.json, the current link and npm next to node.
func launchdRoot(t *testing.T, withPlist bool) string {
	t.Helper()
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, strings.TrimPrefix(p, "/")) }
	if withPlist {
		plist := at(launchdTestHome + "/Library/LaunchAgents/ai.openclaw.gateway.plist")
		if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(plist, []byte("<plist/>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pkg := at(strings.TrimSuffix(launchdIndex, "/dist/index.js"))
	if err := os.MkdirAll(filepath.Join(pkg, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"version":"2026.6.10"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Dir(at(launchdNode))
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"node", "npm"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func launchdDeps(root string, fake *launchdFake, procargs func(int) ([]byte, error)) installDeps {
	return installDeps{
		run:       fake.run,
		home:      launchdTestHome,
		fsRoot:    root,
		agentPath: "/usr/bin:/bin",
		goos:      "darwin",
		uid:       501,
		procargs:  procargs,
	}
}

func gatewayProcArgs(index string) func(int) ([]byte, error) {
	return func(pid int) ([]byte, error) {
		if pid != 4242 {
			return nil, errors.New("no such process")
		}
		return procArgs2(5, launchdNode, 4, launchdNode, index, "gateway", "--port", "18789", "OPENCLAW_GATEWAY_TOKEN=do-not-copy-this-token"), nil
	}
}

func TestDiscoverLaunchdGatewayManagedAndRunning(t *testing.T) {
	root := launchdRoot(t, true)
	fake := &launchdFake{print: launchctlPrintRunning, marker: model.OpenClawLaunchdMarker}
	i := discoverInstall(context.Background(), launchdDeps(root, fake, gatewayProcArgs(launchdIndex)))

	if i.Service != model.OpenClawServiceLaunchd || !i.UnitFound || !i.UnitManaged {
		t.Fatalf("service/found/managed = %q %v %v (%s)", i.Service, i.UnitFound, i.UnitManaged, i.UnitReason)
	}
	if i.UnitPath != launchdTestHome+"/Library/LaunchAgents/ai.openclaw.gateway.plist" {
		t.Fatalf("UnitPath = %q", i.UnitPath)
	}
	if i.MainPID != 4242 || i.NodePath != launchdNode {
		t.Fatalf("pid/node = %d %q", i.MainPID, i.NodePath)
	}
	if want := strings.TrimSuffix(launchdIndex, "/dist/index.js"); i.RunningDir != want || !i.RunningDirExists || i.RunningDirVersion != "2026.6.10" {
		t.Fatalf("running dir = %q exists=%v version=%q (%s)", i.RunningDir, i.RunningDirExists, i.RunningDirVersion, i.RunningDirReason)
	}
	if strings.Join(i.GatewayArgs, " ") != "gateway --port 18789" {
		t.Fatalf("GatewayArgs = %q", i.GatewayArgs)
	}
	if i.ProcessIndexJS != launchdIndex || i.ProcessMatchesUnit == nil || !*i.ProcessMatchesUnit {
		t.Fatalf("process = %q match=%v (%s)", i.ProcessIndexJS, i.ProcessMatchesUnit, i.ProcessReason)
	}
	if i.NodeVersion != "v24.11.1" || i.NpmVersion != "11.6.2" {
		t.Fatalf("node/npm = %q %q (%s / %s)", i.NodeVersion, i.NpmVersion, i.NodeVersionReason, i.NpmReason)
	}
	if i.KillMode != "" || i.NRestarts != nil || len(i.DropInPaths) != 0 {
		t.Fatalf("systemd-only fields were filled: %+v", i)
	}
	if fake.calls[0] != launchctlPath+" print gui/501/ai.openclaw.gateway" {
		t.Fatalf("first call = %q", fake.calls[0])
	}
	b, _ := json.Marshal(i)
	if strings.Contains(string(b), "do-not-copy-this-token") || strings.Contains(string(b), "SSH_AUTH_SOCK") {
		t.Fatalf("an environment value reached the observation: %s", b)
	}
	if !strings.Contains(string(b), `"service":"launchd"`) {
		t.Fatalf("service not in JSON: %s", b)
	}
}

func TestDiscoverLaunchdGatewayUsersOwnJob(t *testing.T) {
	root := launchdRoot(t, true)
	fake := &launchdFake{print: launchctlPrintRunning, markerErr: errors.New("exit status 1")}
	i := discoverInstall(context.Background(), launchdDeps(root, fake, gatewayProcArgs(launchdIndex)))
	if !i.UnitFound || i.UnitManaged {
		t.Fatalf("a plist without the marker must read as the user's own job: found=%v managed=%v", i.UnitFound, i.UnitManaged)
	}
	if i.MainPID != 4242 || i.RunningDirVersion != "2026.6.10" {
		t.Fatalf("the user's own job is still observed: %+v", i)
	}
}

func TestDiscoverLaunchdGatewayAnotherMarkerIsNotOurs(t *testing.T) {
	root := launchdRoot(t, true)
	fake := &launchdFake{print: launchctlPrintRunning, marker: "openclaw-v2"}
	if i := discoverInstall(context.Background(), launchdDeps(root, fake, gatewayProcArgs(launchdIndex))); i.UnitManaged {
		t.Fatal("only the exact marker value counts as AI-Intune's")
	}
}

func TestDiscoverLaunchdGatewayNotInstalled(t *testing.T) {
	root := launchdRoot(t, false)
	fake := &launchdFake{printErr: errors.New("exit status 113"),
		printOut: `Bad request.
Could not find service "ai.openclaw.gateway" in domain for user gui: 501`}
	i := discoverInstall(context.Background(), launchdDeps(root, fake, nil))
	if i.Service != model.OpenClawServiceLaunchd || i.UnitFound || i.MainPID != 0 || i.NodePath != "" {
		t.Fatalf("not installed read as %+v", i)
	}
	if !strings.Contains(i.UnitReason, "no launchd job ai.openclaw.gateway in gui/501") {
		t.Fatalf("UnitReason = %q", i.UnitReason)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %q, want only launchctl print", fake.calls)
	}
	if !i.DiskFreeMeasured {
		t.Fatalf("disk free is measured whether or not the job exists: %s", i.DiskFreeReason)
	}
}

func TestDiscoverLaunchdGatewayPlistNotLoaded(t *testing.T) {
	root := launchdRoot(t, true)
	fake := &launchdFake{printErr: errors.New("exit status 113"),
		printOut: `Could not find service "ai.openclaw.gateway" in domain for user gui: 501`,
		marker:   model.OpenClawLaunchdMarker}
	i := discoverInstall(context.Background(), launchdDeps(root, fake, nil))
	if !i.UnitFound || !i.UnitManaged || i.MainPID != 0 {
		t.Fatalf("an unloaded AI-Intune plist read as %+v", i)
	}
	if !strings.Contains(i.UnitReason, "has not loaded") || !strings.Contains(i.ProcessReason, "not loaded") {
		t.Fatalf("reasons = %q / %q", i.UnitReason, i.ProcessReason)
	}
}

func TestDiscoverLaunchdGatewayLoadedNotRunning(t *testing.T) {
	root := launchdRoot(t, true)
	out := strings.Replace(launchctlPrintRunning, "\tstate = running", "\tstate = not running", 1)
	out = strings.Replace(out, "\tpid = 4242\n", "", 1)
	fake := &launchdFake{print: out, marker: model.OpenClawLaunchdMarker}
	i := discoverInstall(context.Background(), launchdDeps(root, fake, gatewayProcArgs(launchdIndex)))
	if i.MainPID != 0 || i.ProcessMatchesUnit != nil {
		t.Fatalf("pid/match = %d %v", i.MainPID, i.ProcessMatchesUnit)
	}
	if i.ProcessReason != "launchd reports no running process for the job (state not running)" {
		t.Fatalf("ProcessReason = %q", i.ProcessReason)
	}
	if i.RunningDirVersion != "2026.6.10" {
		t.Fatalf("the job's release is read even while it is stopped: %+v", i)
	}
}

func TestDiscoverLaunchdGatewayProcessRunsAnotherRelease(t *testing.T) {
	root := launchdRoot(t, true)
	fake := &launchdFake{print: launchctlPrintRunning, marker: model.OpenClawLaunchdMarker}
	other := "/Users/ann/.local/share/clawctl/openclaw/releases/2026.5.1/lib/node_modules/openclaw/dist/index.js"
	i := discoverInstall(context.Background(), launchdDeps(root, fake, gatewayProcArgs(other)))
	if i.ProcessMatchesUnit == nil || *i.ProcessMatchesUnit || i.ProcessIndexJS != other {
		t.Fatalf("process = %q match=%v", i.ProcessIndexJS, i.ProcessMatchesUnit)
	}
}

func TestDiscoverLaunchdGatewayLaunchctlFails(t *testing.T) {
	root := launchdRoot(t, false)
	fake := &launchdFake{printErr: errors.New("exit status 5"), printOut: "Operation not permitted"}
	i := discoverInstall(context.Background(), launchdDeps(root, fake, nil))
	if i.UnitFound || !strings.Contains(i.UnitReason, "launchctl print gui/501/ai.openclaw.gateway failed") {
		t.Fatalf("found=%v reason=%q", i.UnitFound, i.UnitReason)
	}
}

func TestParseLaunchctlPrintIgnoresNestedKeys(t *testing.T) {
	out := `gui/501/x = {
	state = running
	endpoints = {
		"com.example" = {
			pid = 77
			state = active
		}
	}
	pid = 9
}
`
	job, ok := parseLaunchctlPrint(out)
	if !ok || job.pid != 9 || job.state != "running" {
		t.Fatalf("job = %+v ok=%v", job, ok)
	}
	if _, ok := parseLaunchctlPrint("Bad request.\n"); ok {
		t.Fatal("output without a service block parsed as a job")
	}
}
