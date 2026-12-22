package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
	"github.com/TED-H-com/AI-Intune/internal/rollout"
)

// openClawDefaultPort is the gateway's port when AI-Intune writes the first
// LaunchAgent on a Mac; upstream's own installer uses the same one.
const openClawDefaultPort = 18789

// maxLaunchdPlist bounds the read of a plist AI-Intune keeps for rollback.
// The plist it writes is well under 2 KiB.
const maxLaunchdPlist = 64 << 10

// openclawLaunchdExecutor installs, upgrades and rolls back OpenClaw on macOS
// as AI-Intune's own per-user LaunchAgent ai.openclaw.gateway. It shares the
// spec checks, the npm staging, the openclaw.json and database snapshot and
// the health check with the Linux executor; launchd takes the place of
// systemd and the plist the place of the drop-in.
//
// It only runs a gateway whose plist carries AI-Intune's marker, or writes
// the first one where there is none. A LaunchAgent the user or upstream's
// installer wrote is the user's own: the job is refused and AI-Intune only
// watches it, as the design for MR-39 says.
type openclawLaunchdExecutor struct {
	deps execDeps
	// uid is the gui domain the LaunchAgent lives in.
	uid int
	// launchctl runs /bin/launchctl with the given arguments.
	launchctl execSystemctlFunc
	// procArgv reads a process's arguments (kern.procargs2 on macOS).
	procArgv func(pid int) ([]string, error)
	// portFree says whether nothing on this Mac listens on the gateway's
	// loopback port.
	portFree func(port int) error
}

func defaultOpenClawLaunchdExecutor(hubURL, token string) openclawLaunchdExecutor {
	base := defaultOpenClawExecutor(hubURL, token)
	return openclawLaunchdExecutor{
		deps: base.deps,
		uid:  os.Getuid(),
		launchctl: func(ctx context.Context, args ...string) (string, string, error) {
			return runExecutorCommand(ctx, probe.LaunchctlPath, args...)
		},
		procArgv: probe.ProcessArgv,
		portFree: loopbackPortFree,
	}
}

func loopbackPortFree(port int) error {
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	return l.Close()
}

func (e openclawLaunchdExecutor) withDefaults() openclawLaunchdExecutor {
	e.deps = (openclawExecutor{deps: e.deps}).withDefaults()
	// macOS has no systemd-run; npm runs as the Agent's own child, and the
	// Agent's LaunchAgent sets no memory limit for it to inherit.
	e.deps.plainNPM = true
	if e.launchctl == nil {
		e.launchctl = func(ctx context.Context, args ...string) (string, string, error) {
			return runExecutorCommand(ctx, probe.LaunchctlPath, args...)
		}
	}
	if e.procArgv == nil {
		e.procArgv = probe.ProcessArgv
	}
	if e.portFree == nil {
		e.portFree = loopbackPortFree
	}
	return e
}

// launchdTarget is the gateway's service name in the user's gui domain.
func (e openclawLaunchdExecutor) launchdTarget() string {
	return fmt.Sprintf("gui/%d/%s", e.uid, model.OpenClawLaunchdLabel)
}

func (e openclawLaunchdExecutor) plistPath() string {
	return probe.OpenClawLaunchdPlist(e.deps.home)
}

func (e openclawLaunchdExecutor) logPath() string {
	return filepath.Join(e.deps.home, "Library", "Logs", "clawctl", "openclaw-gateway.log")
}

// managedNode and managedNPM are AI-Intune's Node runtime, the only Node the
// LaunchAgent AI-Intune writes ever names.
func (e openclawLaunchdExecutor) managedNode() string {
	return filepath.Join(e.deps.home, ".local", "share", "clawctl", "node-runtime", "current", "bin", "node")
}

func (e openclawLaunchdExecutor) managedNPM() string {
	return filepath.Join(e.deps.home, ".local", "share", "clawctl", "node-runtime", "current",
		"lib", "node_modules", "npm", "bin", "npm-cli.js")
}

