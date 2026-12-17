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
// disabled for the agent's user, and two copies of it that the probe works on
// as a separate standard account. GitHub's runner account is the machine's
// built-in Administrator, which Windows by default gives no filtered token,
// so a task of its own runs elevated and cannot show what the agent's
// least-privilege token may do. The probe account has no administrator rights
// at all, which is what the agent's filtered token comes to for Task
// Scheduler: the Administrators group in it only counts for deny entries.
const (
	gatewayTaskName       = "openclaw-gateway"
	gatewayGrantedName    = "openclaw-probe-granted"
	gatewayControlName    = "openclaw-probe-default"
	gatewayProbeUser      = "clawctl-oc-probe"
	gatewayProbeTaskPath  = `\clawctl-acceptance\`
	gatewayProbeTaskName  = "openclaw-task-probe"
	gatewayProbeLimit     = 4 * time.Minute
	systemTaskLimit       = 2 * time.Minute
	gatewayStandInCommand = `\System32\WindowsPowerShell\v1.0\powershell.exe`
	// FILE_GENERIC_READ | FILE_GENERIC_WRITE | FILE_GENERIC_EXECUTE: what the
	// installer grants the agent's user on the gateway task.
	gatewayGrantMask = 0x1201bf
	// performanceLogUsers holds "Log on as a batch job" by default, which an
	// S4U task needs, and no administrator rights.
	performanceLogUsers = "S-1-5-32-559"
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
	// Registered says how the probe's own task was registered.
	Registered string `json:"-"`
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

// probeGatewayTask proves that the agent's account, with no administrator
// rights in its token, can do to the gateway task what installing and
// removing OpenClaw needs: set its action, enable, run, end and disable it.
// It checks the task the installer registered, then registers the installer's
// template twice for a standard probe account, once with the installer's
// grant and once with Task Scheduler's defaults, and runs every step from a
// task of that account that runs the way the agent's does: S4U, least
// privilege, session 0. The steps must work on the granted copy; the default
// copy's result is evidence. It returns the evidence lines and the marker it
// left on the installer's task, so the reinstall can show it keeps the task.
func probeGatewayTask(work, installer string) ([]string, string, error) {
	registered, err := readGatewayTask(work, gatewayTaskName)
	if err != nil {
		return nil, "", err
	}
	if err := registered.installedDisabled(registered.Me); err != nil {
		return nil, "", fmt.Errorf("installer's OpenClaw gateway task: %w", err)
	}
	grant, err := sddlGrant(registered.SDDL, registered.Me)
	if err != nil {
		return nil, "", fmt.Errorf("installer's OpenClaw gateway task: %w", err)
	}
	lines := []string{fmt.Sprintf(`installer registered %s%s: state=%s logon=%s runlevel=%s user=%s triggers=%s grant=%s`,
		windowsTaskPath, gatewayTaskName, registered.State, registered.Logon, registered.RunLevel, registered.User,
		strings.Join(registered.Triggers, ","), grant)}

	script, err := os.ReadFile(installer)
	if err != nil {
		return nil, "", err
	}
	account, err := createProbeAccount(work)
	if err != nil {
		return nil, "", err
	}
	defer removeProbeAccount(work)
	lines = append(lines, fmt.Sprintf("probe account %s (%s), a standard user in Performance Log Users; UAC EnableLUA=%s",
		gatewayProbeUser, account.SID, account.LUA))

	defer func() {
		_, _ = powershell(work, "openclaw-task-copies-cleanup", `foreach ($n in `+psQuote(gatewayGrantedName)+`, `+psQuote(gatewayControlName)+`) {
  Get-ScheduledTask -TaskPath '\clawctl\' -TaskName $n -ErrorAction SilentlyContinue | ForEach-Object {
    Stop-ScheduledTask -InputObject $_ -ErrorAction SilentlyContinue; Unregister-ScheduledTask -InputObject $_ -Confirm:$false } }`)
	}()
	for _, copy := range []struct {
		name  string
		grant bool
	}{{gatewayGrantedName, true}, {gatewayControlName, false}} {
		xml, err := gatewayCopyXML(string(script), copy.name, account.SID, copy.grant)
		if err != nil {
			return nil, "", err
		}
		how, err := registerGatewayCopy(work, copy.name, xml)
		if err != nil {
			return nil, "", err
		}
		lines = append(lines, fmt.Sprintf("registered %s%s %s", windowsTaskPath, copy.name, how))
	}
	granted, err := readGatewayTask(work, gatewayGrantedName)
	if err != nil {
		return nil, "", err
	}
	if err := granted.installedDisabled(account.SID); err != nil {
		return nil, "", fmt.Errorf("%s%s: %w", windowsTaskPath, gatewayGrantedName, err)
	}
	control, err := readGatewayTask(work, gatewayControlName)
	if err != nil {
		return nil, "", err
	}

	marker, err := randomMarker()
	if err != nil {
		return nil, "", err
	}
	probe, err := runGatewayProbe(work, marker, account.SID)
	if err != nil {
		return nil, "", err
	}
	switch {
	case probe.Error != "":
		return nil, "", fmt.Errorf("OpenClaw task probe stopped: %s", probe.Error)
	case probe.Elevated:
		return nil, "", errors.New("OpenClaw task probe ran as an administrator; the agent's task runs with least privilege")
	case probe.Session != 0:
		return nil, "", fmt.Errorf("OpenClaw task probe ran in session %d; the agent's task runs in session 0", probe.Session)
	case probe.User != account.SID:
		return nil, "", fmt.Errorf("OpenClaw task probe ran as %s, want the probe account %s", probe.User, account.SID)
	}
	lines = append(lines, fmt.Sprintf("probe task (%s) runs as the agent's does: user=%s session=%d administrator=%t", probe.Registered, probe.User, probe.Session, probe.Elevated))

	var withGrant, withDefaults gatewayProbeTask
	for _, t := range probe.Tasks {
		switch t.Name {
		case gatewayGrantedName:
			withGrant = t
		case gatewayControlName:
			withDefaults = t
		}
	}
	// The default copy shows why the installer grants the user its rights.
	// It passes or fails on what Task Scheduler does by default, so it is
	// evidence, not a requirement.
	lines = append(lines, fmt.Sprintf("with Task Scheduler's default security (%s): %s", control.SDDL, withDefaults.summary()))
	if err := withGrant.allowed(probe.User); err != nil {
		return nil, "", fmt.Errorf("probe account on the installer's template (%s): %w; the run: %s", granted.SDDL, err, withGrant.summary())
	}
	lines = append(lines, fmt.Sprintf("with the installer's grant (%s): %s", granted.SDDL, withGrant.summary()))

	after, err := readGatewayTask(work, gatewayGrantedName)
	if err != nil {
		return nil, "", err
	}
	if err := after.changedByProbe(marker, account.SID); err != nil {
		return nil, "", fmt.Errorf("after the probe, %s%s: %w", windowsTaskPath, gatewayGrantedName, err)
	}
	if _, err := sddlGrant(after.SDDL, account.SID); err != nil {
		return nil, "", fmt.Errorf("after the probe, %s%s: %w", windowsTaskPath, gatewayGrantedName, err)
	}
	lines = append(lines, fmt.Sprintf("after the probe: state=%s logon=%s runlevel=%s action=%s, grant kept",
		after.State, after.Logon, after.RunLevel, windowsBase(after.Execute)))

	if err := markGatewayTask(work, marker); err != nil {
		return nil, "", err
	}
	return lines, marker, nil
}

// checkGatewayTaskKept proves that a reinstall left the gateway task as it
// was after the probe changed its action.
func checkGatewayTaskKept(work, marker string) (string, error) {
	t, err := readGatewayTask(work, gatewayTaskName)
	if err != nil {
		return "", err
	}
	if err := t.changedByProbe(marker, t.Me); err != nil {
		return "", fmt.Errorf("after the reinstall, %s%s: %w", windowsTaskPath, gatewayTaskName, err)
	}
	return fmt.Sprintf("reinstall kept %s%s as it was left: state=%s action=%s", windowsTaskPath, gatewayTaskName, t.State, windowsBase(t.Execute)), nil
}

// markGatewayTask points the installer's task at the stand-in, as an
// administrator, so the reinstall can show it leaves the task alone.
func markGatewayTask(work, marker string) error {
	_, err := powershell(work, "openclaw-task-mark", `$ErrorActionPreference = 'Stop'
