package probe

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// launchctlPath and plutilPath are absolute, because a LaunchAgent's PATH is
// only /usr/bin:/bin:/usr/sbin:/sbin and these are where macOS keeps them.
const (
	launchctlPath = "/bin/launchctl"
	plutilPath    = "/usr/bin/plutil"
)

// openClawLaunchdPlist is where a per-user LaunchAgent with upstream's label
// lives, for upstream's installer and for AI-Intune alike.
func openClawLaunchdPlist(home string) string {
	return filepath.Join(home, "Library", "LaunchAgents", model.OpenClawLaunchdLabel+".plist")
}

// launchdJob is the part of `launchctl print gui/<uid>/<label>` the probe
// keeps: the plist path, the job state, its program and arguments, and the pid
// launchd reports for it.
type launchdJob struct {
	path      string
	state     string
	program   string
	arguments []string
	pid       int
}

// parseLaunchctlPrint reads the service block `launchctl print` writes. Apple
// documents this output for people, not programs, so the parser keeps to the
// few keys that have read the same for years (path, state, program, pid and
// the arguments block) and ignores everything else.
//
// It never keeps anything from the environment blocks: a gateway's plist can
// carry a token there, and the observation goes to the Hub.
func parseLaunchctlPrint(out string) (launchdJob, bool) {
	var job launchdJob
	depth := 0
	block := ""
	seen := false
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if line == "}" {
			if depth > 0 {
				depth--
			}
			if depth <= 1 {
				block = ""
			}
			continue
		}
		if strings.HasSuffix(line, "= {") {
			depth++
			if depth == 1 {
				seen = true
			}
			if depth == 2 {
				block = strings.TrimSpace(strings.TrimSuffix(line, "= {"))
			}
			continue
		}
		switch {
		case depth == 2 && block == "arguments":
			job.arguments = append(job.arguments, line)
		case depth == 1:
			key, value, ok := strings.Cut(line, " = ")
			if !ok {
				continue
			}
			switch strings.TrimSpace(key) {
			case "path":
				job.path = strings.TrimSpace(value)
			case "state":
				job.state = strings.TrimSpace(value)
			case "program":
				job.program = strings.TrimSpace(value)
			case "pid":
				if n, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && n > 0 {
					job.pid = n
				}
			}
		}
	}
	return job, seen
}

// launchctlNotFound says whether launchctl print failed because the domain
// has no such job, as opposed to failing for another reason.
func launchctlNotFound(stdout, stderr string) bool {
	text := stdout + " " + stderr
	return strings.Contains(text, "Could not find service") || strings.Contains(text, "could not find service")
}

// discoverLaunchdGateway reads OpenClaw's gateway on macOS: the LaunchAgent
// ai.openclaw.gateway in the user's gui domain, whether its plist carries
// AI-Intune's marker, the command it runs and the process launchd reports.
// Like the systemd path, each fact that cannot be read leaves its own reason
// and does not wipe out the others.
func discoverLaunchdGateway(ctx context.Context, i *model.OpenClawInstall, deps installDeps) {
	i.Service = model.OpenClawServiceLaunchd
	plist := openClawLaunchdPlist(deps.home)
	_, plistErr := os.Stat(deps.fsPath(plist))
	plistExists := plistErr == nil

	target := fmt.Sprintf("gui/%d/%s", deps.uid, model.OpenClawLaunchdLabel)
	out, stderr, err := deps.run(ctx, cmdTimeout, launchctlPath, "print", target)
	var job launchdJob
	loaded := false
	switch {
	case err == nil:
		job, loaded = parseLaunchctlPrint(out)
		if !loaded {
			i.UnitReason = "launchctl print " + target + " printed no service block"
		}
	case launchctlNotFound(out, stderr):
		if plistExists {
			i.UnitReason = "launchd has not loaded " + model.OpenClawLaunchdLabel + " in gui/" +
				strconv.Itoa(deps.uid) + ", though " + plist + " exists"
		} else {
			i.UnitReason = "no launchd job " + model.OpenClawLaunchdLabel + " in gui/" +
				strconv.Itoa(deps.uid) + " and no " + plist
		}
	default:
		i.UnitReason = commandFailure(launchctlPath+" print "+target, out, stderr, err)
	}

	if !loaded && !plistExists {
		return
	}
	i.UnitFound = true
	i.UnitPath = plist
	if job.path != "" {
		i.UnitPath = job.path
	}
	i.UnitManaged = managedLaunchdPlist(ctx, deps, i.UnitPath)

	argv := job.arguments
	if len(argv) == 0 && job.program != "" {
		argv = []string{job.program}
	}
	if loaded {
		i.MainPID = job.pid
		i.ExecStart = strings.Join(argv, " ")
		if len(argv) > 0 {
			i.NodePath = argv[0]
		}
		parsed, parseErr := parseGatewayArgv(argv)
		if parseErr != nil {
			i.RunningDirReason = parseErr.Error()
		} else {
			i.RunningDir = parsed.runningDir
			i.GatewayArgs = parsed.args
			discoverRunningDir(i, deps)
		}
		discoverLaunchdProcess(i, deps, parsed.indexJS, job.state)
	} else {
		i.ProcessReason = "launchd has not loaded the job, so no gateway runs from it"
	}
	discoverNode(ctx, i, deps)
	discoverNPM(ctx, i, deps)
}

