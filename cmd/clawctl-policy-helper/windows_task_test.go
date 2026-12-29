package main

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func TestEncodePowerShell(t *testing.T) {
	for _, script := range []string{
		"$value = 'one'\r\nWrite-Output \"$value\"\n",
		"Write-Output '\u00e9\U0001f331'",
	} {
		b, err := base64.StdEncoding.DecodeString(encodePowerShell(script))
		if err != nil || len(b)%2 != 0 {
			t.Fatalf("invalid encoding, %d bytes, %v", len(b), err)
		}
		units := make([]uint16, len(b)/2)
		for i := range units {
			units[i] = binary.LittleEndian.Uint16(b[i*2:])
		}
		if got := string(utf16.Decode(units)); got != script {
			t.Fatalf("decoded %q, want %q", got, script)
		}
	}
}

func TestWindowsTask(t *testing.T) {
	const want = `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <URI>\clawctl\clawctl-policy-helper</URI>
    <Description>Apply the assigned AI role</Description>
  </RegistrationInfo>
  <Triggers>
    <BootTrigger>
      <Enabled>true</Enabled>
    </BootTrigger>
    <TimeTrigger>
      <Repetition>
        <Interval>PT1M</Interval>
        <StopAtDurationEnd>false</StopAtDurationEnd>
      </Repetition>
      <StartBoundary>2000-01-01T00:00:00</StartBoundary>
      <Enabled>true</Enabled>
    </TimeTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>S-1-5-18</UserId>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>true</Hidden>
    <ExecutionTimeLimit>PT10M</ExecutionTimeLimit>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>C:\Program Files\clawctl &amp; co\clawctl-policy-helper.exe</Command>
      <Arguments>run</Arguments>
    </Exec>
  </Actions>
</Task>`
	task := helperTaskXML(`C:\Program Files\clawctl & co\clawctl-policy-helper.exe`)
	if task != want {
		t.Fatalf("unexpected task XML\n%s", task)
	}
	const register = `$ErrorActionPreference = 'Stop'
$xml = @'
` + want + `
'@
Register-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-policy-helper' -Xml $xml -Force | Out-Null`
	if got, err := registerTaskScript(task); err != nil || got != register {
		t.Fatalf("register script error %v\n%s", err, got)
	}
	if _, err := registerTaskScript("<Task>\n'@\n</Task>"); err == nil {
		t.Fatal("accepted a here-string terminator")
	}

	const remove = `$ErrorActionPreference = 'Stop'
$task = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-policy-helper' -ErrorAction SilentlyContinue
if ($task) {
  Stop-ScheduledTask -InputObject $task
  Unregister-ScheduledTask -InputObject $task -Confirm:$false
}`
	if removeTaskScript != remove {
		t.Fatalf("unexpected remove script\n%s", removeTaskScript)
	}
	const principal = `$ErrorActionPreference = 'Stop'
$task = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-agent' -ErrorAction SilentlyContinue
if ($task) {
  [string]$task.Principal.UserId
}`
	if agentPrincipalScript != principal {
		t.Fatalf("unexpected principal script\n%s", agentPrincipalScript)
	}
}
