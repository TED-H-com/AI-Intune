#Requires -Version 5.1
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$Step = 'initialization'
$ReadingEnrollment = $false
$Rollback = $false
$Snapshot = $null
$StagedBinary = $null
$CreatedTokenFile = $null
$GatewayCreated = $false
$Enrolled = $false

$OriginalModules = $env:PSModulePath
$OriginalHttpProxy = $env:HTTP_PROXY
$OriginalHttpsProxy = $env:HTTPS_PROXY

function Clear-InstallFiles([switch]$KeepSnapshot) {
  $env:PSModulePath = $OriginalModules
  $env:HTTP_PROXY = $OriginalHttpProxy
  $env:HTTPS_PROXY = $OriginalHttpsProxy
  $files = @($StagedBinary, $CreatedTokenFile)
  if (!$KeepSnapshot) { $files += $Snapshot }
  foreach ($file in $files) {
    if ($file) { Remove-Item -LiteralPath $file -Force -Recurse -ErrorAction SilentlyContinue }
  }
  # Release last: the cleanup above runs under the lock.
  Exit-InstallLock
}

function Exit-InstallLock {
  $held = Get-Variable -Name ClawctlInstallLock -Scope Global -ValueOnly -ErrorAction SilentlyContinue
  if ($held) { $held.Dispose() }
  $global:ClawctlInstallLock = $null
}

function Fail([string]$Message, [switch]$Exact) {
  if ($Rollback -or $ReadingEnrollment) { throw $Message }
  Clear-InstallFiles
  if (!$Exact) { $Message = "Error: $Message" }
  [Console]::Error.WriteLine($Message)
  exit 1
}

function XmlEscape([string]$Value) {
  return (($Value -replace '&', '&amp;') -replace '<', '&lt;') -replace '>', '&gt;'
}

function Set-PrivateFile([string]$Path) {
  $acl = Get-Acl -LiteralPath $Path
  $acl.SetAccessRuleProtection($true, $false)
  foreach ($rule in @($acl.Access)) {
    $acl.RemoveAccessRule($rule) | Out-Null
  }
  $user = [System.Security.Principal.WindowsIdentity]::GetCurrent().User
  if ($null -eq $user) {
    Fail "Current user security identifier is unavailable"
  }
  $acl.SetOwner($user)
  $allow = New-Object System.Security.AccessControl.FileSystemAccessRule(
    $user, 'FullControl', 'None', 'None', 'Allow')
  $acl.SetAccessRule($allow)
  Set-Acl -LiteralPath $Path -AclObject $acl
}

function Finish-Failure {
  $script:FailureStatus = 1
  $result = "Install failed: $Step."
  $keep = $false
  if ($Rollback) {
    if ($Step -eq 'Hub readiness' -and !$HadInstall -and !$HadConfig) {
      $script:FailureStatus = 24
      $result = "Install incomplete: Hub readiness. The agent is installed and enrolled. Check $Hub/readiness"
    } elseif ($Step -eq 'agent stop') {
      if ($WasRunning -and $SavedTask) {
        try { Start-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath | Out-Null } catch {}
      }
      $result += " Previous agent kept: $PreviousVersion. Run this installer again."
    } else {
      $script:RestoreStep = 'agent stop'
      try {
        Restore-Agent
        if ($HadInstall) {
          $result += " Previous agent restored: $PreviousVersion."
          if ($WasRunning -and !$SavedTask) { $result += ' The agent is not running.' }
        } elseif ($Enrolled) { $result += ' This device is enrolled.' }
        if (!$HadInstall -or !$WasRunning -or !$SavedTask) { $result += ' Run this installer again.' }
      } catch {
        $result += " Restore failed: $RestoreStep."
        if ($Snapshot) {
          $keep = $true
          $result += " Previous agent files: $Snapshot."
        }
        $result += ' Run this installer again.'
      }
    }
  }
  Clear-InstallFiles -KeepSnapshot:$keep
  return $result
}

trap {
  [Console]::Error.WriteLine((Finish-Failure))
  exit $script:FailureStatus
}

function Enter-InstallLock([string]$Sid) {
  # Existence of the kernel object is the lock. The session holds the handle,
  # so every ending releases it and the next run here closes an interrupted one.
  # A script variable would keep it until the garbage collector ran.
  Exit-InstallLock
  $created = $false
  $guard = [Threading.Mutex]::new($false, "Global\clawctl-install-$Sid", [ref]$created)
  if (!$created) {
    $guard.Dispose()
    [Console]::Error.WriteLine('Another installer is running on this device. Wait for it to finish and run this installer again.')
    exit 1
  }
  $global:ClawctlInstallLock = $guard
}

