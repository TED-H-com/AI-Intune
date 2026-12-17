package main

import (
	"crypto/rand"
	"encoding/base64"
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
// disabled for the agent's user, and two copies of it that a separate probe
// account registers for itself and then works on. GitHub's runner account is
// the machine's built-in Administrator, which Windows by default gives no
// filtered token, so a task of its own runs elevated and cannot show what the
// agent's least-privilege token may do. Task Scheduler on the runner refuses
// an S4U task for any other account, to an administrator and to the local
// system account alike, even with the batch logon right in the account's own
// name, while it takes an account's own: so the probe account, an
// administrator as the agent's user is, registers its copies itself,
// elevated, as the installer does for the agent's user. The runner then gave
// that account an elevated token even at least privilege, so it leaves
// Administrators before the probe, whose tasks log on with its password.
//
// What the probe found decided the task's shape: with the installer's grant
// the agent's token may enable, run, end and disable the task, but Task
// Scheduler refuses it a new action. So the action is fixed at install time
// to a launcher file the agent writes, and the probe proves the agent's way
// of working: write the launcher, enable, run, end, disable.
const (
	gatewayTaskName       = "openclaw-gateway"
	gatewayGrantedName    = "openclaw-probe-granted"
	gatewayControlName    = "openclaw-probe-default"
	gatewayProbeUser      = "clawctl-oc-probe"
	gatewayProbeTaskPath  = `\clawctl-acceptance\`
	gatewayProbeTaskName  = "openclaw-task-probe"
	gatewayRegistrarName  = "openclaw-task-registrar"
	gatewayProbeLimit     = 4 * time.Minute
	gatewayRegistrarLimit = 2 * time.Minute
	// gatewayLauncherHome is where the installer puts the gateway's
	// launcher, under the agent's home: the agent's OpenClaw folder.
	gatewayLauncherHome = `\.local\share\clawctl\openclaw\gateway.cmd`
	// FILE_GENERIC_READ | FILE_GENERIC_WRITE | FILE_GENERIC_EXECUTE: what the
	// installer grants the agent's user on the gateway task.
	gatewayGrantMask = 0x1201bf
	// The Users and Administrators groups the agent's user is in.
	builtinUsers          = "S-1-5-32-545"
	builtinAdministrators = "S-1-5-32-544"
	// performanceLogUsers holds "Log on as a batch job" by default, which
	// the probe account's tasks need once it has left Administrators.
	performanceLogUsers = "S-1-5-32-559"
	// probeSecretVariable carries the probe account's password to the
	// PowerShell that creates the account and registers its tasks, so it is
	// on no command line and in no log.
	probeSecretVariable = "CLAWCTL_PROBE_SECRET"
)

var gatewayTemplatePattern = regexp.MustCompile(`(?s)\$GatewayTaskTemplate = @'\r?\n(.*?)\r?\n'@`)

var xmlText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// gatewayTask is what Task Scheduler reports about one gateway task to an
// administrator, with the home the installer ran in.
type gatewayTask struct {
	Found     bool     `json:"found"`
	State     string   `json:"state"`
	Enabled   bool     `json:"enabled"`
	Logon     string   `json:"logon"`
	RunLevel  string   `json:"runlevel"`
	User      string   `json:"user"`
	Me        string   `json:"me"`
	Home      string   `json:"home"`
	Execute   string   `json:"execute"`
	Arguments string   `json:"arguments"`
	Triggers  []string `json:"triggers"`
	SDDL      string   `json:"sd"`
}

// gatewayProbe is what the probe script reports from inside a task that runs
// as the agent does: least privilege, session 0.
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

// gatewayProbeSteps are what the probe tries on each copy, in order. All but
// set-action are what the agent will do; set-action registers the task's own
// action again, which Task Scheduler refused the agent's token, and is
// evidence for the fixed launcher.
var gatewayProbeSteps = []string{"read", "set-action", "launcher", "enable", "start", "running", "stop", "stopped", "disable"}

const gatewayEvidenceStep = "set-action"

const gatewayTaskScript = `$ErrorActionPreference = 'Stop'
$t = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName NAME -ErrorAction SilentlyContinue
if ($null -eq $t) { [pscustomobject]@{ found = $false; home = $env:USERPROFILE } | ConvertTo-Json -Compress; exit 0 }
$uid = [string]$t.Principal.UserId
if ($uid -notlike 'S-1-*') { $uid = (New-Object Security.Principal.NTAccount($uid)).Translate([Security.Principal.SecurityIdentifier]).Value }
$svc = New-Object -ComObject Schedule.Service
$svc.Connect()
$sd = $svc.GetFolder('\clawctl').GetTask(NAME).GetSecurityDescriptor(4)
[pscustomobject]@{
  found = $true; state = [string]$t.State; enabled = [bool]$t.Settings.Enabled
  logon = [string]$t.Principal.LogonType; runlevel = [string]$t.Principal.RunLevel; user = $uid
  me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value; home = $env:USERPROFILE
  execute = [string]$t.Actions[0].Execute; arguments = [string]$t.Actions[0].Arguments
  triggers = @($t.Triggers | Where-Object { $_.Enabled } | ForEach-Object { $_.CimClass.CimClassName })
  sd = [string]$sd
} | ConvertTo-Json -Compress`

// gatewayProbeScript runs as the agent's user, the way the agent runs, and
// tries every step on each named task: first with the ScheduledTasks cmdlets
// the agent uses elsewhere, then with the Task Scheduler COM API. Each task
// runs <Dir>\<task>.cmd, which the script writes as the agent will write the
// gateway's launcher: it starts a stand-in that stays up, as node does. It
// writes what each step did to -Out.
const gatewayProbeScript = `param([string]$Out, [string]$Marker, [string]$Dir, [string]$Tasks)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$path = '\clawctl\'
$standin = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'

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
      $parent = Get-CimInstance Win32_Process -Filter ('ProcessId=' + $p.ParentProcessId) -ErrorAction SilentlyContinue
      $parentName = 'gone'
      if ($null -ne $parent) { $parentName = [string]$parent.Name }
      return ('pid=' + $p.ProcessId + ' session=' + $p.SessionId + ' parent=' + $parentName + ' owner=' + $owner)
    }
    if (-not $Running -and $found.Count -eq 0) { return 'no stand-in process left' }
    Start-Sleep -Milliseconds 500
  }
  throw ('stand-in processes after 45s: ' + $found.Count)
}

