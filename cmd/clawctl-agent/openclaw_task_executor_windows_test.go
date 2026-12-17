package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
)

// liveGatewayTask is the installer's gateway task, as
// ops/install-agent-windows.ps1 registers it, with no triggers: the test
// starts it itself and must not leave anything to start at the next boot or
// sign-in.
const liveGatewayTask = `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>AI-Intune live test of the OpenClaw gateway task.</Description>
    <URI>\clawctl\openclaw-gateway</URI>
    <SecurityDescriptor>D:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFWFX;;;@@SID@@)</SecurityDescriptor>
  </RegistrationInfo>
  <Principals>
    <Principal id="Author">
      <UserId>@@SID@@</UserId>
      <LogonType>S4U</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>false</Enabled>
    <Hidden>true</Hidden>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%SystemRoot%\System32\cmd.exe</Command>
      <Arguments>/d /s /c ""@@LAUNCHER@@""</Arguments>
    </Exec>
  </Actions>
</Task>
`

func livePowerShell(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	out, err := exec.Command(path, "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil {
		t.Fatalf("PowerShell %q: %v\n%s", script, err, out)
	}
	return string(out)
}

// TestWindowsLiveOpenClawTaskExecutor installs, upgrades and rolls back a
// stand-in OpenClaw with the production executor: real npm, the real Task
// Scheduler, the real probe and node.exe command lines read from the running
// processes. It registers \clawctl\openclaw-gateway and ends node.exe
// processes it started, so it runs only where CLAWCTL_WINDOWS_LIVE_TEST=1
// says that is fine (CI's Windows job), and never where that task exists.
// The test runs elevated; that the Agent's least-privilege token may enable,
// start, end and disable the task was proved by MR-39e-1's acceptance probe.
func TestWindowsLiveOpenClawTaskExecutor(t *testing.T) {
	if os.Getenv("CLAWCTL_WINDOWS_LIVE_TEST") != "1" {
		t.Skip("set CLAWCTL_WINDOWS_LIVE_TEST=1 to register a stand-in OpenClaw gateway task")
	}
	exists := livePowerShell(t, `if (Get-ScheduledTask -TaskPath '\clawctl\' -TaskName 'openclaw-gateway' -ErrorAction SilentlyContinue) { 'yes' } else { 'no' }`)
	if strings.TrimSpace(exists) != "no" {
		t.Skip(`\clawctl\openclaw-gateway is already registered; leaving it alone`)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("the live test needs node.exe on PATH: %v", err)
	}
	if real, err := filepath.EvalSymlinks(node); err == nil {
		node = real
	}
	npm := filepath.Join(filepath.Dir(node), "node_modules", "npm")
	if _, err := os.Stat(filepath.Join(npm, "bin", "npm-cli.js")); err != nil {
		t.Fatalf("node at %s has no npm beside it: %v", node, err)
	}
	out, err := exec.Command(node, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	nodeVersion := strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
	major := strings.SplitN(nodeVersion, ".", 2)[0]

	// The executor and the probe find home through USERPROFILE. The long
	// form of the temporary folder keeps 8.3 names out of gateway.cmd and the
	// task's action.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", home)

	// AI-Intune's Node runtime, laid out as its own job leaves it on Windows:
	// releases\<version>\bin\node.exe and lib\node_modules\npm, with current
	// a pointer file naming the release.
	runtime := filepath.Join(home, ".local", "share", "clawctl", "node-runtime")
	release := filepath.Join(runtime, "releases", nodeVersion)
	if err := os.MkdirAll(filepath.Join(release, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(node)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyFile(node, filepath.Join(release, "bin", "node.exe"), info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := copyTree(npm, filepath.Join(release, "lib", "node_modules", "npm")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtime, "current"), []byte(`releases\`+nodeVersion+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	launcher := probe.OpenClawWindowsLauncherPath(home)
	var escaped bytes.Buffer
	if err := xml.EscapeText(&escaped, []byte(launcher)); err != nil {
		t.Fatal(err)
	}
	taskXML := strings.ReplaceAll(liveGatewayTask, "@@SID@@", tokenUser.User.Sid.String())
	taskXML = strings.ReplaceAll(taskXML, "@@LAUNCHER@@", escaped.String())
	xmlPath := filepath.Join(home, "gateway-task.xml")
	if err := os.WriteFile(xmlPath, []byte(taskXML), 0o600); err != nil {
		t.Fatal(err)
	}
	livePowerShell(t, `Register-ScheduledTask -TaskPath '\clawctl\' -TaskName 'openclaw-gateway' -Xml ([IO.File]::ReadAllText('`+
		strings.ReplaceAll(xmlPath, "'", "''")+`')) -ErrorAction Stop | Out-Null`)
	root := filepath.Join(home, ".local", "share", "clawctl", "openclaw")
	// Cleanups run last in, first out: this one ends the gateway before the
	// temporary folder, which a running node.exe would hold, is removed.
	t.Cleanup(func() {
		path := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		_ = exec.Command(path, "-NoProfile", "-NonInteractive", "-Command",
			`Stop-ScheduledTask -TaskPath '\clawctl\' -TaskName 'openclaw-gateway' -ErrorAction SilentlyContinue; `+
				`Unregister-ScheduledTask -TaskPath '\clawctl\' -TaskName 'openclaw-gateway' -Confirm:$false -ErrorAction SilentlyContinue`).Run()
		for range 20 {
			procs, err := probe.NodeCommandLines()
			left := 0
			for _, p := range procs {
				if gatewayArgv(p.Argv, root) {
					left++
					_, _ = probe.TerminateNodeProcess(p.PID, func(argv []string) bool { return gatewayArgv(argv, root) })
				}
			}
			if err == nil && left == 0 {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Errorf("a stand-in gateway under %s still runs", root)
	})

	artifacts := map[string][]byte{}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := artifacts[strings.TrimPrefix(r.URL.Path, "/v1/artifacts/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	defer hub.Close()
	jobFor := func(id, version string, broken bool) model.JobResponse {
		body := standInTarball(t, version, broken)
		sum := sha256.Sum256(body)
		digest := hex.EncodeToString(sum[:])
		artifacts[digest] = body
		spec := fmt.Sprintf(`{"kind":"openclaw","version":%q,"artifact":{"sha256":%q,"size":%d,"url":"/v1/artifacts/%s","engines_node":">=%s"}}`,
			version, digest, len(body), digest, major)
		return model.JobResponse{JobID: id, ResourceKind: agentadapter.ExecutorKindOpenClaw,
			ResourceID: agentadapter.ExecutorKindOpenClaw, Spec: []byte(spec), ArtifactDigest: "sha256:" + digest,
			ExecutionTimeout: 120}
	}
	e := defaultOpenClawTaskExecutor(hub.URL, "")
	if e.deps.home != home {
		t.Fatalf("executor home = %q, want %q", e.deps.home, home)
	}
	index := func(version string) string {
		return filepath.Join(root, "releases", version, "node_modules", "openclaw", "dist", "index.js")
	}
	run := func(job model.JobResponse, budget time.Duration) []model.JobVerificationRequest {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		vs, err := e.Run(ctx, job)
		if err != nil {
			t.Fatalf("%s: %v", job.JobID, err)
		}
		for _, v := range vs {
			t.Logf("%s %s passed=%v exit=%d\n  stdout: %s\n  stderr: %s", job.JobID, v.RuleID, v.Passed, v.ExitCode,
				v.StdoutExcerpt, v.StderrExcerpt)
		}
		return vs
	}
	// state is what the Hub would read: the probe's own view of the task.
	state := func() string {
		i := probe.DiscoverOpenClawInstall(context.Background(), home)
		if i == nil {
			return "probe read nothing"
		}
		matches := "unknown"
		if i.ProcessMatchesUnit != nil {
			matches = fmt.Sprint(*i.ProcessMatchesUnit)
		}
		return fmt.Sprintf("service=%s state=%s managed=%v pid=%d node=%s dir=%s matches=%s",
			i.Service, i.TaskState, i.UnitManaged, i.MainPID, i.NodePath, i.RunningDir, matches)
	}
	serving := func(version string) bool {
		i := probe.DiscoverOpenClawInstall(context.Background(), home)
		return i != nil && i.TaskState == model.OpenClawTaskRunning && i.UnitManaged && i.MainPID > 0 &&
			i.ProcessMatchesUnit != nil && *i.ProcessMatchesUnit &&
			strings.EqualFold(i.RunningDir, filepath.Dir(filepath.Dir(index(version))))
	}
	healthy := func() bool {
		resp, err := http.Get("http://127.0.0.1:18789/health")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	}
	pointer := func() string {
		return managedinstall.CurrentPointer(filepath.Join(root, "current"))
	}

	// 1. First install: the task is registered and disabled, with no
	// gateway.cmd. The executor writes gateway.cmd, enables the task and
	// starts it.
	vs := run(jobFor("live-1", "2026.6.10", false), 3*time.Minute)
	if !allPassed(vs) || len(vs) != 4 {
		t.Fatalf("first install: %v", ruleIDs(vs))
	}
	if !serving("2026.6.10") || !healthy() || pointer() != "2026.6.10" {
		t.Fatalf("after the first install: %s, current=%q", state(), pointer())
	}

	// 2. Upgrade: the executor ends the task and its node.exe, points current
	// at the new release, writes gateway.cmd for it and starts the task.
	vs = run(jobFor("live-2", "2026.6.11", false), 3*time.Minute)
	if !allPassed(vs) || len(vs) != 4 {
		t.Fatalf("upgrade: %v", ruleIDs(vs))
	}
	if !serving("2026.6.11") || !healthy() || pointer() != "2026.6.11" {
		t.Fatalf("after the upgrade: %s, current=%q", state(), pointer())
	}
	for _, line := range e.AfterSucceeded(context.Background(), jobFor("live-2", "2026.6.11", false)) {
		t.Logf("after live-2: %s", line)
	}
	upgraded, err := os.ReadFile(launcher)
	if err != nil {
		t.Fatal(err)
	}

	// 3. A release whose gateway never starts: health fails, and the
	// executor puts gateway.cmd for 2026.6.11 back and starts the task again.
	vs = run(jobFor("live-3", "2026.6.12", true), time.Minute)
	last := vs[len(vs)-1]
	if allPassed(vs[:len(vs)-1]) || last.RuleID != "rollback" || !last.Passed {
		t.Fatalf("broken release: %v", ruleIDs(vs))
	}
	if got, err := os.ReadFile(launcher); err != nil || !bytes.Equal(got, upgraded) {
		t.Fatalf("gateway.cmd after rollback differs (err=%v):\n%s", err, got)
	}
	if !serving("2026.6.11") || !healthy() || pointer() != "2026.6.11" {
		t.Fatalf("after the rollback: %s, current=%q", state(), pointer())
	}

	// 4. The gateway exits on its own: gateway.cmd runs it again after a
	// pause, as systemd and launchd do on Linux and macOS, and the task keeps
	// running throughout.
	before := probe.DiscoverOpenClawInstall(context.Background(), home)
	if before == nil || before.MainPID == 0 {
		t.Fatalf("before the gateway exits: %s", state())
	}
	if ended, err := probe.TerminateNodeProcess(before.MainPID, func(argv []string) bool { return gatewayArgv(argv, root) }); err != nil || !ended {
		t.Fatalf("end the gateway %d: ended=%v err=%v", before.MainPID, ended, err)
	}
	deadline := time.Now().Add(time.Duration(model.OpenClawWindowsGatewayRestartSeconds+25) * time.Second)
	for {
		after := probe.DiscoverOpenClawInstall(context.Background(), home)
		if after != nil && after.MainPID != 0 && after.MainPID != before.MainPID && serving("2026.6.11") && healthy() {
			t.Logf("the gateway came back as %d after %d ended", after.MainPID, before.MainPID)
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the gateway did not come back after it exited: %s", state())
		}
		time.Sleep(time.Second)
	}
}
