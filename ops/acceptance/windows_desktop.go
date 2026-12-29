package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Always put the sampler on the InteractiveToken desktop. The CI harness can
// run in session zero, where an empty EnumWindows result proves nothing.
type windowsDesktop struct {
	work           string
	index, session int
}

type windowReport struct {
	Session, Baseline, Samples, Peak, Extra int
	Legacy                                  bool
}

func (d *windowsDesktop) start() error {
	observer, err := filepath.Abs("ops/acceptance/testdata/windows-desktop.ps1")
	if err != nil {
		return err
	}
	diagnostic, err := filepath.Abs("ops/windows-console-windows.ps1")
	if err != nil {
		return err
	}
	args := `-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File "` + observer + `" "` + d.work + `" "` + diagnostic + `"`
	harness, err := powershell(d.work, "desktop", `$ErrorActionPreference = 'Stop'
$me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$principal = New-ScheduledTaskPrincipal -UserId $me -LogonType Interactive -RunLevel Limited
$action = New-ScheduledTaskAction -Execute "$PSHOME\powershell.exe" -Argument `+psQuote(args)+`
Register-ScheduledTask -TaskPath '\clawctl\' -TaskName 'acceptance-desktop' -Action $action -Principal $principal | Out-Null
Start-ScheduledTask -TaskPath '\clawctl\' -TaskName 'acceptance-desktop'
(Get-Process -Id $PID).SessionId`)
	if err != nil {
		return err
	}
	report, err := d.read()
	if err != nil {
		return err
	}
	d.session = report.Session
	step("desktop", fmt.Sprintf("harness session=%s interactive sampler session=%d baseline=%d", harness, d.session, report.Baseline))
	return nil
}

func (d *windowsDesktop) read() (windowReport, error) {
	var r windowReport
	index := d.index
	d.index++
	if err := os.WriteFile(filepath.Join(d.work, fmt.Sprintf("sample-%d", index)), nil, 0600); err != nil {
		return r, err
	}
	path := filepath.Join(d.work, fmt.Sprintf("report-%d", index))
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path)
		if err == nil {
			if err := json.Unmarshal(b, &r); err != nil {
				return r, err
			}
			if r.Session == 0 || d.session != 0 && r.Session != d.session || r.Samples < 1 {
				return r, fmt.Errorf("invalid interactive desktop report: %+v", r)
			}
			return r, nil
		}
		if !os.IsNotExist(err) {
			return r, err
		}
		if failure, err := os.ReadFile(filepath.Join(d.work, "sampler-error")); err == nil {
			return r, fmt.Errorf("interactive desktop report %d failed: %s", index, failure)
		}
		time.Sleep(100 * time.Millisecond)
	}
	state, _ := powershell(d.work, "sampler-state", `$t = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName 'acceptance-desktop'
'state=' + $t.State + ' result=0x' + ('{0:x8}' -f ($t | Get-ScheduledTaskInfo).LastTaskResult)`)
	return r, fmt.Errorf("interactive desktop report %d timed out: %s", index, state)
}

func (d *windowsDesktop) check(stage string, session int, visible, continuous bool) error {
	r, err := d.read()
	if err != nil {
		return err
	}
	if session != 0 && r.Session != session {
		return fmt.Errorf("%s agent session=%d, sampler session=%d", stage, session, r.Session)
	}
	step("desktop", fmt.Sprintf("%s session=%d baseline=%d samples=%d new=%d peak=%d", stage, r.Session, r.Baseline, r.Samples, r.Extra, r.Peak))
	if (visible && !r.Legacy) || (r.Extra > 0) != visible || continuous && r.Peak != 0 {
		return fmt.Errorf("%s: visible window check failed: %+v", stage, r)
	}
	return nil
}

func (d *windowsDesktop) installSignedIn(machineID, base string) error {
	if err := d.check("before signed-in", 0, false, false); err != nil {
		return err
	}
	ready, err := runWindowsInstaller(filepath.Join(d.work, "bundle"), d.work, "signed-in", machineID, "--hub", base, "--task-mode", "signed-in")
	if err != nil {
		return err
	}
	step("signed-in", ready)
	s, err := readWindowsScheduler(d.work)
	if err != nil {
		return err
	}
	task, err := s.task()
	if err != nil {
		return err
	}
	if task.LogonType != "InteractiveToken" || len(task.Boot) != 0 || len(task.Logon) != 1 || !task.Logon[0].Enabled ||
		len(task.Time) != 1 || !task.Time[0].Enabled || task.Time[0].Interval != "PT1M" || task.Instances != "IgnoreNew" {
		return fmt.Errorf("signed-in triggers: %+v", task)
	}
	if len(s.Processes) != 1 || s.Processes[0].Session != d.session || s.Processes[0].Owner != s.User {
		return fmt.Errorf("expected one agent in session %d, got %+v", d.session, s.Processes)
	}
	if _, err := checkGatewayTaskKept(d.work); err != nil {
		return err
	}
	return d.check("signed-in observation", d.session, false, true)
}

// The first OpenClaw job starts the console Node version command, which
// starts the long-lived grandchild. The gateway belongs to Task Scheduler.
func (d *windowsDesktop) restartSignedIn(machineID, base string) error {
	if err := d.check("signed-in job", d.session, false, true); err != nil {
		return err
	}
	s, err := readWindowsScheduler(d.work)
	if err != nil {
		return err
	}
	if len(s.Processes) != 1 || s.Processes[0].Session != d.session {
		return fmt.Errorf("signed-in agent missing")
	}
	gateway, err := powershell(d.work, "job-tree", fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$tree = Get-Content -Raw -LiteralPath "$env:LOCALAPPDATA\clawctl\acceptance-child.json" | ConvertFrom-Json
$child = Get-CimInstance Win32_Process -Filter "ProcessId=$($tree.grandchild)"
if ($tree.agent -ne %d) { throw "version command started by unexpected agent $($tree.agent)" }
if (-not $child) { throw "grandchild $($tree.grandchild) exited with version command $($tree.node)" }
if ($child.ParentProcessId -ne $tree.node) { throw 'grandchild parent changed' }
if ($child.SessionId -ne %d) { throw 'grandchild session changed' }
if ($child.CommandLine -notlike '*clawctl-job-acceptance*') { throw 'grandchild marker missing' }
$gateway = Get-NetTCPConnection -LocalPort %d -State Listen | Select-Object -First 1
$node = Get-Process -Id $gateway.OwningProcess
$held = Get-Process -Id $tree.grandchild
$null = $node.Handle
$null = $held.Handle
Stop-Process -Id $tree.agent -Force
if (-not $held.WaitForExit(5000)) { throw 'job grandchild survived agent exit' }
if ($node.HasExited) { throw 'gateway exited with agent' }
$node.Id`, s.Processes[0].PID, d.session, openClawGatewayPort))
	if err != nil {
		return err
	}
	ready, err := runWindowsInstaller(filepath.Join(d.work, "bundle"), d.work, "background-restart", machineID, "--hub", base)
	if err != nil {
		return err
	}
	_, err = powershell(d.work, "gateway-survived", fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$listener = Get-NetTCPConnection -LocalPort %d -State Listen | Select-Object -First 1
if ($listener.OwningProcess -ne %s) { throw 'gateway changed across agent restart' }`, openClawGatewayPort, gateway))
	if err != nil {
		return err
	}
	if err := gatewayHealth(); err != nil {
		return err
	}
	step("restart", "job grandchild exited, gateway pid="+gateway+" kept serving; "+ready)
	return d.check("agent restart", d.session, false, true)
}
