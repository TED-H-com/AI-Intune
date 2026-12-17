package main

import (
	"encoding/xml"
	"io"
	"os"
	"strings"
	"testing"
)

const testSID = "S-1-5-21-1111111111-2222222222-3333333333-1001"

func TestGatewayCopiesAreTheInstallersTaskForTheProbeAccount(t *testing.T) {
	script, err := os.ReadFile("../install-agent-windows.ps1")
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{string(script), strings.ReplaceAll(string(script), "\n", "\r\n")} {
		for _, tc := range []struct {
			name  string
			grant bool
		}{{gatewayGrantedName, true}, {gatewayControlName, false}} {
			copy, err := gatewayCopyXML(body, tc.name, testSID, tc.grant)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(copy, "@@") || strings.Contains(copy, `\clawctl\openclaw-gateway<`) {
				t.Fatalf("%s keeps a placeholder or the installer's name:\n%s", tc.name, copy)
			}
			var task struct {
				URI     string `xml:"RegistrationInfo>URI"`
				SD      string `xml:"RegistrationInfo>SecurityDescriptor"`
				Enabled bool   `xml:"Settings>Enabled"`
				User    string `xml:"Principals>Principal>UserId"`
				Logon   string `xml:"Principals>Principal>LogonType"`
				Logons  []struct {
					User string `xml:"UserId"`
				} `xml:"Triggers>LogonTrigger"`
			}
			decoder := xml.NewDecoder(strings.NewReader(copy))
			decoder.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
			if err := decoder.Decode(&task); err != nil {
				t.Fatal(err)
			}
			if task.URI != `\clawctl\`+tc.name || task.Enabled || task.Logon != "S4U" || task.User != testSID ||
				len(task.Logons) != 1 || task.Logons[0].User != testSID {
				t.Fatalf("%s task = %+v", tc.name, task)
			}
			wantSD := ""
			if tc.grant {
				wantSD = "D:(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFWFX;;;" + testSID + ")"
			}
			if task.SD != wantSD {
				t.Fatalf("%s security descriptor = %q, want %q", tc.name, task.SD, wantSD)
			}
		}
	}
	if _, err := gatewayCopyXML("no template here", gatewayGrantedName, testSID, true); err == nil {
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
		{sddl: "D:(A;;FRFX;;;" + testSID + ")(A;;FW;;;" + testSID + ")"},
		{sddl: "D:(A;CIIO;FA;;;" + testSID + ")(A;;FR;;;" + testSID + ")", err: "want read, write and run"},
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
	if err := installed.installedDisabled(testSID); err != nil {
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
		if err := g.installedDisabled(testSID); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	changed := installed
	changed.Execute = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	changed.Arguments = gatewayStandInArgs("abc")
	if err := changed.changedByProbe("abc", testSID); err != nil {
		t.Fatal(err)
	}
	if err := changed.changedByProbe("abc", "S-1-5-18"); err == nil {
		t.Fatal("a stand-in for another user accepted")
	}
	if err := changed.changedByProbe("def", testSID); err == nil {
		t.Fatal("another probe's stand-in accepted")
	}
	if err := installed.changedByProbe("abc", testSID); err == nil {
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

func TestSDDLTrusteeReadsTheBuiltInAdministratorAlias(t *testing.T) {
	// What GitHub's Windows runner reported for the installer's task: its
	// account is the machine's built-in Administrator, which SDDL writes LA.
	runner := "S-1-5-21-305700462-3032579219-2959144209-500"
	sddl := "D:(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1201bf;;;LA)(A;ID;0x1f019f;;;BA)(A;ID;0x1f019f;;;SY)(A;ID;FA;;;BA)(A;;FR;;;LA)"
	if rights, err := sddlGrant(sddl, runner); err != nil || rights != "0x1201bf+FR" {
		t.Fatalf("rights %q, error %v", rights, err)
	}
	if _, err := sddlGrant(sddl, testSID); err == nil {
		t.Fatal("LA read as an account that is not the built-in Administrator")
	}
	if !sddlTrustee("LG", "S-1-5-21-1-2-3-501") || sddlTrustee("LA", "S-1-5-32-500") {
		t.Fatal("alias outside the machine's accounts")
	}
}
