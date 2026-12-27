# Exercise installer functions without touching the host's task scheduler.
param([string]$Fixtures)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$source = [IO.File]::ReadAllText((Join-Path $PSScriptRoot '../install-agent-windows.ps1'))
$errorsFound = $null
$tree = [Management.Automation.Language.Parser]::ParseInput($source,[ref]$null,[ref]$errorsFound)
if ($errorsFound.Count) { throw 'Installer parse failure' }
foreach ($fn in $tree.FindAll({param($n) $n -is [Management.Automation.Language.FunctionDefinitionAst]}, $true)) {
  Invoke-Expression $fn.Extent.Text
}
function Set-PrivateFile($Path) {}
$OriginalModules = $env:PSModulePath
$OriginalHttpProxy = $env:HTTP_PROXY
$OriginalHttpsProxy = $env:HTTPS_PROXY
$TaskName = 'sample-agent'
$TaskPath = '\sample\'
# Run the installer's real trap in a child process, including the exit status.
foreach ($case in 'first-readiness','config-only','install-only','first-task') {
  & {
    $dir = [IO.Directory]::CreateDirectory((Join-Path $Fixtures $case)).FullName
    $child = Join-Path $dir 'failed.ps1'
    $prefix = $source.Substring(0, $source.IndexOf('function Enter-InstallLock'))
    [IO.File]::WriteAllText($child, $prefix + @'
$Hub = 'https://hub.example.com'
$HadInstall = $args[0] -eq 'install-only'
$HadConfig = $args[0] -eq 'config-only'
$Step = if ($args[0] -eq 'first-task') { 'scheduled task start' } else { 'Hub readiness' }
$Rollback = $Enrolled = $true
$WasRunning = $SavedTask = $false
$PreviousVersion = 'sample'
$StagedBinary = Join-Path $PSScriptRoot 'stage'
[IO.File]::WriteAllText($StagedBinary, 'sample')
function Restore-Agent { [IO.File]::WriteAllText((Join-Path $PSScriptRoot 'restore'), 'called') }
Fail 'private diagnostic'
'@)
    $output = & {
      $ErrorActionPreference = 'Continue'
      $PSNativeCommandUseErrorActionPreference = $false
      & pwsh -NoProfile -NonInteractive -File $child $case 2>&1
    }
    $status = $LASTEXITCODE
    if (Test-Path (Join-Path $dir 'stage')) { throw 'Failure kept staging files' }
    $restored = Test-Path (Join-Path $dir 'restore')
    if ($case -eq 'first-readiness') {
      if ($status -ne 24 -or $restored -or "$output" -cne 'Install incomplete: Hub readiness. The agent is installed and enrolled. Check https://hub.example.com/readiness') {
        throw "First readiness status $status, restore called $restored"
      }
    } elseif ($status -ne 1 -or !$restored -or "$output" -notlike 'Install failed:*') {
      throw "Wrong rollback for $case"
    }
  }
}

foreach ($case in 'rotation','different','invalid','blank','otherHub') {
  & {
    $SavedConfig = Join-Path $Fixtures "$case.saved"
    $ConfigFile = Join-Path $Fixtures "$case.live"
    $old = '{"machine_id":"sample","hub_url":"https://hub.example","agent_token":"old","jobs_enabled":false,"proxy_url":"http://old.example"}'
    [IO.File]::WriteAllText($SavedConfig,$old)
    [IO.File]::WriteAllText($ConfigFile,$old.Replace('"old"','"rotated"'))
    Set-AgentConfig $ConfigFile $true 'http://new.example'
    $live = [IO.File]::ReadAllText($ConfigFile)
    switch ($case) {
      different { $live = $live.Replace('sample','different') }
      invalid { $live = '{' }
      blank { $live = $live.Replace('rotated','two words') }
      otherHub { $live = $live.Replace('hub.example','other.example') }
    }
    [IO.File]::WriteAllText($ConfigFile,$live)
    Restore-AgentConfig
    $result = [IO.File]::ReadAllText($ConfigFile)
    if ($case -eq 'rotation') {
      $cfg = $result | ConvertFrom-Json
      if ($cfg.agent_token -cne 'rotated' -or $cfg.jobs_enabled -or $cfg.proxy_url -ne 'http://old.example') { throw 'Rotation restore failed' }
    } elseif ($result -cne $old) { throw 'Saved bytes changed' }
  }
}
foreach ($initial in $true,$false) {
  foreach ($stuck in $true,$false) {
    & {
      $calls = [Collections.Generic.List[string]]::new()
      $state = @{Enabled=$initial; Registered=$true}
      function Get-ScheduledTask { @{ Settings=@{Enabled=$initial} } }
      function Disable-ScheduledTask { $state.Enabled=$false; $calls.Add('disable') }
      function Enable-ScheduledTask { $state.Enabled=$true; $calls.Add('enable') }
      function Stop-ScheduledTask { $calls.Add('stop') }
      function Get-CimInstance {}
      function Get-ManagedAgent { if ($stuck) { return 1 }; $calls.Add('gone') }
      function Unregister-ScheduledTask { $state.Registered=$false; $calls.Add('unregister') }
      $failed=$false
      try { Stop-ManagedAgent 0 } catch { $failed=$true }
      if ($stuck) {
        if (!$failed -or !$state.Registered -or $state.Enabled -ne $initial) { throw 'Failed stop lost task state' }
      } elseif ($failed -or ($calls -join ',') -ne 'disable,stop,gone,unregister') { throw 'Unregister before confirmed exit' }
    }
  }
}
foreach ($case in 'first','agent binary','agent config','scheduled task','scheduled task start','running','noTask','idle') {
  & {
    $dir = [IO.Directory]::CreateDirectory((Join-Path $Fixtures $case)).FullName
    $Snapshot = [IO.Directory]::CreateDirectory((Join-Path $dir 'snapshot')).FullName
    $SavedBinary = Join-Path $Snapshot 'agent.exe'
    $SavedConfig = Join-Path $Snapshot 'agent.json'
    $BinFile = Join-Path $dir 'agent.exe'
    $ConfigFile = Join-Path $dir 'agent.json'
    $StagedBinary = Join-Path $dir 'stage'
    $CreatedTokenFile = Join-Path $dir 'private'
    foreach ($file in $SavedBinary,$SavedConfig,$StagedBinary,$CreatedTokenFile) { [IO.File]::WriteAllText($file,'sample') }
    $Rollback=$HadInstall=$HadConfig=$HadBinary=$WasEnabled=$true
    $WasRunning=$case -ne 'idle'
    $GatewayCreated=$false
    $PreviousVersion='sample'
    $SavedTask = if ($case -ne 'noTask') { 'xml' }
    $Step = if ($case -eq 'first') { 'agent stop' } else { 'Hub readiness' }
    $calls = [Collections.Generic.List[string]]::new()
    function Stop-ManagedAgent { $calls.Add('restore') }
    function Copy-Item { if ($case -eq 'agent binary') { throw 'copy' } }
    function Restore-AgentConfig { if ($case -eq 'agent config') { throw 'write' } }
    function Register-ScheduledTask { if ($case -eq 'scheduled task') { throw 'register' }; $calls.Add('register') }
    function Start-ScheduledTask { if ($case -eq 'scheduled task start') { throw 'start' }; $calls.Add('start') }
    function Get-ManagedAgent { $calls.Add('confirmed'); return 1 }
    $line = Finish-Failure
    if ((Test-Path $StagedBinary) -or (Test-Path $CreatedTokenFile)) { throw 'Staging files retained' }
    $expected = 'Install failed: Hub readiness. Previous agent restored: sample.'
    switch ($case) {
      first { $expected='Install failed: agent stop. Previous agent kept: sample. Run this installer again.'; $order='start' }
      running { $order='restore,register,start,confirmed' }
      noTask { $expected+=' The agent is not running. Run this installer again.'; $order='restore' }
      idle { $expected+=' Run this installer again.'; $order='restore,register' }
      default {
        if (!(Test-Path $SavedBinary) -or !(Test-Path $SavedConfig)) { throw 'Failed restore deleted snapshot' }
        if ($line -cne "Install failed: Hub readiness. Restore failed: $case. Previous agent files: $Snapshot. Run this installer again.") { throw "Wrong restore step $case" }
        return
      }
    }
    if ($line -cne $expected -or ($calls -join ',') -ne $order -or (Test-Path $Snapshot)) { throw "Wrong outcome $case" }
  }
}
& {
  $dir = Join-Path $Fixtures ('clawctl-backup-' + [guid]::NewGuid().ToString('N'))
  [void][IO.Directory]::CreateDirectory($dir)
  [void][IO.Directory]::CreateDirectory($dir+'-other')
  Remove-OldSnapshots $Fixtures
  if ((Test-Path $dir) -or !(Test-Path ($dir+'-other'))) { throw 'Backup cleanup mismatch' }
}
foreach ($case in 'same','different','invalid','missing') {
  & {
    function Fail($message,[switch]$Exact) { throw $message }
    $Hub = ConvertTo-AgentHubUrl 'HTTPS://HUB.example'
    $path = Join-Path $Fixtures "$case.enrollment"
    $data = '{"machine_id":"sample","agent_token":"sample","hub_url":"https://Hub.EXAMPLE/"}'
    $expected = 'Check the Hub URL and agent enrollment'
    switch ($case) {
      same { $expected='' }
      different { $data=$data.Replace('Hub','other'); $expected='This device is enrolled with https://other.example. Run this installer again with --hub https://other.example' }
      invalid { $data=$data.Replace('https://','invalid') }
      missing { $data=$data.Replace('machine_id','other') }
    }
    [IO.File]::WriteAllText($path,$data)
    $message=''
    try { $null=Get-Enrollment $path } catch { $message=$_.Exception.Message }
    if ($message -cne $expected -or [IO.File]::ReadAllText($path) -cne $data) { throw "Enrollment mismatch $case" }
  }
}
& {
  $sid = [guid]::NewGuid().ToString('N')
  $scriptPath = Join-Path $Fixtures 'lock.ps1'
  $marker = Join-Path $Fixtures 'state'
  $ready = Join-Path $Fixtures 'holder-ready'
  $body = 'function Exit-InstallLock {' + (Get-Command Exit-InstallLock).Definition + "}`n" +
    'function Enter-InstallLock {' + (Get-Command Enter-InstallLock).Definition + "}`n" +
    'function Clear-InstallFiles {' + (Get-Command Clear-InstallFiles).Definition + "}`n" +
    '$OriginalModules = $env:PSModulePath; $OriginalHttpProxy = $env:HTTP_PROXY; $OriginalHttpsProxy = $env:HTTPS_PROXY' + "`n" +
    '$StagedBinary = $CreatedTokenFile = $Snapshot = $null' + "`n"
  # args: lock name, marker file, then what this run does after it entered.
  [IO.File]::WriteAllText($scriptPath, $body + @'
Enter-InstallLock $args[0]
switch ($args[2]) {
  hold { [IO.File]::WriteAllText($args[1], 'started'); Wait-Event -SourceIdentifier held -Timeout 30 }
  ended { Clear-InstallFiles; [IO.File]::WriteAllText($args[1], 'started'); Wait-Event -SourceIdentifier held -Timeout 30 }
  interrupted { Enter-InstallLock $args[0]; [IO.File]::WriteAllText($args[1], 'started') }
  default { [IO.File]::WriteAllText($args[1], 'started') }
}
'@)
  $refusal = 'Another installer is running on this device. Wait for it to finish and run this installer again.'
  # A session that stays open: while its run is in progress, and after that run ended.
  foreach ($case in 'hold', 'ended') {
    Remove-Item -LiteralPath $ready, $marker -Force -ErrorAction SilentlyContinue
    $holder = Start-Process pwsh -ArgumentList "-NoProfile -File `"$scriptPath`" $sid `"$ready`" $case" -PassThru
    try {
      $until = [DateTime]::UtcNow.AddSeconds(10)
      while (!(Test-Path $ready)) {
        if ($holder.HasExited -or [DateTime]::UtcNow -ge $until) { throw "Lock holder did not start: $case" }
        Start-Sleep -Milliseconds 50
      }
      $out = & pwsh -NoProfile -File $scriptPath $sid $marker 2>&1
      if ($case -eq 'hold') {
        if ($LASTEXITCODE -ne 1 -or (Test-Path $marker) -or "$out" -cne $refusal) { throw 'Concurrent installer accepted' }
      } elseif ($LASTEXITCODE -or !(Test-Path $marker)) { throw 'Finished installer kept the lock' }
    } finally { if (!$holder.HasExited) { $holder.Kill(); $holder.WaitForExit() }; $holder.Dispose() }
  }
  Remove-Item -LiteralPath $marker -Force
  & pwsh -NoProfile -File $scriptPath $sid $marker
  if ($LASTEXITCODE -or !(Test-Path $marker)) { throw 'Installer lock persisted' }
  # One session: the run after an interrupted one enters.
  Remove-Item -LiteralPath $marker -Force
  & pwsh -NoProfile -File $scriptPath $sid $marker interrupted
  if ($LASTEXITCODE -or !(Test-Path $marker)) { throw 'Interrupted installer kept the lock' }
}
