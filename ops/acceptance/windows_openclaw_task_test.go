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
			launcher := `D:\a\_temp\work & co\openclaw-task-probe\` + tc.name + ".cmd"
			copy, err := gatewayCopyXML(body, tc.name, testSID, launcher, tc.grant)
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
				Command   string `xml:"Actions>Exec>Command"`
				Arguments string `xml:"Actions>Exec>Arguments"`
			}
			decoder := xml.NewDecoder(strings.NewReader(copy))
			decoder.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
			if err := decoder.Decode(&task); err != nil {
				t.Fatal(err)
			}
			if task.URI != `\clawctl\`+tc.name || task.Enabled || task.Logon != "S4U" || task.User != testSID ||
				len(task.Logons) != 1 || task.Logons[0].User != testSID ||
				task.Command != `%SystemRoot%\System32\cmd.exe` || task.Arguments != `/d /s /c ""`+launcher+`""` {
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
	if _, err := gatewayCopyXML("no template here", gatewayGrantedName, testSID, `C:\x.cmd`, true); err == nil {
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
		Home: `C:\Users\agent\`, Execute: `%SystemRoot%\System32\cmd.exe`,
		Arguments: `/d /s /c ""C:\Users\agent\.local\share\clawctl\openclaw\gateway.cmd""`,
		Triggers:  []string{"MSFT_TaskBootTrigger", "MSFT_TaskLogonTrigger"},
	}
	if got := installed.installerLauncher(); got != `C:\Users\agent\.local\share\clawctl\openclaw\gateway.cmd` {
		t.Fatalf("installerLauncher = %q", got)
	}
	if err := installed.installedDisabled(testSID, installed.installerLauncher()); err != nil {
		t.Fatal(err)
	}
	for name, broken := range map[string]func(*gatewayTask){
		"enabled":         func(g *gatewayTask) { g.Enabled, g.State = true, "Ready" },
		"interactive":     func(g *gatewayTask) { g.Logon = "Interactive" },
		"elevated":        func(g *gatewayTask) { g.RunLevel = "Highest" },
		"other user":      func(g *gatewayTask) { g.User = "S-1-5-18" },
		"no boot":         func(g *gatewayTask) { g.Triggers = g.Triggers[1:] },
		"old placeholder": func(g *gatewayTask) { g.Arguments = "/d /c exit 1" },
		"other launcher":  func(g *gatewayTask) { g.Arguments = `/d /s /c ""C:\Users\other\gateway.cmd""` },
		"other program":   func(g *gatewayTask) { g.Execute = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe` },
		"unquoted":        func(g *gatewayTask) { g.Arguments = `/d /c C:\Users\agent\.local\share\clawctl\openclaw\gateway.cmd` },
		"missing":         func(g *gatewayTask) { g.Found = false },
	} {
		g := installed
		g.Triggers = append([]string(nil), installed.Triggers...)
		broken(&g)
		if err := g.installedDisabled(testSID, installed.installerLauncher()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	enabled := installed
	enabled.Enabled, enabled.State = true, "Ready"
	if err := enabled.launches(installed.installerLauncher()); err != nil {
		t.Fatal(err)
	}
	if err := enabled.installedDisabled(testSID, installed.installerLauncher()); err == nil {
		t.Fatal("an enabled task read as the installer's")
	}
	if got := windowsBase(installed.Execute); got != "cmd.exe" {
		t.Fatalf("windowsBase = %q", got)
	}
}

func TestGatewayProbeRequiresTheAgentsStepsAsTheAgentsUser(t *testing.T) {
	steps := func() []gatewayProbeStep {
		var s []gatewayProbeStep
		for _, name := range gatewayProbeSteps {
			s = append(s, gatewayProbeStep{Step: name, OK: true, Method: "cmdlet"})
		}
		s[5].Detail = "pid=42 session=0 parent=cmd.exe owner=" + testSID
		s[7].Detail = "no stand-in process left after ending the task"
		return s
	}
	if gatewayProbeSteps[1] != gatewayEvidenceStep || gatewayProbeSteps[5] != "running" || gatewayProbeSteps[7] != "stopped" {
		t.Fatalf("steps = %v", gatewayProbeSteps)
	}
	ok := gatewayProbeTask{Name: gatewayTaskName, Steps: steps()}
	if err := ok.allowed(testSID); err != nil {
		t.Fatal(err)
	}

	// What GitHub's Windows runner answered: the agent's token may not
	// register the task's action, which the agent never does, and ending the
	// task leaves the launcher's child running, so the agent ends it itself.
	runner := gatewayProbeTask{Steps: steps()}
	runner.Steps[1] = gatewayProbeStep{Step: gatewayEvidenceStep, Denied: "cmdlet: Access is denied.; com: Access is denied. (Exception from HRESULT: 0x80070005 (E_ACCESSDENIED))"}
	runner.Steps[7].Detail = "ending the task left 1 stand-in process(es), which the account ended itself"
	if err := runner.allowed(testSID); err != nil {
		t.Fatal(err)
	}
	if got := runner.summary(); !strings.Contains(got, "set-action=refused (cmdlet: Access is denied.; com: Access is denied.") ||
		!strings.Contains(got, "running=pid=42 session=0 parent=cmd.exe") || !strings.Contains(got, "stopped=ending the task left 1") {
		t.Fatalf("summary = %q", got)
	}

	com := gatewayProbeTask{Steps: steps()}
	com.Steps[3].Method, com.Steps[3].Denied = "com", "cmdlet: Access is denied."
	if err := com.allowed(testSID); err != nil {
		t.Fatal(err)
	}
	if got := com.summary(); !strings.Contains(got, "enable=com (cmdlet refused: cmdlet: Access is denied.)") {
		t.Fatalf("summary = %q", got)
	}

	for i, name := range []string{"launcher", "enable", "start", "stop", "stopped", "disable"} {
		refused := gatewayProbeTask{Steps: steps()}
		at := map[string]int{"launcher": 2, "enable": 3, "start": 4, "stop": 6, "stopped": 7, "disable": 8}[name]
		refused.Steps[at] = gatewayProbeStep{Step: name, Denied: "cmdlet: Access is denied."}
		if err := refused.allowed(testSID); err == nil || !strings.Contains(err.Error(), name+" was refused") {
			t.Fatalf("case %d %s: error %v", i, name, err)
		}
	}

	for name, detail := range map[string]string{
		"signed-in session": "pid=42 session=1 parent=cmd.exe owner=" + testSID,
		"not the launcher":  "pid=42 session=0 parent=svchost.exe owner=" + testSID,
		"other owner":       "pid=42 session=0 parent=cmd.exe owner=S-1-5-18",
	} {
		other := gatewayProbeTask{Steps: steps()}
		other.Steps[5].Detail = detail
		if err := other.allowed(testSID); err == nil {
			t.Fatalf("%s: stand-in accepted", name)
		}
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
