//go:build darwin

package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// TestDarwinLaunchdGatewayOnARealMac loads a stand-in gateway as the
// LaunchAgent ai.openclaw.gateway and reads it back with the production
// launchctl, plutil and sysctl paths. It changes the user's launchd domain,
// so it runs only where CLAWCTL_LAUNCHD_LIVE_TEST=1 says that is fine (CI's
// macOS job), and never where a gateway job already exists.
func TestDarwinLaunchdGatewayOnARealMac(t *testing.T) {
	if os.Getenv("CLAWCTL_LAUNCHD_LIVE_TEST") != "1" {
		t.Skip("set CLAWCTL_LAUNCHD_LIVE_TEST=1 to load a stand-in ai.openclaw.gateway job")
	}
	ctx := context.Background()
	uid := os.Getuid()
	target := fmt.Sprintf("gui/%d/%s", uid, model.OpenClawLaunchdLabel)
	if err := exec.Command(launchctlPath, "print", target).Run(); err == nil {
		t.Skip("an ai.openclaw.gateway job is already loaded; leaving it alone")
	}

	// macOS's temporary folder sits behind the /var -> /private/var link;
	// use the real path so launchd, ps and the probe all name the same files.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Before the job exists, the probe says there is none.
	before := discoverInstall(ctx, defaultInstallDeps(home))
	if before.Service != model.OpenClawServiceLaunchd || before.UnitFound {
		t.Fatalf("before loading: %+v", before)
	}
	if !strings.Contains(before.UnitReason, "no launchd job ai.openclaw.gateway") {
		t.Fatalf("before loading, UnitReason = %q", before.UnitReason)
	}

	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on this Mac")
	}
	if real, err := filepath.EvalSymlinks(node); err == nil {
		node = real
	}
	pkg := filepath.Join(home, ".local", "share", "clawctl", "openclaw", "current", "lib", "node_modules", "openclaw")
	if err := os.MkdirAll(filepath.Join(pkg, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(`{"version":"2026.6.10"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "dist", "index.js"), []byte("setInterval(() => {}, 1000);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(pkg, "dist", "index.js")
	plist := openClawLaunchdPlist(home)
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>ai.openclaw.gateway</string>
<key>ProgramArguments</key><array>
<string>` + node + `</string><string>` + index + `</string><string>gateway</string><string>--port</string><string>18789</string>
</array>
<key>EnvironmentVariables</key><dict>
<key>CLAWCTL_MANAGED</key><string>openclaw-v1</string>
<key>OPENCLAW_GATEWAY_TOKEN</key><string>live-test-token-not-for-the-hub</string>
</dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
</dict></plist>
`
	if err := os.WriteFile(plist, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(launchctlPath, "bootstrap", fmt.Sprintf("gui/%d", uid), plist).CombinedOutput(); err != nil {
		t.Fatalf("launchctl bootstrap: %v: %s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command(launchctlPath, "bootout", target).Run()
	})

	var got *model.OpenClawInstall
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		got = discoverInstall(ctx, defaultInstallDeps(home))
		if got.MainPID > 0 && got.ProcessMatchesUnit != nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	b, _ := json.MarshalIndent(got, "", "  ")
	t.Logf("observation: %s", b)
	if !got.UnitFound || !got.UnitManaged || got.UnitPath != plist {
		t.Fatalf("found=%v managed=%v path=%q", got.UnitFound, got.UnitManaged, got.UnitPath)
	}
	if got.MainPID <= 0 || got.ProcessMatchesUnit == nil || !*got.ProcessMatchesUnit || got.ProcessIndexJS != index {
		t.Fatalf("process: pid=%d match=%v index=%q (%s)", got.MainPID, got.ProcessMatchesUnit, got.ProcessIndexJS, got.ProcessReason)
	}
	if got.NodePath != node || !strings.HasPrefix(got.NodeVersion, "v") {
		t.Fatalf("node = %q %q (%s)", got.NodePath, got.NodeVersion, got.NodeVersionReason)
	}
	if got.RunningDir != pkg || got.RunningDirVersion != "2026.6.10" {
		t.Fatalf("running dir = %q %q (%s)", got.RunningDir, got.RunningDirVersion, got.RunningDirReason)
	}
	if strings.Contains(string(b), "live-test-token-not-for-the-hub") {
		t.Fatal("the job's environment reached the observation")
	}

	// The process scan finds the same gateway as the openclaw tool.
	procs, status := scanProcesses()
	proc, script, running := matchProcess(procs, "openclaw", "")
	if status != model.ProcessScanComplete || !running || proc.pid != got.MainPID || script != index {
		t.Fatalf("scan = %q, match = %+v %q %v, want pid %d", status, proc, script, running, got.MainPID)
	}
}
