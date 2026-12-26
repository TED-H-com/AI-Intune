#Requires -Version 5.1
param([switch]$Json)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

# Acceptance uses the same desktop enumeration in a tight sampling loop.
if (-not ('ConsoleDesktop' -as [type])) {
  Add-Type -TypeDefinition @'
using System;
using System.Collections.Generic;
using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;

public static class ConsoleDesktop {
  [DllImport("shell32.dll", CharSet=CharSet.Unicode)]
  static extern IntPtr CommandLineToArgvW(string text, out int count);
  [DllImport("kernel32.dll")]
  static extern IntPtr LocalFree(IntPtr ptr);
  public static string[] Split(string text) {
    if (String.IsNullOrWhiteSpace(text)) return new string[0];
    int count;
    IntPtr ptr = CommandLineToArgvW(text, out count);
    if (ptr == IntPtr.Zero) return new string[0];
    try {
      string[] values = new string[count];
      for (int i=0; i<count; ++i)
        values[i] = Marshal.PtrToStringUni(Marshal.ReadIntPtr(ptr, i*IntPtr.Size));
      return values;
    } finally { LocalFree(ptr); }
  }
  public class Window {
    public long Handle;
    public uint Owner;
    public string Class;
    public string Title;
  }
  delegate bool Callback(IntPtr h, IntPtr arg);
  [DllImport("user32.dll", SetLastError=true)]
  static extern bool EnumWindows(Callback callback, IntPtr arg);
  [DllImport("user32.dll")]
  static extern bool IsWindowVisible(IntPtr h);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)]
  static extern int GetClassName(IntPtr h, StringBuilder buf, int size);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)]
  static extern int GetWindowText(IntPtr h, StringBuilder buf, int size);
  [DllImport("user32.dll")]
  static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);

  public static Window[] Read() {
    var windows = new List<Window>();
    var buf = new StringBuilder(4096);
    if (!EnumWindows(delegate(IntPtr h, IntPtr arg) {
      if (!IsWindowVisible(h)) return true;
      GetClassName(h, buf, buf.Capacity);
      string cls = buf.ToString();
      if (cls != "ConsoleWindowClass" && cls != "CASCADIA_HOSTING_WINDOW_CLASS") return true;
      uint pid;
      GetWindowThreadProcessId(h, out pid);
      GetWindowText(h, buf, buf.Capacity);
      windows.Add(new Window { Handle=h.ToInt64(), Owner=pid, Class=cls, Title=buf.ToString() });
      return true;
    }, IntPtr.Zero)) throw new Win32Exception();
    return windows.ToArray();
  }
}
'@
}

function Get-Started($ProcessInfo) {
  if ($ProcessInfo.CreationDate) { return $ProcessInfo.CreationDate.ToUniversalTime().ToString('o') }
}

function Get-WindowReport {
  $managed = Join-Path $env:LOCALAPPDATA 'clawctl\bin\clawctl-agent.exe'
  try {
    $task = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-agent' -ErrorAction Stop
    if ($task.Actions[0].Execute) { $managed = [Environment]::ExpandEnvironmentVariables($task.Actions[0].Execute) }
  } catch {}
  $byID = @{}
  $agents = @{}
  foreach ($p in Get-CimInstance Win32_Process) {
    $byID[[uint32]$p.ProcessId] = $p
    if ($p.ExecutablePath -eq $managed) {
      $agents[$p.ProcessId] = [pscustomobject]@{
        ProcessId=$p.ProcessId; Session=$p.SessionId; Started=Get-Started $p; Programs=0
      }
    }
  }
  $chains = @{}
  foreach ($item in $byID.Values) {
    $chain = @()
    $seen = @{}
    $managedChain = 'no'
    for ($p=$item; $null -ne $p -and -not $seen[$p.ProcessId]; $p=$parentProcess) {
      $seen[$p.ProcessId] = $true
      if ($agents.ContainsKey($p.ProcessId)) {
        $managedChain = 'yes'
        if ($p.ProcessId -ne $item.ProcessId) { $agents[$p.ProcessId].Programs++ }
      }
      $chain += "$($p.Name) ($($p.ProcessId))"
      $parentProcess = $byID[[uint32]$p.ParentProcessId]
      if ($parentProcess -and (!$parentProcess.CreationDate -or !$p.CreationDate -or $parentProcess.CreationDate -gt $p.CreationDate)) { break }
    }
    $chains[$item.ProcessId] = @{Names=$chain -join ' <- '; Managed=$managedChain}
  }
  $rows = @(foreach ($window in [ConsoleDesktop]::Read()) {
    $owner = $byID[$window.Owner]
    $row = [pscustomobject]@{
      Class=$window.Class; Handle=$window.Handle; ProcessId=$window.Owner
      Process=$null; Path=$null; Started=$null; Session=$null; ParentChain=$null
      Arguments=0; Files=@(); ManagedAgent='no'
    }
    $values = @()
    if ($owner) {
      $row.Process = $owner.Name
      $row.Path = $owner.ExecutablePath
      $row.Started = Get-Started $owner
      $row.Session = $owner.SessionId
      $row.ParentChain = $chains[$window.Owner].Names
      $row.ManagedAgent = $chains[$window.Owner].Managed
      if ($row.ManagedAgent -eq 'no' -and $window.Class -eq 'CASCADIA_HOSTING_WINDOW_CLASS' -and
          ($agents.Values | Where-Object { $_.Session -eq $row.Session })) { $row.ManagedAgent = 'unknown' }
      $values = @([ConsoleDesktop]::Split($owner.CommandLine) | Select-Object -Skip 1)
      $row.Arguments = $values.Count
    }
    foreach ($value in ($values + @($window.Title) + [ConsoleDesktop]::Split($window.Title))) {
      if ($value -match '^[A-Za-z]:[\\/]' -and [IO.File]::Exists($value) -and $value -notin $row.Files) {
        $row.Files += $value
      }
    }
    $row
  })
  [pscustomobject]@{Agents=@($agents.Values); Windows=$rows}
}

if ($MyInvocation.InvocationName -ne '.') {
  $report = Get-WindowReport
  if ($Json) { ConvertTo-Json -InputObject $report -Depth 5 -Compress }
  else {
    if ($report.Agents.Count) { $report.Agents | Format-List }
    else { 'The agent is not running.' }
    if ($report.Windows.Count) { $report.Windows | Format-List }
    else { 'No console window is open on this desktop.' }
  }
}