function Remove-OldSnapshots([string]$Directory) {
  foreach ($dir in Get-ChildItem -LiteralPath $Directory -Directory -Force -ErrorAction SilentlyContinue) {
    if ($dir.Name -cmatch '^clawctl-backup-[a-fA-F0-9]{32}\z' -and !($dir.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
      Remove-Item -LiteralPath $dir.FullName -Recurse -Force -ErrorAction SilentlyContinue
    }
  }
}

$Hub = ''
$Token = ''
$TokenFile = ''
$BinSrc = ''
$JobsEnabled = $null
$TaskMode = 'background'
$ReadinessSeconds = 120
$Proxy = ''
for ($i = 0; $i -lt $args.Count; ) {
  switch ($args[$i]) {
    '--hub' {
      if ($i + 1 -ge $args.Count) { Fail "--hub requires a URL" }
      $Hub = [string]$args[$i + 1]
      $i += 2
    }
    '--token' {
      if ($i + 1 -ge $args.Count) { Fail "--token requires a token" }
      $Token = [string]$args[$i + 1]
      $i += 2
    }
    '--token-file' {
      if ($i + 1 -ge $args.Count) { Fail "--token-file requires a file" }
      $TokenFile = [string]$args[$i + 1]
      $i += 2
    }
    '--jobs-enabled' {
      if ($i + 1 -ge $args.Count -or $args[$i + 1] -notin @('true', 'false')) { Fail '--jobs-enabled requires true or false' }
      $JobsEnabled = $args[$i + 1] -eq 'true'
      $i += 2
    }
    '--proxy' {
      if ($i + 1 -ge $args.Count) { Fail "--proxy requires a URL" }
      $Proxy = [string]$args[$i + 1]
      $i += 2
    }
    '--binary' {
      if ($i + 1 -ge $args.Count) { Fail "--binary requires a file" }
      $BinSrc = [string]$args[$i + 1]
      $i += 2
    }
    '--task-mode' {
      if ($i + 1 -ge $args.Count -or $args[$i + 1] -cnotin @('background', 'signed-in')) { Fail '--task-mode requires background or signed-in' }
      $TaskMode = $args[$i + 1]
      $i += 2
    }
    '--readiness-timeout' {
      if ($i + 1 -ge $args.Count -or $args[$i + 1] -notmatch '^[1-9][0-9]{0,2}$' -or [int]$args[$i + 1] -gt 600) {
        Fail '--readiness-timeout requires 1 to 600 seconds'
      }
      $ReadinessSeconds = [int]$args[$i + 1]
      $i += 2
    }
    '--help' {
      Write-Output "Usage: $($MyInvocation.MyCommand.Name) --hub URL [--token TOKEN | --token-file FILE] [--binary FILE] [--jobs-enabled true|false] [--proxy URL] [--task-mode background|signed-in] [--readiness-timeout SECONDS]"
      Write-Output "  --hub http://127.0.0.1:<port>         (Hub on this machine)"
      Write-Output "  --hub http://<tailscale-ipv4>:<port>  (same address as the operator UI)"
      Write-Output "  --hub https://<hostname>[:port]       (Cloudflare Tunnel; agent check-in only)"
      exit 0
    }
    default { Fail "Unknown option. Run with --help" }
  }
}

function Test-HubOctet([string]$Octet) {
  if ($Octet -notmatch '^[0-9]+$') { return $false }
  if ($Octet.Length -gt 1 -and $Octet.StartsWith('0')) { return $false }
  $n = [int]$Octet
  return ($n -ge 0 -and $n -le 255)
}

function Test-HubPort([string]$Port) {
  if ($Port -notmatch '^[0-9]+$') { return $false }
  if ($Port.Length -gt 1 -and $Port.StartsWith('0')) { return $false }
  $n = [int]$Port
  return ($n -ge 1 -and $n -le 65535)
}

# http:// is a loopback Hub on this machine, or the operator UI address: a
# literal Tailscale IPv4 and an explicit port. https:// is a public HTTPS Hub.
# internal/agenthub.Parse is the rule; TestInstallerHubURLMatchesParse keeps
# this copy equal to it.
function ConvertTo-AgentHubUrl([string]$Raw) {
  if ($Raw -match '[@?#\s]') { Fail "--hub must not include userinfo, a query, or a fragment" }
  if ($Raw.EndsWith('/')) { $Raw = $Raw.Substring(0, $Raw.Length - 1) }
  $Raw = $Raw -replace '^http://', 'http://' -replace '^https://', 'https://'
  if ($Raw.StartsWith('http://')) {
    $rest = $Raw.Substring('http://'.Length)
    if ($rest.Contains('/')) { Fail "--hub must not include a path" }
    if ($rest -cmatch '^(127\.0\.0\.1|\[::1\])(:([0-9]+))?$') {
      if ($Matches[3] -and -not (Test-HubPort $Matches[3])) { Fail "--hub http URL must be http://127.0.0.1:<port> on this machine or http://<tailscale-ipv4>:<port>" }
      return "http://$rest"
    }
    $colon = $rest.LastIndexOf(':')
    if ($colon -lt 1) { Fail "--hub http URL must be a Tailscale IPv4 and an explicit port" }
    $ip = $rest.Substring(0, $colon)
    $port = $rest.Substring($colon + 1)
    $parts = $ip.Split('.')
    if ($parts.Length -ne 4) { Fail "--hub http URL must be a Tailscale IPv4 and an explicit port" }
    foreach ($part in $parts) {
      if (-not (Test-HubOctet $part)) { Fail "--hub http URL must be a Tailscale IPv4 and an explicit port" }
    }
    if (-not (Test-HubPort $port)) { Fail "--hub http URL must be a Tailscale IPv4 and an explicit port" }
    $o1 = [int]$parts[0]; $o2 = [int]$parts[1]; $o3 = [int]$parts[2]
    if ($o1 -ne 100 -or $o2 -lt 64 -or $o2 -gt 127) { Fail "--hub http URL must be a Tailscale node IPv4" }
    if ($ip -eq '100.100.100.100' -or ($o2 -eq 115 -and ($o3 -eq 92 -or $o3 -eq 93))) {
      Fail "--hub http URL must be a Tailscale node IPv4"
    }
    return "http://${ip}:${port}"
  }
  if ($Raw.StartsWith('https://')) {
    $rest = $Raw.Substring('https://'.Length)
    if ($rest.Contains('/')) { Fail "--hub must not include a path" }
    $HubHost = $rest
    $port = ''
    $colon = $rest.LastIndexOf(':')
    if ($colon -ge 0) {
      $HubHost = $rest.Substring(0, $colon)
      $port = $rest.Substring($colon + 1)
    }
    $HubHost = $HubHost.ToLowerInvariant()
    if ($HubHost -notmatch '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$' -or $HubHost -notmatch '[a-z]' -or $HubHost -match '(^|\.)localhost($|\.)') {
      Fail "--hub https URL must be a DNS hostname"
    }
    if ($port -ne '') {
      if (-not (Test-HubPort $port)) { Fail "--hub https URL must be a DNS hostname and an explicit port" }
      return "https://${HubHost}:${port}"
    }
    return "https://${HubHost}"
  }
  Fail "--hub must be https://<hostname>, http://127.0.0.1:<port>, or http://<tailscale-ipv4>:<port>"
}

$Step = 'preflight'
if ($Proxy) {
  $proxyUri = $null
  if (-not [uri]::TryCreate($Proxy, [UriKind]::Absolute, [ref]$proxyUri) -or $proxyUri.Scheme -notin @('http', 'https') -or -not $proxyUri.Host -or $proxyUri.UserInfo -or $proxyUri.Query -or $proxyUri.Fragment -or $Proxy -match '\s') {
    Fail '--proxy requires an absolute HTTP or HTTPS URL without credentials, query or fragment'
  }
}
if ([string]::IsNullOrWhiteSpace($Hub)) { Fail "--hub URL is required" }
$Hub = ConvertTo-AgentHubUrl $Hub
# Ops test hook: validate --hub and stop. Not an operator feature.
if ($env:CLAWCTL_INSTALL_AGENT_CHECK_HUB -eq '1') {
  Write-Output $Hub
  exit 0
}
if ($env:OS -ne 'Windows_NT') {
  Fail "This installer requires Windows. On Linux run ./install-agent.sh. On macOS run ./install-agent-macos.sh"
}
# Windows PowerShell can inherit incompatible PowerShell 7 modules.
if ($PSVersionTable.PSEdition -eq 'Desktop') {
  $machineModules = [Environment]::GetEnvironmentVariable('PSModulePath', 'Machine')
  if ($machineModules) { $env:PSModulePath = $machineModules }
}
$identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
if ($null -eq $identity -or $identity.User -eq $null) {
  Fail "Current user security identifier is unavailable"
}
if ($identity.User.IsWellKnown([System.Security.Principal.WellKnownSidType]::LocalSystemSid)) {
  Fail "Run this installer as the user account that will run the agent"
}
if (-not (New-Object System.Security.Principal.WindowsPrincipal($identity)).IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)) {
  Fail "Run this installer in PowerShell as Administrator, signed in as the account that will run the agent"
}
if (-not [string]::IsNullOrEmpty($Token) -and -not [string]::IsNullOrEmpty($TokenFile)) {
  Fail "Use only one of --token and --token-file"
}

