package main

import (
	"encoding/xml"
	"io"
	"os"
	"strings"
	"testing"
)

const testSID = "S-1-5-21-1111111111-2222222222-3333333333-1001"

func TestGatewayControlIsTheInstallersTaskWithoutItsGrant(t *testing.T) {
	script, err := os.ReadFile("../install-agent-windows.ps1")
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{string(script), strings.ReplaceAll(string(script), "\n", "\r\n")} {
		control, err := gatewayControlXML(body)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(control, "SecurityDescriptor") || strings.Contains(control, `\clawctl\openclaw-gateway`) {
			t.Fatalf("control keeps the installer's grant or name:\n%s", control)
		}
		var task struct {
			URI     string `xml:"RegistrationInfo>URI"`
			Enabled bool   `xml:"Settings>Enabled"`
			Logon   string `xml:"Principals>Principal>LogonType"`
		}
		decoder := xml.NewDecoder(strings.NewReader(control))
		decoder.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
		if err := decoder.Decode(&task); err != nil {
			t.Fatal(err)
		}
		if task.URI != `\clawctl\openclaw-probe-default` || task.Enabled || task.Logon != "S4U" {
			t.Fatalf("control task = %+v", task)
		}
	}
	if _, err := gatewayControlXML("no template here"); err == nil {
		t.Fatal("an installer without the template must be refused")
	}
}

func TestGatewayGrantNeedsReadWriteAndRunForTheUser(t *testing.T) {
	for _, tc := range []struct {
		sddl, err string
	}{
		{sddl: "D:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFWFX;;;" + testSID + ")"},
		{sddl: "D:(A;;FA;;;SY)(A;;0x1201bf;;;" + testSID + ")"},
		{sddl: "D:(A;;GRGWGX;;;" + testSID + ")"},
		{sddl: "D:(A;;FA;;;" + testSID + ")"},
		{sddl: "D:(A;;FRFX;;;" + testSID + ")", err: "want read, write and run"},
		{sddl: "D:(A;;FA;;;SY)(A;;FA;;;BA)", err: "grants " + testSID + " nothing"},
		{sddl: "D:(D;;FA;;;" + testSID + ")", err: "nothing"},
		{sddl: "D:(A;;ZZ;;;" + testSID + ")", err: "unknown SDDL right"},
	} {
		rights, err := sddlGrant(tc.sddl, testSID)
		if tc.err == "" && (err != nil || rights == "") {
			t.Errorf("%s: rights %q, error %v", tc.sddl, rights, err)
		}
		if tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%s: error %v, want %q", tc.sddl, err, tc.err)
		}
	}
}

func TestGatewayTaskChecks(t *testing.T) {
	installed := gatewayTask{
		Found: true, State: "Disabled", Logon: "S4U", RunLevel: "Limited", User: testSID, Me: testSID,
		Execute: `%SystemRoot%\System32\cmd.exe`, Arguments: "/d /c exit 1",
		Triggers: []string{"MSFT_TaskBootTrigger", "MSFT_TaskLogonTrigger"},
	}
	if err := installed.installedDisabled(); err != nil {
		t.Fatal(err)
	}
	for name, broken := range map[string]func(*gatewayTask){
		"enabled":     func(g *gatewayTask) { g.Enabled, g.State = true, "Ready" },
		"interactive": func(g *gatewayTask) { g.Logon = "Interactive" },
		"elevated":    func(g *gatewayTask) { g.RunLevel = "Highest" },
		"other user":  func(g *gatewayTask) { g.User = "S-1-5-18" },
		"no boot":     func(g *gatewayTask) { g.Triggers = g.Triggers[1:] },
		"action":      func(g *gatewayTask) { g.Arguments = "/c start evil" },
		"missing":     func(g *gatewayTask) { g.Found = false },
	} {
		g := installed
		g.Triggers = append([]string(nil), installed.Triggers...)
		broken(&g)
		if err := g.installedDisabled(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	changed := installed
	changed.Execute = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	changed.Arguments = "-NoProfile -NonInteractive -Command Start-Sleep -Seconds 300 # clawctl-standin-abc"
	if err := changed.changedByProbe("abc"); err != nil {
		t.Fatal(err)
	}
	if err := changed.changedByProbe(""); err != nil {
		t.Fatal(err)
	}
	if err := changed.changedByProbe("def"); err == nil {
		t.Fatal("another probe's stand-in accepted")
	}
	if err := installed.changedByProbe(""); err == nil {
		t.Fatal("the installer's placeholder read as the agent's change")
	}
	if got := windowsBase(changed.Execute); got != "powershell.exe" {
		t.Fatalf("windowsBase = %q", got)
	}
}

func TestGatewayProbeRequiresEveryStepAsTheAgentsUser(t *testing.T) {
	steps := func() []gatewayProbeStep {
		var s []gatewayProbeStep
		for _, name := range gatewayProbeSteps {
			s = append(s, gatewayProbeStep{Step: name, OK: true, Method: "cmdlet"})
		}
		s[4].Detail = "pid=42 session=0 owner=" + testSID
		return s
	}
	ok := gatewayProbeTask{Name: gatewayTaskName, Steps: steps()}
	if err := ok.allowed(testSID); err != nil {
		t.Fatal(err)
	}

	com := gatewayProbeTask{Steps: steps()}
	com.Steps[1].Method, com.Steps[1].Denied = "com", "cmdlet: Access is denied."
	if err := com.allowed(testSID); err != nil {
		t.Fatal(err)
	}
	if got := com.summary(); !strings.Contains(got, "set-action=com (cmdlet refused: cmdlet: Access is denied.)") ||
		!strings.Contains(got, "running=pid=42 session=0") {
		t.Fatalf("summary = %q", got)
	}

	refused := gatewayProbeTask{Steps: steps()}
	refused.Steps[2] = gatewayProbeStep{Step: "enable", Denied: "cmdlet: Access is denied.; com: Access is denied."}
	if err := refused.allowed(testSID); err == nil || !strings.Contains(err.Error(), "enable was refused") {
		t.Fatalf("error %v", err)
	}
	if got := refused.summary(); !strings.Contains(got, "enable=refused (cmdlet: Access is denied.; com: Access is denied.)") {
		t.Fatalf("summary = %q", got)
	}

	other := gatewayProbeTask{Steps: steps()}
	other.Steps[4].Detail = "pid=42 session=1 owner=" + testSID
	if err := other.allowed(testSID); err == nil {
		t.Fatal("a stand-in in the signed-in session accepted")
	}
	if err := (gatewayProbeTask{Steps: steps()[:3]}).allowed(testSID); err == nil {
		t.Fatal("a short report accepted")
	}
	if got := (gatewayProbeTask{}).summary(); got != "no steps reported" {
		t.Fatalf("summary = %q", got)
	}
}
