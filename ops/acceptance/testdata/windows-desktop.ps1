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
    if ($index -eq 1) {
      $rows = (& $Diagnostic -Json) | ConvertFrom-Json
      foreach ($row in $rows) {
        if ($row.Title -like '*clawctl-acceptance-L1*' -or $row.ManagedAgent -or
            ($row.Class -eq 'CASCADIA_HOSTING_WINDOW_CLASS' -and -not $baseline.ContainsKey("$($row.Handle)-$($row.ProcessId)"))) {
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