$AgentArch = ''
try {
  switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()) {
    'X64' { $AgentArch = 'amd64' }
    'Arm64' { $AgentArch = 'arm64' }
    default { Fail "Unsupported architecture: $([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture)" }
  }
} catch {
  Fail "Native Windows architecture is unavailable"
}

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$TaskTemplate = Join-Path $ScriptDir 'clawctl-agent.task.xml'
if (-not (Test-Path -LiteralPath $TaskTemplate -PathType Leaf)) {
  Fail "Scheduled task template must be a regular file: $TaskTemplate"
}

if ([string]::IsNullOrEmpty($BinSrc)) {
  foreach ($candidate in @(
      (Join-Path $ScriptDir 'clawctl-agent.exe'),
      (Join-Path $ScriptDir "..\build\clawctl-agent-windows-$AgentArch"),
      (Join-Path $ScriptDir '..\build\clawctl-agent.exe')
    )) {
    if (Test-Path -LiteralPath $candidate -PathType Leaf) {
      $BinSrc = $candidate
      break
    }
  }
}
if ([string]::IsNullOrEmpty($BinSrc) -or -not (Test-Path -LiteralPath $BinSrc -PathType Leaf)) {
  Fail "Agent binary not found; use --binary FILE"
}

$BinDir = Join-Path $env:LOCALAPPDATA 'clawctl\bin'
$BinFile = Join-Path $BinDir 'clawctl-agent.exe'
$ConfigDir = Join-Path $env:APPDATA 'clawctl'
$ConfigFile = Join-Path $ConfigDir 'agent.json'
$TaskName = 'clawctl-agent'
$TaskPath = '\clawctl\'
$GatewayTaskName = 'openclaw-gateway'
# The agent keeps OpenClaw under its user's home, as on Linux and macOS.
$GatewayLauncher = Join-Path $env:USERPROFILE '.local\share\clawctl\openclaw\gateway.cmd'