function Get-ComFolder {
  $svc = New-Object -ComObject Schedule.Service
  $svc.Connect()
  return $svc.GetFolder('\clawctl')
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
    $standinTag = 'clawctl-standin-' + $Marker + '-' + $taskName
    $launcher = Join-Path $Dir ($taskName + '.cmd')
    $steps = @()
    $steps += (Invoke-Step 'read' { [string](Get-ScheduledTask -TaskPath $path -TaskName $taskName).State } { [string](Get-ComFolder).GetTask($taskName).State })
    $steps += (Invoke-Step 'set-action' {
        $t = Get-ScheduledTask -TaskPath $path -TaskName $taskName
        Set-ScheduledTask -TaskPath $path -TaskName $taskName -Action $t.Actions | Out-Null
        'same action registered again'
      } {
        $folder = Get-ComFolder
        $def = $folder.GetTask($taskName).Definition
        $folder.RegisterTaskDefinition($taskName, $def, 4, $def.Principal.UserId, $null, 2) | Out-Null
        'same action registered again'
      })
    $steps += (Invoke-Step 'launcher' {
        $body = '@echo off' + [Environment]::NewLine + '"' + $standin + '" -NoProfile -NonInteractive -Command Start-Sleep -Seconds 300 # ' + $standinTag + [Environment]::NewLine
        [IO.File]::WriteAllText($launcher, $body, (New-Object Text.ASCIIEncoding))
        'wrote ' + (Split-Path -Leaf $launcher)
      } $null)
    $steps += (Invoke-Step 'enable' { Enable-ScheduledTask -TaskPath $path -TaskName $taskName | Out-Null; 'enabled' } { $reg = (Get-ComFolder).GetTask($taskName); $reg.Enabled = $true; 'enabled' })
    $steps += (Invoke-Step 'start' { Start-ScheduledTask -TaskPath $path -TaskName $taskName; 'started' } { $reg = (Get-ComFolder).GetTask($taskName); $reg.Run($null) | Out-Null; 'started' })
    $steps += (Invoke-Step 'running' { Wait-StandIn $true } $null)
    $steps += (Invoke-Step 'stop' { Stop-ScheduledTask -TaskPath $path -TaskName $taskName; 'ended' } { $reg = (Get-ComFolder).GetTask($taskName); $reg.Stop(0); 'ended' })
    # Ending a task ends the process its action started; whether the
    # launcher's child goes with it decides whether the agent must end it.
    $steps += (Invoke-Step 'stopped' {
        try {
          Wait-StandIn $false | Out-Null
          'ending the task ended the launcher and the stand-in'
        } catch {
          $left = @(Find-StandIn)
          $left | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
          Wait-StandIn $false | Out-Null
          'ending the task left ' + $left.Count + ' stand-in process(es), which the account ended itself'
        }
      } $null)
    $steps += (Invoke-Step 'disable' { Disable-ScheduledTask -TaskPath $path -TaskName $taskName | Out-Null; 'disabled' } { $reg = (Get-ComFolder).GetTask($taskName); $reg.Enabled = $false; 'disabled' })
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
// removing OpenClaw needs: write the launcher the task runs, enable, run, end
// and disable it. It checks the task the installer registered, then has a
// probe account, an administrator as the agent's user is, register the
// installer's template for itself twice from an elevated task, once with the
// installer's grant and once with Task Scheduler's defaults, and runs every
// step from a task of that account that runs the way the agent's does: least
// privilege, session 0. The agent's steps must work on the granted copy; the
// default copy's result and registering the action again are evidence. It
// returns the evidence lines and enables the installer's task, as the agent
// will, so the reinstall can show it keeps the task.
func probeGatewayTask(work, installer string) (_ []string, err error) {
	var lines []string
	defer func() {
		if err != nil && len(lines) > 0 {
			err = fmt.Errorf("%w; evidence so far: %s", err, strings.Join(lines, " | "))
		}
	}()
	registered, err := readGatewayTask(work, gatewayTaskName)
	if err != nil {
		return nil, err
	}
	if err := registered.installedDisabled(registered.Me, registered.installerLauncher()); err != nil {
		return nil, fmt.Errorf("installer's OpenClaw gateway task: %w", err)
	}
	grant, err := sddlGrant(registered.SDDL, registered.Me)
	if err != nil {
		return nil, fmt.Errorf("installer's OpenClaw gateway task: %w", err)
	}
	lines = []string{fmt.Sprintf(`installer registered %s%s: state=%s logon=%s runlevel=%s user=%s triggers=%s grant=%s launcher=%s`,
		windowsTaskPath, gatewayTaskName, registered.State, registered.Logon, registered.RunLevel, registered.User,
		strings.Join(registered.Triggers, ","), grant, registered.installerLauncher())}

	script, err := os.ReadFile(installer)
	if err != nil {
		return nil, err
	}
	account, err := createProbeAccount(work)
	if err != nil {
		return nil, err
	}
	defer removeProbeAccount(work)
	lines = append(lines, fmt.Sprintf("probe account %s (%s), an administrator as the agent's user is; UAC EnableLUA=%s",
		gatewayProbeUser, account.SID, account.LUA))
	dir, err := probeFolder(work, account.SID)
	if err != nil {
		return nil, err
	}
	defer removeProbeTasks(work)

	defer func() {
		_, _ = powershell(work, "openclaw-task-copies-cleanup", `foreach ($n in `+psQuote(gatewayGrantedName)+`, `+psQuote(gatewayControlName)+`) {
  Get-ScheduledTask -TaskPath '\clawctl\' -TaskName $n -ErrorAction SilentlyContinue | ForEach-Object {
    Stop-ScheduledTask -InputObject $_ -ErrorAction SilentlyContinue; Unregister-ScheduledTask -InputObject $_ -Confirm:$false } }`)
	}()
	launchers := map[string]string{}
	for _, copy := range []struct {
		name  string
		grant bool
	}{{gatewayGrantedName, true}, {gatewayControlName, false}} {
		launchers[copy.name] = filepath.Join(dir, copy.name+".cmd")
		xml, err := gatewayCopyXML(string(script), copy.name, account.SID, launchers[copy.name], copy.grant)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, copy.name+".xml"), []byte(xml), 0o600); err != nil {
			return nil, err
		}
	}
	registrar, err := registerGatewayCopies(work, dir, account)
	if err != nil {
		return nil, err
	}
	lines = append(lines, "the probe account registered both copies for itself, elevated, as the installer does for the agent's user: "+registrar)
	// The runner gave the account an elevated token even at least privilege,
	// so the account leaves Administrators before the probe signs in: an
	// administrator's filtered token only counts the group for deny entries,
	// so for Task Scheduler's allow entries the two are the same.
	if _, err := powershell(work, "openclaw-task-account-standard", `$ErrorActionPreference = 'Stop'
Remove-LocalGroupMember -SID `+psQuote(builtinAdministrators)+` -Member (Get-LocalUser -SID `+psQuote(account.SID)+`)`); err != nil {
		return nil, err
	}
	lines = append(lines, "then the account left Administrators, so the probe signs in with no administrator rights")
	granted, err := readGatewayTask(work, gatewayGrantedName)
	if err != nil {
		return nil, err
	}
	if err := granted.installedDisabled(account.SID, launchers[gatewayGrantedName]); err != nil {
		return nil, fmt.Errorf("%s%s: %w", windowsTaskPath, gatewayGrantedName, err)
	}
	control, err := readGatewayTask(work, gatewayControlName)
	if err != nil {
		return nil, err
	}

	marker, err := randomMarker()
	if err != nil {
		return nil, err
	}
	probe, err := runGatewayProbe(work, dir, marker, account)
	if err != nil {
		return nil, err
	}
	switch {
	case probe.Error != "":
		return nil, fmt.Errorf("OpenClaw task probe stopped: %s", probe.Error)
	case probe.Elevated:
		return nil, errors.New("OpenClaw task probe ran as an administrator; the agent's task runs with least privilege")
	case probe.Session != 0:
		return nil, fmt.Errorf("OpenClaw task probe ran in session %d; the agent's task runs in session 0", probe.Session)
	case probe.User != account.SID:
		return nil, fmt.Errorf("OpenClaw task probe ran as %s, want the probe account %s", probe.User, account.SID)
	}
	lines = append(lines, fmt.Sprintf("probe task runs as the agent's does: user=%s session=%d administrator=%t", probe.User, probe.Session, probe.Elevated))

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
		return nil, fmt.Errorf("probe account on the installer's template (%s): %w; the run: %s", granted.SDDL, err, withGrant.summary())
	}
	lines = append(lines, fmt.Sprintf("with the installer's grant (%s): %s", granted.SDDL, withGrant.summary()))

	after, err := readGatewayTask(work, gatewayGrantedName)
	if err != nil {
		return nil, err
	}
	if err := after.installedDisabled(account.SID, launchers[gatewayGrantedName]); err != nil {
		return nil, fmt.Errorf("after the probe, %s%s: %w", windowsTaskPath, gatewayGrantedName, err)
	}
	if _, err := sddlGrant(after.SDDL, account.SID); err != nil {
		return nil, fmt.Errorf("after the probe, %s%s: %w", windowsTaskPath, gatewayGrantedName, err)
	}
	lines = append(lines, fmt.Sprintf("after the probe: state=%s logon=%s runlevel=%s, the installer's action and grant kept",
		after.State, after.Logon, after.RunLevel))

	if err := enableGatewayTask(work); err != nil {
		return nil, err
	}
	return lines, nil
}

