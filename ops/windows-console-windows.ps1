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

function Protect-WindowText([string]$Text) {
  # Do not print shell payloads, credential arguments or URL credentials.
  if ($Text -match '(?i)token|passw|secret|api[_-]?key|credential|authorization|bearer|://[^/ ]+@|[?&][^ ]+=|(?:^|\s)[/-](?:c|k|command|enc\w*)\s') {
    return '[redacted]'
  }
  return $Text
}

function Get-ConsoleWindow {
  $managed = Join-Path $env:LOCALAPPDATA 'clawctl\bin\clawctl-agent.exe'
  $byID = @{}
  foreach ($p in Get-CimInstance Win32_Process) { $byID[[uint32]$p.ProcessId] = $p }
  foreach ($window in [ConsoleDesktop]::Read()) {
    $owner = $byID[$window.Owner]
    $chain = @()
    $agent = $false
    $seen = @{}
    for ($p = $owner; $null -ne $p -and -not $seen[$p.ProcessId]; $p = $parentProcess) {
      $seen[$p.ProcessId] = $true
      if ($p.ExecutablePath -eq $managed) { $agent = $true }
      $chain += "$($p.Name) ($($p.ProcessId))"
      $parentProcess = $byID[[uint32]$p.ParentProcessId]
      if ($null -ne $parentProcess -and $parentProcess.CreationDate -gt $p.CreationDate) { break }
    }
    $row = [pscustomobject]@{
      ManagedAgent = $agent
      Class = $window.Class
      Handle = $window.Handle
      Title = Protect-WindowText $window.Title
      ProcessId = $window.Owner
      Process = $null
      CommandLine = $null
      Started = $null
      Session = $null
      ParentChain = $chain -join ' <- '
    }
    if ($owner) {
      $row.Process = $owner.Name
      $row.CommandLine = Protect-WindowText $owner.CommandLine
      $row.Started = $owner.CreationDate.ToUniversalTime().ToString('o')
      $row.Session = $owner.SessionId
    }
    $row
  }
}

if ($MyInvocation.InvocationName -ne '.') {
  $rows = @(Get-ConsoleWindow)
  if ($Json) { ConvertTo-Json -InputObject $rows -Depth 4 -Compress }
  else { $rows | Format-List }
}
