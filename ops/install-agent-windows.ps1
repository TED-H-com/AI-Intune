#Requires -Version 5.1
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$Step = 'initialization'

function Fail([string]$Message) {
  [Console]::Error.WriteLine("Error: $Message")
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

trap {
  [Console]::Error.WriteLine("Install failed: $Step")
  break
}

$Hub = ''
$Token = ''
$TokenFile = ''
$BinSrc = ''
$JobsEnabled = $null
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
    '--help' {
      Write-Output "Usage: $($MyInvocation.MyCommand.Name) --hub URL [--token TOKEN | --token-file FILE] [--binary FILE] [--jobs-enabled true|false] [--proxy URL]"
      Write-Output "  --hub http://127.0.0.1:<port>         (Hub on this machine)"
      Write-Output "  --hub http://<tailscale-ipv4>:<port>  (same address as the operator UI)"
      Write-Output "  --hub https://<hostname>[:port]       (Cloudflare Tunnel; agent check-in only)"
      exit 0
    }
    default { Fail "Unknown option: $($args[$i])" }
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
  # Enrollment runs before agent.json exists.
  $env:HTTP_PROXY = $Proxy
  $env:HTTPS_PROXY = $Proxy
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

function New-ManagedDirectory([string]$Path) {
  if (Test-Path -LiteralPath $Path) {
    $item = Get-Item -LiteralPath $Path
    if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
      Fail "Directory must not be a reparse point: $Path"
    }
    if (-not $item.PSIsContainer) {
      Fail "Path exists and is not a directory: $Path"
    }
    return
  }
  New-Item -ItemType Directory -Path $Path | Out-Null
}

$Step = 'agent stop'
# Stop the agent, whether this or an earlier version of the task started it,
# before its binary is replaced. A removed task leaves its process running.
$OldTask = Get-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -ErrorAction SilentlyContinue
if ($null -ne $OldTask) {
  Stop-ScheduledTask -InputObject $OldTask -ErrorAction SilentlyContinue
  Unregister-ScheduledTask -InputObject $OldTask -Confirm:$false
}
$AgentProcesses = @(Get-CimInstance Win32_Process -Filter "Name='clawctl-agent.exe'" | Where-Object { $_.ExecutablePath -eq $BinFile })
foreach ($agentProcess in $AgentProcesses) {
  Stop-Process -Id $agentProcess.ProcessId -Force -ErrorAction SilentlyContinue
}
if ($AgentProcesses.Count -gt 0) {
  Wait-Process -Id @($AgentProcesses | ForEach-Object { $_.ProcessId }) -Timeout 30 -ErrorAction SilentlyContinue
}

$Step = 'agent install'
New-ManagedDirectory $BinDir
New-ManagedDirectory $ConfigDir
$AgentVersion = (& $BinSrc version | Out-String).Trim()
if ($LASTEXITCODE -ne 0) { Fail "Agent version failed" }
if ([string]::IsNullOrWhiteSpace($AgentVersion)) { Fail "Agent version is empty" }
Copy-Item -LiteralPath $BinSrc -Destination ($BinFile + '.new') -Force
Move-Item -LiteralPath ($BinFile + '.new') -Destination $BinFile -Force
Write-Output "Agent installed: $AgentVersion"

$Step = 'agent enrollment'
$CreatedTokenFile = $null
try {
  if (-not (Test-Path -LiteralPath $ConfigFile)) {
    if (-not [string]::IsNullOrEmpty($TokenFile)) {
      if (-not (Test-Path -LiteralPath $TokenFile -PathType Leaf)) {
        Fail "Token file must be a regular file: $TokenFile"
      }
    } else {
      if ([string]::IsNullOrEmpty($Token)) {
        $secure = Read-Host -Prompt 'Enrollment token' -AsSecureString
        $Token = [Runtime.InteropServices.Marshal]::PtrToStringAuto(
          [Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure))
      }
      if ([string]::IsNullOrWhiteSpace($Token)) { Fail "Enrollment token is required" }
      $CreatedTokenFile = Join-Path ([IO.Path]::GetTempPath()) ("clawctl-token-" + [guid]::NewGuid().ToString('N'))
      Set-Content -LiteralPath $CreatedTokenFile -Value $Token -Encoding ascii -NoNewline
      $Token = ''
      Set-PrivateFile $CreatedTokenFile
      $TokenFile = $CreatedTokenFile
    }
    & $BinFile enroll --hub $Hub --token-file $TokenFile | Out-Host
    if ($LASTEXITCODE -ne 0) { Fail "Enrollment failed" }
    if (-not (Test-Path -LiteralPath $ConfigFile -PathType Leaf)) {
      Fail "Enrollment did not create a regular config file: $ConfigFile"
    }
  } elseif ((Get-Item -LiteralPath $ConfigFile).Attributes -band [IO.FileAttributes]::ReparsePoint) {
    Fail "Agent config must be a regular file: $ConfigFile"
  }
} finally {
  if ($CreatedTokenFile -and (Test-Path -LiteralPath $CreatedTokenFile)) {
    Remove-Item -LiteralPath $CreatedTokenFile -Force
  }
}

