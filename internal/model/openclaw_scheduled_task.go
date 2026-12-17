package model

import (
	"bytes"
	"errors"
	"strings"
)

// OpenClaw on Windows runs as AI-Intune's own Scheduled Task. The Agent
// installer (ops/install-agent-windows.ps1, which runs elevated) registers
// \clawctl\openclaw-gateway disabled for the Agent's account, with one fixed
// action: cmd.exe running gateway.cmd in AI-Intune's OpenClaw folder. The
// Agent runs with a least-privilege token that may enable, start, end and
// disable that task but may not change its action, so it switches releases by
// rewriting gateway.cmd, which lives in its own folder.

// OpenClawServiceScheduledTask is OpenClawInstall.Service for a gateway that
// Task Scheduler runs as \clawctl\openclaw-gateway (Windows).
const OpenClawServiceScheduledTask = "scheduled_task"

// OpenClawScheduledTaskCapability says a Windows device's Agent can install,
// upgrade and roll back OpenClaw in the installer's task. An older Windows
// Agent has no OpenClaw executor at all, so the Hub must not send it the job.
const OpenClawScheduledTaskCapability = "openclaw_scheduled_task_v1"

const (
	// OpenClawWindowsTaskFolder and OpenClawWindowsTaskName name the task
	// the installer registers, \clawctl\openclaw-gateway.
	OpenClawWindowsTaskFolder = `\clawctl\`
	OpenClawWindowsTaskName   = "openclaw-gateway"
	// OpenClawWindowsTaskCommand is the task's program, as the installer
	// registers it (Task Scheduler expands %SystemRoot% when it runs).
	OpenClawWindowsTaskCommand = `%SystemRoot%\System32\cmd.exe`
	// OpenClawWindowsLauncherName is the launcher file in AI-Intune's
	// OpenClaw folder, %USERPROFILE%\.local\share\clawctl\openclaw.
	OpenClawWindowsLauncherName = "gateway.cmd"
	// OpenClawWindowsLauncherHeader is the second line of every launcher
	// AI-Intune writes.
	OpenClawWindowsLauncherHeader = "rem AI-Intune managed OpenClaw launcher v1"
)

// OpenClawWindowsTask is the task's full path.
const OpenClawWindowsTask = OpenClawWindowsTaskFolder + OpenClawWindowsTaskName

// OpenClaw gateway task states, as OpenClawInstall.TaskState reports them.
// They are Task Scheduler's own states.
const (
	OpenClawTaskDisabled = "disabled"
	OpenClawTaskQueued   = "queued"
	OpenClawTaskReady    = "ready"
	OpenClawTaskRunning  = "running"
)

// ValidOpenClawTaskState says whether state is one of the task states above.
func ValidOpenClawTaskState(state string) bool {
	switch state {
	case OpenClawTaskDisabled, OpenClawTaskQueued, OpenClawTaskReady, OpenClawTaskRunning:
		return true
	}
	return false
}

// OpenClawWindowsTaskArguments are the arguments of the task's action for a
// launcher at launcher: cmd's /s /c with the launcher's path quoted inside
// one more pair of quotes, the form cmd keeps a quoted path in.
func OpenClawWindowsTaskArguments(launcher string) string {
	return `/d /s /c ""` + launcher + `""`
}

// OpenClawWindowsLauncher is the gateway.cmd AI-Intune writes to run argv:
// node.exe, OpenClaw's dist\index.js and the gateway's arguments. It puts
// node.exe's folder first on PATH, as the macOS LaunchAgent does, so what the
// gateway starts finds the same Node. Every argument is quoted, and one cmd
// would read differently inside quotes (a quote, a percent sign, a line
// break) is refused rather than escaped.
func OpenClawWindowsLauncher(argv []string) ([]byte, error) {
	if len(argv) < 2 {
		return nil, errors.New("the launcher needs node.exe and OpenClaw's dist\\index.js")
	}
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		if arg == "" || strings.ContainsAny(arg, "\"%\r\n\x00") {
			return nil, errors.New("a launcher argument is empty or holds a quote, a percent sign or a line break: " + arg)
		}
		quoted[i] = `"` + arg + `"`
	}
	cut := strings.LastIndexAny(argv[0], `\/`)
	if cut <= 0 {
		return nil, errors.New("node.exe's path has no folder: " + argv[0])
	}
	var b bytes.Buffer
	for _, line := range []string{
		"@echo off",
		OpenClawWindowsLauncherHeader,
		`set "PATH=` + argv[0][:cut] + `;%PATH%"`,
		strings.Join(quoted, " "),
	} {
		b.WriteString(line)
		b.WriteString("\r\n")
	}
	return b.Bytes(), nil
}

// ParseOpenClawWindowsLauncher reads a gateway.cmd back into the argv it
// runs. Only a launcher exactly as OpenClawWindowsLauncher writes it is
// accepted: anything else is not AI-Intune's, so nothing is read from it.
func ParseOpenClawWindowsLauncher(body []byte) ([]string, error) {
	notOurs := errors.New("the launcher is not one AI-Intune writes")
	lines := strings.Split(string(body), "\r\n")
	if len(lines) != 5 || lines[4] != "" || lines[1] != OpenClawWindowsLauncherHeader {
		return nil, notOurs
	}
	// The command line is quoted arguments joined by single spaces, and no
	// argument holds a quote, so each one runs from a quote to the next.
	var argv []string
	for rest := lines[3]; rest != ""; {
		inner, ok := strings.CutPrefix(rest, `"`)
		if !ok {
			return nil, notOurs
		}
		arg, after, ok := strings.Cut(inner, `"`)
		if !ok {
			return nil, notOurs
		}
		argv = append(argv, arg)
		if after != "" {
			if after, ok = strings.CutPrefix(after, " "); !ok || after == "" {
				return nil, notOurs
			}
		}
		rest = after
	}
	want, err := OpenClawWindowsLauncher(argv)
	if err != nil || !bytes.Equal(want, body) {
		return nil, notOurs
	}
	return argv, nil
}
