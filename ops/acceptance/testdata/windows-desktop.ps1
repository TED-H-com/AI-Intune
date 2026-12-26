# The interactive task and the harness exchange only counts and session
# numbers. Window titles and command lines must stay out of CI artifacts.
param([string]$Work, [string]$Diagnostic)
$ErrorActionPreference = 'Stop'
trap {
  # Report the failing operation without recording any window data.
  $at = $_.InvocationInfo
  $failure = '{0}:{1} {2} {3}' -f [IO.Path]::GetFileName($at.ScriptName), $at.ScriptLineNumber, $_.Exception.GetType().Name, $_.CategoryInfo.Reason
  [IO.File]::WriteAllText("$Work\sampler-error", $failure)
  exit 1
}
. $Diagnostic
function Test-DesktopPrivacy {
  $scriptPath = Join-Path $Work 'desktop-fixture.ps1'
  $program = Join-Path $PSHOME 'powershell.exe'
  # Console hosts can own the HWND. Include both existing files in its title.
  [IO.File]::WriteAllText($scriptPath, @'
[Console]::Title = '"' + $PSCommandPath + '" "' + $PSHOME + '\powershell.exe" fixture-title'
Wait-Event -SourceIdentifier sample -Timeout 60
'@)
  $child = Start-Process -FilePath $program -ArgumentList ('-NoProfile -ExecutionPolicy Bypass -File "' + $scriptPath + '" -e c2FtcGxl -p fixture-value -u sample:fixture-pass fixture-bare') -PassThru
  try {
    $until = [DateTime]::UtcNow.AddSeconds(18)
    do {
      $raw = & $Diagnostic -Json
      if ($raw -match 'c2FtcGxl|fixture-value|fixture-pass|fixture-bare|fixture-title|"CommandLine"|"Title"') { throw 'Desktop privacy failure' }
      $report = $raw | ConvertFrom-Json
      foreach ($w in $report.Windows) {
        if ($w.Files -contains $scriptPath -and ($w.Files -contains $program -or $w.Path -eq $program)) { return }
      }
      Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $until)
    throw 'Missing desktop fixture files'
  } finally {
    if (!$child.HasExited) { $child.Kill(); $child.WaitForExit() }
    Remove-Item -LiteralPath $scriptPath -Force
  }
}
Test-DesktopPrivacy

$session = (Get-Process -Id $PID).SessionId
$baseline = @{}
foreach ($w in [ConsoleDesktop]::Read()) { $baseline["$($w.Handle)-$($w.Owner)"] = $true }
$index = 0
$samples = 0
$peak = 0
$deadline = [DateTime]::UtcNow.AddMinutes(30)
while ([DateTime]::UtcNow -lt $deadline) {
  $extra = 0
  foreach ($w in [ConsoleDesktop]::Read()) {
    if (-not $baseline.ContainsKey("$($w.Handle)-$($w.Owner)")) { $extra++ }
  }
  $peak = [Math]::Max($peak, $extra)
  $samples++
  if (Test-Path -LiteralPath "$Work\sample-$index") {
    $legacy = $false
    if ($index -in 1,2) {
      $report = (& $Diagnostic -Json) | ConvertFrom-Json
      foreach ($row in $report.Windows) {
        if (-not $baseline.ContainsKey("$($row.Handle)-$($row.ProcessId)") -and
            ($row.ManagedAgent -in @('yes','unknown') -or ($report.Agents | Where-Object { $_.Session -eq $session }))) {
          $legacy = $true
        }
      }
    }
    $state = @{ Legacy = $legacy; Session = $session; Baseline = $baseline.Count; Extra = $extra; Peak = $peak; Samples = $samples }
    [IO.File]::WriteAllText("$Work\report.tmp", ($state | ConvertTo-Json -Compress))
    [IO.File]::Move("$Work\report.tmp", "$Work\report-$index")
    $index++
    $peak = 0
    $samples = 0
  }
  Start-Sleep -Milliseconds 50
}
