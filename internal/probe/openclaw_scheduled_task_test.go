package probe

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// These tests use POSIX paths so they run on any system; the Windows
// branch builds every path with filepath, as it does on Windows.
const (
	winHome     = "/home/ann"
	winNode     = "/home/ann/.local/share/clawctl/node-runtime/releases/24.11.1/bin/node.exe"
	winNPMCLI   = "/home/ann/.local/share/clawctl/node-runtime/releases/24.11.1/lib/node_modules/npm/bin/npm-cli.js"
	winIndex    = "/home/ann/.local/share/clawctl/openclaw/releases/2026.6.1/node_modules/openclaw/dist/index.js"
	winOldIndex = "/home/ann/.local/share/clawctl/openclaw/releases/2026.5.4/node_modules/openclaw/dist/index.js"
)

func winLauncher() string { return OpenClawWindowsLauncherPath(winHome) }

// taskReport prints what openClawTaskQueryScript would for a task with one
// action.
func taskReport(state int, execute, arguments, lastrun string) string {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	return "found=1\r\nstate=" + strconv.Itoa(state) + "\r\nactions=1\r\nexecute=" + b64(execute) +
		"\r\narguments=" + b64(arguments) + "\r\nlastrun=" + lastrun + "\r\n"
}

func managedTaskReport(state int) string {
	return taskReport(state, model.OpenClawWindowsTaskCommand,
		model.OpenClawWindowsTaskArguments(winLauncher()), "2026-12-17T09:30:00Z")
}

type taskFake struct {
	report    string
	reportErr error
	calls     []string
}

func (f *taskFake) run(_ context.Context, _ time.Duration, name string, args ...string) (string, string, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	switch {
	case name == "powershell.exe":
		if f.reportErr != nil {
			return "", "Access is denied.", f.reportErr
		}
		return f.report, "", nil
	case name == winNode && len(args) == 1 && args[0] == "--version":
		return "v24.11.1\r\n", "", nil
	case name == winNode && len(args) == 2 && args[0] == winNPMCLI && args[1] == "--version":
		return "11.6.2\r\n", "", nil
	}
	return "", "", errors.New("unexpected command " + name + " " + strings.Join(args, " "))
}

