package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The OpenClaw gateway's task, which install-agent-windows.ps1 registers
// disabled for the agent's user, and a copy registered without the
// installer's security descriptor, to show what Task Scheduler allows the
// agent on a task it was granted nothing on.
const (
	gatewayTaskName       = "openclaw-gateway"
	gatewayControlName    = "openclaw-probe-default"
	gatewayProbeTaskPath  = `\clawctl-acceptance\`
	gatewayProbeTaskName  = "openclaw-task-probe"
	gatewayProbeLimit     = 4 * time.Minute
	gatewayStandInCommand = `\System32\WindowsPowerShell\v1.0\powershell.exe`
	// FILE_GENERIC_READ | FILE_GENERIC_WRITE | FILE_GENERIC_EXECUTE: what the
	// installer grants the agent's user on the gateway task.
	gatewayGrantMask = 0x1201bf
)

var gatewayTemplatePattern = regexp.MustCompile(`(?s)\$GatewayTaskTemplate = @'\r?\n(.*?)\r?\n'@`)

// gatewayTask is what Task Scheduler reports about one gateway task to an
// administrator.
type gatewayTask struct {
	Found     bool     `json:"found"`
	State     string   `json:"state"`
	Enabled   bool     `json:"enabled"`
	Logon     string   `json:"logon"`
	RunLevel  string   `json:"runlevel"`
	User      string   `json:"user"`
	Me        string   `json:"me"`
	Execute   string   `json:"execute"`
	Arguments string   `json:"arguments"`
	Triggers  []string `json:"triggers"`
	SDDL      string   `json:"sd"`
}

// gatewayProbe is what the probe script reports from inside a task that runs
// as the agent does: S4U, least privilege, session 0.
type gatewayProbe struct {
	User     string             `json:"user"`
	Elevated bool               `json:"elevated"`
	Session  int                `json:"session"`
	Error    string             `json:"error"`
	Tasks    []gatewayProbeTask `json:"tasks"`
}

type gatewayProbeTask struct {
	Name  string             `json:"name"`
	Steps []gatewayProbeStep `json:"steps"`
}

type gatewayProbeStep struct {
	Step   string `json:"step"`
	OK     bool   `json:"ok"`
	Method string `json:"method"`
	Detail string `json:"detail"`
	Denied string `json:"denied"`
}

// gatewayProbeSteps are what the agent will do to the gateway task, in order.
var gatewayProbeSteps = []string{"read", "set-action", "enable", "start", "running", "stop", "stopped", "disable"}

const gatewayTaskScript = `$ErrorActionPreference = 'Stop'
$t = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName NAME -ErrorAction SilentlyContinue
if ($null -eq $t) { [pscustomobject]@{ found = $false } | ConvertTo-Json -Compress; exit 0 }
$uid = [string]$t.Principal.UserId
if ($uid -notlike 'S-1-*') { $uid = (New-Object Security.Principal.NTAccount($uid)).Translate([Security.Principal.SecurityIdentifier]).Value }
$svc = New-Object -ComObject Schedule.Service
$svc.Connect()
$sd = $svc.GetFolder('\clawctl').GetTask(NAME).GetSecurityDescriptor(4)
[pscustomobject]@{
  found = $true; state = [string]$t.State; enabled = [bool]$t.Settings.Enabled
  logon = [string]$t.Principal.LogonType; runlevel = [string]$t.Principal.RunLevel; user = $uid
  me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
  execute = [string]$t.Actions[0].Execute; arguments = [string]$t.Actions[0].Arguments
  triggers = @($t.Triggers | Where-Object { $_.Enabled } | ForEach-Object { $_.CimClass.CimClassName })
  sd = [string]$sd
} | ConvertTo-Json -Compress`

// gatewayProbeScript runs as the agent's user, the way the agent runs, and
// tries every step the agent will take on each named task: first with the
// ScheduledTasks cmdlets the agent uses elsewhere, then with the Task
// Scheduler COM API. It writes what each step did to -Out.
const gatewayProbeScript = `param([string]$Out, [string]$Marker, [string]$Tasks)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$path = '\clawctl\'
$standin = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$standinTag = 'clawctl-standin-' + $Marker
$standinArgs = '-NoProfile -NonInteractive -Command Start-Sleep -Seconds 300 # ' + $standinTag

function New-StepResult($Name, $Ok, $Method, $Detail, $Denied) {
  [pscustomobject]@{ step = [string]$Name; ok = [bool]$Ok; method = [string]$Method; detail = [string]$Detail; denied = (@($Denied) -join '; ') }
}

function Invoke-Step([string]$Step, [scriptblock]$Cmdlet, [scriptblock]$Com) {
  $denied = @()
  try {
    $detail = & $Cmdlet
    return (New-StepResult $Step $true 'cmdlet' $detail $denied)
  } catch {
    $denied += ('cmdlet: ' + $_.Exception.Message)
  }
  if ($null -ne $Com) {
    try {
      $detail = & $Com
      return (New-StepResult $Step $true 'com' $detail $denied)
    } catch {
      $denied += ('com: ' + $_.Exception.Message)
    }
  }
  return (New-StepResult $Step $false '' '' $denied)
}

function Find-StandIn {
  @(Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" | Where-Object { $_.CommandLine -and $_.CommandLine.Contains($standinTag) })
}

function Wait-StandIn([bool]$Running) {
  $found = @()
  $deadline = (Get-Date).AddSeconds(45)
  while ((Get-Date) -lt $deadline) {
    $found = @(Find-StandIn)
    if ($Running -and $found.Count -eq 1) {
      $p = $found[0]
      $owner = [string](Invoke-CimMethod -InputObject $p -MethodName GetOwnerSid).Sid
      return ('pid=' + $p.ProcessId + ' session=' + $p.SessionId + ' owner=' + $owner)
    }
    if (-not $Running -and $found.Count -eq 0) { return 'no stand-in process left' }
    Start-Sleep -Milliseconds 500
  }
  throw ('stand-in processes after 45s: ' + $found.Count)
}

function Get-ComTask([string]$Name) {
  $svc = New-Object -ComObject Schedule.Service
  $svc.Connect()
  return $svc.GetFolder('\clawctl').GetTask($Name)
}

$id = [Security.Principal.WindowsIdentity]::GetCurrent()
$user = $id.User.Value
$elevated = (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
$session = [Diagnostics.Process]::GetCurrentProcess().SessionId
$failure = ''
$report = @()
try {
  # -File passes -Tasks as one string; split on spaces too in case a
  # PowerShell turns the list into an array and joins it.
  foreach ($taskName in $Tasks.Split([char[]]@(',', ' '), [StringSplitOptions]::RemoveEmptyEntries)) {
    $steps = @()
    $steps += (Invoke-Step 'read' { [string](Get-ScheduledTask -TaskPath $path -TaskName $taskName).State } { [string](Get-ComTask $taskName).State })
    $steps += (Invoke-Step 'set-action' {
        Set-ScheduledTask -TaskPath $path -TaskName $taskName -Action (New-ScheduledTaskAction -Execute $standin -Argument $standinArgs) | Out-Null
        'action set'
      } {
        $svc = New-Object -ComObject Schedule.Service
        $svc.Connect()
        $folder = $svc.GetFolder('\clawctl')
        $def = $folder.GetTask($taskName).Definition
        $def.Actions.Clear()
        $action = $def.Actions.Create(0)
        $action.Path = $standin
        $action.Arguments = $standinArgs
        $folder.RegisterTaskDefinition($taskName, $def, 4, $def.Principal.UserId, $null, 2) | Out-Null
        'action set'
      })
    $steps += (Invoke-Step 'enable' { Enable-ScheduledTask -TaskPath $path -TaskName $taskName | Out-Null; 'enabled' } { $reg = Get-ComTask $taskName; $reg.Enabled = $true; 'enabled' })
    $steps += (Invoke-Step 'start' { Start-ScheduledTask -TaskPath $path -TaskName $taskName; 'started' } { $reg = Get-ComTask $taskName; $reg.Run($null) | Out-Null; 'started' })
    $steps += (Invoke-Step 'running' { Wait-StandIn $true } $null)
    $steps += (Invoke-Step 'stop' { Stop-ScheduledTask -TaskPath $path -TaskName $taskName; 'stopped' } { $reg = Get-ComTask $taskName; $reg.Stop(0); 'stopped' })
    $steps += (Invoke-Step 'stopped' { Wait-StandIn $false } $null)
    $steps += (Invoke-Step 'disable' { Disable-ScheduledTask -TaskPath $path -TaskName $taskName | Out-Null; 'disabled' } { $reg = Get-ComTask $taskName; $reg.Enabled = $false; 'disabled' })
    Find-StandIn | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
    $report += [pscustomobject]@{ name = $taskName; steps = $steps }
  }
} catch {
  $failure = $_.Exception.Message
}
$json = [pscustomobject]@{ user = $user; elevated = $elevated; session = $session; error = $failure; tasks = $report } | ConvertTo-Json -Depth 6 -Compress
[IO.File]::WriteAllText($Out + '.tmp', $json, (New-Object Text.UTF8Encoding($false)))
Move-Item -LiteralPath ($Out + '.tmp') -Destination $Out -Force`

// probeGatewayTask proves that the agent, running as its S4U least-privilege
// task, can do to the gateway task what installing and removing OpenClaw
// needs: set its action, enable, run, end and disable it. It runs the steps
// from a task with the agent's principal, against the task the installer
// registered and against a control copy without the installer's grant, and
// returns the evidence lines. The gateway task is left disabled, with the
// stand-in action, so a reinstall can show it keeps the task.
func probeGatewayTask(work, installer string) ([]string, error) {
	registered, err := readGatewayTask(work, gatewayTaskName)
	if err != nil {
		return nil, err
	}
	if err := registered.installedDisabled(); err != nil {
		return nil, fmt.Errorf("installer's OpenClaw gateway task: %w", err)
	}
	grant, err := sddlGrant(registered.SDDL, registered.Me)
	if err != nil {
		return nil, fmt.Errorf("installer's OpenClaw gateway task: %w", err)
	}
	lines := []string{fmt.Sprintf(`installer registered %s%s: state=%s logon=%s runlevel=%s user=%s triggers=%s grant=%s`,
		windowsTaskPath, gatewayTaskName, registered.State, registered.Logon, registered.RunLevel, registered.User,
		strings.Join(registered.Triggers, ","), grant)}

	if err := registerGatewayControl(work, installer); err != nil {
		return nil, err
	}
	defer func() {
		_, _ = powershell(work, "openclaw-task-control-cleanup", `Get-ScheduledTask -TaskPath '\clawctl\' -TaskName `+psQuote(gatewayControlName)+` -ErrorAction SilentlyContinue | ForEach-Object {
  Stop-ScheduledTask -InputObject $_ -ErrorAction SilentlyContinue; Unregister-ScheduledTask -InputObject $_ -Confirm:$false }`)
	}()
	control, err := readGatewayTask(work, gatewayControlName)
	if err != nil {
		return nil, err
	}

	marker, err := randomMarker()
	if err != nil {
		return nil, err
	}
	probe, err := runGatewayProbe(work, marker)
	if err != nil {
		return nil, err
	}
	switch {
	case probe.Error != "":
		return nil, fmt.Errorf("OpenClaw task probe stopped: %s", probe.Error)
	case probe.Elevated:
		return nil, errors.New("OpenClaw task probe ran elevated; the agent's task runs with least privilege")
	case probe.Session != 0:
		return nil, fmt.Errorf("OpenClaw task probe ran in session %d; the agent's task runs in session 0", probe.Session)
	case probe.User != registered.Me:
		return nil, fmt.Errorf("OpenClaw task probe ran as %s, want the installing user %s", probe.User, registered.Me)
	}
	lines = append(lines, fmt.Sprintf("probe task runs as the agent does: user=%s session=%d elevated=%t", probe.User, probe.Session, probe.Elevated))

	var installed, unguarded gatewayProbeTask
	for _, t := range probe.Tasks {
		switch t.Name {
		case gatewayTaskName:
			installed = t
		case gatewayControlName:
			unguarded = t
		}
	}
	// The control shows why the installer grants the user its rights. It
	// passes or fails on what Task Scheduler does by default, so it is
	// evidence, not a requirement.
	lines = append(lines, fmt.Sprintf("without the installer's grant (Task Scheduler's default %s): %s", control.SDDL, unguarded.summary()))
	if err := installed.allowed(probe.User); err != nil {
		return nil, fmt.Errorf("agent's user on %s%s: %w; the run: %s", windowsTaskPath, gatewayTaskName, err, installed.summary())
	}
	lines = append(lines, "agent's user on the installer's task: "+installed.summary())

	after, err := readGatewayTask(work, gatewayTaskName)
	if err != nil {
		return nil, err
	}
	if err := after.changedByProbe(marker); err != nil {
		return nil, fmt.Errorf("after the probe, %s%s: %w", windowsTaskPath, gatewayTaskName, err)
	}
	if _, err := sddlGrant(after.SDDL, after.Me); err != nil {
		return nil, fmt.Errorf("after the probe, %s%s: %w", windowsTaskPath, gatewayTaskName, err)
	}
	lines = append(lines, fmt.Sprintf("after the probe: state=%s logon=%s runlevel=%s user=%s action=%s, grant kept",
		after.State, after.Logon, after.RunLevel, after.User, windowsBase(after.Execute)))
	return lines, nil
}

// checkGatewayTaskKept proves that a reinstall left the gateway task the
// agent had changed as it was.
func checkGatewayTaskKept(work string) (string, error) {
	t, err := readGatewayTask(work, gatewayTaskName)
	if err != nil {
		return "", err
	}
	if err := t.changedByProbe(""); err != nil {
		return "", fmt.Errorf("after the reinstall, %s%s: %w", windowsTaskPath, gatewayTaskName, err)
	}
	return fmt.Sprintf("reinstall kept %s%s as the agent left it: state=%s action=%s", windowsTaskPath, gatewayTaskName, t.State, windowsBase(t.Execute)), nil
}

func (t gatewayTask) principalIsTheAgents() error {
	switch {
	case !t.Found:
		return errors.New("task not registered")
	case t.Logon != "S4U":
		return fmt.Errorf("logon type is %q, want S4U", t.Logon)
	case t.RunLevel != "Limited":
		return fmt.Errorf("run level is %q, want least privilege", t.RunLevel)
	case t.User != t.Me:
		return fmt.Errorf("runs as %s, want the installing user %s", t.User, t.Me)
	}
	return nil
}

func (t gatewayTask) installedDisabled() error {
	if err := t.principalIsTheAgents(); err != nil {
		return err
	}
	switch {
	case t.Enabled || t.State != "Disabled":
		return fmt.Errorf("state is %s (enabled=%t), want Disabled", t.State, t.Enabled)
	case !strings.EqualFold(windowsBase(t.Execute), "cmd.exe") || t.Arguments != "/d /c exit 1":
		return fmt.Errorf("action is %s %s, want the installer's placeholder", t.Execute, t.Arguments)
	case strings.Join(t.Triggers, ",") != "MSFT_TaskBootTrigger,MSFT_TaskLogonTrigger":
		return fmt.Errorf("enabled triggers are %v, want boot and logon", t.Triggers)
	}
	return nil
}

// changedByProbe reports whether the task carries the probe's stand-in
// action, disabled, with the agent's principal. An empty marker accepts any
// probe's.
func (t gatewayTask) changedByProbe(marker string) error {
	if err := t.principalIsTheAgents(); err != nil {
		return err
	}
	tag := "clawctl-standin-" + marker
	switch {
	case t.Enabled || t.State != "Disabled":
		return fmt.Errorf("state is %s (enabled=%t), want Disabled", t.State, t.Enabled)
	case !strings.HasSuffix(strings.ToLower(t.Execute), strings.ToLower(gatewayStandInCommand)) || !strings.Contains(t.Arguments, tag):
		return fmt.Errorf("action is %s %s, want the probe's stand-in", t.Execute, t.Arguments)
	}
	return nil
}

// allowed requires every step to have worked, and the stand-in to have run as
// the agent's user in session 0.
func (t gatewayProbeTask) allowed(user string) error {
	if len(t.Steps) != len(gatewayProbeSteps) {
		return fmt.Errorf("probe reported %d steps, want %d", len(t.Steps), len(gatewayProbeSteps))
	}
	for i, s := range t.Steps {
		if s.Step != gatewayProbeSteps[i] {
			return fmt.Errorf("probe step %d is %q, want %q", i+1, s.Step, gatewayProbeSteps[i])
		}
		if !s.OK {
			return fmt.Errorf("%s was refused: %s", s.Step, s.Denied)
		}
	}
	running := t.Steps[4].Detail
	if !strings.Contains(running, " session=0 ") || !strings.HasSuffix(running, " owner="+user) {
		return fmt.Errorf("stand-in ran as %q, want session 0 and owner %s", running, user)
	}
	return nil
}

// summary is one line: each step with how it worked or why it was refused.
func (t gatewayProbeTask) summary() string {
	if len(t.Steps) == 0 {
		return "no steps reported"
	}
	parts := make([]string, 0, len(t.Steps))
	for _, s := range t.Steps {
		switch {
		case !s.OK:
			parts = append(parts, s.Step+"=refused ("+firstLine(s.Denied)+")")
		case s.Step == "running":
			parts = append(parts, s.Step+"="+s.Detail)
		case s.Denied != "":
			parts = append(parts, s.Step+"="+s.Method+" (cmdlet refused: "+firstLine(s.Denied)+")")
		default:
			parts = append(parts, s.Step+"="+s.Method)
		}
	}
	return strings.Join(parts, " ")
}

func readGatewayTask(work, name string) (gatewayTask, error) {
	var t gatewayTask
	out, err := powershell(work, "openclaw-task-"+name, strings.ReplaceAll(gatewayTaskScript, "NAME", psQuote(name)))
	if err != nil {
		return t, err
	}
	if err := json.Unmarshal([]byte(out), &t); err != nil {
		return t, fmt.Errorf("decode %s task state: %w: %s", name, err, firstLine(out))
	}
	return t, nil
}

// registerGatewayControl registers the installer's gateway task under another
// name, without its security descriptor, as an administrator does with
// Task Scheduler's defaults.
func registerGatewayControl(work, installer string) error {
	script, err := os.ReadFile(installer)
	if err != nil {
		return err
	}
	xml, err := gatewayControlXML(string(script))
	if err != nil {
		return err
	}
	file := filepath.Join(work, gatewayControlName+".xml")
	if err := os.WriteFile(file, []byte(xml), 0o600); err != nil {
		return err
	}
	_, err = powershell(work, "openclaw-task-control", `$ErrorActionPreference = 'Stop'
$xml = [IO.File]::ReadAllText(`+psQuote(file)+`).Replace('@@CLAWCTL_AGENT_USER_SID@@', [Security.Principal.WindowsIdentity]::GetCurrent().User.Value)
Register-ScheduledTask -TaskPath '\clawctl\' -TaskName `+psQuote(gatewayControlName)+` -Xml $xml | Out-Null`)
	return err
}

// gatewayControlXML is the installer's gateway task template, renamed and
// without its security descriptor.
func gatewayControlXML(installer string) (string, error) {
	m := gatewayTemplatePattern.FindStringSubmatch(installer)
	if m == nil {
		return "", errors.New("install-agent-windows.ps1 has no $GatewayTaskTemplate here-string")
	}
	template := strings.ReplaceAll(m[1], "\r\n", "\n")
	sd := regexp.MustCompile(`\n\s*<SecurityDescriptor>[^<]*</SecurityDescriptor>`)
	if !sd.MatchString(template) || !strings.Contains(template, `\clawctl\`+gatewayTaskName) {
		return "", errors.New("gateway task template has no security descriptor or URI to replace")
	}
	template = sd.ReplaceAllString(template, "")
	return strings.ReplaceAll(template, `\clawctl\`+gatewayTaskName, `\clawctl\`+gatewayControlName), nil
}

// runGatewayProbe runs the probe script from a task registered with the
// agent's principal and returns its report.
func runGatewayProbe(work, marker string) (gatewayProbe, error) {
	var probe gatewayProbe
	script := filepath.Join(work, "openclaw-task-probe.ps1")
	out := filepath.Join(work, "openclaw-task-probe.json")
	if err := os.WriteFile(script, []byte(gatewayProbeScript), 0o600); err != nil {
		return probe, err
	}
	args := fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s" -Out "%s" -Marker %s -Tasks %s,%s`,
		script, out, marker, gatewayTaskName, gatewayControlName)
	defer func() {
		_, _ = powershell(work, "openclaw-task-probe-cleanup", `Get-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -ErrorAction SilentlyContinue | ForEach-Object {
  Stop-ScheduledTask -InputObject $_ -ErrorAction SilentlyContinue; Unregister-ScheduledTask -InputObject $_ -Confirm:$false }`)
	}()
	if _, err := powershell(work, "openclaw-task-probe-start", `$ErrorActionPreference = 'Stop'
$me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$ps = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$action = New-ScheduledTaskAction -Execute $ps -Argument `+psQuote(args)+`
$principal = New-ScheduledTaskPrincipal -UserId $me -LogonType S4U -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Minutes 5)
Register-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(gatewayProbeTaskName)+` -Action $action -Principal $principal -Settings $settings -Force | Out-Null
Start-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(gatewayProbeTaskName)); err != nil {
		return probe, err
	}
	deadline := time.Now().Add(gatewayProbeLimit)
	for time.Now().Before(deadline) {
		body, err := os.ReadFile(out)
		if errors.Is(err, os.ErrNotExist) {
			time.Sleep(time.Second)
			continue
		}
		if err != nil {
			return probe, err
		}
		// Windows PowerShell may write a byte order mark.
		body = []byte(strings.TrimPrefix(string(body), "\ufeff"))
		if err := json.Unmarshal(body, &probe); err != nil {
			return probe, fmt.Errorf("decode OpenClaw task probe: %w: %s", err, firstLine(string(body)))
		}
		return probe, nil
	}
	state, _ := powershell(work, "openclaw-task-probe-state", `$t = Get-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(gatewayProbeTaskName)+`
$i = $t | Get-ScheduledTaskInfo
'state=' + $t.State + ' last_result=' + $i.LastTaskResult + ' last_run=' + $i.LastRunTime`)
	return probe, fmt.Errorf("OpenClaw task probe wrote no report within %s: %s", gatewayProbeLimit, state)
}

// windowsBase is the last element of a Windows path, on any OS.
func windowsBase(path string) string {
	return path[strings.LastIndexAny(path, `\/`)+1:]
}

func randomMarker() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// sddlGrant returns the rights the DACL allows the SID, and an error unless
// they cover read, write and run.
func sddlGrant(sddl, sid string) (string, error) {
	ace := sddlUserACE(sddl, sid)
	if ace == "" {
		return "", fmt.Errorf("security descriptor %q grants %s nothing", sddl, sid)
	}
	rights := strings.Split(strings.Trim(ace, "()"), ";")[2]
	mask, err := sddlRights(rights)
	if err != nil {
		return "", err
	}
	if mask&gatewayGrantMask != gatewayGrantMask {
		return "", fmt.Errorf("security descriptor grants %s %s (0x%x), want read, write and run (0x%x)", sid, rights, mask, gatewayGrantMask)
	}
	return rights, nil
}

// sddlUserACE returns the first allow ACE for the SID in an SDDL DACL, or "".
func sddlUserACE(sddl, sid string) string {
	for _, ace := range regexp.MustCompile(`\([^()]*\)`).FindAllString(sddl, -1) {
		fields := strings.Split(strings.Trim(ace, "()"), ";")
		if len(fields) == 6 && fields[0] == "A" && strings.EqualFold(fields[5], sid) {
			return ace
		}
	}
	return ""
}

var sddlRightCodes = map[string]uint32{
	"GA": 0x10000000, "GR": 0x80000000, "GW": 0x40000000, "GX": 0x20000000,
	"FA": 0x1f01ff, "FR": 0x120089, "FW": 0x120116, "FX": 0x1200a0,
	"RC": 0x20000, "SD": 0x10000, "WD": 0x40000, "WO": 0x80000,
	"CC": 0x1, "DC": 0x2, "LC": 0x4, "SW": 0x8, "RP": 0x10, "WP": 0x20, "DT": 0x40, "LO": 0x80, "CR": 0x100,
}

// sddlRights reads an SDDL rights field, either a hexadecimal mask or
// two-letter codes. Generic rights count as the file rights they map to.
func sddlRights(field string) (uint32, error) {
	if strings.HasPrefix(field, "0x") || strings.HasPrefix(field, "0X") {
		n, err := strconv.ParseUint(field[2:], 16, 32)
		return uint32(n), err
	}
	if len(field)%2 != 0 {
		return 0, fmt.Errorf("unreadable SDDL rights %q", field)
	}
	var mask uint32
	for i := 0; i < len(field); i += 2 {
		bits, ok := sddlRightCodes[field[i:i+2]]
		if !ok {
			return 0, fmt.Errorf("unknown SDDL right %q", field[i:i+2])
		}
		mask |= bits
	}
	if mask&0x10000000 != 0 {
		mask |= sddlRightCodes["FA"]
	}
	if mask&0x80000000 != 0 {
		mask |= sddlRightCodes["FR"]
	}
	if mask&0x40000000 != 0 {
		mask |= sddlRightCodes["FW"]
	}
	if mask&0x20000000 != 0 {
		mask |= sddlRightCodes["FX"]
	}
	return mask, nil
}
