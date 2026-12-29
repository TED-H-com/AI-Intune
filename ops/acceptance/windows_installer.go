package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/processenv"
)

const (
	windowsTaskPath = `\clawctl\`
	windowsTaskName = "clawctl-agent"
	// The task's keep-alive trigger fires every minute.
	windowsRestartLimit = 150 * time.Second
	legacyTaskTemplate  = "ops/acceptance/testdata/clawctl-agent-logon.task.xml"
)

// windowsScheduler is what Task Scheduler and Win32_Process report about the
// agent task and every clawctl-agent.exe process.
type windowsScheduler struct {
	User      string         `json:"user"`
	Scheduler int            `json:"scheduler"`
	State     string         `json:"state"`
	XML       string         `json:"xml"`
	Processes []agentProcess `json:"processes"`
}

type agentProcess struct {
	PID     int    `json:"pid"`
	Parent  int    `json:"parent"`
	Session int    `json:"session"`
	Path    string `json:"path"`
	Owner   string `json:"owner"`
}

// windowsTask is the registered task definition, reduced to what keeps the
// agent running while nobody is signed in.
type windowsTask struct {
	Boot []struct {
		Enabled bool
	} `xml:"Triggers>BootTrigger"`
	Logon []struct {
		Enabled bool
	} `xml:"Triggers>LogonTrigger"`
	Time []struct {
		Enabled  bool
		Interval string `xml:"Repetition>Interval"`
	} `xml:"Triggers>TimeTrigger"`
	LogonType string `xml:"Principals>Principal>LogonType"`
	Instances string `xml:"Settings>MultipleInstancesPolicy"`
}

const windowsSchedulerScript = `$ErrorActionPreference = 'Stop'
$task = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-agent'
$processes = @(Get-CimInstance Win32_Process -Filter "Name='clawctl-agent.exe'" | ForEach-Object {
  [pscustomobject]@{
    pid = [int]$_.ProcessId; parent = [int]$_.ParentProcessId; session = [int]$_.SessionId
    path = [string]$_.ExecutablePath; owner = [string](Invoke-CimMethod -InputObject $_ -MethodName GetOwnerSid).Sid
  }
})
[pscustomobject]@{
  user = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
  scheduler = [int](Get-CimInstance Win32_Service -Filter "Name='Schedule'").ProcessId
  state = [string]$task.State
  xml = [string](Export-ScheduledTask -InputObject $task)
  processes = $processes
} | ConvertTo-Json -Depth 4 -Compress`

// installWindows runs install-agent-windows.ps1 from a bundle staged like
// make agent-bundles-windows, checks the OpenClaw gateway task it registered
// and proves a least-privilege account can run, end and switch a task made
// from it. It upgrades both logon tasks and verifies rollback after a failed
// start. Each reinstall must keep the gateway task as the agent left it.
func (d *windowsDesktop) installWindows(agent, work, machineID, base, token string) (string, error) {
	bundle, err := stageWindowsBundle(agent, work)
	if err != nil {
		return "", err
	}
	tokenFile := filepath.Join(work, "enroll-token")
	if err := writePrivateFile(tokenFile, []byte(token)); err != nil {
		return "", fmt.Errorf("write token file: %w", err)
	}
	errorLog := windowsAgentErrorLog()
	if err := os.Remove(errorLog); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("remove the error log an earlier run left at %s: %w", errorLog, err)
	}
	first, err := runWindowsInstaller(bundle, work, "install", machineID, "--hub", base, "--token-file", tokenFile)
	_ = os.Remove(tokenFile)
	if err != nil {
		return "", err
	}
	step("install", first)
	// Only the agent the task started opens the error log, and it does so
	// before its first check-in, which the installer waited for.
	if _, err := os.Stat(errorLog); err != nil {
		return "", fmt.Errorf("the scheduled agent did not create its error log: %w", err)
	}
	step("error-log", errorLog+" created by the scheduled agent")

	gateway, err := probeGatewayTask(work, filepath.Join(bundle, "install-agent-windows.ps1"))
	if err != nil {
		return "", err
	}
	for _, line := range gateway {
		step("oc-task", line)
	}

	console, err := windowsFixture(work, "L1")
	if err != nil {
		return "", err
	}
	gui, err := windowsFixture(work, "L2")
	if err != nil {
		return "", err
	}
	broken, err := windowsFixture(work, "exit")
	if err != nil {
		return "", err
	}
	if err := d.start(); err != nil {
		return "", err
	}
	if _, err := d.upgrade(bundle, machineID, base, "L1", consoleTaskTemplate, console, broken); err != nil {
		return "", err
	}
	again, err := d.upgrade(bundle, machineID, base, "L2", legacyTaskTemplate, gui, "")
	if err != nil {
		return "", err
	}
	if err := checkWindowsRestore(bundle, work, machineID, base, console, broken); err != nil {
		return "", err
	}
	kept, err := checkGatewayTaskKept(work)
	if err != nil {
		return "", err
	}
	step("oc-task", kept)
	return again, nil
}

// windowsAgentErrorLog is where an agent installed with the installer's
// defaults keeps its error log.
func windowsAgentErrorLog() string {
	return filepath.Join(os.Getenv("ProgramData"), "AI-Intune", "logs", "errors.jsonl")
}

// stageWindowsBundle copies the windows rows of ops/agent-bundle-layout.txt
// into <work>/bundle, with the agent under test as clawctl-agent.exe.
func stageWindowsBundle(agent, work string) (string, error) {
	layout, err := os.Open("ops/agent-bundle-layout.txt")
	if err != nil {
		return "", fmt.Errorf("run acceptance from the repository root: %w", err)
	}
	defer layout.Close()
	dir := filepath.Join(work, "bundle")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	staged := 0
	scanner := bufio.NewScanner(layout)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 4 || fields[0] != "windows" {
			continue
		}
		entry, source := fields[2], fields[3]
		var body []byte
		switch source {
		case "@version":
			body = []byte("acceptance\n")
		case "@agent":
			body, err = os.ReadFile(agent)
		default:
			body, err = os.ReadFile(filepath.FromSlash(source))
		}
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, entry), body, 0o600); err != nil {
			return "", err
		}
		staged++
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	if staged == 0 {
		return "", errors.New("ops/agent-bundle-layout.txt has no windows entries")
	}
	return dir, nil
}

func invokeWindowsInstaller(bundle, work, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), installLimit)
	defer cancel()
	argv := append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-File", filepath.Join(bundle, "install-agent-windows.ps1")}, args...)
	cmd := processenv.CommandContext(ctx, "powershell.exe", argv...)
	cmd.Dir = bundle
	out, err := cmd.CombinedOutput()
	_ = os.WriteFile(filepath.Join(work, name+".log"), out, 0o600)
	text := strings.TrimSpace(string(out))
	return text, err
}

// runWindowsInstaller checks both the final receipt and the Hub readiness line.
func runWindowsInstaller(bundle, work, name, machineID string, args ...string) (string, error) {
	text, err := invokeWindowsInstaller(bundle, work, name, args...)
	if err != nil {
		return "", fmt.Errorf("install-agent-windows.ps1 (%s): %v: %s", name, err, lastLine(text))
	}
	mode := "background"
	for i, arg := range args {
		if arg == "--task-mode" {
			mode = args[i+1]
		}
	}
	want := "Managed: agent=acceptance service=" + windowsTaskPath + windowsTaskName + " mode=" + mode + " config=" + filepath.Join(os.Getenv("APPDATA"), "clawctl", "agent.json")
	if lastLine(text) != want {
		return "", fmt.Errorf("%s final line %q, want %q", name, lastLine(text), want)
	}
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "Hub ready: machine_id="+machineID+" ") {
			return line, nil
		}
	}
	return "", fmt.Errorf("install-agent-windows.ps1 (%s) did not report Hub ready for %s; see %s", name, machineID, filepath.Join(work, name+".log"))
}

// startLegacyTask replaces the agent task with the logon task earlier releases
// installed, starts it and waits until its agent runs in the signed-in
// user's session.
func startLegacyTask(work, taskFile, binary string) (agentProcess, error) {
	template, err := filepath.Abs(taskFile)
	if err != nil {
		return agentProcess{}, err
	}
	script := `$ErrorActionPreference = 'Stop'
$task = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-agent'
Stop-ScheduledTask -InputObject $task
Unregister-ScheduledTask -InputObject $task -Confirm:$false
$bin = Join-Path $env:LOCALAPPDATA 'clawctl\bin\clawctl-agent.exe'
Get-CimInstance Win32_Process -Filter "Name='clawctl-agent.exe'" | Where-Object { $_.ExecutablePath -eq $bin } | ForEach-Object {
  $p = Get-Process -Id $_.ProcessId -ErrorAction SilentlyContinue
  if ($p) {
    Stop-Process -InputObject $p -Force -ErrorAction SilentlyContinue
    if (-not $p.WaitForExit(30000)) { throw 'agent did not exit' }
  }
}
Copy-Item -LiteralPath ` + psQuote(binary) + ` -Destination $bin -Force
$xml = [IO.File]::ReadAllText(` + psQuote(template) + `)
$xml = $xml.Replace('@@CLAWCTL_AGENT_BIN@@', $bin).Replace('@@CLAWCTL_AGENT_USER_SID@@', [Security.Principal.WindowsIdentity]::GetCurrent().User.Value)
$xml = $xml -replace '^<\?xml[^?]*\?>', '<?xml version="1.0" encoding="UTF-16"?>'
Register-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-agent' -Xml $xml | Out-Null
Start-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-agent'`
	if _, err := powershell(work, "legacy-task", script); err != nil {
		return agentProcess{}, err
	}
	var last string
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		s, err := readWindowsScheduler(work)
		if err != nil {
			return agentProcess{}, err
		}
		task, err := s.task()
		if err != nil {
			return agentProcess{}, err
		}
		last = fmt.Sprintf("logon=%s processes=%+v", task.LogonType, s.Processes)
		if task.LogonType == "InteractiveToken" && len(s.Processes) == 1 && s.Processes[0].Session != 0 {
			return s.Processes[0], nil
		}
		time.Sleep(time.Second)
	}
	return agentProcess{}, fmt.Errorf("logon task from an earlier release did not start the agent in the user's session: %s", last)
}

