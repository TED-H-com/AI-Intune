#Requires -Version 5.1
# Public bootstrap. No credentials are embedded in this file.
[CmdletBinding()]
param(
  [string]$Hub = '@@CLAWCTL_PUBLIC_URL@@',
  [string]$LogFile = (Join-Path $env:ProgramData 'clawctl\join.log'),
  [string]$Proxy = '',
  [switch]$JobsEnabled
)
Set-PSDebug -Off
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$VerbosePreference = 'SilentlyContinue'
$DebugPreference = 'SilentlyContinue'

function Assert-NoReparsePoint([string]$Path) {
  $current = [IO.Path]::GetFullPath($Path)
  while ($current) {
    if (Test-Path -LiteralPath $current) {
      if ((Get-Item -LiteralPath $current -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw 'A managed path contains a reparse point.'
      }
    }
    $current = Split-Path -Parent $current
  }
}
function Set-JoinPrivate([string]$Path, [bool]$Directory) {
  $acl = Get-Acl -LiteralPath $Path
  $acl.SetAccessRuleProtection($true, $false)
  foreach ($rule in @($acl.Access)) { [void]$acl.RemoveAccessRule($rule) }
  $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User
  $inheritance = [Security.AccessControl.InheritanceFlags]::None
  if ($Directory) { $inheritance = [Security.AccessControl.InheritanceFlags]'ContainerInherit, ObjectInherit' }
  $acl.SetOwner($sid)
  $rule = New-Object Security.AccessControl.FileSystemAccessRule($sid, 'FullControl', $inheritance, 'None', 'Allow')
  $acl.SetAccessRule($rule)
  Set-Acl -LiteralPath $Path -AclObject $acl
}
function Write-JoinProgress([string]$Message) {
  Write-Host $Message
  Add-Content -LiteralPath $LogFile -Value ("{0:u} {1}" -f [DateTime]::UtcNow, $Message)
}
function Protect-JoinInstallerOutput([string]$Text, [string[]]$Secrets) {
  # Literal replacement also covers credentials printed without a field name.
  foreach ($secret in @($Secrets | Sort-Object Length -Descending)) {
    if (-not [string]::IsNullOrEmpty($secret)) { $Text = $Text.Replace($secret, '[REDACTED]') }
  }
  $value = '(?:"[^"]*"|''[^'']*''|\[REDACTED\]|[^\s,;}\]]+)'
  $Text = $Text -replace ('(?i)(\b[\w-]*(?:token|secret)\b["'']?\s*[:=]\s*)' + $value), '$1[REDACTED]'
  $Text = $Text -replace ('(?i)(\bbearer["'']?(?:\s+|\s*[:=]\s*))' + $value), '$1[REDACTED]'
  return $Text
}
function Invoke-JoinInstaller([string]$Installer, [string]$Hub, [string]$TokenFile, [string]$Jobs, [string[]]$Secrets, [string]$Proxy = '') {
  # A child process captures even the installer's [Console]::Error writes.
  $engine = Join-Path $PSHOME 'powershell.exe'
  if ($PSVersionTable.PSEdition -eq 'Core') {
    $engine = Join-Path $PSHOME 'pwsh'
    if ($env:OS -eq 'Windows_NT') { $engine += '.exe' }
  }
  $proxyArgs = @()
  if ($Proxy) { $proxyArgs = @('--proxy', $Proxy) }
  $tail = New-Object 'Collections.Generic.Queue[string]'
  try {
    & {
      # Windows PowerShell 5.1 wraps native stderr in error records. Capture them
      # without stopping the pipeline; the child's exit code decides success.
      $ErrorActionPreference = 'Continue'
      $PSNativeCommandUseErrorActionPreference = $false
      # Native commands update the global variable; a local one would hide it.
      $global:LASTEXITCODE = 1
      & $engine -NoProfile -NonInteractive -ExecutionPolicy Bypass -File $Installer --hub $Hub --token-file $TokenFile --jobs-enabled $Jobs @proxyArgs *>&1
      if ($LASTEXITCODE -ne 0) { throw 'Agent installer failed.' }
    } | ForEach-Object {
      $line = Protect-JoinInstallerOutput ([string]$_) $Secrets
      Add-Content -LiteralPath $LogFile -Value $line -ErrorAction Stop
      $tail.Enqueue($line)
      if ($tail.Count -gt 10) { [void]$tail.Dequeue() }
    }
  } catch {
    $line = Protect-JoinInstallerOutput $_.Exception.Message $Secrets
    Add-Content -LiteralPath $LogFile -Value $line
    Add-Content -LiteralPath $LogFile -Value 'Agent installer failed. Last redacted output lines:'
    foreach ($line in $tail) { Add-Content -LiteralPath $LogFile -Value $line }
    throw 'Agent installer failed. See the join log for redacted diagnostics.'
  }
}
function Read-JoinBlock([IO.Stream]$Stream, [byte[]]$Buffer) {
  $offset = 0
  while ($offset -lt $Buffer.Length) {
    $n = $Stream.Read($Buffer, $offset, $Buffer.Length - $offset)
    if ($n -eq 0) { throw 'Truncated agent archive.' }
    $offset += $n
  }
}
# Accept only the four flat regular files emitted by build-agent-bundles.sh.
# No external tar invocation, links, directories, prefixes, duplicate names,
# absolute paths or traversal are accepted, including Windows path separators.
function Expand-JoinBundle([string]$Archive, [string]$Destination) {
  $expected = @('VERSION', 'clawctl-agent.exe', 'install-agent-windows.ps1', 'clawctl-agent.task.xml')
  $seen = @{}
  $inputStream = [IO.File]::OpenRead($Archive)
  $gzip = New-Object IO.Compression.GZipStream($inputStream, [IO.Compression.CompressionMode]::Decompress)
  try {
    $total = 0L
    while ($true) {
      $header = New-Object byte[] 512
      Read-JoinBlock $gzip $header
      if (@($header | Where-Object { $_ -ne 0 }).Count -eq 0) { break }
      $name = [Text.Encoding]::ASCII.GetString($header, 0, 100).TrimEnd([char]0)
      $prefix = [Text.Encoding]::ASCII.GetString($header, 345, 155).TrimEnd([char]0)
      if ($name -cnotin $expected -or $seen.ContainsKey($name) -or $prefix -ne '' -or $header[156] -notin @(0, 48)) {
        throw 'Unsafe agent archive member.'
      }
      $sizeText = [Text.Encoding]::ASCII.GetString($header, 124, 12).Trim([char]0, [char]32)
      if ($sizeText -notmatch '^[0-7]{1,11}$') { throw 'Invalid archive size.' }
      $size = [Convert]::ToInt64($sizeText, 8)
      $total += $size
      if ($size -gt 64MB -or $total -gt 128MB) { throw 'Agent archive is too large.' }
      $outputStream = [IO.File]::Open((Join-Path $Destination $name), [IO.FileMode]::CreateNew)
      try {
        $remaining = $size
        while ($remaining -gt 0) {
          $buffer = New-Object byte[] ([int][Math]::Min(65536, $remaining))
          Read-JoinBlock $gzip $buffer
          $outputStream.Write($buffer, 0, $buffer.Length)
          $remaining -= $buffer.Length
        }
      } finally { $outputStream.Dispose() }
      $padding = [int]((512 - ($size % 512)) % 512)
      if ($padding -gt 0) { Read-JoinBlock $gzip (New-Object byte[] $padding) }
      $seen[$name] = $true
    }
    if ($seen.Count -ne $expected.Count) { throw 'Incomplete agent archive.' }
  } finally { $gzip.Dispose(); $inputStream.Dispose() }
}

function Get-ManagedAgent([string]$BinFile) {
  Get-CimInstance Win32_Process -Filter "Name='clawctl-agent.exe'" | Where-Object { $_.ExecutablePath -eq $BinFile }
}

# Return a refusal or set the success message. Neither case requests a code.
function Get-JoinEnrollment([string]$Hub, [ref]$AlreadyJoined, [int]$TimeoutSeconds = 30) {
  $invalid = 'Restore the agent configuration before joining.'
  try {
    $configFile = Join-Path $env:APPDATA 'clawctl\agent.json'
    Assert-NoReparsePoint $configFile
    if (-not (Test-Path -LiteralPath $configFile -ErrorAction Stop)) { return }
    $json = [IO.File]::ReadAllText($configFile)
    if ($json -notmatch '^\s*\{') { return $invalid }
    $config = $json | ConvertFrom-Json -ErrorAction Stop
    foreach ($key in 'hub_url','machine_id','agent_token') {
      if ($config.$key -isnot [string] -or [string]::IsNullOrWhiteSpace($config.$key)) { return $invalid }
    }
  } catch { return $invalid }

  $recovery = "Retire the device in that Hub, remove $configFile, and run the join command again."
  if ($config.hub_url.TrimEnd('/') -cne $Hub) { return "This user is enrolled to a different Hub. $recovery" }
  $TaskName = 'clawctl-agent'
  $TaskPath = '\clawctl\'
  $action = ''
  try {
    $task = Get-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath -ErrorAction Stop
  } catch {
    if ($_.CategoryInfo.Category -ne 'ObjectNotFound') {
      return "Check $TaskPath$TaskName in Task Scheduler and run the join command again."
    }
    $task = $null
  }
  if (!$task) {
    $device = 'the device'
    if ($config.machine_id -cmatch '^[A-Za-z0-9-]{1,64}\z') { $device = "device $($config.machine_id)" }
    return "Already enrolled to $Hub without an agent service. Retire $device in that Hub, remove $configFile, and run the join command again."
  }

  $failed = "The agent did not start. Check $TaskPath$TaskName in Task Scheduler and run the join command again."
  try {
    $binFile = Join-Path $env:LOCALAPPDATA 'clawctl\bin\clawctl-agent.exe'
    if (-not (Get-ManagedAgent $binFile)) {
      Start-ScheduledTask -TaskName $TaskName -TaskPath $TaskPath | Out-Null
      $deadline = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
      while (-not (Get-ManagedAgent $binFile)) {
        if ([DateTime]::UtcNow -ge $deadline) { return $failed }
        Start-Sleep -Milliseconds 100
      }
      $action = ' The agent was started.'
    }
  } catch { return $failed }
  $AlreadyJoined.Value = "Already joined to $Hub.$action Check $Hub/readiness"
}

function Get-JoinStartFailure($Failure, [string]$Hub) {
  $generic = 'The Hub did not start this join. No join code was created. Run the join command again.'
  try {
    $response = $Failure.Exception.Response
    if ([int]$response.StatusCode -ne 429) { return $generic }
    $body = if ($Failure.ErrorDetails -and $Failure.ErrorDetails.Message) { $Failure.ErrorDetails.Message }
    elseif ($response.PSObject.Methods['GetResponseStream']) {
      $reader = [IO.StreamReader]::new($response.GetResponseStream())
      try { $reader.ReadToEnd() } finally { $reader.Dispose() }
    } else {
      $response.Content.ReadAsStringAsync().GetAwaiter().GetResult()
    }
    $code = ($body | ConvertFrom-Json -ErrorAction Stop).error
    if ($code -isnot [string]) { return $generic }
  } catch { return $generic }

  $seconds = 60
  try {
    # Both WebHeaderCollection and HttpResponseHeaders expose GetValues.
    $values = @($response.Headers.GetValues('Retry-After'))
    if ($values.Count -eq 1 -and $values[0] -match '^[0-9]+$' -and [int]$values[0] -gt 0) {
      $seconds = [int]$values[0]
    }
  } catch { }
  $wait = if ($seconds -eq 1) { '1 second' }
          elseif ($seconds -lt 120) { "$seconds seconds" }
          else { "$([Math]::Ceiling($seconds / 60)) minutes" }
  if ($code -ceq 'Too Many Requests') {
    return "The Hub is receiving too many join requests from this address. No join code was created. Run the join command again in $wait."
  }
  if ($code -ceq 'JOIN_QUEUE_FULL') {
    return "The Hub's join queue is full. No join code was created. Approve or reject waiting requests at $Hub/machines/join, or run the join command again in $wait."
  }
  return $generic
}

function Get-JoinLifetime($Seconds) {
  if (($Seconds -isnot [int] -and $Seconds -isnot [long]) -or $Seconds -lt 1 -or $Seconds -gt 900) {
    throw 'Invalid join expiry.'
  }
  return [int]$Seconds
}

# Return only a terminal message on failure. Keep the approval off the output stream.
function Wait-JoinApproval($Started, $Timer, $ProxyOptions, [ref]$Approval) {
  $pollBody = @{device_secret = $Started.device_secret} | ConvertTo-Json -Compress
  $expired = "Join code $($Started.join_code) expired. Run the join command again."
  $offline = $false
  $approvalNotice = $false
  while ($Timer.Elapsed.TotalSeconds -lt $Started.expires_in) {
    $left = $Started.expires_in - $Timer.Elapsed.TotalSeconds
    $timeout = [Math]::Max(1, [Math]::Min(30, [int][Math]::Ceiling($left)))
    try {
      $response = Invoke-WebRequest @proxyOptions -UseBasicParsing -Uri "$Hub/v1/join/poll" -Method Post -ContentType 'application/json' -Body $pollBody -TimeoutSec $timeout -MaximumRedirection 0
      $status = [int]$response.StatusCode
      $content = $response.Content
    } catch {
      $status = 0
      $diagnostic = $_.Exception.GetType().Name
      if ($_.Exception.PSObject.Properties['Response'] -and $null -ne $_.Exception.Response) {
        $status = [int]$_.Exception.Response.StatusCode
        if ($status -eq 410) {
          $content = if ($_.ErrorDetails) { $_.ErrorDetails.Message }
          elseif ($_.Exception.Response.PSObject.Methods['GetResponseStream']) {
            # Windows PowerShell can leave the error body on the response stream.
            $reader = [IO.StreamReader]::new($_.Exception.Response.GetResponseStream())
            try { $reader.ReadToEnd() } finally { $reader.Dispose() }
          }
        }
      }
    }
    if ($status -in @(200, 202, 410)) {
      if ($offline) { Write-JoinProgress 'The Hub answered. Waiting for approval.'; $offline = $false }
      if ($status -eq 200) { $Approval.Value = $content | ConvertFrom-Json; return }
      if ($status -eq 410) {
        try { $state = ($content | ConvertFrom-Json).state } catch { return $expired }
        if ($state -eq 'rejected') { return 'The Hub rejected this join request. To ask again, run the join command again.' }
        if ($state -ne 'approval_expired') { return $expired }
        if (-not $approvalNotice) {
          Write-JoinProgress 'Approval expired. Ask the administrator to approve this code again.'
          $approvalNotice = $true
        }
      }
    } else {
      if ($status) { $diagnostic = "HTTP $status" }
      Add-Content -LiteralPath $LogFile -Value ("{0:u} Poll failed: {1}" -f [DateTime]::UtcNow, $diagnostic)
      if ($status -ne 0 -and $status -ne 429 -and ($status -lt 500 -or $status -ge 600)) {
        return 'The Hub could not check this join. Run the join command again.'
      }
      $minutes = [Math]::Ceiling(($Started.expires_in - $Timer.Elapsed.TotalSeconds) / 60)
      if (-not $offline -and $minutes -gt 0) {
        $unit = if ($minutes -eq 1) { 'minute' } else { 'minutes' }
        Write-JoinProgress "The Hub is not answering. Trying again for up to $minutes more $unit."
      }
      $offline = $true
    }
    $left = $Started.expires_in - $Timer.Elapsed.TotalSeconds
    if ($left -gt 0) { Start-Sleep -Seconds ([Math]::Min([double]$Started.poll_seconds, [Math]::Ceiling($left))) }
  }
  if ($offline) { return "The Hub did not answer before join code $($Started.join_code) expired. Run the join command again." }
  return $expired
}

$work = $null
$outcome = $null
$started = $null
$approved = $null
$headers = $null
$step = 'preflight'
try {
  if ($env:OS -ne 'Windows_NT') { throw 'Windows is required.' }
  $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
  $principal = New-Object Security.Principal.WindowsPrincipal($identity)
  if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run PowerShell as Administrator.'
  }
  $uri = [uri]$Hub
  if (-not $uri.IsAbsoluteUri -or $uri.Scheme -ne 'https' -or -not $uri.Host -or $uri.UserInfo -or $uri.Query -or $uri.Fragment -or $uri.AbsolutePath -ne '/' -or $Hub -match '\s') {
    throw 'Provide a public HTTPS Hub URL.'
  }
  $Hub = $Hub.TrimEnd('/')
  $proxyOptions = @{}
  if ($Proxy) {
    $proxyUri = [uri]$Proxy
    if (-not $proxyUri.IsAbsoluteUri -or $proxyUri.Scheme -notin @('http', 'https') -or -not $proxyUri.Host -or $proxyUri.UserInfo -or $proxyUri.Query -or $proxyUri.Fragment -or $Proxy -match '\s') {
      throw 'Provide an absolute HTTP or HTTPS proxy URL without credentials, query or fragment.'
    }
    $env:HTTP_PROXY = $Proxy
    $env:HTTPS_PROXY = $Proxy
    # Windows PowerShell 5.1 web cmdlets also need an explicit proxy.
    $proxyOptions.Proxy = $Proxy
  }
  $arch = switch ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()) {
    'X64' { 'amd64' }
    'Arm64' { 'arm64' }
    default { throw 'Supported architectures are amd64 and arm64.' }
  }
  # Windows PowerShell 5.1 can otherwise select obsolete TLS defaults.
  [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
  Assert-NoReparsePoint $LogFile
  $logParent = Split-Path -Parent ([IO.Path]::GetFullPath($LogFile))
  [void][IO.Directory]::CreateDirectory($logParent)
  if (-not (Test-Path -LiteralPath $LogFile)) { [IO.File]::WriteAllText($LogFile, '') }
  Set-JoinPrivate $LogFile $false
  Write-JoinProgress 'Checking this machine.'
  $work = Join-Path ([IO.Path]::GetTempPath()) ('clawctl-join-' + [guid]::NewGuid().ToString('N'))
  Assert-NoReparsePoint $work
  [void][IO.Directory]::CreateDirectory($work)
  Set-JoinPrivate $work $true
  $alreadyJoined = $null
  $outcome = Get-JoinEnrollment $Hub ([ref]$alreadyJoined)
  if ($outcome) { throw $outcome }
  if ($alreadyJoined) { Write-JoinProgress $alreadyJoined; return }
  $step = 'starting join'
  Write-JoinProgress 'Starting the join.'
  $body = @{hostname = [Environment]::MachineName; os = 'windows'; arch = $arch; user = [Environment]::UserName} | ConvertTo-Json -Compress
  $started = Invoke-RestMethod @proxyOptions -Uri "$Hub/v1/join/start" -Method Post -ContentType 'application/json' -Body $body -TimeoutSec 30 -MaximumRedirection 0
  $timer = [Diagnostics.Stopwatch]::StartNew()
  $started.expires_in = Get-JoinLifetime $started.expires_in
  if ($started.join_code -cnotmatch '^[A-HJ-NP-Z2-9]{4}-[A-HJ-NP-Z2-9]{4}$' -or $started.device_secret -cnotmatch '^[A-Za-z0-9_-]{43}$' -or $started.poll_seconds -lt 1 -or $started.poll_seconds -gt 60) { throw 'Invalid join response.' }
  $expires = [DateTimeOffset]::Parse($started.expires_at)
  Write-JoinProgress "Join code: $($started.join_code)"
  Write-JoinProgress "Open $Hub/machines/join and approve this code. Expires: $($expires.ToString('u'))"
  $step = 'downloading bundle'
  Write-JoinProgress 'Downloading the agent.'
  # Download before poll redemption ends device-secret authority, exactly as join.sh.
  $archive = Join-Path $work 'bundle.tar.gz'
  $headers = @{Authorization = 'Bearer ' + $started.device_secret}
  Invoke-WebRequest @proxyOptions -UseBasicParsing -Uri "$Hub/v1/join/bundle/windows-$arch" -Headers $headers -OutFile $archive -TimeoutSec 120 -MaximumRedirection 0 | Out-Null
  if ((Get-Item -LiteralPath $archive).Length -gt 64MB) { throw 'Agent bundle is too large.' }
  $step = 'waiting for approval'
  Write-JoinProgress 'Waiting for approval.'
  $outcome = Wait-JoinApproval $started $timer $proxyOptions ([ref]$approved)
  if ($outcome) { throw $outcome }
  $step = 'verifying approved bundle'
  Write-JoinProgress 'Checking the approved agent.'
  if ($approved.state -ne 'approved' -or $approved.hub_url -cne $Hub -or $approved.bundle.url -cne "$Hub/v1/join/bundle/windows-$arch" -or $approved.bundle.sha256 -cnotmatch '^[a-f0-9]{64}$' -or [string]::IsNullOrWhiteSpace($approved.enroll_token)) { throw 'Invalid approval response.' }
  if ((Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash.ToLowerInvariant() -cne $approved.bundle.sha256) { throw 'Agent bundle checksum does not match.' }
  $stage = Join-Path $work 'bundle'
  [void][IO.Directory]::CreateDirectory($stage)
  Expand-JoinBundle $archive $stage
  $tokenFile = Join-Path $work 'token'
  [IO.File]::WriteAllText($tokenFile, $approved.enroll_token, (New-Object Text.UTF8Encoding($false)))
  Set-JoinPrivate $tokenFile $false
  $step = 'installing agent'
  Write-JoinProgress 'Installing the agent.'
  $jobs = 'false'
  if ($JobsEnabled) { $jobs = 'true' }
  # One-time enrollment token from approval, never an operator token or argv secret.
  Invoke-JoinInstaller (Join-Path $stage 'install-agent-windows.ps1') $Hub $tokenFile $jobs @($approved.enroll_token, $started.device_secret) $Proxy
  Write-JoinProgress "Joined. jobs_enabled=$jobs. Progress: $Hub/readiness"
} catch {
  # Never serialize exceptions/responses: they may contain device/enrollment secrets.
  $message = "Windows join failed during $step."
  if ($step -eq 'preflight') { $message += ' Run as Administrator with a public HTTPS Hub and writable local log path.' }
  if ($step -eq 'starting join' -and $_.Exception.PSObject.Properties['Response'] -and $null -ne $_.Exception.Response) {
    $message = Get-JoinStartFailure $_ $Hub
  }
  $installerStatus = Get-Variable -Name LASTEXITCODE -Scope Global -ValueOnly -ErrorAction Ignore
  if ($step -eq 'installing agent' -and $installerStatus -eq 24) {
    $message = "The agent is installed and enrolled. The Hub has not confirmed its first report. Check $Hub/readiness"
  }
  if ($outcome) { $message = $outcome }
  if ($work) { Add-Content -LiteralPath $LogFile -Value $message -ErrorAction SilentlyContinue }
  throw $message
} finally {
  $headers = $null; $started = $null; $approved = $null
  if ($work -and (Test-Path -LiteralPath $work)) {
    # Best-effort overwrite and deletion; private ACLs protect files on all paths.
    $secretPath = Join-Path $work 'token'
    if (Test-Path -LiteralPath $secretPath) {
      try {
        $secretLength = [int](Get-Item -LiteralPath $secretPath).Length
        [IO.File]::WriteAllBytes($secretPath, (New-Object byte[] $secretLength))
      } catch { }
    }
    Remove-Item -LiteralPath $work -Recurse -Force
  }
}