// launchdState asks launchd about the gateway's job. loaded is false only
// when launchctl says it has no such job; any other failure is an error, so
// the executor never mistakes "could not ask" for "not there".
func (e openclawLaunchdExecutor) launchdState(ctx context.Context) (probe.LaunchdJob, bool, error) {
	out, stderr, err := e.launchctl(ctx, "print", e.launchdTarget())
	if err != nil {
		if probe.LaunchctlNotFound(out, stderr) {
			return probe.LaunchdJob{}, false, nil
		}
		return probe.LaunchdJob{}, false, fmt.Errorf("launchctl print %s: %s", e.launchdTarget(), commandErr(stderr, err))
	}
	job, ok := probe.ParseLaunchctlPrint(out)
	if !ok {
		return job, false, fmt.Errorf("launchctl print %s printed no service block", e.launchdTarget())
	}
	return job, true, nil
}

// launchdPlan is what the gate settled: the Node and npm to use, the
// gateway's arguments and port, and what launchd and the probe saw.
type launchdPlan struct {
	spec    openClawRunSpec
	install *model.OpenClawInstall
	loaded  bool
	job     probe.LaunchdJob
	node    string
	npm     string
	args    []string
	port    int
}

func (e openclawLaunchdExecutor) Run(ctx context.Context, job model.JobResponse) ([]model.JobVerificationRequest, error) {
	e = e.withDefaults()
	d := e.deps
	plan, err := e.gate(ctx, job)
	if err != nil {
		return nil, err
	}

	release := filepath.Join(d.releasesDir(), plan.spec.Version)
	indexJS := filepath.Join(release, "lib", "node_modules", "openclaw", "dist", "index.js")
	runningReleaseDir := filepath.Join(release, "lib", "node_modules", "openclaw")
	if plan.loaded && samePath(plan.install.RunningDir, runningReleaseDir) && plan.job.PID > 0 &&
		plan.install.ProcessMatchesUnit != nil && *plan.install.ProcessMatchesUnit {
		return e.verify(ctx, plan.node, indexJS, plan.spec.Version, plan.port, "already on target release"), nil
	}

	stageInstall := &model.OpenClawInstall{NodePath: plan.node, NpmPath: plan.npm}
	note, stageFailure, err := d.stage(ctx, job, plan.spec, stageInstall, release)
	if err != nil {
		return nil, err
	}
	if stageFailure != nil {
		return []model.JobVerificationRequest{*stageFailure}, nil
	}

	snapshot, err := e.switchRelease(ctx, job, plan, indexJS, release)
	if err != nil {
		failed := d.verification("switch", "switch OpenClaw release", "", err.Error(), 1, false)
		rollback := e.rollbackWithOwnBudget(ctx, job, snapshot, plan.port)
		return []model.JobVerificationRequest{failed, rollback}, nil
	}

	verifications := e.verify(ctx, plan.node, indexJS, plan.spec.Version, plan.port, note)
	if allPassed(verifications) {
		return verifications, nil
	}
	return append(verifications, e.rollbackWithOwnBudget(ctx, job, snapshot, plan.port)), nil
}

// AfterSucceeded keeps what the Linux executor keeps: this job's snapshot,
// the release current points at and the one this job could roll back to.
func (e openclawLaunchdExecutor) AfterSucceeded(ctx context.Context, job model.JobResponse) []string {
	return (openclawExecutor{deps: e.withDefaults().deps}).AfterSucceeded(ctx, job)
}