// parseGatewayArgv finds node .../dist/index.js in a launchd job's program
// arguments, the same shape parseGatewayExecStart reads from systemd.
func parseGatewayArgv(argv []string) (parsedExecStart, error) {
	p := parsedExecStart{raw: strings.Join(argv, " ")}
	if len(argv) == 0 {
		return p, errors.New("the launchd job has no program arguments")
	}
	p.nodePath = argv[0]
	for i, arg := range argv {
		if strings.HasSuffix(arg, "/dist/index.js") {
			p.indexJS = arg
			p.runningDir = strings.TrimSuffix(arg, "/dist/index.js")
			p.args = append([]string(nil), argv[i+1:]...)
			return p, nil
		}
	}
	return p, fmt.Errorf("the launchd job's arguments are not shaped like node .../dist/index.js: %s", p.raw)
}

// managedLaunchdPlist says whether the plist carries AI-Intune's marker. It
// asks plutil for that one key, so the probe never reads the plist's other
// environment entries. A plist plutil cannot read counts as not managed, so
// the Hub treats the job as the user's own.
func managedLaunchdPlist(ctx context.Context, deps installDeps, path string) bool {
	out, _, err := deps.run(ctx, cmdTimeout, plutilPath, "-extract",
		"EnvironmentVariables."+model.OpenClawLaunchdMarkerKey, "raw", "-o", "-", path)
	return err == nil && strings.TrimSpace(out) == model.OpenClawLaunchdMarker
}

// discoverLaunchdProcess checks that the process launchd reports runs the
// same OpenClaw its job names, from the process's own command line.
func discoverLaunchdProcess(i *model.OpenClawInstall, deps installDeps, jobIndexJS, state string) {
	if i.MainPID == 0 {
		if state == "" {
			state = "unknown"
		}
		i.ProcessReason = "launchd reports no running process for the job (state " + state + ")"
		return
	}
	if deps.procargs == nil {
		i.ProcessReason = "this Agent cannot read process command lines on this system"
		return
	}
	raw, err := deps.procargs(i.MainPID)
	if err != nil {
		i.ProcessReason = fmt.Sprintf("cannot read the command line of pid %d: %v", i.MainPID, err)
		return
	}
	_, argv := parseProcArgs2(raw)
	for _, arg := range argv {
		if strings.HasSuffix(arg, "/dist/index.js") {
			i.ProcessIndexJS = arg
			if jobIndexJS == "" {
				i.ProcessReason = "the launchd job has no .../dist/index.js to compare with"
				return
			}
			v := arg == jobIndexJS
			i.ProcessMatchesUnit = &v
			return
		}
	}
	i.ProcessReason = "the process command line has no .../dist/index.js"
	if jobIndexJS != "" {
		v := false
		i.ProcessMatchesUnit = &v
	}
}

// LaunchdJob is what the Agent's macOS OpenClaw executor reads back from
// `launchctl print` after it loads or unloads its own job.
type LaunchdJob struct {
	Path      string
	State     string
	Arguments []string
	PID       int
}

// ParseLaunchctlPrint reads `launchctl print gui/<uid>/<label>` the way the
// probe does, so the executor and the probe agree on what a job is running.
// It reports false when the output has no service block.
func ParseLaunchctlPrint(out string) (LaunchdJob, bool) {
	job, ok := parseLaunchctlPrint(out)
	args := job.arguments
	if len(args) == 0 && job.program != "" {
		args = []string{job.program}
	}
	return LaunchdJob{Path: job.path, State: job.state, Arguments: args, PID: job.pid}, ok
}

// LaunchctlNotFound says whether launchctl failed because the domain has no
// such job, as opposed to failing for another reason.
func LaunchctlNotFound(stdout, stderr string) bool { return launchctlNotFound(stdout, stderr) }

// OpenClawLaunchdPlist is the per-user plist path for the gateway's
// LaunchAgent under home.
func OpenClawLaunchdPlist(home string) string { return openClawLaunchdPlist(home) }

// LaunchctlPath and PlutilPath are where macOS keeps these tools; a
// LaunchAgent's PATH does not reach anywhere else.
const (
	LaunchctlPath = launchctlPath
	PlutilPath    = plutilPath
)

// ProcessArgv reads a running process's arguments from kern.procargs2. Only
// macOS has that sysctl; elsewhere it says so.
func ProcessArgv(pid int) ([]string, error) {
	if platformProcArgs == nil {
		return nil, errors.New("this system has no kern.procargs2")
	}
	raw, err := platformProcArgs(pid)
	if err != nil {
		return nil, err
	}
	_, argv := parseProcArgs2(raw)
	return argv, nil
}
