# Parse without executing platform/install actions, then exercise the real safe
# extractor, redactor and child-process logging. Runs on any host with pwsh.
param([string]$Fixtures)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$tokens = $null
$parseErrors = $null
$ast = [Management.Automation.Language.Parser]::ParseFile((Join-Path $PSScriptRoot 'join.ps1'), [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count -ne 0) { throw 'join.ps1 has PowerShell parse errors.' }
$installerAst = [Management.Automation.Language.Parser]::ParseFile((Join-Path $PSScriptRoot '..\install-agent-windows.ps1'), [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count -ne 0) { throw 'Windows installer has PowerShell parse errors.' }
foreach ($name in @('Read-JoinBlock', 'Expand-JoinBundle', 'Protect-JoinInstallerOutput', 'Invoke-JoinInstaller', 'Write-JoinProgress', 'Wait-JoinApproval', 'Get-JoinLifetime')) {
  $function = $ast.Find({param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $name}, $true)
  if (-not $function) { throw "Missing function $name" }
  Invoke-Expression $function.Extent.Text
}
if ($ast.Find({param($node) $node -is [Management.Automation.Language.ExitStatementAst]}, $true)) { throw 'Join must leave the PowerShell session open.' }
foreach ($invalid in @(0, 901, '5', 1.5, $true, $null)) {
  $rejected = $false
  try { Get-JoinLifetime $invalid | Out-Null } catch { $rejected = $true }
  if (-not $rejected) { throw 'Invalid expires_in accepted.' }
}

function Test-JoinWait($Name, [object[]]$Polls, $Lifetime, $Elapsed, $Notices, $Outcome, $Failures) {
  $Hub = 'https://hub.example.com'
  $LogFile = Join-Path $Fixtures "wait-$Name.log"
  $started = @{join_code='ABCD-2345'; device_secret='fixture'; poll_seconds=5; expires_in=(Get-JoinLifetime $Lifetime)}
  $timer = @{Elapsed=@{TotalSeconds=$Elapsed}}
  $events = [Collections.Generic.List[string]]::new()
  $calls = [Collections.Generic.Queue[object]]::new($Polls)
  $attempts = [Collections.Generic.List[double]]::new()
  function Write-Host($Message) { $events.Add($Message) }
  function Start-Sleep($Seconds) { $timer.Elapsed.TotalSeconds += $Seconds }
  function Invoke-WebRequest {
    $attempts.Add($timer.Elapsed.TotalSeconds)
    if ($calls.Count -eq 0) { return @{StatusCode=404; Content='{}'} }
    $next = $calls.Dequeue()
    if ($next -eq 'offline') { throw 'No connection' }
    if ($next -in @(200, 202)) { return @{StatusCode=$next; Content='{"state":"approved"}'} }
    $state = if ($next -is [string]) { $next } else { 'error' }
    $status = if ($next -is [string]) { 410 } else { $next }
    $exception = [Exception]::new('HTTP error')
    $exception | Add-Member NoteProperty Response @{StatusCode=$status}
    $record = [Management.Automation.ErrorRecord]::new($exception, 'poll', 'InvalidResult', $null)
    $record.ErrorDetails = [Management.Automation.ErrorDetails]::new('{"state":"' + $state + '"}')
    throw $record
  }
  $approved = $null
  $message = Wait-JoinApproval $started $timer @{} ([ref]$approved)
  if ($attempts.Count -ne $Polls.Count) { throw "Unexpected poll count for $Name" }
  for ($i = 0; $i -lt $attempts.Count; $i++) {
    if ($attempts[$i] -ne $Elapsed + $i * $started.poll_seconds) { throw "Incorrect poll interval for $Name" }
  }
  if ($calls.Count -ne 0 -or $message -cne $Outcome -or ($events -join '|') -cne ($Notices -join '|')) { throw "Incorrect wait outcome or notices for $Name" }
  if (-not $Outcome -and $approved.state -ne 'approved') { throw "Missing approval for $Name" }
  if ($Outcome -and $null -ne $approved) { throw "Unexpected approval for $Name" }
  if ($Failures) {
    $log = Get-Content -LiteralPath $LogFile -Raw
    if ($log.Contains('fixture') -or ([regex]::Matches($log, 'Poll failed')).Count -ne $Failures) { throw "Incorrect poll diagnostics for $Name" }
  }
}
$retry = 'The Hub is not answering. Trying again for up to 15 more minutes.'
$online = 'The Hub answered. Waiting for approval.'
$expired = 'Join code ABCD-2345 expired. Run the join command again.'
Test-JoinWait transport @('offline','offline','offline',202,200) 900 0 @($retry,$online) $null 3
Test-JoinWait unavailable @(503,200) 900 0 @($retry,$online) $null 1
Test-JoinWait limited @(429,200) 900 0 @($retry,$online) $null 1
Test-JoinWait offline @('offline','offline') 8 0 @('The Hub is not answering. Trying again for up to 1 more minute.') 'The Hub did not answer before join code ABCD-2345 expired. Run the join command again.' 2
Test-JoinWait missing @(404) 900 0 @() 'The Hub could not check this join. Run the join command again.' 1
Test-JoinWait reapprove @('approval_expired','approval_expired',200) 900 0 @('Approval expired. Ask the administrator to approve this code again.') $null 0
Test-JoinWait rejected @('rejected') 900 0 @() 'The Hub rejected this join request. To ask again, run the join command again.' 0
Test-JoinWait expired @('expired') 900 0 @() $expired 0
Test-JoinWait download @() 1 1 @() $expired 0
Test-JoinWait repeated @(503,202,'offline',200) 900 0 @($retry,$online,$retry,$online) $null 2

# Run the real outer catch in a child so a second console write and a zero
# file exit status are both observable, without Windows preflight or enrollment.
$outer = $ast.EndBlock.Statements | Where-Object { $_ -is [Management.Automation.Language.TryStatementAst] }
$failure = Join-Path $Fixtures 'wait-failure.ps1'
@'
$step = 'waiting for approval'
$work = $null
$outcome = 'Join code ABCD-2345 expired. Run the join command again.'
try { throw $outcome }
'@ + $outer.CatchClauses[0].Extent.Text | Set-Content -LiteralPath $failure
$reported = & {
  $ErrorActionPreference = 'Continue'
  $PSNativeCommandUseErrorActionPreference = $false
  & pwsh -NoProfile -NonInteractive -File $failure 2>&1
} | Out-String
if ($LASTEXITCODE -eq 0 -or ([regex]::Matches($reported, 'ABCD-2345')).Count -ne 1 -or $reported.Contains('Windows join failed')) {
  throw 'File invocation must fail with exactly one wait outcome.'
}
Write-Output 'Windows bootstrap: poll retries, expiry, rejection and approval recovery passed.'
foreach ($name in @('Write-PrivateConfig', 'Restore-AgentConfig', 'Set-AgentConfig', 'Stop-Descendants', 'Restore-Agent', 'Test-GuiImage')) {
  $function = $installerAst.Find({param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq $name}, $true)
  Invoke-Expression $function.Extent.Text
}

# Both PE layouts put the subsystem at the same offset. A DLL, a truncated
# header or a console executable must fail before the installer runs it.
foreach ($magic in @(0x10b, 0x20b)) {
  $image = Join-Path $Fixtures "agent-$magic.exe"
  $header = [byte[]]::new(512)
  $header[0] = 0x4d; $header[1] = 0x5a; $header[60] = 128
  $header[128] = 0x50; $header[129] = 0x45
  $header[148] = 224; $header[150] = 2
  [BitConverter]::GetBytes([uint16]$magic).CopyTo($header, 152)
  $header[220] = 2
  [IO.File]::WriteAllBytes($image, $header)
  if (-not (Test-GuiImage $image)) { throw 'GUI header refused' }
  $header[220] = 3
  [IO.File]::WriteAllBytes($image, $header)
  if (Test-GuiImage $image) { throw 'Console header accepted' }
  $header[220] = 2; $header[151] = 0x20
  [IO.File]::WriteAllBytes($image, $header)
  if (Test-GuiImage $image) { throw 'DLL accepted' }
  [IO.File]::WriteAllBytes($image, $header[0..130])
  if (Test-GuiImage $image) { throw 'Truncated header accepted' }
}

& {
  $stopped = [Collections.Generic.List[int]]::new()
  function Stop-Instance($Instance) { $stopped.Add($Instance.ProcessId) }
  $visited = [Collections.Generic.HashSet[int]]::new()
  $processes = @(
    @{ProcessId=2;ParentProcessId=1;CreationDate=20},
    @{ProcessId=3;ParentProcessId=2;CreationDate=20},
    @{ProcessId=4;ParentProcessId=2;CreationDate=19},
    @{ProcessId=5;ParentProcessId=4;CreationDate=21}
  )
  Stop-Descendants @{ProcessId=1;CreationDate=10}
  if (($stopped -join ',') -ne '3,2') { throw 'Process stop order or PID reuse check failed' }
}

# Exercise first-install cleanup and both stopped task states without using
# the host scheduler. The live installer run covers a running previous task.
foreach ($case in @('unenrolled','enrolled','disabled','ready')) {
  & {
    $calls = [Collections.Generic.List[string]]::new()
    function Stop-ManagedAgent { $calls.Add('stop') }
    function Register-ScheduledTask($TaskName, $TaskPath, $Xml, [switch]$Force) { $calls.Add($Xml) }
    function Disable-ScheduledTask($TaskName, $TaskPath) { $calls.Add('disable') }
    function Start-ScheduledTask { throw 'Stopped task started on restore' }
    function Set-PrivateFile([string]$Path) { $calls.Add('private') }
    $TaskName = 'sample-agent'
    $TaskPath = '\sample\'
    $GatewayCreated = $false
    $Enrolled = $case -eq 'enrolled'
    $WasEnabled = $case -eq 'ready'
    $WasRunning = $false
    $HadBinary = $HadConfig = $case -in @('disabled','ready')
    $SavedTask = if ($HadBinary) { 'export' }
    $BinFile = Join-Path $Fixtures "$case.exe"
    $ConfigFile = Join-Path $Fixtures "$case.json"
    $SavedBinary = Join-Path $Fixtures "$case.saved.exe"
    $SavedConfig = Join-Path $Fixtures "$case.saved.json"
    foreach ($file in @($BinFile, $ConfigFile)) { [IO.File]::WriteAllText($file, 'new') }
    foreach ($file in @($SavedBinary, $SavedConfig)) { [IO.File]::WriteAllText($file, 'previous') }
    Restore-Agent
    if ($HadBinary) {
      if ([IO.File]::ReadAllText($BinFile) -ne 'previous' -or [IO.File]::ReadAllText($ConfigFile) -ne 'previous') { throw 'Prior files missing' }
      $want = if ($WasEnabled) { 'stop,private,export' } else { 'stop,private,export,disable' }
      if (($calls -join ',') -ne $want) { throw 'Stopped task state changed' }
    } elseif ((Test-Path -LiteralPath $BinFile) -or (Test-Path -LiteralPath $ConfigFile) -ne $Enrolled -or ($calls -join ',') -ne 'stop') {
      throw 'Incorrect first-install cleanup'
    }
  }
}
# Stub Windows ACL/reparse operations while exercising config serialization.
function Assert-NoReparsePoint([string]$Path) { }
$script:privateCalls = 0
function Set-PrivateFile([string]$Path) { $script:privateCalls++ }
function Set-JoinPrivate([string]$Path, [bool]$Directory) { }
$configPath = Join-Path $Fixtures 'agent.json'
$original = '{"agent_token":"fixture-token","jobs_enabled":false,"unknown":{"value":1}}'
[IO.File]::WriteAllText($configPath, $original)
Set-AgentConfig $configPath $null ''
if ([IO.File]::ReadAllText($configPath) -cne $original -or $script:privateCalls -ne 0) { throw 'No-proxy config was modified.' }
Set-AgentConfig $configPath $false 'http://proxy.example:8080'
$bytes = [IO.File]::ReadAllBytes($configPath)
if ($bytes.Length -ge 3 -and $bytes[0] -eq 239 -and $bytes[1] -eq 187 -and $bytes[2] -eq 191) { throw 'Config has a UTF-8 BOM.' }
$config = [IO.File]::ReadAllText($configPath) | ConvertFrom-Json
if ($config.proxy_url -ne 'http://proxy.example:8080' -or $config.agent_token -ne 'fixture-token' -or $config.jobs_enabled -ne $false -or $config.unknown.value -ne 1 -or $script:privateCalls -ne 1) { throw 'Proxy config did not preserve fields and private ACL calls.' }
Set-AgentConfig $configPath $true ''
$config = [IO.File]::ReadAllText($configPath) | ConvertFrom-Json
if ($config.proxy_url -ne 'http://proxy.example:8080' -or $config.jobs_enabled -ne $true -or $config.unknown.value -ne 1) { throw 'Reinstall did not preserve proxy and unknown fields.' }
foreach ($mode in @('valid', 'traversal', 'backslash', 'absolute', 'symlink', 'hardlink', 'duplicate', 'missing', 'truncated')) {
  $destination = Join-Path $Fixtures $mode
  [void][IO.Directory]::CreateDirectory($destination)
  $rejected = $false
  try { Expand-JoinBundle (Join-Path $Fixtures "$mode.tar.gz") $destination } catch { $rejected = $true }
  if ($mode -eq 'valid') {
    if ($rejected -or -not (Test-Path -LiteralPath (Join-Path $destination 'clawctl-agent.exe'))) { throw 'Valid bundle did not extract.' }
  } elseif (-not $rejected) { throw "Unsafe archive accepted: $mode" }
}

# Exercise the real redactor with bare literals, regex metacharacters, quoted
# JSON/assignments, mixed case, multiple credentials and useful error context.
$secrets = @('enroll.+[fixture]$value', 'device.*(fixture)^value')
$cases = @(
  'unable to switch the encoding (1,40)',
  "bare $($secrets[0]) and $($secrets[1])",
  'Authorization: Bearer fixture-bearer',
  'BEARER=fixture-bearer-equals',
  'token=fixture-token secret=fixture-secret',
  'enroll_token = "fixture quoted token"; device_secret=''fixture quoted secret''',
  '{"enroll_token":"fixture-json-token","device_secret":"fixture-json-secret"}',
  'access-token=fixture-access-token; client_secret: fixture-client-secret',
  'TOKEN=fixture-upper-token, SECRET=fixture-upper-secret',
  'token="" secret='''''
)
foreach ($text in $cases) {
  $redacted = Protect-JoinInstallerOutput $text $secrets
  foreach ($secret in $secrets) {
    if ($redacted.Contains($secret)) { throw 'Literal credential leaked by redactor.' }
  }
  if ($redacted -match 'fixture') { throw 'Pattern credential leaked by redactor.' }
}
if ((Protect-JoinInstallerOutput $cases[0] @('', $null)) -ne $cases[0]) { throw 'Redactor removed useful diagnostic text.' }

# Invoke the real child-process capture with direct Console stdout/stderr, as
# used by Fail in the installer. Neither stream may escape to the console.
$Installer = Join-Path $Fixtures 'fixture installer.ps1'
@'
if ($args.Count -ne 8 -or $args[0] -ne '--hub' -or $args[1] -ne 'https://hub.example.com' -or $args[2] -ne '--token-file' -or $args[4] -ne '--jobs-enabled' -or $args[5] -ne 'false' -or $args[6] -ne '--proxy' -or $args[7] -ne 'http://proxy.example:8080') { exit 91 }
if ($args[3] -notmatch 'token file$') { exit 92 }
[Console]::WriteLine('stdout encoding diagnostic; bare enroll.+[fixture]$value')
[Console]::Error.WriteLine('stderr unable to switch the encoding; bare device.*(fixture)^value')
Write-Output 'token=fixture-token secret="fixture quoted secret" Authorization: Bearer fixture-bearer'
for ($i = 1; $i -le 15; $i++) { Write-Output "installer diagnostic $i" }
if (Test-Path -LiteralPath (Join-Path $PSScriptRoot 'fail-installer')) { exit 23 }
'@ | Set-Content -LiteralPath $Installer
foreach ($fail in @($false, $true)) {
  if ($fail) { [IO.File]::WriteAllText((Join-Path $Fixtures 'fail-installer'), '') }
  $LogFile = Join-Path $Fixtures "installer-$fail.log"
  $failed = $false
  $console = @()
  try {
    $console = @(Invoke-JoinInstaller $Installer 'https://hub.example.com' (Join-Path $Fixtures 'token file') 'false' $secrets 'http://proxy.example:8080' *>&1)
  } catch {
    $failed = $true
    if ($_.Exception.Message -ne 'Agent installer failed. See the join log for redacted diagnostics.') { throw 'Unexpected installer failure.' }
  }
  if ($failed -ne $fail) { throw "Installer exit status was not preserved: expected failure=$fail, got failure=$failed." }
  if ($console.Count -ne 0) { throw 'Installer output escaped to console.' }
  $log = Get-Content -LiteralPath $LogFile -Raw
  if ($log -match 'fixture|enroll\.\+|device\.\*') { throw 'Credential leaked to installer log.' }
  if ($log -notmatch 'stdout encoding diagnostic' -or $log -notmatch 'stderr unable to switch the encoding') { throw 'Installer output was lost.' }
  if ($log -notmatch '\[REDACTED\]') { throw 'Installer credentials were not redacted.' }
  if ($fail) {
    $tail = ($log -split 'Last redacted output lines:', 2)[1]
    if ($tail -notmatch 'installer diagnostic 15' -or $tail -match 'installer diagnostic 5\r?\n') { throw 'Installer failure tail was not bounded.' }
  } elseif ($log -match 'Agent installer failed') { throw 'Successful installer reported failure.' }
}
Write-Output 'Windows bootstrap: PowerShell parsing, safe extraction, redaction and installer diagnostics passed.'
& (Join-Path $PSScriptRoot "test-recovery.ps1") -Fixtures $Fixtures