# AI-Intune installs OpenClaw later, through a Hub job the agent runs without
# elevation, where it cannot register a task of its own. So the installer
# registers the gateway's task now, disabled, for the same user, and grants
# that user read, write and run on it in the task's own security descriptor.
# That grant lets the agent enable, run, end and disable the task, but Task
# Scheduler still refuses it a new action, so the action is fixed here: cmd
# runs a launcher file in the agent's OpenClaw folder, which the agent writes
# when it installs or upgrades OpenClaw. Until then there is no launcher and
# the task, which stays disabled, would only fail. Task Scheduler takes this
# .NET string as UTF-16.
$GatewayTaskTemplate = @'
<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>OpenClaw gateway managed by AI-Intune. Disabled until AI-Intune installs OpenClaw on this machine.</Description>
    <URI>\clawctl\openclaw-gateway</URI>
    <SecurityDescriptor>D:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFWFX;;;@@CLAWCTL_AGENT_USER_SID@@)</SecurityDescriptor>
  </RegistrationInfo>
  <Triggers>
    <BootTrigger>
      <Enabled>true</Enabled>
      <Delay>PT30S</Delay>
    </BootTrigger>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <Delay>PT30S</Delay>
      <UserId>@@CLAWCTL_AGENT_USER_SID@@</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>@@CLAWCTL_AGENT_USER_SID@@</UserId>
      <LogonType>S4U</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <IdleSettings>
      <StopOnIdleEnd>false</StopOnIdleEnd>
      <RestartOnIdle>false</RestartOnIdle>
    </IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>false</Enabled>
    <Hidden>true</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%SystemRoot%\System32\cmd.exe</Command>
      <Arguments>/d /s /c ""@@CLAWCTL_OPENCLAW_LAUNCHER@@""</Arguments>
    </Exec>
  </Actions>
</Task>
'@

function Set-AgentConfig([string]$Path, $JobsEnabled, [string]$Proxy) {
  if ($null -eq $JobsEnabled -and -not $Proxy) { return }
  $cfg = [IO.File]::ReadAllText($Path) | ConvertFrom-Json
  if ($null -ne $JobsEnabled) {
    $cfg | Add-Member -NotePropertyName jobs_enabled -NotePropertyValue ([bool]$JobsEnabled) -Force
  }
  if ($Proxy) {
    $cfg | Add-Member -NotePropertyName proxy_url -NotePropertyValue $Proxy -Force
  }
  Write-PrivateConfig $Path ([Text.Encoding]::UTF8.GetBytes(($cfg | ConvertTo-Json -Depth 100)))
}

function Write-PrivateConfig([string]$Path, [byte[]]$Bytes) {
  # Leave a newly enrolled device with a usable config even if the write fails.
  $staged = $Path + '.' + [guid]::NewGuid().ToString('N')
  try {
    [IO.File]::Create($staged).Dispose()
    Set-PrivateFile $staged
    [IO.File]::WriteAllBytes($staged, $Bytes)
    if (![IO.File]::Exists($Path)) { [IO.File]::Move($staged, $Path); return }
    [IO.File]::Replace($staged, $Path, [NullString]::Value)
  } finally {
    if (Test-Path -LiteralPath $staged) { Remove-Item -LiteralPath $staged -Force }
  }
}