// checkWindowsTask proves with Task Scheduler's own state that the installed
// task runs the agent without a signed-in session and starts it again after
// it is stopped. It returns the evidence lines and the time the agent was
// stopped.
func checkWindowsTask(work string) ([]string, time.Time, error) {
	s, err := readWindowsScheduler(work)
	if err != nil {
		return nil, time.Time{}, err
	}
	task, err := s.task()
	if err != nil {
		return nil, time.Time{}, err
	}
	if err := task.runsWithoutSignIn(); err != nil {
		return nil, time.Time{}, err
	}
	first, err := s.scheduledAgent()
	if err != nil {
		return nil, time.Time{}, err
	}
	lines := []string{
		fmt.Sprintf(`task %s%s: logon=%s triggers=boot,logon,every %s instances=%s state=%s`,
			windowsTaskPath, windowsTaskName, task.LogonType, task.Time[0].Interval, task.Instances, s.State),
		fmt.Sprintf("agent pid=%d parent=%d (Task Scheduler service) session=%d owner=%s path=%s",
			first.PID, first.Parent, first.Session, first.Owner, first.Path),
	}

	process, err := os.FindProcess(first.PID)
	if err != nil {
		return nil, time.Time{}, err
	}
	stoppedAt := time.Now().UTC()
	if err := process.Kill(); err != nil {
		return nil, time.Time{}, fmt.Errorf("stop agent pid %d: %w", first.PID, err)
	}
	_ = process.Release()
	last := "no answer"
	deadline := stoppedAt.Add(windowsRestartLimit)
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		s, err := readWindowsScheduler(work)
		if err != nil {
			last = err.Error()
			continue
		}
		next, err := s.scheduledAgent()
		if err != nil {
			last = err.Error()
			continue
		}
		if next.PID == first.PID {
			last = fmt.Sprintf("pid %d still running", first.PID)
			continue
		}
		lines = append(lines, fmt.Sprintf("restart: stopped pid %d; Task Scheduler started pid %d (parent=%d session=%d) after %s",
			first.PID, next.PID, next.Parent, next.Session, time.Since(stoppedAt).Round(time.Second)))
		return lines, stoppedAt, nil
	}
	return nil, time.Time{}, fmt.Errorf("Task Scheduler did not start the agent again within %s of stopping pid %d: %s", windowsRestartLimit, first.PID, last)
}

