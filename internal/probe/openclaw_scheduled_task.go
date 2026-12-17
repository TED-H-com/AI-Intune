package probe

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// openClawTaskQueryScript reads \clawctl\openclaw-gateway: whether it exists,
// its state, how many actions it has, the first action's program and
// arguments, and when it last ran. The program and arguments come back as
// base64 of their UTF-8, so a quote or a line break in them cannot break the
// report. It reads no other part of the task.
const openClawTaskQueryScript = `$t=Get-ScheduledTask -TaskPath '` + model.OpenClawWindowsTaskFolder +
	`' -TaskName '` + model.OpenClawWindowsTaskName + `' -ErrorAction SilentlyContinue; ` +
	`if($null -eq $t){ 'found=0'; exit 0 }; ` +
	`$i=Get-ScheduledTaskInfo -InputObject $t -ErrorAction SilentlyContinue; $run=$null; if($null -ne $i){ $run=$i.LastRunTime }; ` +
	`if($null -eq $run -or $run -eq [DateTime]::MinValue -or $run.Year -lt 2000){ $stamp='0001-01-01T00:00:00Z' } else { $stamp=$run.ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ') }; ` +
	`$a=@($t.Actions); 'found=1'; 'state='+[int]$t.State; 'actions='+$a.Count; ` +
	`if($a.Count -gt 0){ $e=[Text.Encoding]::UTF8; 'execute='+[Convert]::ToBase64String($e.GetBytes([string]$a[0].Execute)); 'arguments='+[Convert]::ToBase64String($e.GetBytes([string]$a[0].Arguments)) }; ` +
	`'lastrun='+$stamp`

// openClawTaskReport is what openClawTaskQueryScript prints.
type openClawTaskReport struct {
	found     bool
	state     int
	actions   int
	execute   string
	arguments string
	lastRun   time.Time
}

func parseOpenClawTaskReport(stdout string) (openClawTaskReport, error) {
	var r openClawTaskReport
	bad := errors.New("cannot parse the report on the OpenClaw gateway task")
	seen := map[string]bool{}
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || seen[key] {
			return openClawTaskReport{}, bad
		}
		seen[key] = true
		var err error
		switch key {
		case "found":
			switch value {
			case "1":
				r.found = true
			case "0":
			default:
				err = bad
			}
		case "state":
			r.state, err = strconv.Atoi(value)
		case "actions":
			r.actions, err = strconv.Atoi(value)
		case "execute", "arguments":
			var b []byte
			b, err = base64.StdEncoding.DecodeString(value)
			if key == "execute" {
				r.execute = string(b)
			} else {
				r.arguments = string(b)
			}
		case "lastrun":
			var t time.Time
			t, err = time.Parse(time.RFC3339, value)
			if err == nil && t.Year() >= 2000 {
				r.lastRun = t.UTC()
			}
		default:
			err = bad
		}
		if err != nil {
			return openClawTaskReport{}, bad
		}
	}
	if !seen["found"] || (r.found && (!seen["state"] || !seen["actions"])) {
		return openClawTaskReport{}, bad
	}
	return r, nil
}

// openClawTaskState names a Task Scheduler TASK_STATE.
func openClawTaskState(state int) (string, bool) {
	switch state {
	case windowsTaskStateDisabled:
		return model.OpenClawTaskDisabled, true
	case windowsTaskStateQueued:
		return model.OpenClawTaskQueued, true
	case windowsTaskStateReady:
		return model.OpenClawTaskReady, true
	case windowsTaskStateRunning:
		return model.OpenClawTaskRunning, true
	}
	return "", false
}

// openClawWindowsRoot is AI-Intune's OpenClaw folder under home.
func openClawWindowsRoot(home string) string {
	return filepath.Join(home, ".local", "share", "clawctl", "openclaw")
}

// OpenClawWindowsLauncherPath is where the gateway task's launcher lives
// under home: the path the installer fixes in the task's action.
func OpenClawWindowsLauncherPath(home string) string {
	return filepath.Join(openClawWindowsRoot(home), model.OpenClawWindowsLauncherName)
}