function Assert-PrivateFile([string]$Path) {
  $item = Get-Item -LiteralPath $Path
  $acl = Get-Acl -LiteralPath $Path
  $sid = [Security.Principal.SecurityIdentifier]
  if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -or
      $acl.GetOwner($sid) -ne $identity.User -or -not $acl.AreAccessRulesProtected) {
    Fail 'Use a private file owned by the installing user'
  }
  $rules = $acl.GetAccessRules($true, $true, $sid)
  if (-not $rules.Count) { Fail 'Grant the installing user access to the private file' }
  foreach ($rule in $rules) {
    if ($rule.IdentityReference -ne $identity.User -or $rule.AccessControlType -ne 'Allow' -or
        $rule.InheritanceFlags -ne 'None' -or $rule.PropagationFlags -ne 'None') {
      Fail 'Grant only the installing user access to the private file'
    }
  }
}

function Test-GuiImage([string]$Path) {
  $reader = [IO.BinaryReader]::new([IO.File]::OpenRead($Path))
  try {
    if ($reader.ReadUInt16() -ne 0x5a4d) { return $false }
    $reader.BaseStream.Position = 0x3c
    $pe = $reader.ReadUInt32()
    $reader.BaseStream.Position = $pe
    if ($reader.ReadUInt32() -ne 0x4550) { return $false }
    $reader.BaseStream.Position = $pe + 20
    if ($reader.ReadUInt16() -lt 70) { return $false }
    $flags = $reader.ReadUInt16()
    if (-not ($flags -band 2) -or ($flags -band 0x2000)) { return $false }
    if ($reader.ReadUInt16() -notin @(0x10b, 0x20b)) { return $false }
    # Subsystem has offset 68 in both PE32 and PE32+ optional headers.
    $reader.BaseStream.Position = $pe + 24 + 68
    return $reader.ReadUInt16() -eq 2
  } catch {
    return $false
  } finally {
    $reader.Dispose()
  }
}

function Test-InteractiveSession {
  # An elevated shell may run under a different account from the desktop.
  if ('AgentSessions' -as [type]) { return [AgentSessions]::SignedIn($identity.User) }
  Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Security.Principal;
public static class AgentSessions {
  [StructLayout(LayoutKind.Sequential)]
  struct Session { public int Id; public IntPtr Name; public int State; }
  [DllImport("wtsapi32.dll", CharSet=CharSet.Unicode)]
  static extern bool WTSEnumerateSessions(IntPtr server, int reserved, int version, out IntPtr list, out int count);
  [DllImport("wtsapi32.dll", CharSet=CharSet.Unicode)]
  static extern bool WTSQuerySessionInformation(IntPtr server, int id, int field, out IntPtr value, out int length);
  [DllImport("wtsapi32.dll")]
  static extern void WTSFreeMemory(IntPtr ptr);
  static string Read(int id, int field) {
    IntPtr value;
    int length;
    if (!WTSQuerySessionInformation(IntPtr.Zero, id, field, out value, out length)) return null;
    try { return Marshal.PtrToStringUni(value); }
    finally { WTSFreeMemory(value); }
  }
  public static bool SignedIn(SecurityIdentifier sid) {
    IntPtr list;
    int count;
    if (!WTSEnumerateSessions(IntPtr.Zero, 0, 1, out list, out count)) return false;
    try {
      for (int i = 0; i < count; ++i) {
        Session s = (Session)Marshal.PtrToStructure(IntPtr.Add(list, i * Marshal.SizeOf(typeof(Session))), typeof(Session));
        if (s.Id == 0 || (s.State != 0 && s.State != 4)) continue; // Active or disconnected
        string user = Read(s.Id, 5), domain = Read(s.Id, 7);
        if (String.IsNullOrEmpty(user)) continue;
        try {
          if (sid.Equals(new NTAccount(domain, user).Translate(typeof(SecurityIdentifier)))) return true;
        } catch (IdentityNotMappedException) {}
      }
    } finally { WTSFreeMemory(list); }
    return false;
  }
}
'@
  return [AgentSessions]::SignedIn($identity.User)
}

function Stop-Instance($Instance) {
  # Pin the process handle and check the exact CIM creation time again before
  # killing it. The snapshot PID alone can already refer to another process.
  $live = Get-Process -Id $Instance.ProcessId -ErrorAction SilentlyContinue
  if ($null -eq $live) { return }
  try {
    $null = $live.Handle
    $current = Get-CimInstance Win32_Process -Filter "ProcessId=$($Instance.ProcessId)"
    if ($null -ne $current -and $current.CreationDate -eq $Instance.CreationDate) {
      Stop-Process -InputObject $live -Force
      if (-not $live.WaitForExit([Math]::Max(0, [int]($deadline - [DateTime]::UtcNow).TotalMilliseconds))) {
        throw 'Process stop timed out'
      }
    }
  } catch {
    if (-not $live.HasExited) { throw }
  } finally {
    $live.Dispose()
  }
}

function Stop-Descendants($Parent) {
  if ($null -eq $Parent.CreationDate) { throw 'Process creation time unavailable' }
  foreach ($child in $processes | Where-Object {
    $_.ParentProcessId -eq $Parent.ProcessId -and $null -ne $_.CreationDate -and $_.CreationDate -ge $Parent.CreationDate
  }) {
    if ($visited.Add([int]$child.ProcessId)) {
      Stop-Descendants $child
      Stop-Instance $child
    }
  }
}