func (t windowsTask) runsWithoutSignIn() error {
	switch {
	case t.LogonType != "S4U":
		return fmt.Errorf("agent task logon type is %q, want S4U", t.LogonType)
	case len(t.Boot) != 1 || !t.Boot[0].Enabled:
		return errors.New("agent task has no enabled boot trigger")
	case len(t.Logon) != 1 || !t.Logon[0].Enabled:
		return errors.New("agent task has no enabled logon trigger")
	case len(t.Time) != 1 || !t.Time[0].Enabled || t.Time[0].Interval == "":
		return errors.New("agent task has no enabled repeating time trigger")
	case t.Instances != "IgnoreNew":
		return fmt.Errorf("agent task multiple-instances policy is %q, want IgnoreNew", t.Instances)
	}
	return nil
}

// scheduledAgent returns the one agent process, if Task Scheduler started it
// from the installed binary, as the installing user, outside any sign-in
// session.
func (s windowsScheduler) scheduledAgent() (agentProcess, error) {
	if len(s.Processes) != 1 {
		return agentProcess{}, fmt.Errorf("%d clawctl-agent.exe processes running, want 1: %+v", len(s.Processes), s.Processes)
	}
	p := s.Processes[0]
	want := filepath.Join(os.Getenv("LOCALAPPDATA"), "clawctl", "bin", "clawctl-agent.exe")
	switch {
	case !strings.EqualFold(p.Path, want):
		return p, fmt.Errorf("agent runs from %s, want %s", p.Path, want)
	case p.Parent != s.Scheduler:
		return p, fmt.Errorf("agent pid %d has parent %d, not the Task Scheduler service pid %d", p.PID, p.Parent, s.Scheduler)
	case p.Session != 0:
		return p, fmt.Errorf("agent pid %d runs in session %d, want session 0", p.PID, p.Session)
	case p.Owner != s.User:
		return p, fmt.Errorf("agent pid %d runs as %s, want the installing user %s", p.PID, p.Owner, s.User)
	}
	return p, nil
}