function Set-AgentConfig([string]$Path, $JobsEnabled, [string]$Proxy) {
  if ($null -eq $JobsEnabled -and -not $Proxy) { return }
  $cfg = Get-Content -LiteralPath $Path -Raw | ConvertFrom-Json
  if ($null -ne $JobsEnabled) {
    $cfg | Add-Member -NotePropertyName jobs_enabled -NotePropertyValue ([bool]$JobsEnabled) -Force
  }
  if ($Proxy) {
    $cfg | Add-Member -NotePropertyName proxy_url -NotePropertyValue $Proxy -Force
  }
  [IO.File]::WriteAllText($Path, ($cfg | ConvertTo-Json -Depth 100), (New-Object Text.UTF8Encoding($false)))
  Set-PrivateFile $Path
  $cfg = $null
}
Set-AgentConfig $ConfigFile $JobsEnabled $Proxy

$Step = 'scheduled task'
$TaskXml = [IO.File]::ReadAllText($TaskTemplate)
$TaskXml = $TaskXml.Replace('@@CLAWCTL_AGENT_BIN@@', (XmlEscape $BinFile))
$TaskXml = $TaskXml.Replace('@@CLAWCTL_AGENT_USER_SID@@', (XmlEscape $identity.User.Value))
if ($TaskXml.Contains('@@')) { Fail "Scheduled task XML contains an unresolved placeholder" }
# Register-ScheduledTask receives a UTF-16 .NET string, not the UTF-8 file bytes.
$TaskXml = $TaskXml -replace '^<\?xml[^?]*\?>', '<?xml version="1.0" encoding="UTF-16"?>'
try {
  Register-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -Xml $TaskXml -Force -ErrorAction Stop | Out-Null
} catch {
  Fail "Scheduled task registration failed: $($_.Exception.Message)"
}

$Step = 'OpenClaw gateway task'
# An existing gateway task is the agent's: it may run OpenClaw, so a
# reinstall leaves it as it is.
if ($null -eq (Get-ScheduledTask -TaskName $GatewayTaskName -TaskPath $TaskPath -ErrorAction SilentlyContinue)) {
  # cmd would read a quote as the end of the path and a percent sign as the
  # start of a variable.
  if ($GatewayLauncher.Contains('"') -or $GatewayLauncher.Contains('%')) {
    Fail "OpenClaw gateway launcher path has a quote or percent sign cmd cannot run: $GatewayLauncher"
  }
  $GatewayTaskXml = $GatewayTaskTemplate.Replace('@@CLAWCTL_AGENT_USER_SID@@', (XmlEscape $identity.User.Value))
  $GatewayTaskXml = $GatewayTaskXml.Replace('@@CLAWCTL_OPENCLAW_LAUNCHER@@', (XmlEscape $GatewayLauncher))
  if ($GatewayTaskXml.Contains('@@')) { Fail "OpenClaw gateway task XML contains an unresolved placeholder" }
  try {
    Register-ScheduledTask -TaskName $GatewayTaskName -TaskPath $TaskPath -Xml $GatewayTaskXml -ErrorAction Stop | Out-Null
  } catch {
    Fail "OpenClaw gateway task registration failed: $($_.Exception.Message)"
  }
}

$Step = 'scheduled task start'
$ServiceStartedAt = [DateTime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ssZ')
Start-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath

$Step = 'Hub readiness'
$VerifyOptions = @()
if ($JobsEnabled -eq $false) { $VerifyOptions += '--monitor-only' }
& $BinFile verify --hub $Hub --since $ServiceStartedAt --timeout 2m --require-platform-evidence @VerifyOptions | Out-Host
if ($LASTEXITCODE -ne 0) { Fail "Hub readiness verification failed" }

Write-Output "Managed: agent=$AgentVersion service=$TaskPath$TaskName config=$ConfigFile"