$standin = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$action = New-ScheduledTaskAction -Execute $standin -Argument `+psQuote(gatewayStandInArgs(marker))+`
Set-ScheduledTask -TaskPath '\clawctl\' -TaskName `+psQuote(gatewayTaskName)+` -Action $action | Out-Null`)
	return err
}

func gatewayStandInArgs(marker string) string {
	return "-NoProfile -NonInteractive -Command Start-Sleep -Seconds 300 # clawctl-standin-" + marker
}

func (t gatewayTask) principalIs(user string) error {
	switch {
	case !t.Found:
		return errors.New("task not registered")
	case t.Logon != "S4U":
		return fmt.Errorf("logon type is %q, want S4U", t.Logon)
	case t.RunLevel != "Limited":
		return fmt.Errorf("run level is %q, want least privilege", t.RunLevel)
	case t.User != user:
		return fmt.Errorf("runs as %s, want %s", t.User, user)
	}
	return nil
}

func (t gatewayTask) installedDisabled(user string) error {
	if err := t.principalIs(user); err != nil {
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

// changedByProbe reports whether the task carries the stand-in action with
// the marker, disabled, and still runs as user with S4U at least privilege.
func (t gatewayTask) changedByProbe(marker, user string) error {
	if err := t.principalIs(user); err != nil {
		return err
	}
	switch {
	case t.Enabled || t.State != "Disabled":
		return fmt.Errorf("state is %s (enabled=%t), want Disabled", t.State, t.Enabled)
	case !strings.HasSuffix(strings.ToLower(t.Execute), strings.ToLower(gatewayStandInCommand)) || t.Arguments != gatewayStandInArgs(marker):
		return fmt.Errorf("action is %s %s, want the probe's stand-in", t.Execute, t.Arguments)
	}
	return nil
}

// allowed requires every step to have worked, and the stand-in to have run as
// the probe's user in session 0.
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

// probeAccount is the standard account the probe runs as.
type probeAccount struct {
	SID string `json:"sid"`
	LUA string `json:"lua"`
}

// createProbeAccount creates the probe's standard account with a random
// password nobody keeps: an S4U task needs no password, only the account and
// its "Log on as a batch job" right, which Performance Log Users holds.
func createProbeAccount(work string) (probeAccount, error) {
	var a probeAccount
	out, err := powershell(work, "openclaw-task-account", `$ErrorActionPreference = 'Stop'
$name = `+psQuote(gatewayProbeUser)+`
$old = Get-LocalUser -Name $name -ErrorAction SilentlyContinue
if ($null -ne $old) { Remove-LocalUser -InputObject $old }
$bytes = New-Object byte[] 24
[Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($bytes)
$secret = ConvertTo-SecureString ([Convert]::ToBase64String($bytes) + 'aA1!') -AsPlainText -Force
$u = New-LocalUser -Name $name -Password $secret -Description 'AI-Intune acceptance: OpenClaw task probe' -PasswordNeverExpires -AccountNeverExpires -UserMayNotChangePassword
Add-LocalGroupMember -SID `+psQuote(performanceLogUsers)+` -Member $u
$lua = (Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System' -ErrorAction SilentlyContinue).EnableLUA
[pscustomobject]@{ sid = $u.SID.Value; lua = [string]$lua } | ConvertTo-Json -Compress`)
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		return a, fmt.Errorf("decode probe account: %w: %s", err, firstLine(out))
	}
	if !strings.HasPrefix(a.SID, "S-1-5-21-") {
		return a, fmt.Errorf("probe account has SID %q", a.SID)
	}
	return a, nil
}

// removeProbeAccount deletes the probe account and the profile its tasks'
// logons created.
func removeProbeAccount(work string) {
	_, _ = powershell(work, "openclaw-task-account-cleanup", `$u = Get-LocalUser -Name `+psQuote(gatewayProbeUser)+` -ErrorAction SilentlyContinue
if ($null -ne $u) {
  Get-CimInstance Win32_UserProfile -Filter ("SID='" + $u.SID.Value + "'") -ErrorAction SilentlyContinue | Remove-CimInstance -ErrorAction SilentlyContinue
  Remove-LocalUser -InputObject $u
}`)
}

// registerGatewayCopy registers one copy of the installer's gateway task and
// says how. An administrator registers it as the installer does; when Task
// Scheduler refuses that, the administrator registers it without its security
// descriptor and sets the descriptor after, and when that is refused too, the
// local system account registers it. Each refusal is kept as evidence.
func registerGatewayCopy(work, name, xml string) (string, error) {
	file := filepath.Join(work, name+".xml")
	if err := os.WriteFile(file, []byte(xml), 0o600); err != nil {
		return "", err
	}
	return adminOrSystem(work, "openclaw-task-"+name, `$xml = [IO.File]::ReadAllText(`+psQuote(file)+`)
Get-ScheduledTask -TaskPath '\clawctl\' -TaskName `+psQuote(name)+` -ErrorAction SilentlyContinue | Unregister-ScheduledTask -Confirm:$false
try {
  Register-ScheduledTask -TaskPath '\clawctl\' -TaskName `+psQuote(name)+` -Xml $xml | Out-Null
  'with its security descriptor'
} catch {
  $whole = $_.Exception.Message.Trim()
  $sd = [regex]::Match($xml, '<SecurityDescriptor>([^<]*)</SecurityDescriptor>')
  if (-not $sd.Success) { throw $whole }
  try {
    Register-ScheduledTask -TaskPath '\clawctl\' -TaskName `+psQuote(name)+` -Xml ($xml.Remove($sd.Index, $sd.Length)) | Out-Null
    $svc = New-Object -ComObject Schedule.Service
    $svc.Connect()
    $svc.GetFolder('\clawctl').GetTask(`+psQuote(name)+`).SetSecurityDescriptor($sd.Groups[1].Value, 0)
  } catch {
    throw ('with its security descriptor: ' + $whole + '; without it, then setting it: ' + $_.Exception.Message.Trim())
  }
  'without its security descriptor, then set it (with it: ' + $whole + ')'
}`)
}

// adminOrSystem runs a script as the runner's administrator and, when that
// fails, again from a task of the local system account. It returns the
// script's output and which account ran it.
func adminOrSystem(work, name, script string) (string, error) {
	out, err := powershell(work, name, "$ErrorActionPreference = 'Stop'\n"+script)
	if err == nil {
		return out + ", as administrator", nil
	}
	sysOut, sysErr := asSystem(work, name, script)
	if sysErr != nil {
		return "", fmt.Errorf("%v; as the local system account: %v", err, sysErr)
	}
	return fmt.Sprintf("%s, as the local system account (as administrator: %v)", sysOut, err), nil
}

// asSystem runs a PowerShell script from a task of the local system account
// and returns its output.
func asSystem(work, name, script string) (string, error) {
	dir := filepath.Join(work, "system-"+name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	file := filepath.Join(dir, "run.ps1")
	out := filepath.Join(dir, "out.txt")
	body := `$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
try {
  $result = 'ok ' + ((& {
` + script + `
  }) | Out-String).Trim()
} catch {
  $result = 'error ' + $_.Exception.Message.Trim()
}
[IO.File]::WriteAllText(` + psQuote(out+".tmp") + `, $result, (New-Object Text.UTF8Encoding($false)))
Move-Item -LiteralPath ` + psQuote(out+".tmp") + ` -Destination ` + psQuote(out) + ` -Force`
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		return "", err
	}
	task := "system-" + name
	defer func() {
		_, _ = powershell(work, task+"-cleanup", `Get-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(task)+` -ErrorAction SilentlyContinue | ForEach-Object {
  Stop-ScheduledTask -InputObject $_ -ErrorAction SilentlyContinue; Unregister-ScheduledTask -InputObject $_ -Confirm:$false }`)
	}()
	if _, err := powershell(work, task, `$ErrorActionPreference = 'Stop'
$ps = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$action = New-ScheduledTaskAction -Execute $ps -Argument `+psQuote(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "`+file+`"`)+`
$principal = New-ScheduledTaskPrincipal -UserId 'S-1-5-18' -LogonType ServiceAccount -RunLevel Highest
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Minutes 3)
Register-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(task)+` -Action $action -Principal $principal -Settings $settings -Force | Out-Null
Start-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(task)); err != nil {
		return "", err
	}
	deadline := time.Now().Add(systemTaskLimit)
	for time.Now().Before(deadline) {
		body, err := os.ReadFile(out)
		if errors.Is(err, os.ErrNotExist) {
			time.Sleep(time.Second)
			continue
		}
		if err != nil {
			return "", err
		}
		result := strings.TrimPrefix(string(body), "\ufeff")
		if rest, ok := strings.CutPrefix(result, "ok "); ok {
			return strings.TrimSpace(rest), nil
		}
		if result == "ok" {
			return "", nil
		}
		return "", errors.New(strings.TrimSpace(strings.TrimPrefix(result, "error ")))
	}
	return "", fmt.Errorf("the system account's task wrote no result within %s", systemTaskLimit)
}

// gatewayCopyXML is the installer's gateway task template under another name
// for the user with the given SID, with the installer's security descriptor
// or without it.
func gatewayCopyXML(installer, name, sid string, grant bool) (string, error) {
	m := gatewayTemplatePattern.FindStringSubmatch(installer)
	if m == nil {
		return "", errors.New("install-agent-windows.ps1 has no $GatewayTaskTemplate here-string")
	}
	template := strings.ReplaceAll(m[1], "\r\n", "\n")
	sd := regexp.MustCompile(`\n\s*<SecurityDescriptor>[^<]*</SecurityDescriptor>`)
	if !sd.MatchString(template) || !strings.Contains(template, `\clawctl\`+gatewayTaskName+"<") {
		return "", errors.New("gateway task template has no security descriptor or URI to replace")
	}
	if !grant {
		template = sd.ReplaceAllString(template, "")
	}
	template = strings.ReplaceAll(template, `\clawctl\`+gatewayTaskName+"<", `\clawctl\`+name+"<")
	template = strings.ReplaceAll(template, "@@CLAWCTL_AGENT_USER_SID@@", sid)
	if strings.Contains(template, "@@") {
		return "", errors.New("gateway task template has a placeholder besides the user's SID")
	}
	return template, nil
}

// runGatewayProbe runs the probe script from an S4U least-privilege task of
// the account with the given SID and returns its report.
func runGatewayProbe(work, marker, sid string) (gatewayProbe, error) {
	var probe gatewayProbe
	dir := filepath.Join(work, "openclaw-task-probe")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return probe, err
	}
	// The probe account writes its report here.
	if _, err := powershell(work, "openclaw-task-probe-folder", `$ErrorActionPreference = 'Stop'
$acl = Get-Acl -LiteralPath `+psQuote(dir)+`
$rule = New-Object Security.AccessControl.FileSystemAccessRule((New-Object Security.Principal.SecurityIdentifier(`+psQuote(sid)+`)), 'Modify', 'ContainerInherit,ObjectInherit', 'None', 'Allow')
$acl.AddAccessRule($rule)
Set-Acl -LiteralPath `+psQuote(dir)+` -AclObject $acl`); err != nil {
		return probe, err
	}
	script := filepath.Join(dir, "probe.ps1")
	out := filepath.Join(dir, "probe.json")
	if err := os.WriteFile(script, []byte(gatewayProbeScript), 0o600); err != nil {
		return probe, err
	}
	args := fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s" -Out "%s" -Marker %s -Tasks %s,%s`,
		script, out, marker, gatewayGrantedName, gatewayControlName)
	defer func() {
		_, _ = powershell(work, "openclaw-task-probe-cleanup", `Get-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -ErrorAction SilentlyContinue | ForEach-Object {
  Stop-ScheduledTask -InputObject $_ -ErrorAction SilentlyContinue; Unregister-ScheduledTask -InputObject $_ -Confirm:$false }`)
	}()
	how, err := adminOrSystem(work, "openclaw-task-probe-register", `$ps = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$action = New-ScheduledTaskAction -Execute $ps -Argument `+psQuote(args)+`
$principal = New-ScheduledTaskPrincipal -UserId `+psQuote(sid)+` -LogonType S4U -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Minutes 5)
Register-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(gatewayProbeTaskName)+` -Action $action -Principal $principal -Settings $settings -Force | Out-Null
'registered'`)
	if err != nil {
		return probe, err
	}
	probe.Registered = how
	if _, err := powershell(work, "openclaw-task-probe-start", `$ErrorActionPreference = 'Stop'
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
'state=' + $t.State + ' last_result=0x' + ('{0:x8}' -f $i.LastTaskResult) + ' last_run=' + $i.LastRunTime`)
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

// sddlGrant returns the rights the DACL's allow entries give the SID, and an
// error unless together they cover read, write and run.
func sddlGrant(sddl, sid string) (string, error) {
	var mask uint32
	var rights []string
	for _, ace := range regexp.MustCompile(`\([^()]*\)`).FindAllString(sddl, -1) {
		fields := strings.Split(strings.Trim(ace, "()"), ";")
		if len(fields) != 6 || fields[0] != "A" || strings.Contains(fields[1], "IO") || !sddlTrustee(fields[5], sid) {
			continue
		}
		bits, err := sddlRights(fields[2])
		if err != nil {
			return "", err
		}
		mask |= bits
		rights = append(rights, fields[2])
	}
	if len(rights) == 0 {
		return "", fmt.Errorf("security descriptor %q grants %s nothing", sddl, sid)
	}
	if mask&gatewayGrantMask != gatewayGrantMask {
		return "", fmt.Errorf("security descriptor grants %s %s (0x%x), want read, write and run (0x%x)", sid, strings.Join(rights, "+"), mask, gatewayGrantMask)
	}
	return strings.Join(rights, "+"), nil
}

// sddlTrustee reports whether an SDDL trustee names the SID. Windows writes
// some accounts as two-letter aliases; LA and LG are the machine's built-in
// Administrator (RID 500) and Guest (RID 501), and GitHub's runner account is
// that Administrator.
func sddlTrustee(field, sid string) bool {
	if strings.EqualFold(field, sid) {
		return true
	}
	rid := map[string]string{"LA": "-500", "LG": "-501"}[strings.ToUpper(field)]
	return rid != "" && strings.HasPrefix(strings.ToUpper(sid), "S-1-5-21-") && strings.HasSuffix(sid, rid)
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
