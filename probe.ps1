# Scratch probe 2 for MR-23: standard users, the batch logon right, DPAPI under S4U.
$ErrorActionPreference = 'Continue'
wevtutil set-log Microsoft-Windows-TaskScheduler/Operational /enabled:true
$Out = Join-Path $env:RUNNER_TEMP 'probe'
New-Item -ItemType Directory -Force -Path $Out | Out-Null
icacls $Out /grant "*S-1-5-32-545:(OI)(CI)M" | Out-Null
function Say($m) { Write-Output ("probe {0:HH:mm:ss} {1}" -f (Get-Date), $m) }
$ps = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$payload = Join-Path $Out 'payload.ps1'
@'
param([string]$Out, [string]$Name)
Add-Type -AssemblyName System.Security
$dpapi = try { [Text.Encoding]::UTF8.GetString([Security.Cryptography.ProtectedData]::Unprotect([IO.File]::ReadAllBytes((Join-Path $env:APPDATA 'mr23-dpapi.bin')), $null, 'CurrentUser')) } catch { "error: $($_.Exception.Message)" }
$own = try { $t = Get-ScheduledTask -TaskPath '\mr23\' -TaskName $Name -ErrorAction Stop; "state=$($t.State)" } catch { "error: $($_.Exception.Message)" }
$elev = (New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
Set-Content -LiteralPath (Join-Path $Out "$Name-$PID.txt") -Value @("user=$([Security.Principal.WindowsIdentity]::GetCurrent().Name)", "session=$((Get-Process -Id $PID).SessionId)", "APPDATA=$env:APPDATA", "dpapi=$dpapi", "own-task=$own", "elevated=$elev")
Start-Sleep -Seconds 600
'@ | Set-Content -LiteralPath $payload
function TaskXml([string]$Name, [string]$UserSid, [bool]$WithBoot) {
  $bootXml = ''
  if ($WithBoot) { $bootXml = '<BootTrigger><Enabled>true</Enabled><Delay>PT30S</Delay></BootTrigger>' }
  return @"
<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers>$bootXml<LogonTrigger><Enabled>true</Enabled><UserId>$UserSid</UserId></LogonTrigger></Triggers>
  <Principals><Principal id="Author"><UserId>$UserSid</UserId><LogonType>S4U</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>
  <Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><ExecutionTimeLimit>PT0S</ExecutionTimeLimit><Hidden>true</Hidden></Settings>
  <Actions Context="Author"><Exec><Command>$ps</Command><Arguments>-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File "$payload" -Out "$Out" -Name $Name</Arguments></Exec></Actions>
</Task>
"@
}
function Show([string]$Name) {
  $t = Get-ScheduledTask -TaskPath '\mr23\' -TaskName $Name -ErrorAction SilentlyContinue
  if (-not $t) { Say "$Name not registered"; return }
  $i = $t | Get-ScheduledTaskInfo
  Say ("{0} state={1} last-result=0x{2:X8} last-run={3}" -f $Name, $t.State, $i.LastTaskResult, $i.LastRunTime)
}
function Rights([string]$Tag) {
  secedit /export /cfg (Join-Path $Out "rights-$Tag.inf") /areas USER_RIGHTS | Out-Null
  Say ("batch right ${Tag}: " + ((Select-String -Path (Join-Path $Out "rights-$Tag.inf") -Pattern 'SeBatchLogonRight').Line))
}
Add-Type -AssemblyName System.Security

Say '--- admin S4U task reads DPAPI and its own task'
$me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
[IO.File]::WriteAllBytes((Join-Path $env:APPDATA 'mr23-dpapi.bin'), [Security.Cryptography.ProtectedData]::Protect([Text.Encoding]::UTF8.GetBytes('secret-ok'), $null, 'CurrentUser'))
Register-ScheduledTask -TaskPath '\mr23\' -TaskName 'admin' -Xml (TaskXml 'admin' $me $true) -Force | Out-Null
Start-ScheduledTask -TaskPath '\mr23\' -TaskName 'admin'

Say '--- standard user'
Rights 'before'
$pw = ConvertTo-SecureString ('Mr23-' + [guid]::NewGuid().ToString('N').Substring(0, 8) + '!a') -AsPlainText -Force
try { New-LocalUser -Name 'mr23std' -Password $pw -PasswordNeverExpires -ErrorAction Stop | Out-Null; Add-LocalGroupMember -Group 'Users' -Member 'mr23std' -ErrorAction SilentlyContinue; Say 'mr23std created' } catch { Say "New-LocalUser FAILED: $($_.Exception.Message)" }
$std = (New-Object Security.Principal.NTAccount("$env:COMPUTERNAME\mr23std")).Translate([Security.Principal.SecurityIdentifier]).Value
Say "mr23std sid=$std groups=$((Get-LocalGroup | Where-Object { (Get-LocalGroupMember $_ -ErrorAction SilentlyContinue).Name -contains "$env:COMPUTERNAME\mr23std" }).Name -join ',')"
(TaskXml 'std-self' $std $true) | Set-Content -LiteralPath (Join-Path $Out 'std-self.xml') -Encoding Unicode
(TaskXml 'std-self-noboot' $std $false) | Set-Content -LiteralPath (Join-Path $Out 'std-self-noboot.xml') -Encoding Unicode
$regScript = Join-Path $Out 'std-register.ps1'
@'
param([string]$Out)
$r = @("whoami=$([Security.Principal.WindowsIdentity]::GetCurrent().Name)")
foreach ($n in 'std-self', 'std-self-noboot') {
  try { Register-ScheduledTask -TaskPath '\mr23\' -TaskName $n -Xml (Get-Content -Raw (Join-Path $Out "$n.xml")) -Force -ErrorAction Stop | Out-Null; $r += "$n register=ok" } catch { $r += "$n register=FAILED $($_.Exception.Message) hresult=0x$('{0:X8}' -f $_.Exception.HResult)" }
}
$it = '<?xml version="1.0" encoding="UTF-16"?><Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task"><Triggers><LogonTrigger><Enabled>true</Enabled><UserId>' + [Security.Principal.WindowsIdentity]::GetCurrent().User.Value + '</UserId></LogonTrigger></Triggers><Principals><Principal id="Author"><UserId>' + [Security.Principal.WindowsIdentity]::GetCurrent().User.Value + '</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals><Actions Context="Author"><Exec><Command>cmd.exe</Command></Exec></Actions></Task>'
try { Register-ScheduledTask -TaskPath '\mr23\' -TaskName 'std-interactive' -Xml $it -Force -ErrorAction Stop | Out-Null; $r += 'std-interactive register=ok' } catch { $r += "std-interactive register=FAILED $($_.Exception.Message)" }
Set-Content -LiteralPath (Join-Path $Out 'std-result.log') -Value $r
'@ | Set-Content -LiteralPath $regScript
$cred = New-Object Management.Automation.PSCredential("$env:COMPUTERNAME\mr23std", $pw)
try {
  $proc = Start-Process -FilePath $ps -ArgumentList @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $regScript, '-Out', $Out) -Credential $cred -LoadUserProfile -WorkingDirectory $Out -Wait -PassThru -ErrorAction Stop
  Say "std process exit=$($proc.ExitCode)"
} catch { Say "Start-Process as mr23std FAILED: $($_.Exception.Message)" }
if (Test-Path (Join-Path $Out 'std-result.log')) { Get-Content (Join-Path $Out 'std-result.log') | ForEach-Object { Say "  std: $_" } }
Rights 'after-self'

Say '--- admin registers an S4U task for the standard user'
try { Register-ScheduledTask -TaskPath '\mr23\' -TaskName 'std-byadmin' -Xml (TaskXml 'std-byadmin' $std $true) -Force -ErrorAction Stop | Out-Null; Say 'std-byadmin registered' } catch { Say "std-byadmin register FAILED: $($_.Exception.Message)" }
Rights 'after-admin'
foreach ($n in 'std-byadmin', 'std-self', 'std-self-noboot') {
  if (Get-ScheduledTask -TaskPath '\mr23\' -TaskName $n -ErrorAction SilentlyContinue) {
    try { Start-ScheduledTask -TaskPath '\mr23\' -TaskName $n -ErrorAction Stop; Say "$n started" } catch { Say "$n start FAILED: $($_.Exception.Message)" }
  }
}
Start-Sleep 20
foreach ($n in 'admin', 'std-byadmin', 'std-self', 'std-self-noboot') { Show $n }

Say '--- remove the batch right from Administrators and start the admin task again'
$inf = Join-Path $Out 'rights-after-admin.inf'
$line = (Select-String -Path $inf -Pattern '^SeBatchLogonRight').Line
$cut = "[Unicode]`r`nUnicode=yes`r`n[Version]`r`nsignature=`"`$CHICAGO`$`"`r`nRevision=1`r`n[Privilege Rights]`r`nSeBatchLogonRight = *S-1-5-32-551`r`n"
Set-Content -LiteralPath (Join-Path $Out 'cut.inf') -Value $cut -Encoding Unicode
secedit /configure /db (Join-Path $Out 'cut.sdb') /cfg (Join-Path $Out 'cut.inf') /areas USER_RIGHTS | Out-Null
Rights 'cut'
Stop-ScheduledTask -TaskPath '\mr23\' -TaskName 'admin'; Start-Sleep 3
try { Start-ScheduledTask -TaskPath '\mr23\' -TaskName 'admin' -ErrorAction Stop; Say 'admin restarted' } catch { Say "admin restart FAILED: $($_.Exception.Message)" }
Start-Sleep 15
Show 'admin'
Get-ChildItem $Out -Filter '*-*.txt' | ForEach-Object { Say "== $($_.Name)"; Get-Content $_.FullName | ForEach-Object { Say "   $_" } }
Get-WinEvent -LogName 'Microsoft-Windows-TaskScheduler/Operational' -MaxEvents 80 -ErrorAction SilentlyContinue | Where-Object { $_.Message -like '*\mr23\*' -and $_.Id -in 101, 103, 104, 311, 330, 100, 111 } | Select-Object -First 25 | ForEach-Object { Say ("event {0} {1:HH:mm:ss} {2}" -f $_.Id, $_.TimeCreated, (($_.Message -replace "[\r\n]+", ' '))) }
Say 'done'
