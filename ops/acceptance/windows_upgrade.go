package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

const consoleTaskTemplate = "ops/acceptance/testdata/clawctl-agent-console.task.xml"

// Only replace the two platform hooks. Both generations use the real agent
// and its config, and the failing GUI still runs the real readiness verifier.
func windowsFixture(work, name string) (string, error) {
	hooks, flags := "legacy", "-X main.version="+name
	if name != "L1" {
		flags += " -H=windowsgui"
	}
	if name == "exit" {
		hooks = "exit"
	}
	overlay := filepath.Join(work, name+".json")
	data, err := json.Marshal(map[string]any{"Replace": map[string]string{
		"cmd/clawctl-agent/containment_windows.go": "ops/acceptance/testdata/" + hooks + "_windows.go",
	}})
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(overlay, data, 0600); err != nil {
		return "", err
	}
	output := filepath.Join(work, name+".exe")
	ctx, cancel := context.WithTimeout(context.Background(), agentCmdLimit)
	defer cancel()
	cmd := processenv.CommandContext(ctx, "go", "build", "-trimpath", "-overlay", overlay, "-ldflags", flags, "-o", output, "./cmd/clawctl-agent")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build %s: %w: %s", name, err, lastLine(string(out)))
	}
	return output, nil
}

// Hold process handles across the upgrade so PID reuse cannot look like a
// survivor. The marker is unique to the legacy overlay's cmd and PowerShell.
func legacyTree(work string, root int) (string, error) {
	return powershell(work, "legacy-tree", fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$deadline = [DateTime]::UtcNow.AddSeconds(15)
do {
  $tree = @(Get-CimInstance Win32_Process | Where-Object { $_.ProcessId -ne $PID -and $_.CommandLine -like '*clawctl-legacy-acceptance*' })
  $child = @($tree | Where-Object { $_.ParentProcessId -eq %d -and $_.Name -eq 'cmd.exe' })
  if ($child.Count -eq 1) {
    $grandchild = @($tree | Where-Object { $_.ParentProcessId -eq $child[0].ProcessId -and $_.Name -eq 'powershell.exe' })
    if ($grandchild.Count -eq 1) {
      @($child[0].ProcessId, $grandchild[0].ProcessId) -join ','
      exit 0
    }
  }
  Start-Sleep -Milliseconds 100
} while ([DateTime]::UtcNow -lt $deadline)
throw 'legacy agent did not start a command and grandchild'`, root))
}

func (d *windowsDesktop) upgrade(bundle, machineID, base, generation, template, binary, broken string) (string, error) {
	legacy, err := startLegacyTask(d.work, template, binary)
	if err != nil {
		return "", err
	}
	if err := d.check(generation, legacy.Session, generation == "L1", false); err != nil {
		return "", err
	}
	if broken != "" {
		before, err := readWindowsScheduler(d.work)
		if err != nil {
			return "", err
		}
		if _, err := legacyTree(d.work, legacy.PID); err != nil {
			return "", err
		}
		if err := expectInstallerFailure(bundle, d.work, "legacy-restore", "Install failed: Hub readiness. Previous agent restored: L1.", "--hub", base, "--binary", broken, "--readiness-timeout", "20"); err != nil {
			return "", err
		}
		after, err := readWindowsScheduler(d.work)
		if err != nil {
			return "", err
		}
		if before.XML != after.XML || after.State != "Running" || len(after.Processes) != 1 ||
			after.Processes[0].PID == legacy.PID || after.Processes[0].Session != legacy.Session ||
			after.Processes[0].Owner != legacy.Owner || after.Processes[0].Path != legacy.Path {
			return "", fmt.Errorf("legacy restore: task unchanged=%t state=%s agents=%d", before.XML == after.XML, after.State, len(after.Processes))
		}
		legacy = after.Processes[0]
		if err := d.check("L1 restored", legacy.Session, true, false); err != nil {
			return "", err
		}
	}
	pids, err := legacyTree(d.work, legacy.PID)
	if err != nil {
		return "", err
	}
	for _, value := range strings.Split(strconv.Itoa(legacy.PID)+","+pids, ",") {
		id, err := strconv.Atoi(value)
		if err != nil {
			return "", err
		}
		process, err := os.FindProcess(id)
		if err != nil {
			return "", err
		}
		defer process.Release()
	}
	ready, err := runWindowsInstaller(bundle, d.work, "upgrade-"+generation, machineID, "--hub", base)
	if err != nil {
		return "", err
	}
	s, err := readWindowsScheduler(d.work)
	if err != nil {
		return "", err
	}
	if _, err := s.scheduledAgent(); err != nil {
		return "", err
	}
	_, err = powershell(d.work, "retired-"+generation, fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$ids = @(%d,%s)
if (Get-Process -Id $ids -ErrorAction SilentlyContinue) { throw 'legacy process survived upgrade' }`, legacy.PID, pids))
	if err != nil {
		return "", err
	}
	if err := d.check(generation+" upgraded", legacy.Session, false, false); err != nil {
		return "", err
	}
	step("upgrade", generation+" to "+ready)
	return ready, nil
}

func expectInstallerFailure(bundle, work, name, final string, args ...string) error {
	out, err := invokeWindowsInstaller(bundle, work, name, args...)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() == 0 || lastLine(out) != final {
		return fmt.Errorf("%s: exit=%v final line=%q, want %q", name, err, lastLine(out), final)
	}
	step(name, final)
	return nil
}

func checkWindowsRestore(bundle, work, machineID, base, console, broken string) error {
	before, err := readWindowsScheduler(work)
	if err != nil {
		return err
	}
	p, err := before.scheduledAgent()
	if err != nil {
		return err
	}
	if err := expectInstallerFailure(bundle, work, "refuse-console", "Error: Use the Windows GUI agent from the Windows bundle", "--hub", base, "--binary", console); err != nil {
		return err
	}
	after, err := readWindowsScheduler(work)
	if err != nil {
		return err
	}
	if got, err := after.scheduledAgent(); err != nil || got.PID != p.PID || before.XML != after.XML {
		return fmt.Errorf("console preflight disturbed the running task: %v", err)
	}
	since := time.Now().UTC()
	if err := expectInstallerFailure(bundle, work, "restore", "Install failed: Hub readiness. Previous agent restored: acceptance.", "--hub", base, "--binary", broken, "--jobs-enabled", "false", "--readiness-timeout", "20"); err != nil {
		return err
	}
	ready, err := agentCommand(p.Path, os.Environ(), work, "restored-verify", "verify", "--hub", base, "--since", since.Format(time.RFC3339), "--timeout", verifyDeadline, "--require-platform-evidence")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(lastLine(ready), "Hub ready: machine_id="+machineID+" ") {
		return errors.New("restored agent did not verify")
	}
	restored, err := readWindowsScheduler(work)
	if err != nil {
		return err
	}
	if next, err := restored.scheduledAgent(); err != nil || next.PID == p.PID {
		return fmt.Errorf("previous agent did not restart: %v", err)
	}
	task, err := restored.task()
	if err != nil {
		return err
	}
	return task.runsWithoutSignIn()
}
