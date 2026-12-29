package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(units))
	for i, unit := range units {
		binary.LittleEndian.PutUint16(b[2*i:], unit)
	}
	return base64.StdEncoding.EncodeToString(b)
}

const taskXMLTemplate = `<?xml version="1.0" encoding="UTF-16"?>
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
      <Command>{binary}</Command>
      <Arguments>run</Arguments>
    </Exec>
  </Actions>
</Task>`

func helperTaskXML(binary string) string {
	var escaped strings.Builder
	xml.EscapeText(&escaped, []byte(binary))
	return strings.Replace(taskXMLTemplate, "{binary}", escaped.String(), 1)
}

const registerTaskTemplate = `$ErrorActionPreference = 'Stop'
$xml = @'
%s
'@
Register-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-policy-helper' -Xml $xml -Force | Out-Null`

func registerTaskScript(taskXML string) (string, error) {
	if strings.Contains(taskXML, "'@") {
		return "", errors.New("invalid task XML")
	}
	return fmt.Sprintf(registerTaskTemplate, taskXML), nil
}

const removeTaskScript = `$ErrorActionPreference = 'Stop'
$task = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-policy-helper' -ErrorAction SilentlyContinue
if ($task) {
  Stop-ScheduledTask -InputObject $task
  Unregister-ScheduledTask -InputObject $task -Confirm:$false
}`

const agentPrincipalScript = `$ErrorActionPreference = 'Stop'
$task = Get-ScheduledTask -TaskPath '\clawctl\' -TaskName 'clawctl-agent' -ErrorAction SilentlyContinue
if ($task) {
  [string]$task.Principal.UserId
}`