// checkGatewayTaskKept proves that a reinstall left the gateway task as the
// agent may leave it: enabled, with the installer's action and grant.
func checkGatewayTaskKept(work string) (string, error) {
	t, err := readGatewayTask(work, gatewayTaskName)
	if err != nil {
		return "", err
	}
	if err := t.principalIs(t.Me); err != nil {
		return "", fmt.Errorf("after the reinstall, %s%s: %w", windowsTaskPath, gatewayTaskName, err)
	}
	if !t.Enabled || t.State == "Disabled" {
		return "", fmt.Errorf("after the reinstall, %s%s is %s (enabled=%t); the reinstall replaced the task the agent enabled",
			windowsTaskPath, gatewayTaskName, t.State, t.Enabled)
	}
	if err := t.launches(t.installerLauncher()); err != nil {
		return "", fmt.Errorf("after the reinstall, %s%s: %w", windowsTaskPath, gatewayTaskName, err)
	}
	if _, err := sddlGrant(t.SDDL, t.Me); err != nil {
		return "", fmt.Errorf("after the reinstall, %s%s: %w", windowsTaskPath, gatewayTaskName, err)
	}
	return fmt.Sprintf("reinstall kept %s%s as the agent left it: state=%s, the installer's action and grant", windowsTaskPath, gatewayTaskName, t.State), nil
}

