# Scratch probe for MR-23: what Task Scheduler does with S4U tasks on a hosted runner.
$ErrorActionPreference = 'Continue'
$Out = Join-Path $env:RUNNER_TEMP 'probe'
New-Item -ItemType Directory -Force -Path $Out | Out-Null
function Say($m) { Write-Output ("probe {0:HH:mm:ss} {1}" -f (Get-Date), $m) }
wevtutil set-log Microsoft-Windows-TaskScheduler/Operational /enabled:true
$me = [Security.Principal.WindowsIdentity]::GetCurrent()
$admin = (New-Object Security.Principal.WindowsPrincipal($me)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
Say "whoami=$($me.Name) sid=$($me.User.Value) elevated-admin=$admin session=$((Get-Process -Id $PID).SessionId)"
Say "quser:"; (quser 2>&1 | Out-String).Trim() -split "`n" | ForEach-Object { Say "  $_" }
$sched = (Get-CimInstance Win32_Service -Filter "Name='Schedule'")
Say "Schedule service pid=$($sched.ProcessId) state=$($sched.State)"
secedit /export /cfg (Join-Path $Out 'rights-before.inf') /areas USER_RIGHTS | Out-Null
Say ("batch right before: " + ((Select-String -Path (Join-Path $Out 'rights-before.inf') -Pattern 'SeBatchLogonRight').Line))

# Payload: records its own identity and environment, then stays up like the agent.
$payload = Join-Path $Out 'payload.ps1'
@'
param([string]$Out, [string]$Name)
$p = Get-CimInstance Win32_Process -Filter "ProcessId=$PID"
$https = try { (Invoke-WebRequest -UseBasicParsing -Uri https://api.github.com/zen -TimeoutSec 20).StatusCode } catch { "error: $($_.Exception.Message)" }
$profileRead = try { (Get-Item -LiteralPath (Join-Path $env:APPDATA 'mr23-marker.txt')).Length } catch { "error: $($_.Exception.Message)" }
$elev = (New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
$lines = @(
  "user=$([Security.Principal.WindowsIdentity]::GetCurrent().Name)",
  "session=$((Get-Process -Id $PID).SessionId)", "parent=$($p.ParentProcessId)",
  "USERPROFILE=$env:USERPROFILE", "APPDATA=$env:APPDATA", "LOCALAPPDATA=$env:LOCALAPPDATA",
  "TEMP=$env:TEMP", "https=$https", "profile-read=$profileRead", "elevated=$elev",
  "impersonation-level=$([Security.Principal.WindowsIdentity]::GetCurrent().ImpersonationLevel)",
  "authtype=$([Security.Principal.WindowsIdentity]::GetCurrent().AuthenticationType)"
)
Set-Content -LiteralPath (Join-Path $Out "$Name-$PID.txt") -Value $lines
Start-Sleep -Seconds 3600
'@ | Set-Content -LiteralPath $payload
Set-Content -LiteralPath (Join-Path $env:APPDATA 'mr23-marker.txt') -Value 'marker'

$sid = $me.User.Value
$ps = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
function TaskXml([string]$Name, [string]$Logon, [bool]$Repeat, [string]$UserSid) {
  $start = (Get-Date).AddSeconds(-30).ToString('s')
  $rep = ''
  if ($Repeat) { $rep = "<TimeTrigger><StartBoundary>$start</StartBoundary><Enabled>true</Enabled><Repetition><Interval>PT1M</Interval><StopAtDurationEnd>false</StopAtDurationEnd></Repetition></TimeTrigger>" }
  $boot = ''
  if ($Logon -eq 'S4U') { $boot = '<BootTrigger><Enabled>true</Enabled><Delay>PT30S</Delay></BootTrigger>' }
  return @"
<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers>$boot<LogonTrigger><Enabled>true</Enabled><Delay>PT30S</Delay><UserId>$UserSid</UserId></LogonTrigger>$rep</Triggers>
  <Principals><Principal id="Author"><UserId>$UserSid</UserId><LogonType>$Logon</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate><StartWhenAvailable>true</StartWhenAvailable>
    <IdleSettings><StopOnIdleEnd>false</StopOnIdleEnd><RestartOnIdle>false</RestartOnIdle></IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand><Enabled>true</Enabled><Hidden>true</Hidden>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure><Interval>PT1M</Interval><Count>999</Count></RestartOnFailure>
  </Settings>
  <Actions Context="Author"><Exec><Command>$ps</Command><Arguments>-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File "$payload" -Out "$Out" -Name $Name</Arguments></Exec></Actions>
</Task>
"@
}
function TaskPids([string]$Name) {
  @(Get-CimInstance Win32_Process -Filter "Name='powershell.exe'" | Where-Object { $_.CommandLine -like "*-Name $Name" } | ForEach-Object { $_.ProcessId })
}
function Show([string]$Name) {
  $t = Get-ScheduledTask -TaskPath '\mr23\' -TaskName $Name -ErrorAction SilentlyContinue
  if (-not $t) { Say "$Name not registered"; return }
  $i = $t | Get-ScheduledTaskInfo
  Say ("{0} state={1} logon={2} last-result=0x{3:X8} last-run={4} pids={5}" -f $Name, $t.State, $t.Principal.LogonType, $i.LastTaskResult, $i.LastRunTime, ((TaskPids $Name) -join ','))
}
function Reg([string]$Name, [string]$Xml) {
  try { Register-ScheduledTask -TaskPath '\mr23\' -TaskName $Name -Xml $Xml -Force -ErrorAction Stop | Out-Null; Say "$Name registered" }
  catch { Say "$Name register FAILED: $($_.Exception.Message)" }
}

Say '--- Q1 register S4U variants and a legacy InteractiveToken task'
Reg 's4u-restart' (TaskXml 's4u-restart' 'S4U' $false $sid)
Reg 's4u-repeat' (TaskXml 's4u-repeat' 'S4U' $true $sid)
Reg 'legacy' (TaskXml 'legacy' 'InteractiveToken' $false $sid)
foreach ($n in 's4u-restart', 's4u-repeat', 'legacy') {
  try { Start-ScheduledTask -TaskPath '\mr23\' -TaskName $n -ErrorAction Stop; Say "$n started" } catch { Say "$n start FAILED: $($_.Exception.Message)" }
}
Start-Sleep 15
foreach ($n in 's4u-restart', 's4u-repeat', 'legacy') { Show $n }
Get-ChildItem $Out -Filter '*.txt' | ForEach-Object { Say "== $($_.Name)"; Get-Content $_.FullName | ForEach-Object { Say "   $_" } }
secedit /export /cfg (Join-Path $Out 'rights-after.inf') /areas USER_RIGHTS | Out-Null
Say ("batch right after: " + ((Select-String -Path (Join-Path $Out 'rights-after.inf') -Pattern 'SeBatchLogonRight').Line))
(Get-ScheduledTask -TaskPath '\mr23\' -TaskName 's4u-repeat' | Export-ScheduledTask) -split "`n" | Select-String -Pattern 'Trigger|LogonType|Interval|StartBoundary' | ForEach-Object { Say "  xml: $($_.Line.Trim())" }

Say '--- Q4 kill each S4U task process and watch for a restart'
foreach ($n in 's4u-restart', 's4u-repeat') { foreach ($p in (TaskPids $n)) { Stop-Process -Id $p -Force; Say "$n killed pid $p" } }
for ($s = 0; $s -lt 200; $s += 10) {
  Start-Sleep 10
  Say ("t+{0}s s4u-restart={1} s4u-repeat={2}" -f ($s + 10), ((TaskPids 's4u-restart') -join ','), ((TaskPids 's4u-repeat') -join ','))
}
foreach ($n in 's4u-restart', 's4u-repeat') { Show $n }

Say '--- Q7 unregister a running task: does its process survive?'
$before = TaskPids 's4u-repeat'
Unregister-ScheduledTask -TaskPath '\mr23\' -TaskName 's4u-repeat' -Confirm:$false
Start-Sleep 5
Say "s4u-repeat pids before=$($before -join ',') after-unregister=$((TaskPids 's4u-repeat') -join ',')"
Say '--- Q8 Stop-ScheduledTask kills the process?'
Start-ScheduledTask -TaskPath '\mr23\' -TaskName 's4u-restart'; Start-Sleep 5
$before = TaskPids 's4u-restart'
Stop-ScheduledTask -TaskPath '\mr23\' -TaskName 's4u-restart'; Start-Sleep 5
Say "s4u-restart pids before=$($before -join ',') after-stop=$((TaskPids 's4u-restart') -join ',')"
Show 's4u-restart'

Say '--- Q6 standard (non-admin) local user'
$pw = 'Mr23-' + [guid]::NewGuid().ToString('N').Substring(0, 12) + '!a'
net user mr23std $pw /add | Out-Null
$std = (New-Object Security.Principal.NTAccount("$env:COMPUTERNAME\mr23std")).Translate([Security.Principal.SecurityIdentifier]).Value
Say "mr23std sid=$std"
$regScript = Join-Path $Out 'std-register.ps1'
@"
`$ErrorActionPreference = 'Continue'
`$r = @()
`$r += "whoami=`$([Security.Principal.WindowsIdentity]::GetCurrent().Name)"
try { Register-ScheduledTask -TaskPath '\mr23\' -TaskName 'std-self' -Xml (Get-Content -Raw '$Out\std.xml') -Force -ErrorAction Stop | Out-Null; `$r += 'self-register=ok' } catch { `$r += "self-register=FAILED `$(`$_.Exception.Message)" }
try { Start-ScheduledTask -TaskPath '\mr23\' -TaskName 'std-self' -ErrorAction Stop; `$r += 'self-start=ok' } catch { `$r += "self-start=FAILED `$(`$_.Exception.Message)" }
Set-Content -LiteralPath '$Out\std-result.log' -Value `$r
"@ | Set-Content -LiteralPath $regScript
(TaskXml 'std-self' 'S4U' $false $std) | Set-Content -LiteralPath (Join-Path $Out 'std.xml') -Encoding Unicode
icacls $Out /grant "mr23std:(OI)(CI)M" | Out-Null
$cred = New-Object Management.Automation.PSCredential("$env:COMPUTERNAME\mr23std", (ConvertTo-SecureString $pw -AsPlainText -Force))
try {
  $proc = Start-Process -FilePath $ps -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $regScript) -Credential $cred -LoadUserProfile -Wait -PassThru -ErrorAction Stop
  Say "std process exit=$($proc.ExitCode)"
} catch { Say "Start-Process as mr23std FAILED: $($_.Exception.Message)" }
if (Test-Path (Join-Path $Out 'std-result.log')) { Get-Content (Join-Path $Out 'std-result.log') | ForEach-Object { Say "  std: $_" } }
Start-Sleep 15
Show 'std-self'
Say '--- Q6b admin registers the S4U task for the standard user'
Reg 'std-byadmin' (TaskXml 'std-byadmin' 'S4U' $false $std)
try { Start-ScheduledTask -TaskPath '\mr23\' -TaskName 'std-byadmin' -ErrorAction Stop; Say 'std-byadmin started' } catch { Say "std-byadmin start FAILED: $($_.Exception.Message)" }
Start-Sleep 15
Show 'std-byadmin'
secedit /export /cfg (Join-Path $Out 'rights-final.inf') /areas USER_RIGHTS | Out-Null
Say ("batch right final: " + ((Select-String -Path (Join-Path $Out 'rights-final.inf') -Pattern 'SeBatchLogonRight').Line))
Get-ChildItem $Out -Filter 'std-*-*.txt' | ForEach-Object { Say "== $($_.Name)"; Get-Content $_.FullName | ForEach-Object { Say "   $_" } }
Get-WinEvent -LogName 'Microsoft-Windows-TaskScheduler/Operational' -MaxEvents 60 -ErrorAction SilentlyContinue | Where-Object { $_.Message -like '*\mr23\*' } | Select-Object -First 40 | ForEach-Object { Say ("event {0} {1:HH:mm:ss} {2}" -f $_.Id, $_.TimeCreated, (($_.Message -split "`n")[0])) }
Say 'done'