func (e openclawLaunchdExecutor) gate(ctx context.Context, job model.JobResponse) (launchdPlan, error) {
	d := e.deps
	spec, err := validateOpenClawJob(job)
	plan := launchdPlan{spec: spec, node: e.managedNode(), npm: e.managedNPM()}
	if err != nil {
		return plan, err
	}
	install := d.discover(ctx)
	if install == nil {
		return plan, rejectPrecondition("discover did not return OpenClawInstall")
	}
	plan.install = install
	plan.job, plan.loaded, err = e.launchdState(ctx)
	if err != nil {
		return plan, rejectPrecondition("cannot read launchd: " + err.Error())
	}
	_, plistErr := os.Lstat(d.fsPath(e.plistPath()))
	plistExists := plistErr == nil
	if plistErr != nil && !errors.Is(plistErr, os.ErrNotExist) {
		return plan, rejectPrecondition("cannot read " + e.plistPath() + ": " + plistErr.Error())
	}

	fresh := !plan.loaded && !plistExists
	if !fresh {
		if !install.UnitFound {
			// The probe read launchd a moment earlier and found nothing; a job
			// that appeared since is someone else's change in progress.
			detail := "launchd job " + model.OpenClawLaunchdLabel + " appeared while the job was checked"
			if install.UnitReason != "" {
				detail += ": " + install.UnitReason
			}
			return plan, rejectPrecondition(detail)
		}
		if !install.UnitManaged {
			// ⚠ The user's own LaunchAgent (upstream's installer writes one with
			// the same label). Rewriting it would change a file the user owns,
			// and nothing could hand it back; AI-Intune only watches it.
			return plan, rejectPrecondition("OpenClaw runs from the user's own LaunchAgent " + install.UnitPath +
				"; AI-Intune does not take over a LaunchAgent it did not write")
		}
		if plan.loaded && plan.job.PID > 0 {
			if install.ProcessMatchesUnit == nil {
				detail := "missing ProcessMatchesUnit"
				if install.ProcessReason != "" {
					detail += ": " + install.ProcessReason
				}
				return plan, rejectPrecondition(detail)
			}
			if !*install.ProcessMatchesUnit {
				return plan, rejectPrecondition("ProcessMatchesUnit=false: the LaunchAgent was changed without a restart; " + install.ProcessReason)
			}
		}
		plan.args = append([]string(nil), install.GatewayArgs...)
	}
	if len(plan.args) == 0 {
		plan.args = []string{"gateway", "--port", strconv.Itoa(openClawDefaultPort)}
	}
	port, ok := gatewayPort(plan.args)
	if !ok {
		return plan, rejectPrecondition("GatewayArgs missing --port N")
	}
	plan.port = port
	if !plan.loaded || plan.job.PID == 0 {
		// Nothing of AI-Intune's listens yet, so anything on the port is a
		// program the gateway would fight with.
		if err := e.portFree(port); err != nil {
			return plan, rejectPrecondition(fmt.Sprintf("another program listens on 127.0.0.1:%d: %v", port, err))
		}
	}

	for _, need := range []struct{ path, name string }{{plan.node, "Node"}, {plan.npm, "npm"}} {
		info, err := os.Stat(d.fsPath(need.path))
		if err != nil || !info.Mode().IsRegular() {
			if err == nil {
				err = errors.New("not a regular file")
			}
			return plan, rejectPrecondition("AI-Intune's Node runtime has no " + need.name + " at " + need.path +
				" (install the Node runtime first): " + err.Error())
		}
	}
	stdout, stderr, err := d.run(ctx, plan.node, "--version")
	nodeVersion := strings.TrimSpace(stdout)
	if err != nil || nodeVersion == "" {
		if err == nil {
			err = errors.New("printed nothing")
		}
		return plan, rejectPrecondition(plan.node + " --version: " + commandErr(stderr, err))
	}
	matched, understood := rollout.NodeSatisfiesRange(nodeVersion, spec.Artifact.EnginesNode)
	if !understood {
		return plan, rejectPrecondition("unsupported engines syntax: " + spec.Artifact.EnginesNode)
	}
	if !matched {
		return plan, rejectPrecondition(fmt.Sprintf("NodeVersion %s does not satisfy engines %s", nodeVersion, spec.Artifact.EnginesNode))
	}

	share := filepath.Join(d.home, ".local", "share")
	if err := d.requireWritableAncestor(share); err != nil {
		return plan, rejectPrecondition("~/.local/share is not writable: " + err.Error())
	}
	agents := filepath.Dir(e.plistPath())
	if err := d.requireWritableAncestor(agents); err != nil {
		return plan, rejectPrecondition("~/Library/LaunchAgents is not writable: " + err.Error())
	}
	return plan, nil
}