function Get-ManagedAgent {
  Get-CimInstance Win32_Process -Filter "Name='clawctl-agent.exe'" | Where-Object { $_.ExecutablePath -eq $BinFile }
}

function Stop-ManagedAgent([int]$TimeoutSeconds = 30) {
  $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
  $task = Get-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -ErrorAction SilentlyContinue
  if ($task) { $enabled = $task.Settings.Enabled }
  try {
    if ($task) { Disable-ScheduledTask -InputObject $task | Out-Null }
    # Capture descendants before Task Scheduler can orphan them.
    $processes = @(Get-CimInstance Win32_Process)
    if ($task) { Stop-ScheduledTask -InputObject $task }
    do {
      $visited = [Collections.Generic.HashSet[int]]::new()
      foreach ($agentProcess in $processes | Where-Object { $_.ExecutablePath -eq $BinFile }) {
        $null = $visited.Add([int]$agentProcess.ProcessId)
        Stop-Descendants $agentProcess
        Stop-Instance $agentProcess
      }
      if (@(Get-ManagedAgent).Count -eq 0) { break }
      if ([DateTime]::UtcNow -ge $deadline) { throw 'Agent stop timed out' }
      $processes = @(Get-CimInstance Win32_Process)
    } while ($true)
    if ($task) { Unregister-ScheduledTask -InputObject $task -Confirm:$false }
  } catch {
    if ($task -and $enabled) { Enable-ScheduledTask -InputObject $task | Out-Null }
    throw
  }
}

function Restore-AgentConfig {
  $bytes = [IO.File]::ReadAllBytes($SavedConfig)
  try {
    $old = [IO.File]::ReadAllText($SavedConfig) | ConvertFrom-Json -ErrorAction Stop
    $current = [IO.File]::ReadAllText($ConfigFile) | ConvertFrom-Json -ErrorAction Stop
    if ($old.machine_id -and $old.hub_url -and $old.machine_id -ceq $current.machine_id -and
        $old.hub_url -ceq $current.hub_url -and $current.agent_token -is [string] -and
        $current.agent_token -cmatch '\A\S+\z' -and $current.agent_token -cne $old.agent_token) {
      $old.agent_token = $current.agent_token
      $bytes = [Text.Encoding]::UTF8.GetBytes(($old | ConvertTo-Json -Depth 100))
    }
  } catch {}
  Write-PrivateConfig $ConfigFile $bytes
}

function Restore-Agent {
  Stop-ManagedAgent
  $script:RestoreStep = 'agent binary'
  if ($HadBinary) {
    Copy-Item -LiteralPath $SavedBinary -Destination $BinFile -Force
  } elseif (Test-Path -LiteralPath $BinFile) {
    Remove-Item -LiteralPath $BinFile -Force
  }
  $script:RestoreStep = 'agent config'
  if ($HadConfig) {
    Restore-AgentConfig
  } elseif (-not $Enrolled -and (Test-Path -LiteralPath $ConfigFile)) {
    Remove-Item -LiteralPath $ConfigFile -Force
  }
  if ($SavedTask) {
    $script:RestoreStep = 'scheduled task'
    Register-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -Xml $SavedTask -Force | Out-Null
    if ($WasRunning) {
      if (-not $WasEnabled) { Enable-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath | Out-Null }
      $script:RestoreStep = 'scheduled task start'
      Start-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath
      $until = [DateTime]::UtcNow.AddSeconds(30)
      while (-not (Get-ManagedAgent)) {
        if ([DateTime]::UtcNow -ge $until) { throw 'Agent restart timed out' }
        Start-Sleep -Milliseconds 100
      }
    }
    if (-not $WasEnabled) {
      Disable-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath | Out-Null
    }
  }
  if ($GatewayCreated) {
    $script:RestoreStep = 'OpenClaw gateway task'
    Unregister-ScheduledTask -TaskName $GatewayTaskName -TaskPath $TaskPath -Confirm:$false
  }
}

function Get-Enrollment([string]$Path) {
  $ReadingEnrollment = $true
  try {
    $stored = [IO.File]::ReadAllText($Path) | ConvertFrom-Json -ErrorAction Stop
    if ($stored.machine_id -isnot [string] -or !$stored.machine_id.Trim() -or
        $stored.agent_token -isnot [string] -or $stored.agent_token -cnotmatch '\A\S+\z' -or
        $stored.hub_url -isnot [string]) { throw 'Invalid enrollment' }
    $address = ConvertTo-AgentHubUrl $stored.hub_url
  } catch {
    $ReadingEnrollment = $false
    Fail 'Check the Hub URL and agent enrollment'
  }
  $ReadingEnrollment = $false
  if ($address -cne $Hub) {
    Fail "This device is enrolled with $address. Run this installer again with --hub $address" -Exact
  }
  return $stored
}