// enableGatewayTask enables the installer's task, as the agent will once it
// has installed OpenClaw, so the reinstall can show it leaves the task alone.
// The launcher does not exist yet, and nothing triggers the task before the
// reinstall.
func enableGatewayTask(work string) error {
	_, err := powershell(work, "openclaw-task-enable", `$ErrorActionPreference = 'Stop'
Enable-ScheduledTask -TaskPath '\clawctl\' -TaskName `+psQuote(gatewayTaskName)+` | Out-Null`)
	return err
}

// installerLauncher is where the installer, run with this home, points the
// gateway task.
func (t gatewayTask) installerLauncher() string {
	return strings.TrimRight(t.Home, `\/`) + gatewayLauncherHome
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

// launches reports whether the task's action is cmd running the launcher.
func (t gatewayTask) launches(launcher string) error {
	if !strings.EqualFold(windowsBase(t.Execute), "cmd.exe") || t.Arguments != `/d /s /c ""`+launcher+`""` {
		return fmt.Errorf("action is %s %s, want cmd running %s", t.Execute, t.Arguments, launcher)
	}
	return nil
}

func (t gatewayTask) installedDisabled(user, launcher string) error {
	if err := t.principalIs(user); err != nil {
		return err
	}
	if t.Enabled || t.State != "Disabled" {
		return fmt.Errorf("state is %s (enabled=%t), want Disabled", t.State, t.Enabled)
	}
	if err := t.launches(launcher); err != nil {
		return err
	}
	if strings.Join(t.Triggers, ",") != "MSFT_TaskBootTrigger,MSFT_TaskLogonTrigger" {
		return fmt.Errorf("enabled triggers are %v, want boot and logon", t.Triggers)
	}
	return nil
}

// allowed requires every step the agent takes to have worked, and the
// stand-in to have run from the launcher as the probe's user in session 0.
// Registering the action again is evidence either way.
func (t gatewayProbeTask) allowed(user string) error {
	if len(t.Steps) != len(gatewayProbeSteps) {
		return fmt.Errorf("probe reported %d steps, want %d", len(t.Steps), len(gatewayProbeSteps))
	}
	running := ""
	for i, s := range t.Steps {
		if s.Step != gatewayProbeSteps[i] {
			return fmt.Errorf("probe step %d is %q, want %q", i+1, s.Step, gatewayProbeSteps[i])
		}
		if !s.OK && s.Step != gatewayEvidenceStep {
			return fmt.Errorf("%s was refused: %s", s.Step, s.Denied)
		}
		if s.Step == "running" {
			running = s.Detail
		}
	}
	if !strings.Contains(running, " session=0 ") || !strings.Contains(running, " parent=cmd.exe ") ||
		!strings.HasSuffix(running, " owner="+user) {
		return fmt.Errorf("stand-in ran as %q, want a child of the launcher's cmd in session 0 owned by %s", running, user)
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
		case s.Step == "running" || s.Step == "stopped":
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

// probeAccount is the administrator account the probe runs as. Its password
// stays in this process and the environment of the PowerShell that needs it.
type probeAccount struct {
	SID    string `json:"sid"`
	LUA    string `json:"lua"`
	secret string
}

// createProbeAccount creates the probe's account with a random password in
// Users and Administrators, as the agent's user is, and in Performance Log
// Users, which keeps its batch logon right once it leaves Administrators.
func createProbeAccount(work string) (probeAccount, error) {
	var a probeAccount
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return a, err
	}
	secret := base64.StdEncoding.EncodeToString(raw) + "aA1!"
	out, err := powershellWith(work, "openclaw-task-account", []string{probeSecretVariable + "=" + secret}, `$ErrorActionPreference = 'Stop'
$name = `+psQuote(gatewayProbeUser)+`
$old = Get-LocalUser -Name $name -ErrorAction SilentlyContinue
if ($null -ne $old) { Remove-LocalUser -InputObject $old }
$secret = ConvertTo-SecureString $env:`+probeSecretVariable+` -AsPlainText -Force
$u = New-LocalUser -Name $name -Password $secret -Description 'AI-Intune acceptance: OpenClaw task probe' -PasswordNeverExpires -AccountNeverExpires -UserMayNotChangePassword
foreach ($group in `+psQuote(builtinUsers)+`, `+psQuote(builtinAdministrators)+`, `+psQuote(performanceLogUsers)+`) { Add-LocalGroupMember -SID $group -Member $u }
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
	a.secret = secret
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

// probeFolder is where the probe account reads its scripts and the copies'
// XML and writes its reports.
func probeFolder(work, sid string) (string, error) {
	dir := filepath.Join(work, "openclaw-task-probe")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	_, err := powershell(work, "openclaw-task-probe-folder", `$ErrorActionPreference = 'Stop'
$acl = Get-Acl -LiteralPath `+psQuote(dir)+`
$rule = New-Object Security.AccessControl.FileSystemAccessRule((New-Object Security.Principal.SecurityIdentifier(`+psQuote(sid)+`)), 'Modify', 'ContainerInherit,ObjectInherit', 'None', 'Allow')
$acl.AddAccessRule($rule)
Set-Acl -LiteralPath `+psQuote(dir)+` -AclObject $acl`)
	return dir, err
}

// startProbeTask registers and starts a task of the probe account that runs
// Windows PowerShell with args in session 0, elevated or at least privilege.
// It logs on with the account's password because Task Scheduler refuses an
// S4U task for another account.
func startProbeTask(work string, account probeAccount, task, args string, elevated bool) error {
	level := "Limited"
	if elevated {
		level = "Highest"
	}
	_, err := powershellWith(work, task, []string{probeSecretVariable + "=" + account.secret}, `$ErrorActionPreference = 'Stop'
$ps = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$action = New-ScheduledTaskAction -Execute $ps -Argument `+psQuote(args)+`
$settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit (New-TimeSpan -Minutes 5)
$user = $env:COMPUTERNAME + '\' + `+psQuote(gatewayProbeUser)+`
Register-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(task)+` -Action $action -Settings $settings -User $user -Password $env:`+probeSecretVariable+` -RunLevel `+level+` -Force | Out-Null
Start-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(task))
	return err
}

// waitProbeReport waits for a task of the probe account to write its report.
func waitProbeReport(work, task, out string, limit time.Duration) ([]byte, error) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		body, err := os.ReadFile(out)
		if errors.Is(err, os.ErrNotExist) {
			time.Sleep(time.Second)
			continue
		}
		if err != nil {
			return nil, err
		}
		// Windows PowerShell may write a byte order mark.
		return []byte(strings.TrimPrefix(string(body), "\ufeff")), nil
	}
	state, _ := powershell(work, task+"-state", `$t = Get-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -TaskName `+psQuote(task)+`
$i = $t | Get-ScheduledTaskInfo
'state=' + $t.State + ' last_result=0x' + ('{0:x8}' -f $i.LastTaskResult) + ' last_run=' + $i.LastRunTime`)
	return nil, fmt.Errorf("%s wrote no report within %s: %s", task, limit, state)
}

// removeProbeTasks unregisters the probe account's own tasks.
func removeProbeTasks(work string) {
	_, _ = powershell(work, "openclaw-task-probe-cleanup", `Get-ScheduledTask -TaskPath `+psQuote(gatewayProbeTaskPath)+` -ErrorAction SilentlyContinue | ForEach-Object {
  Stop-ScheduledTask -InputObject $_ -ErrorAction SilentlyContinue; Unregister-ScheduledTask -InputObject $_ -Confirm:$false }`)
}

// registerGatewayCopies has the probe account register the two copies whose
// XML is in dir for itself from an elevated task, as the installer registers
// the gateway task for the agent's user, and says who registered them.
func registerGatewayCopies(work, dir string, account probeAccount) (string, error) {
	script := filepath.Join(dir, "register.ps1")
	out := filepath.Join(dir, "register.txt")
	body := `param([string]$Dir, [string]$Out)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
$elevated = (New-Object Security.Principal.WindowsPrincipal($id)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
$who = 'user=' + $id.User.Value + ' administrator=' + $elevated
try {
  foreach ($name in ` + psQuote(gatewayGrantedName) + `, ` + psQuote(gatewayControlName) + `) {
    Register-ScheduledTask -TaskPath '\clawctl\' -TaskName $name -Xml ([IO.File]::ReadAllText((Join-Path $Dir ($name + '.xml')))) | Out-Null
  }
  $text = 'ok ' + $who
} catch {
  $text = 'error ' + $_.Exception.Message.Trim() + ' (' + $who + ')'
}
[IO.File]::WriteAllText($Out + '.tmp', $text, (New-Object Text.UTF8Encoding($false)))
Move-Item -LiteralPath ($Out + '.tmp') -Destination $Out -Force
`
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		return "", err
	}
	args := fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s" -Dir "%s" -Out "%s"`, script, dir, out)
	if err := startProbeTask(work, account, gatewayRegistrarName, args, true); err != nil {
		return "", err
	}
	report, err := waitProbeReport(work, gatewayRegistrarName, out, gatewayRegistrarLimit)
	if err != nil {
		return "", err
	}
	text := strings.TrimSpace(string(report))
	who, ok := strings.CutPrefix(text, "ok ")
	if !ok {
		return "", fmt.Errorf("the probe account could not register the copies of the gateway task: %s", strings.TrimPrefix(text, "error "))
	}
	if want := "user=" + account.SID + " administrator=True"; who != want {
		return "", fmt.Errorf("the copies were registered by %s, want %s, as the installer registers the gateway task", who, want)
	}
	return who, nil
}

// gatewayCopyXML is the installer's gateway task template under another name
// for the user with the given SID, running the given launcher, with the
// installer's security descriptor or without it.
func gatewayCopyXML(installer, name, sid, launcher string, grant bool) (string, error) {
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
	template = strings.ReplaceAll(template, "@@CLAWCTL_AGENT_USER_SID@@", xmlText.Replace(sid))
	template = strings.ReplaceAll(template, "@@CLAWCTL_OPENCLAW_LAUNCHER@@", xmlText.Replace(launcher))
	if strings.Contains(template, "@@") {
		return "", errors.New("gateway task template has a placeholder besides the user's SID and the launcher")
	}
	return template, nil
}

// runGatewayProbe runs the probe script from a least-privilege task of the
// probe account in session 0 and returns its report.
func runGatewayProbe(work, dir, marker string, account probeAccount) (gatewayProbe, error) {
	var probe gatewayProbe
	script := filepath.Join(dir, "probe.ps1")
	out := filepath.Join(dir, "probe.json")
	if err := os.WriteFile(script, []byte(gatewayProbeScript), 0o600); err != nil {
		return probe, err
	}
	args := fmt.Sprintf(`-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%s" -Out "%s" -Marker %s -Dir "%s" -Tasks %s,%s`,
		script, out, marker, dir, gatewayGrantedName, gatewayControlName)
	if err := startProbeTask(work, account, gatewayProbeTaskName, args, false); err != nil {
		return probe, err
	}
	body, err := waitProbeReport(work, gatewayProbeTaskName, out, gatewayProbeLimit)
	if err != nil {
		return probe, err
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return probe, fmt.Errorf("decode OpenClaw task probe: %w: %s", err, firstLine(string(body)))
	}
	return probe, nil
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