// switchRelease stops AI-Intune's gateway if launchd runs it, snapshots
// openclaw.json and the database, points current at the new release and
// loads a LaunchAgent that runs it. The previous plist and whether it was
// loaded go into previous.json first, so a rollback can put both back.
func (e openclawLaunchdExecutor) switchRelease(ctx context.Context, job model.JobResponse, plan launchdPlan,
	indexJS, release string) (switchSnapshot, error) {
	d := e.deps
	snapshot := switchSnapshot{
		dir: filepath.Join(d.snapshotsDir(), safeJobID(job.JobID)),
		previous: previousRelease{
			ExecStart:  plan.install.ExecStart,
			RunningDir: plan.install.RunningDir,
			Loaded:     plan.loaded,
		},
	}
	plist := e.plistPath()
	if info, err := os.Lstat(d.fsPath(plist)); err == nil {
		if !info.Mode().IsRegular() || info.Size() > maxLaunchdPlist {
			return snapshot, errors.New("invalid existing LaunchAgent plist " + plist)
		}
		body, readErr := os.ReadFile(d.fsPath(plist))
		if readErr != nil {
			return snapshot, readErr
		}
		snapshot.previous.PlistExisted = true
		snapshot.previous.Plist = body
	} else if !errors.Is(err, os.ErrNotExist) {
		return snapshot, err
	}
	env, err := e.carriedEnvironment(ctx, snapshot.previous.PlistExisted)
	if err != nil {
		return snapshot, err
	}
	if err := os.MkdirAll(d.fsPath(snapshot.dir), 0o700); err != nil {
		return snapshot, err
	}
	previousJSON, err := json.MarshalIndent(snapshot.previous, "", "  ")
	if err != nil {
		return snapshot, err
	}
	previousJSON = append(previousJSON, '\n')
	if err := atomicWriteFile(d.fsPath(filepath.Join(snapshot.dir, "previous.json")), previousJSON, 0o600); err != nil {
		return snapshot, err
	}

	if plan.loaded {
		if err := e.unload(ctx, plan.job.PID); err != nil {
			return snapshot, err
		}
	}
	if err := d.snapshotOpenClawState(&snapshot); err != nil {
		return snapshot, err
	}
	if err := d.configureLocalGateway(ctx, plan.node, indexJS); err != nil {
		return snapshot, err
	}
	if err := d.setCurrent(release); err != nil {
		return snapshot, fmt.Errorf("failed to switch current symlink: %w", err)
	}
	for _, dir := range []string{filepath.Dir(plist), filepath.Dir(e.logPath())} {
		if err := os.MkdirAll(d.fsPath(dir), 0o755); err != nil {
			return snapshot, err
		}
	}
	argv := append([]string{plan.node, indexJS}, plan.args...)
	body := launchdPlistContent(argv, env, e.logPath())
	if err := atomicWriteFile(d.fsPath(plist), body, 0o644); err != nil {
		return snapshot, err
	}
	if _, stderr, err := e.launchctl(ctx, "bootstrap", fmt.Sprintf("gui/%d", e.uid), plist); err != nil {
		return snapshot, fmt.Errorf("launchctl bootstrap failed: %s", commandErr(stderr, err))
	}
	return snapshot, nil
}

// carriedEnvironment keeps the EnvironmentVariables of AI-Intune's earlier
// plist, so an entry a person added (a gateway token, a proxy) survives the
// upgrade. It asks plutil for that one dictionary and never logs it. The
// marker and PATH are always AI-Intune's own.
func (e openclawLaunchdExecutor) carriedEnvironment(ctx context.Context, plistExisted bool) (map[string]string, error) {
	env := map[string]string{}
	if plistExisted {
		out, stderr, err := e.deps.run(ctx, probe.PlutilPath, "-extract", "EnvironmentVariables", "json", "-o", "-", e.plistPath())
		if err == nil {
			if jsonErr := json.Unmarshal([]byte(out), &env); jsonErr != nil {
				return nil, errors.New("the earlier LaunchAgent's EnvironmentVariables are not a dictionary of strings")
			}
		} else if !strings.Contains(stderr+out, "No value at that key path") {
			return nil, fmt.Errorf("cannot read the earlier LaunchAgent's EnvironmentVariables: %s", commandErr(stderr, err))
		}
	}
	env[model.OpenClawLaunchdMarkerKey] = model.OpenClawLaunchdMarker
	env["PATH"] = filepath.Dir(e.managedNode()) + ":/usr/bin:/bin:/usr/sbin:/sbin"
	return env, nil
}

// unload boots the gateway's job out of launchd and waits until launchd no
// longer has it and its process is gone, so the database is copied from a
// stopped gateway, as on Linux.
func (e openclawLaunchdExecutor) unload(ctx context.Context, pid int) error {
	_, stderr, bootoutErr := e.launchctl(ctx, "bootout", e.launchdTarget())
	for {
		_, loaded, err := e.launchdState(ctx)
		if err != nil {
			return err
		}
		gone := !loaded
		if gone && pid > 0 {
			if _, argErr := e.procArgv(pid); argErr == nil {
				gone = false
			}
		}
		if gone {
			return nil
		}
		if err := e.deps.sleep(ctx, 500*time.Millisecond); err != nil {
			if bootoutErr != nil {
				return fmt.Errorf("launchctl bootout failed: %s", commandErr(stderr, bootoutErr))
			}
			return fmt.Errorf("the gateway did not stop after launchctl bootout: %w", err)
		}
	}
}