Enter-InstallLock $identity.User.Value
foreach ($dir in @((Split-Path -Parent $BinDir), $BinDir, $ConfigDir)) {
  if (Test-Path -LiteralPath $dir) {
    $item = Get-Item -LiteralPath $dir
    if (-not $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
      Fail "Use a regular directory: $dir"
    }
  }
}
foreach ($file in @($BinFile, $ConfigFile)) {
  if (Test-Path -LiteralPath $file) {
    $item = Get-Item -LiteralPath $file
    if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
      Fail "Use a regular file: $file"
    }
  }
}
$BinSrc = (Get-Item -LiteralPath $BinSrc).FullName
if (-not (Test-GuiImage $BinSrc)) { Fail "Use the Windows GUI agent from the Windows bundle" }
$AgentVersion = (& $BinSrc version | Out-String).Trim()
if ($LASTEXITCODE -ne 0) { Fail "Agent version failed" }
if ([string]::IsNullOrWhiteSpace($AgentVersion)) { Fail "Agent version is empty" }
$VerifyTimeout = "$($ReadinessSeconds)s"

$TaskXml = [IO.File]::ReadAllText($TaskTemplate)
$TaskXml = $TaskXml.Replace('@@CLAWCTL_AGENT_BIN@@', (XmlEscape $BinFile))
$TaskXml = $TaskXml.Replace('@@CLAWCTL_AGENT_USER_SID@@', (XmlEscape $identity.User.Value))
if ($TaskXml.Contains('@@')) { Fail "Use the scheduled task template from the Windows bundle" }
$TaskXml = $TaskXml -replace '^<\?xml[^?]*\?>', '<?xml version="1.0" encoding="UTF-16"?>'
$definition = [xml]$TaskXml
if ($definition.Task.Actions.Exec.Command -ne $BinFile -or
    $definition.Task.Principals.Principal.UserId -ne $identity.User.Value -or
    $definition.Task.Principals.Principal.LogonType -ne 'S4U') {
  Fail 'Use the scheduled task template from the Windows bundle'
}
if ($TaskMode -eq 'signed-in') {
  if (-not (Test-InteractiveSession)) {
    Fail "Signed-in mode needs $($identity.Name) signed in on this device. Sign in and run this installer again."
  }
  $definition.Task.Principals.Principal.LogonType = 'InteractiveToken'
  $triggers = $definition.Task.Triggers
  $null = $triggers.RemoveChild($triggers.BootTrigger)
  $TaskXml = $definition.OuterXml
}
$Step = 'task template'
$scheduler = New-Object -ComObject Schedule.Service
$scheduler.Connect()
$validation = $scheduler.NewTask(0)
$validation.XmlText = $TaskXml
if ($null -eq (Get-ScheduledTask -TaskName $GatewayTaskName -TaskPath $TaskPath -ErrorAction SilentlyContinue)) {
  if ($GatewayLauncher.Contains('"') -or $GatewayLauncher.Contains('%')) {
    Fail "Use a gateway launcher path without quotes or percent signs"
  }
  $GatewayTaskXml = $GatewayTaskTemplate.Replace('@@CLAWCTL_AGENT_USER_SID@@', (XmlEscape $identity.User.Value))
  $GatewayTaskXml = $GatewayTaskXml.Replace('@@CLAWCTL_OPENCLAW_LAUNCHER@@', (XmlEscape $GatewayLauncher))
  if ($GatewayTaskXml.Contains('@@')) { Fail "Check the OpenClaw gateway task path" }
  $validation.XmlText = $GatewayTaskXml
}

$Step = 'enrollment preflight'
$HadBinary = Test-Path -LiteralPath $BinFile
$HadConfig = Test-Path -LiteralPath $ConfigFile
$Enrolled = $HadConfig
$MonitorOnly = $JobsEnabled -eq $false
if ($HadConfig) {
  Assert-PrivateFile $ConfigFile
  $config = Get-Enrollment $ConfigFile
  if ($null -eq $JobsEnabled -and $config.PSObject.Properties['jobs_enabled']) {
    $MonitorOnly = -not $config.jobs_enabled
  }
  $config = $null
} else {
  if ($TokenFile) {
    if (-not (Test-Path -LiteralPath $TokenFile -PathType Leaf)) {
      Fail "Token file must be a regular file"
    }
    $TokenFile = (Get-Item -LiteralPath $TokenFile).FullName
    Assert-PrivateFile $TokenFile
    if ([IO.File]::ReadAllText($TokenFile).Trim() -notmatch '^\S+$') { Fail "Use a file containing one enrollment token" }
  } else {
    if ([string]::IsNullOrEmpty($Token)) {
      $secure = Read-Host -Prompt 'Enrollment token' -AsSecureString
      $ptr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure)
      try { $Token = [Runtime.InteropServices.Marshal]::PtrToStringBSTR($ptr) }
      finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($ptr) }
    }
    if ($Token -notmatch '^\S+$') { Fail "One enrollment token is required" }
  }
}