// winRoot lays out the Node runtime, OpenClaw's release and, when launcher
// is not nil, gateway.cmd under a fake root.
func winRoot(t *testing.T, launcher []byte) string {
	t.Helper()
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, strings.TrimPrefix(p, "/")) }
	write := func(p string, body []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(at(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at(p), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(winNode, []byte("MZ"))
	write(winNPMCLI, []byte("// npm"))
	write(winIndex, []byte("// openclaw"))
	write(strings.TrimSuffix(winIndex, "/dist/index.js")+"/package.json", []byte(`{"version":"2026.6.1"}`))
	write(winHome+"/.local/share/clawctl/openclaw/current", []byte("releases\\2026.6.1"))
	if launcher != nil {
		write(winLauncher(), launcher)
	}
	return root
}

func launcherFor(t *testing.T, index string) []byte {
	t.Helper()
	b, err := model.OpenClawWindowsLauncher([]string{winNode, index, "gateway", "--port", "18789"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func taskDeps(root string, fake *taskFake, procs []processCommandLine) installDeps {
	return installDeps{
		run:    fake.run,
		home:   winHome,
		fsRoot: root,
		goos:   "windows",
		commandLines: func() ([]processCommandLine, error) {
			return procs, nil
		},
		systemRoot: `C:\Windows`,
	}
}

func gatewayNode(pid int, index string) processCommandLine {
	return processCommandLine{pid: pid, argv: []string{winNode, index, "gateway", "--port", "18789"}}
}

func TestDiscoverScheduledTaskGatewayManagedAndRunning(t *testing.T) {
	root := winRoot(t, launcherFor(t, winIndex))
	fake := &taskFake{report: managedTaskReport(windowsTaskStateRunning)}
	procs := []processCommandLine{
		{pid: 10, argv: []string{winNode, "/home/ann/tools/other.js"}},
		gatewayNode(4242, winIndex),
	}
	i := discoverInstall(context.Background(), taskDeps(root, fake, procs))

	if i.Service != model.OpenClawServiceScheduledTask || !i.UnitFound || !i.UnitManaged {
		t.Fatalf("service/found/managed = %q %v %v (%s)", i.Service, i.UnitFound, i.UnitManaged, i.UnitReason)
	}
	if i.UnitPath != `\clawctl\openclaw-gateway` || i.TaskState != model.OpenClawTaskRunning || i.UnitReason != "" {
		t.Fatalf("path/state/reason = %q %q %q", i.UnitPath, i.TaskState, i.UnitReason)
	}
	if i.ActiveEnterAt == nil || !i.ActiveEnterAt.Equal(time.Date(2026, 12, 17, 9, 30, 0, 0, time.UTC)) {
		t.Fatalf("ActiveEnterAt = %v", i.ActiveEnterAt)
	}
	if i.NodePath != winNode || i.ExecStart != strings.Join([]string{winNode, winIndex, "gateway", "--port", "18789"}, " ") {
		t.Fatalf("node/exec = %q %q", i.NodePath, i.ExecStart)
	}
	if want := strings.TrimSuffix(winIndex, "/dist/index.js"); i.RunningDir != want || !i.RunningDirExists ||
		i.RunningDirVersion != "2026.6.1" || i.RunningDirReason != "" {
		t.Fatalf("running dir = %q exists=%v version=%q reason=%q", i.RunningDir, i.RunningDirExists, i.RunningDirVersion, i.RunningDirReason)
	}
	if strings.Join(i.GatewayArgs, " ") != "gateway --port 18789" {
		t.Fatalf("GatewayArgs = %q", i.GatewayArgs)
	}
	if i.MainPID != 4242 || i.ProcessIndexJS != winIndex || i.ProcessMatchesUnit == nil || !*i.ProcessMatchesUnit || i.ProcessReason != "" {
		t.Fatalf("process = %d %q match=%v (%s)", i.MainPID, i.ProcessIndexJS, i.ProcessMatchesUnit, i.ProcessReason)
	}
	if i.NodeVersion != "v24.11.1" || i.NpmPath != winNPMCLI || i.NpmVersion != "11.6.2" {
		t.Fatalf("node/npm = %q %q %q (%s / %s)", i.NodeVersion, i.NpmPath, i.NpmVersion, i.NodeVersionReason, i.NpmReason)
	}
	if i.CurrentLink != `releases\2026.6.1` {
		t.Fatalf("CurrentLink = %q", i.CurrentLink)
	}
	if i.KillMode != "" || i.NRestarts != nil || len(i.DropInPaths) != 0 {
		t.Fatalf("systemd-only fields were filled: %+v", i)
	}
	if !strings.Contains(fake.calls[0], "Get-ScheduledTask -TaskPath '\\clawctl\\' -TaskName 'openclaw-gateway'") {
		t.Fatalf("first call = %q", fake.calls[0])
	}
	b, _ := json.Marshal(i)
	if !strings.Contains(string(b), `"service":"scheduled_task"`) || !strings.Contains(string(b), `"task_state":"running"`) {
		t.Fatalf("service or task state not in JSON: %s", b)
	}
}

func TestDiscoverScheduledTaskGatewayAsInstalled(t *testing.T) {
	// What the Agent installer leaves: the task registered and disabled,
	// no launcher yet and no OpenClaw folder content.
	root := t.TempDir()
	fake := &taskFake{report: "found=1\r\nstate=1\r\nactions=1\r\nexecute=" +
		base64.StdEncoding.EncodeToString([]byte(model.OpenClawWindowsTaskCommand)) +
		"\r\narguments=" + base64.StdEncoding.EncodeToString([]byte(model.OpenClawWindowsTaskArguments(winLauncher()))) +
		"\r\nlastrun=0001-01-01T00:00:00Z\r\n"}
	i := discoverInstall(context.Background(), taskDeps(root, fake, nil))
	if !i.UnitFound || !i.UnitManaged || i.TaskState != model.OpenClawTaskDisabled || i.ActiveEnterAt != nil {
		t.Fatalf("found/managed/state/at = %v %v %q %v (%s)", i.UnitFound, i.UnitManaged, i.TaskState, i.ActiveEnterAt, i.UnitReason)
	}
	if !strings.Contains(i.RunningDirReason, "has not written gateway.cmd yet") || i.ExecStart != "" || i.NodePath != "" {
		t.Fatalf("launcher = %q %q (%s)", i.ExecStart, i.NodePath, i.RunningDirReason)
	}
	if i.MainPID != 0 || !strings.Contains(i.ProcessReason, "no node.exe runs OpenClaw") || !strings.Contains(i.ProcessReason, "task disabled") {
		t.Fatalf("process = %d (%s)", i.MainPID, i.ProcessReason)
	}
	if i.NodeVersion != "" || i.NpmReason != "" || len(fake.calls) != 1 {
		t.Fatalf("Node was read without a launcher: %q %q calls=%q", i.NodeVersion, i.NpmReason, fake.calls)
	}
}

func TestDiscoverScheduledTaskGatewayNotRegistered(t *testing.T) {
	fake := &taskFake{report: "found=0\r\n"}
	i := discoverInstall(context.Background(), taskDeps(t.TempDir(), fake, nil))
	if i.Service != model.OpenClawServiceScheduledTask || i.UnitFound || i.TaskState != "" ||
		!strings.Contains(i.UnitReason, `no scheduled task \clawctl\openclaw-gateway`) {
		t.Fatalf("not registered read as %+v", i)
	}
}

func TestDiscoverScheduledTaskGatewayQueryFails(t *testing.T) {
	fake := &taskFake{reportErr: errors.New("exit status 1")}
	i := discoverInstall(context.Background(), taskDeps(t.TempDir(), fake, nil))
	if i.UnitFound || !strings.Contains(i.UnitReason, "Get-ScheduledTask") || !strings.Contains(i.UnitReason, "Access is denied") {
		t.Fatalf("failed query read as %+v", i)
	}
}

func TestDiscoverScheduledTaskGatewayChangedActionIsNotOurs(t *testing.T) {
	root := winRoot(t, launcherFor(t, winIndex))
	for name, report := range map[string]string{
		"another program":  taskReport(3, `C:\Tools\run.exe`, model.OpenClawWindowsTaskArguments(winLauncher()), "0001-01-01T00:00:00Z"),
		"another launcher": taskReport(3, model.OpenClawWindowsTaskCommand, model.OpenClawWindowsTaskArguments(`C:\temp\gateway.cmd`), "0001-01-01T00:00:00Z"),
		"a second action":  strings.Replace(managedTaskReport(3), "actions=1", "actions=2", 1),
		"no action at all": "found=1\r\nstate=3\r\nactions=0\r\nlastrun=0001-01-01T00:00:00Z\r\n",
	} {
		i := discoverInstall(context.Background(), taskDeps(root, &taskFake{report: report}, nil))
		if !i.UnitFound || i.UnitManaged || i.ExecStart != "" ||
			!strings.Contains(i.UnitReason, "not the launcher the Agent installer registers") {
			t.Errorf("%s: found/managed/exec = %v %v %q (%s)", name, i.UnitFound, i.UnitManaged, i.ExecStart, i.UnitReason)
		}
	}
}

func TestDiscoverScheduledTaskGatewayAcceptsExpandedSystemRoot(t *testing.T) {
	root := winRoot(t, launcherFor(t, winIndex))
	report := taskReport(3, `c:\windows\system32\CMD.EXE`, model.OpenClawWindowsTaskArguments(winLauncher()), "0001-01-01T00:00:00Z")
	if i := discoverInstall(context.Background(), taskDeps(root, &taskFake{report: report}, nil)); !i.UnitManaged {
		t.Fatalf("an expanded %%SystemRoot%% is still the installer's action: %s", i.UnitReason)
	}
}

func TestDiscoverScheduledTaskGatewayRefusesAnEditedLauncher(t *testing.T) {
	edited := append(launcherFor(t, winIndex), []byte("start calc.exe\r\n")...)
	root := winRoot(t, edited)
	i := discoverInstall(context.Background(), taskDeps(root, &taskFake{report: managedTaskReport(3)}, nil))
	if !i.UnitManaged || i.ExecStart != "" || i.NodePath != "" ||
		!strings.Contains(i.RunningDirReason, "gateway.cmd is not one AI-Intune writes") {
		t.Fatalf("edited launcher read as exec=%q node=%q (%s)", i.ExecStart, i.NodePath, i.RunningDirReason)
	}
}

func TestDiscoverScheduledTaskGatewayNodeLeftAfterTheTaskEnded(t *testing.T) {
	root := winRoot(t, launcherFor(t, winIndex))
	procs := []processCommandLine{gatewayNode(5150, winIndex)}
	i := discoverInstall(context.Background(), taskDeps(root, &taskFake{report: managedTaskReport(windowsTaskStateReady)}, procs))
	if i.TaskState != model.OpenClawTaskReady || i.ActiveEnterAt != nil {
		t.Fatalf("state/at = %q %v", i.TaskState, i.ActiveEnterAt)
	}
	if i.MainPID != 5150 || i.ProcessMatchesUnit == nil || !*i.ProcessMatchesUnit ||
		!strings.Contains(i.ProcessReason, "still runs OpenClaw though the task is ready") {
		t.Fatalf("leftover node = %d match=%v (%s)", i.MainPID, i.ProcessMatchesUnit, i.ProcessReason)
	}
}

func TestDiscoverScheduledTaskGatewayNodeFromAnotherRelease(t *testing.T) {
	root := winRoot(t, launcherFor(t, winIndex))
	procs := []processCommandLine{gatewayNode(6060, winOldIndex)}
	i := discoverInstall(context.Background(), taskDeps(root, &taskFake{report: managedTaskReport(windowsTaskStateRunning)}, procs))
	if i.MainPID != 6060 || i.ProcessIndexJS != winOldIndex || i.ProcessMatchesUnit == nil || *i.ProcessMatchesUnit {
		t.Fatalf("other release = %d %q match=%v (%s)", i.MainPID, i.ProcessIndexJS, i.ProcessMatchesUnit, i.ProcessReason)
	}
}

func TestDiscoverScheduledTaskGatewayRunningWithoutNode(t *testing.T) {
	root := winRoot(t, launcherFor(t, winIndex))
	procs := []processCommandLine{{pid: 7, argv: []string{winNode, "/home/ann/elsewhere/dist/index.js"}}}
	i := discoverInstall(context.Background(), taskDeps(root, &taskFake{report: managedTaskReport(windowsTaskStateRunning)}, procs))
	if i.MainPID != 0 || i.ProcessMatchesUnit != nil || !strings.Contains(i.ProcessReason, "the task is running, but no node.exe runs OpenClaw") {
		t.Fatalf("running without node = %d %v (%s)", i.MainPID, i.ProcessMatchesUnit, i.ProcessReason)
	}
}

func TestDiscoverScheduledTaskGatewayWithoutProcessLister(t *testing.T) {
	root := winRoot(t, launcherFor(t, winIndex))
	deps := taskDeps(root, &taskFake{report: managedTaskReport(4)}, nil)
	deps.commandLines = nil
	if i := discoverInstall(context.Background(), deps); !strings.Contains(i.ProcessReason, "cannot read process command lines") {
		t.Fatalf("ProcessReason = %q", i.ProcessReason)
	}
}

func TestParseOpenClawTaskReportIsStrict(t *testing.T) {
	good := managedTaskReport(4)
	r, err := parseOpenClawTaskReport(good)
	if err != nil || !r.found || r.state != 4 || r.actions != 1 || r.execute != model.OpenClawWindowsTaskCommand {
		t.Fatalf("good report = %+v, %v", r, err)
	}
	for name, out := range map[string]string{
		"empty":         "",
		"no state":      "found=1\r\nactions=1\r\n",
		"no actions":    "found=1\r\nstate=3\r\n",
		"found twice":   "found=0\r\nfound=1\r\n",
		"unknown key":   good + "author=someone\r\n",
		"bad base64":    strings.Replace(good, "execute=", "execute=!!", 1),
		"bad found":     "found=yes\r\n",
		"not key=value": "found=1\r\nRunning\r\n",
	} {
		if r, err := parseOpenClawTaskReport(out); err == nil {
			t.Errorf("%s: parsed %+v", name, r)
		}
	}
}

func TestGatewayIndexJSTakesEitherSeparator(t *testing.T) {
	for arg, want := range map[string]string{
		`C:\Users\ann\.local\share\clawctl\openclaw\releases\1\node_modules\openclaw\dist\index.js`: `C:\Users\ann\.local\share\clawctl\openclaw\releases\1\node_modules\openclaw`,
		`C:\oc\DIST\Index.JS`:   `C:\oc`,
		"/opt/oc/dist/index.js": "/opt/oc",
	} {
		if got, ok := gatewayIndexJS(arg); !ok || got != want {
			t.Errorf("gatewayIndexJS(%q) = %q, %v", arg, got, ok)
		}
	}
	if _, ok := gatewayIndexJS(`C:\oc\dist\main.js`); ok {
		t.Error("main.js read as the gateway")
	}
}