func (s windowsScheduler) task() (windowsTask, error) {
	var t windowsTask
	decoder := xml.NewDecoder(strings.NewReader(s.XML))
	// The exported XML declares UTF-16; JSON already decoded it to UTF-8.
	decoder.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	if err := decoder.Decode(&t); err != nil {
		return t, fmt.Errorf("parse exported agent task: %w", err)
	}
	return t, nil
}

func readWindowsScheduler(work string) (windowsScheduler, error) {
	var s windowsScheduler
	out, err := powershell(work, "scheduler", windowsSchedulerScript)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		return s, fmt.Errorf("decode scheduler state: %w: %s", err, firstLine(out))
	}
	return s, nil
}

// stopWindowsTask removes the agent and OpenClaw gateway tasks and keeps the
// agent's log with the run's other logs.
func stopWindowsTask(work string) {
	// Only the policy run may remove its helper, and only if it installed it.
	_, _ = powershell(work, "cleanup", `Get-ScheduledTask -TaskPath '\clawctl\' -ErrorAction SilentlyContinue | Where-Object { $_.TaskName -ne 'clawctl-policy-helper' } | ForEach-Object {
  Stop-ScheduledTask -InputObject $_; Unregister-ScheduledTask -InputObject $_ -Confirm:$false }
Remove-Item -LiteralPath "$env:LOCALAPPDATA\clawctl\acceptance-child.json" -Force -ErrorAction SilentlyContinue
Get-CimInstance Win32_Process | Where-Object {
  $_.ProcessId -ne $PID -and (($_.CommandLine -like '*clawctl-legacy-acceptance*' -and $_.Name -in @('cmd.exe','powershell.exe')) -or ($_.Name -eq 'node.exe' -and $_.CommandLine -like '*clawctl-job-acceptance*'))
} | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`)
	if log, err := os.ReadFile(filepath.Join(os.Getenv("LOCALAPPDATA"), "clawctl", "logs", "agent.log")); err == nil {
		_ = os.WriteFile(filepath.Join(work, "agent.log"), log, 0o600)
	}
}

// powershell runs a Windows PowerShell script, keeps its output in
// <work>/<name>.log and returns its standard output. The script starts from
// the machine's module path: the driver runs under PowerShell 7 in CI, whose
// own Microsoft.PowerShell.Security module (Get-Acl, ConvertTo-SecureString)
// Windows PowerShell cannot load.
func powershell(work, name, script string) (string, error) {
	return powershellWith(work, name, nil, script)
}

const windowsPowerShellPrelude = "$ProgressPreference = 'SilentlyContinue'\n$machineModules = [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine')\nif ($machineModules) { $env:PSModulePath = $machineModules }\n"

// powershellWith is powershell with more environment variables, for a value
// that must stay off the command line and out of the log.
func powershellWith(work, name string, env []string, script string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), agentCmdLimit)
	defer cancel()
	cmd := processenv.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		windowsPowerShellPrelude+script)
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	_ = os.WriteFile(filepath.Join(work, name+".log"), append(stdout.Bytes(), stderr.Bytes()...), 0o600)
	if err != nil {
		detail := firstLine(strings.TrimSpace(stderr.String()))
		if detail == "" {
			detail = lastLine(stdout.String())
		}
		return "", fmt.Errorf("powershell %s: %v: %s", name, err, detail)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