// launchdPlistContent writes AI-Intune's LaunchAgent: upstream's label, the
// gateway's command, the marker the probe reads, and logs under
// ~/Library/Logs/clawctl. KeepAlive restarts a gateway that exits, like
// Restart=always on Linux.
func launchdPlistContent(argv []string, env map[string]string, logPath string) []byte {
	var b bytes.Buffer
	text := func(s string) {
		_ = xml.EscapeText(&b, []byte(s))
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>`)
	text(model.OpenClawLaunchdLabel)
	b.WriteString("</string>\n\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, arg := range argv {
		b.WriteString("\t\t<string>")
		text(arg)
		b.WriteString("</string>\n")
	}
	b.WriteString("\t</array>\n\t<key>EnvironmentVariables</key>\n\t<dict>\n")
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		b.WriteString("\t\t<key>")
		text(key)
		b.WriteString("</key>\n\t\t<string>")
		text(env[key])
		b.WriteString("</string>\n")
	}
	b.WriteString("\t</dict>\n\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<true/>\n")
	b.WriteString("\t<key>StandardOutPath</key>\n\t<string>")
	text(logPath)
	b.WriteString("</string>\n\t<key>StandardErrorPath</key>\n\t<string>")
	text(logPath)
	b.WriteString("</string>\n</dict>\n</plist>\n")
	return b.Bytes()
}

// verify checks, in this order, that the gateway answers on its port, that
// launchd runs the job from the new release, that the process launchd names
// really runs that release's index.js, and that the release reports the
// target version. Health goes first: a process launchd has just started may
// not have its arguments in place yet, and KeepAlive may restart it once.
func (e openclawLaunchdExecutor) verify(ctx context.Context, nodePath, indexJS, version string, port int, note string) []model.JobVerificationRequest {
	d := e.deps
	health := d.health(ctx, port, "health")
	ctx, cancel := d.afterHealth(ctx, health)
	defer cancel()
	jobCheck, pid := e.jobEvidence(ctx, indexJS, note)
	process := e.processEvidence(ctx, nodePath, indexJS, pid)
	stdout, stderr, versionErr := d.run(ctx, nodePath, indexJS, "--version")
	versionCheck := d.verification("version", nodePath+" "+indexJS+" --version", excerpt(stdout, maxExecOutput),
		commandErr(stderr, versionErr), exitCode(versionErr), versionErr == nil && strings.Contains(stdout, version))
	return []model.JobVerificationRequest{jobCheck, health, process, versionCheck}
}

// jobEvidence reads the job back from launchd: it must be running, with a
// pid, and its arguments must name the new release.
func (e openclawLaunchdExecutor) jobEvidence(ctx context.Context, indexJS, note string) (model.JobVerificationRequest, int) {
	const rule = "launchd_job"
	command := "launchctl print " + e.launchdTarget()
	for {
		job, loaded, err := e.launchdState(ctx)
		summary := fmt.Sprintf("state=%s pid=%d arguments=%s", job.State, job.PID, strings.Join(job.Arguments, " "))
		if note != "" {
			summary = note + "\n" + summary
		}
		switch {
		case err != nil:
			return e.deps.verification(rule, command, "", err.Error(), 1, false), 0
		case !loaded:
			return e.deps.verification(rule, command, "", "launchd has no job "+model.OpenClawLaunchdLabel, 1, false), 0
		case !containsArg(job.Arguments, indexJS):
			return e.deps.verification(rule, command, summary, "the job does not run "+indexJS, 1, false), 0
		case job.State == "running" && job.PID > 0:
			return e.deps.verification(rule, command, summary, "", 0, true), job.PID
		}
		if err := e.deps.sleep(ctx, time.Second); err != nil {
			return e.deps.verification(rule, command, summary, "timed out waiting for launchd to run the job: "+err.Error(), 1, false), 0
		}
	}
}

// processEvidence reads the arguments of the process launchd runs and checks
// that it is AI-Intune's Node running the new release's index.js. A process
// that is gone (KeepAlive restarted it) is read again under its new pid; a
// process running anything else fails at once, since waiting will not change
// it.
func (e openclawLaunchdExecutor) processEvidence(ctx context.Context, nodePath, indexJS string, pid int) model.JobVerificationRequest {
	const rule = "process_cmdline"
	for {
		command := "kern.procargs2 pid " + strconv.Itoa(pid)
		if pid > 0 {
			argv, err := e.procArgv(pid)
			text := strings.Join(argv, " ")
			switch {
			case err == nil && len(argv) > 0 && samePath(argv[0], nodePath) && containsArg(argv, indexJS):
				return e.deps.verification(rule, command, "pid="+strconv.Itoa(pid)+"\n"+text, "", 0, true)
			case err == nil && len(argv) > 0:
				return e.deps.verification(rule, command, text,
					"pid "+strconv.Itoa(pid)+" is not "+nodePath+" running "+indexJS, 1, false)
			}
		}
		if err := e.deps.sleep(ctx, time.Second); err != nil {
			return e.deps.verification(rule, command, "", "timed out waiting for the gateway process: "+err.Error(), 1, false)
		}
		job, loaded, err := e.launchdState(ctx)
		if err != nil {
			return e.deps.verification(rule, command, "", err.Error(), 1, false)
		}
		if loaded {
			pid = job.PID
		} else {
			pid = 0
		}
	}
}

func containsArg(argv []string, want string) bool {
	for _, arg := range argv {
		if arg == want {
			return true
		}
	}
	return false
}

func (e openclawLaunchdExecutor) rollbackWithOwnBudget(parent context.Context, job model.JobResponse,
	snapshot switchSnapshot, port int) model.JobVerificationRequest {
	// The rollback gets the job's own execution budget, as on Linux: the
	// switch or health check may have used up the executor's.
	ctx := context.WithoutCancel(parent)
	cancel := context.CancelFunc(func() {})
	if job.ExecutionTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(job.ExecutionTimeout)*time.Second)
	}
	defer cancel()
	return e.rollback(ctx, job, snapshot, port)
}

// rollback unloads the new gateway, keeps its openclaw.json and database as
// failure evidence, puts the snapshot, current and the earlier plist back,
// and loads the earlier job again if launchd had it loaded. A first install
// that failed leaves no LaunchAgent behind.
func (e openclawLaunchdExecutor) rollback(ctx context.Context, job model.JobResponse, snapshot switchSnapshot, port int) model.JobVerificationRequest {
	d := e.deps
	var problems []string
	if state, loaded, err := e.launchdState(ctx); err != nil {
		problems = append(problems, err.Error())
	} else if loaded {
		if err := e.unload(ctx, state.PID); err != nil {
			problems = append(problems, "unload new gateway: "+err.Error())
		}
	}
	problems = append(problems, d.restoreOpenClawState(job, snapshot)...)
	if problem := d.restoreCurrent(snapshot.previous.RunningDir); problem != "" {
		problems = append(problems, problem)
	}
	plist := e.plistPath()
	if snapshot.previous.PlistExisted {
		if err := atomicWriteFile(d.fsPath(plist), snapshot.previous.Plist, 0o644); err != nil {
			problems = append(problems, "restore LaunchAgent plist: "+err.Error())
		}
	} else if err := os.Remove(d.fsPath(plist)); err != nil && !errors.Is(err, os.ErrNotExist) {
		problems = append(problems, "delete LaunchAgent plist: "+err.Error())
	}

	var result model.JobVerificationRequest
	if snapshot.previous.Loaded {
		if _, stderr, err := e.launchctl(ctx, "bootstrap", fmt.Sprintf("gui/%d", e.uid), plist); err != nil {
			problems = append(problems, "launchctl bootstrap previous gateway: "+commandErr(stderr, err))
		}
		result = d.health(ctx, port, "rollback")
	} else {
		stdout := "previous gateway was not loaded"
		if !snapshot.previous.PlistExisted {
			stdout = "first install removed; no LaunchAgent left behind"
		}
		result = d.verification("rollback", "restore previous OpenClaw LaunchAgent", stdout, "", 0, true)
	}
	if len(problems) > 0 {
		result.Passed = false
		result.ExitCode = 1
		result.StderrExcerpt = excerpt(strings.Join(append(problems, result.StderrExcerpt), "; "), maxExecOutput)
	}
	if !result.Passed {
		// As on Linux: a bootstrap that succeeded is not a gateway that came
		// back; KeepAlive may be restarting one that exits at once.
		result.StderrExcerpt = excerpt("health still failing after rollback; "+result.StderrExcerpt, maxExecOutput)
		reportFailure(failureJob, "ERROR: job %s health still failing after rollback: %s", job.JobID, result.StderrExcerpt)
	}
	return result
}