$Step = 'snapshot'
$OldTask = Get-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -ErrorAction SilentlyContinue
$WasRunning = @(Get-ManagedAgent).Count -gt 0
$SavedTask = $null
$HadInstall = $HadBinary -or $null -ne $OldTask
$PreviousVersion = 'unknown'
if ($null -ne $OldTask) {
  $SavedTask = Export-ScheduledTask -InputObject $OldTask
  $WasEnabled = $OldTask.Settings.Enabled
  if (-not $SavedTask) { Fail "Export the scheduled task and run this installer again" }
}
if ($HadBinary -or $HadConfig) {
  $Snapshot = Join-Path ([IO.Path]::GetTempPath()) ("clawctl-backup-" + [guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Path $Snapshot | Out-Null
  if ($HadBinary) {
    $SavedBinary = Join-Path $Snapshot 'clawctl-agent.exe'
    Copy-Item -LiteralPath $BinFile -Destination $SavedBinary
    $oldVersion = (& $SavedBinary version | Out-String).Trim()
    if ($LASTEXITCODE -eq 0 -and $oldVersion) { $PreviousVersion = $oldVersion }
  }
  if ($HadConfig) {
    $SavedConfig = Join-Path $Snapshot 'agent.json'
    [IO.File]::Create($SavedConfig).Dispose()
    Set-PrivateFile $SavedConfig
    [IO.File]::WriteAllBytes($SavedConfig, [IO.File]::ReadAllBytes($ConfigFile))
  }
}

$Rollback = $true
$Step = 'agent stop'
Stop-ManagedAgent
# The Hub stores start times to the second. Do not accept even a same-second
# receipt from the generation just stopped.
$ServiceStartedAt = [DateTime]::UtcNow.AddSeconds(1).ToString('yyyy-MM-ddTHH:mm:ssZ')
while ([DateTime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ssZ') -lt $ServiceStartedAt) {
  Start-Sleep -Milliseconds 25
}

$Step = 'agent install'
[IO.Directory]::CreateDirectory($BinDir) | Out-Null
[IO.Directory]::CreateDirectory($ConfigDir) | Out-Null
$StagedBinary = $BinFile + '.' + [guid]::NewGuid().ToString('N')
Copy-Item -LiteralPath $BinSrc -Destination $StagedBinary
Move-Item -LiteralPath $StagedBinary -Destination $BinFile -Force

$Step = 'agent enrollment'
if ($Proxy) {
  $env:HTTP_PROXY = $Proxy
  $env:HTTPS_PROXY = $Proxy
}
if (-not $HadConfig) {
  if (-not $TokenFile) {
    $CreatedTokenFile = Join-Path ([IO.Path]::GetTempPath()) ("clawctl-token-" + [guid]::NewGuid().ToString('N'))
    [IO.File]::Create($CreatedTokenFile).Dispose()
    Set-PrivateFile $CreatedTokenFile
    Set-Content -LiteralPath $CreatedTokenFile -Value $Token -Encoding ascii -NoNewline
    $Token = ''
    $TokenFile = $CreatedTokenFile
  }
  & $BinFile enroll --hub $Hub --token-file $TokenFile | Out-Host
  if ($LASTEXITCODE -ne 0) { Fail "Enrollment failed" }
  if (-not (Test-Path -LiteralPath $ConfigFile -PathType Leaf)) { Fail "Enrollment did not create the agent config" }
  $Enrolled = $true
}

$Step = 'agent config'
Set-AgentConfig $ConfigFile $JobsEnabled $Proxy

$Step = 'scheduled task'
try {
  Register-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -Xml $TaskXml -Force -ErrorAction Stop | Out-Null
} catch {
  Fail "Scheduled task registration failed"
}

$Step = 'OpenClaw gateway task'
if ($null -eq (Get-ScheduledTask -TaskName $GatewayTaskName -TaskPath $TaskPath -ErrorAction SilentlyContinue)) {
  Register-ScheduledTask -TaskName $GatewayTaskName -TaskPath $TaskPath -Xml $GatewayTaskXml -ErrorAction Stop | Out-Null
  $GatewayCreated = $true
}

$Step = 'scheduled task start'
Start-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath

$Step = 'Hub readiness'
$VerifyOptions = @()
if ($MonitorOnly) { $VerifyOptions += '--monitor-only' }
& $BinFile verify --hub $Hub --since $ServiceStartedAt --timeout $VerifyTimeout --require-platform-evidence @VerifyOptions | Out-Host
if ($LASTEXITCODE -ne 0) { Fail "Hub readiness verification failed" }

$Rollback = $false
Remove-OldSnapshots ([IO.Path]::GetTempPath())
Clear-InstallFiles
Write-Output "Managed: agent=$AgentVersion service=$TaskPath$TaskName mode=$TaskMode config=$ConfigFile"