// discoverScheduledTaskGateway reads OpenClaw's gateway on Windows: the task
// \clawctl\openclaw-gateway, whether its action is the fixed launcher the
// installer registers, what that launcher runs and the node.exe that runs
// OpenClaw from AI-Intune's folder. Like the other paths, each fact that
// cannot be read leaves its own reason and does not wipe out the others.
func discoverScheduledTaskGateway(ctx context.Context, i *model.OpenClawInstall, deps installDeps) {
	i.Service = model.OpenClawServiceScheduledTask
	task := model.OpenClawWindowsTask
	out, stderr, err := deps.run(ctx, cmdTimeout, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-Command", openClawTaskQueryScript)
	if err != nil {
		i.UnitReason = commandFailure("Get-ScheduledTask "+task, out, stderr, err)
		return
	}
	report, err := parseOpenClawTaskReport(out)
	if err != nil {
		i.UnitReason = err.Error()
		return
	}
	if !report.found {
		i.UnitReason = "no scheduled task " + task + ": the current Agent installer registers it"
		return
	}
	i.UnitFound = true
	i.UnitPath = task
	if state, ok := openClawTaskState(report.state); ok {
		i.TaskState = state
	} else {
		i.UnitReason = fmt.Sprintf("the task reports state %d, which Task Scheduler does not document", report.state)
	}
	if i.TaskState == model.OpenClawTaskRunning && !report.lastRun.IsZero() {
		at := report.lastRun
		i.ActiveEnterAt = &at
	}
	launcher := OpenClawWindowsLauncherPath(deps.home)
	i.UnitManaged = openClawTaskManaged(report, deps.home, deps.systemRoot)

	indexJS := ""
	if !i.UnitManaged {
		i.UnitReason = appendReason(i.UnitReason, "the task's action is not the launcher the Agent installer registers")
		i.RunningDirReason = "the task does not run AI-Intune's launcher, so what it runs is not read"
	} else if argv, err := readOpenClawWindowsLauncher(deps, launcher); err != nil {
		i.RunningDirReason = err.Error()
	} else {
		i.ExecStart = strings.Join(argv, " ")
		i.NodePath = argv[0]
		parsed, err := parseLauncherArgv(argv)
		if err != nil {
			i.RunningDirReason = err.Error()
		} else {
			i.RunningDir = parsed.runningDir
			i.GatewayArgs = parsed.args
			indexJS = parsed.indexJS
			discoverRunningDir(i, deps)
		}
	}
	discoverScheduledTaskProcess(i, deps, indexJS)
	discoverNode(ctx, i, deps)
	discoverWindowsNPM(ctx, i, deps)
}

// openClawTaskManaged says whether the task has the one action the installer
// registers: cmd.exe running the launcher under home.
func openClawTaskManaged(report openClawTaskReport, home, systemRoot string) bool {
	return report.actions == 1 &&
		openClawTaskCommand(report.execute, systemRoot) &&
		strings.EqualFold(report.arguments, model.OpenClawWindowsTaskArguments(OpenClawWindowsLauncherPath(home)))
}

// OpenClawTask is what Task Scheduler says about \clawctl\openclaw-gateway, as
// the Agent's executor needs it between its steps.
type OpenClawTask struct {
	// Found is false when the task does not exist.
	Found bool
	// State is one of the model.OpenClawTask states, or "" when Task
	// Scheduler reports a state it does not document; RawState keeps the
	// number it reported.
	State    string
	RawState int
	// Managed says the task has the one action the installer registers:
	// cmd.exe running the launcher under home.
	Managed bool
}

// OpenClawTaskQueryScript is the Windows PowerShell command the probe runs
// to read the gateway task, so the Agent's executor reads the same facts the
// Hub shows. ParseOpenClawTask reads what it prints.
const OpenClawTaskQueryScript = openClawTaskQueryScript

// ParseOpenClawTask reads what OpenClawTaskQueryScript printed; home and
// systemRoot say what the installer's action looks like on this machine.
func ParseOpenClawTask(stdout, home, systemRoot string) (OpenClawTask, error) {
	report, err := parseOpenClawTaskReport(stdout)
	if err != nil {
		return OpenClawTask{}, err
	}
	task := OpenClawTask{Found: report.found, RawState: report.state}
	if report.found {
		task.State, _ = openClawTaskState(report.state)
		task.Managed = openClawTaskManaged(report, home, systemRoot)
	}
	return task, nil
}

// NodeProcess is one running node.exe and the arguments its command line
// splits into.
type NodeProcess struct {
	PID  int
	Argv []string
}

// NodeCommandLines lists the node.exe processes this user can read the
// command line of. Only Windows has this list; elsewhere it is an error.
func NodeCommandLines() ([]NodeProcess, error) {
	if platformNodeCommandLines == nil {
		return nil, errors.New("this Agent cannot read process command lines on this system")
	}
	procs, err := platformNodeCommandLines()
	if err != nil {
		return nil, err
	}
	out := make([]NodeProcess, 0, len(procs))
	for _, p := range procs {
		out = append(out, NodeProcess{PID: p.pid, Argv: append([]string(nil), p.argv...)})
	}
	return out, nil
}

// TerminateNodeProcess ends the node.exe with this pid only if its command
// line, read again through the handle that ends it, still satisfies match,
// so a pid Windows has since given to another program is left alone. It
// reports whether it ended the process. Only Windows has it.
func TerminateNodeProcess(pid int, match func(argv []string) bool) (bool, error) {
	if platformTerminateNodeProcess == nil {
		return false, errors.New("this Agent cannot end processes by command line on this system")
	}
	return platformTerminateNodeProcess(pid, match)
}

// OpenClawGatewayIndexJS reports whether arg is an OpenClaw dist/index.js
// path, with either kind of separator, and returns the package folder.
func OpenClawGatewayIndexJS(arg string) (string, bool) { return gatewayIndexJS(arg) }

// PathUnderFold says whether path lies inside root, ignoring case as Windows
// does.
func PathUnderFold(path, root string) bool { return pathUnderFold(path, root) }

// openClawTaskCommand says whether execute is cmd.exe as the installer
// registers it, or as Task Scheduler may show it with %SystemRoot% expanded.
func openClawTaskCommand(execute, systemRoot string) bool {
	if strings.EqualFold(execute, model.OpenClawWindowsTaskCommand) {
		return true
	}
	expanded := strings.TrimRight(systemRoot, `\/`) + `\System32\cmd.exe`
	return systemRoot != "" && strings.EqualFold(execute, expanded)
}

// readOpenClawWindowsLauncher reads gateway.cmd back into the command it
// runs. Only a launcher exactly as AI-Intune writes it is read.
func readOpenClawWindowsLauncher(deps installDeps, path string) ([]string, error) {
	f, err := os.Open(deps.fsPath(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("AI-Intune has not written " + model.OpenClawWindowsLauncherName +
			" yet, so the task has nothing to run")
	}
	if err != nil {
		return nil, errors.New("cannot read " + model.OpenClawWindowsLauncherName + ": " + err.Error())
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxUnitFile+1))
	if err != nil {
		return nil, errors.New("cannot read " + model.OpenClawWindowsLauncherName + ": " + err.Error())
	}
	argv, err := model.ParseOpenClawWindowsLauncher(b)
	if err != nil || len(b) > maxUnitFile {
		return nil, errors.New(model.OpenClawWindowsLauncherName + " is not one AI-Intune writes, so what it runs is not read")
	}
	return argv, nil
}

// gatewayIndexJS reports the OpenClaw package folder of a dist/index.js
// argument, with either kind of separator, since Windows paths use
// backslashes.
func gatewayIndexJS(arg string) (string, bool) {
	lower := strings.ToLower(arg)
	for _, suffix := range []string{"/dist/index.js", `\dist\index.js`} {
		if strings.HasSuffix(lower, suffix) {
			return arg[:len(arg)-len(suffix)], true
		}
	}
	return "", false
}

// parseLauncherArgv finds node.exe ...\dist\index.js in the launcher's
// command, the same shape the other paths read.
func parseLauncherArgv(argv []string) (parsedExecStart, error) {
	p := parsedExecStart{raw: strings.Join(argv, " ")}
	if len(argv) > 0 {
		p.nodePath = argv[0]
	}
	for n, arg := range argv {
		if dir, ok := gatewayIndexJS(arg); ok && n > 0 {
			p.indexJS = arg
			p.runningDir = dir
			p.args = append([]string(nil), argv[n+1:]...)
			return p, nil
		}
	}
	return p, errors.New(model.OpenClawWindowsLauncherName + "'s command is not shaped like node.exe ...\\dist\\index.js: " + p.raw)
}

// processCommandLine is one running process and the arguments its command
// line splits into.
type processCommandLine struct {
	pid  int
	argv []string
}

// discoverScheduledTaskProcess finds the gateway's node.exe. Task Scheduler
// reports no process for a task, and the task's own process is cmd.exe, so
// the gateway is the node.exe whose dist\index.js is the launcher's, or else
// one under AI-Intune's OpenClaw folder. One still running after the task
// stopped is reported too, since it still holds the gateway's port.
func discoverScheduledTaskProcess(i *model.OpenClawInstall, deps installDeps, launcherIndexJS string) {
	if deps.commandLines == nil {
		i.ProcessReason = "this Agent cannot read process command lines on this system"
		return
	}
	procs, err := deps.commandLines()
	if err != nil {
		i.ProcessReason = "cannot list node.exe processes: " + err.Error()
		return
	}
	root := openClawWindowsRoot(deps.home)
	found, foundIndex := findGatewayProcess(procs, func(arg string) bool {
		return launcherIndexJS != "" && strings.EqualFold(arg, launcherIndexJS)
	})
	if found == nil {
		found, foundIndex = findGatewayProcess(procs, func(arg string) bool { return pathUnderFold(arg, root) })
	}
	state := i.TaskState
	if state == "" {
		state = "unknown"
	}
	if found == nil {
		if i.TaskState == model.OpenClawTaskRunning {
			i.ProcessReason = "the task is running, but no node.exe runs OpenClaw from " + root
		} else {
			i.ProcessReason = "no node.exe runs OpenClaw from " + root + " (task " + state + ")"
		}
		return
	}
	i.MainPID = found.pid
	i.ProcessIndexJS = foundIndex
	if launcherIndexJS == "" {
		i.ProcessReason = model.OpenClawWindowsLauncherName + " names no ...\\dist\\index.js to compare with"
	} else {
		v := strings.EqualFold(foundIndex, launcherIndexJS)
		i.ProcessMatchesUnit = &v
	}
	if i.TaskState != model.OpenClawTaskRunning {
		i.ProcessReason = appendReason(i.ProcessReason, "a node.exe still runs OpenClaw though the task is "+state)
	}
}

// findGatewayProcess returns the first process with a .../dist/index.js
// argument (after the program itself) that match accepts.
func findGatewayProcess(procs []processCommandLine, match func(string) bool) (*processCommandLine, string) {
	for n := range procs {
		if len(procs[n].argv) < 2 {
			continue
		}
		for _, arg := range procs[n].argv[1:] {
			if _, ok := gatewayIndexJS(arg); ok && match(arg) {
				return &procs[n], arg
			}
		}
	}
	return nil, ""
}

// pathUnderFold says whether path lies inside root, ignoring case as
// Windows does.
func pathUnderFold(path, root string) bool {
	p := strings.ToLower(filepath.Clean(path))
	r := strings.ToLower(filepath.Clean(root))
	return strings.HasPrefix(p, r+string(filepath.Separator))
}

// discoverWindowsNPM reads the npm that comes with the gateway's node.exe.
// On Windows npm is a script that node.exe runs, kept at
// lib\node_modules\npm\bin\npm-cli.js in the Node runtime AI-Intune
// installs, or at node_modules\npm\bin\npm-cli.js next to node.exe in
// Node's own zip.
func discoverWindowsNPM(ctx context.Context, i *model.OpenClawInstall, deps installDeps) {
	if i.NodePath == "" {
		return
	}
	dir := filepath.Dir(i.NodePath)
	candidates := []string{
		filepath.Join(filepath.Dir(dir), "lib", "node_modules", "npm", "bin", "npm-cli.js"),
		filepath.Join(dir, "node_modules", "npm", "bin", "npm-cli.js"),
	}
	var failures []string
	for _, candidate := range candidates {
		if fi, err := os.Stat(deps.fsPath(candidate)); err != nil || fi.IsDir() {
			continue
		}
		out, stderr, err := deps.run(ctx, cmdTimeout, i.NodePath, candidate, "--version")
		if err != nil {
			failures = append(failures, commandFailure(i.NodePath+" "+candidate+" --version", out, stderr, err))
			continue
		}
		if v := strings.TrimSpace(out); v != "" {
			i.NpmPath, i.NpmVersion = candidate, v
			return
		}
		failures = append(failures, candidate+" --version printed nothing")
	}
	reason := "no usable npm-cli.js next to " + i.NodePath + ": tried " + strings.Join(candidates, " and ")
	if len(failures) > 0 {
		reason += "; " + strings.Join(failures, "; ")
	}
	i.NpmReason = reason
}

// discoverWindowsCurrent reads the current pointer file: the Agent makes no
// links on Windows, so current is a small file holding releases\<version>.
func discoverWindowsCurrent(i *model.OpenClawInstall, deps installDeps) {
	release := managedinstall.CurrentPointer(deps.fsPath(filepath.Join(openClawWindowsRoot(deps.home), "current")))
	if release != "" {
		i.CurrentLink = `releases\` + release
	}
}
