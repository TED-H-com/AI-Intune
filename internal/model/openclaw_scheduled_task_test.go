package model

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestOpenClawWindowsLauncherRoundTrips(t *testing.T) {
	argv := []string{
		`C:\Users\Ann Lee\.local\share\clawctl\node-runtime\releases\24.11.1\bin\node.exe`,
		`C:\Users\Ann Lee\.local\share\clawctl\openclaw\releases\2026.6.1\node_modules\openclaw\dist\index.js`,
		"gateway", "--port", "18789",
	}
	body, err := OpenClawWindowsLauncher(argv)
	if err != nil {
		t.Fatal(err)
	}
	// The launcher runs the gateway again five seconds after it exits, as
	// systemd and launchd do on Linux and macOS.
	want := "@echo off\r\n" + "rem AI-Intune managed OpenClaw launcher v2\r\n" +
		`set "PATH=C:\Users\Ann Lee\.local\share\clawctl\node-runtime\releases\24.11.1\bin;%PATH%"` + "\r\n" +
		":gateway\r\n" +
		`"` + argv[0] + `" "` + argv[1] + `" "gateway" "--port" "18789"` + "\r\n" +
		`"%SystemRoot%\System32\PING.EXE" -n 6 127.0.0.1 >nul` + "\r\n" +
		"goto gateway\r\n"
	if string(body) != want {
		t.Fatalf("launcher =\n%q\nwant\n%q", body, want)
	}
	if !strings.Contains(openClawWindowsLauncherPause, " -n "+strconv.Itoa(OpenClawWindowsGatewayRestartSeconds+1)+" ") {
		t.Fatalf("the pause %q does not wait %d seconds", openClawWindowsLauncherPause, OpenClawWindowsGatewayRestartSeconds)
	}
	got, err := ParseOpenClawWindowsLauncher(body)
	if err != nil || !reflect.DeepEqual(got, argv) {
		t.Fatalf("parse = %q, %v; want %q", got, err, argv)
	}

	// A launcher an older Agent wrote ran the gateway once; it is still
	// read, so the probe and the next job see what it runs.
	v1 := "@echo off\r\n" + "rem AI-Intune managed OpenClaw launcher v1\r\n" +
		`set "PATH=C:\Users\Ann Lee\.local\share\clawctl\node-runtime\releases\24.11.1\bin;%PATH%"` + "\r\n" +
		`"` + argv[0] + `" "` + argv[1] + `" "gateway" "--port" "18789"` + "\r\n"
	got, err = ParseOpenClawWindowsLauncher([]byte(v1))
	if err != nil || !reflect.DeepEqual(got, argv) {
		t.Fatalf("parse v1 = %q, %v; want %q", got, err, argv)
	}
}

func TestOpenClawWindowsLauncherRefusesWhatCmdReadsDifferently(t *testing.T) {
	node := `C:\Node\bin\node.exe`
	for _, argv := range [][]string{
		nil,
		{node},
		{"node.exe", `C:\oc\dist\index.js`},
		{node, `C:\oc\dist\index.js`, ""},
		{node, `C:\oc\dist\index.js`, `--name="x"`},
		{node, `C:\100%\dist\index.js`},
		{node, `C:\oc\dist\index.js`, "a\r\nb"},
	} {
		if body, err := OpenClawWindowsLauncher(argv); err == nil {
			t.Errorf("OpenClawWindowsLauncher(%q) = %q, want an error", argv, body)
		}
	}
}

func TestParseOpenClawWindowsLauncherAcceptsOnlyItsOwnForm(t *testing.T) {
	good, err := OpenClawWindowsLauncher([]string{`C:\Node\bin\node.exe`, `C:\oc\dist\index.js`, "gateway"})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"line feeds only":      strings.ReplaceAll(string(good), "\r\n", "\n"),
		"no header":            strings.Replace(string(good), OpenClawWindowsLauncherHeader, "rem launcher", 1),
		"another PATH":         strings.Replace(string(good), `C:\Node\bin;`, `C:\Other;`, 1),
		"an unquoted argument": strings.Replace(string(good), `"gateway"`, `gateway`, 1),
		"two spaces":           strings.Replace(string(good), `" "gateway"`, `"  "gateway"`, 1),
		"an extra line":        string(good) + "start calc.exe\r\n",
		"another pause":        strings.Replace(string(good), "-n 6", "-n 600", 1),
		"no jump back":         strings.Replace(string(good), "goto gateway\r\n", "rem\r\n", 1),
		"another label":        strings.Replace(string(good), ":gateway\r\n", ":other\r\n", 1),
		"v1 header on v2 body": strings.Replace(string(good), "launcher v2", "launcher v1", 1),
		"no final line break":  strings.TrimSuffix(string(good), "\r\n"),
		"empty":                "",
	} {
		if argv, err := ParseOpenClawWindowsLauncher([]byte(body)); err == nil {
			t.Errorf("%s: parse = %q, want an error", name, argv)
		}
	}
}

func TestOpenClawWindowsTaskArgumentsQuoteTheLauncherForCmd(t *testing.T) {
	got := OpenClawWindowsTaskArguments(`C:\Users\Ann Lee\.local\share\clawctl\openclaw\gateway.cmd`)
	if got != `/d /s /c ""C:\Users\Ann Lee\.local\share\clawctl\openclaw\gateway.cmd""` {
		t.Fatalf("arguments = %s", got)
	}
	for _, state := range []string{OpenClawTaskDisabled, OpenClawTaskQueued, OpenClawTaskReady, OpenClawTaskRunning} {
		if !ValidOpenClawTaskState(state) {
			t.Errorf("%s is not valid", state)
		}
	}
	if ValidOpenClawTaskState("") || ValidOpenClawTaskState("Running") {
		t.Error("an empty or capitalized state is valid")
	}
}
