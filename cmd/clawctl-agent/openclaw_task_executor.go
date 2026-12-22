package main

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/TED-H-com/AI-Intune/internal/probe"
	"github.com/TED-H-com/AI-Intune/internal/rollout"
)

// maxOpenClawLauncher bounds the read of gateway.cmd. The launcher AI-Intune
// writes is a few hundred bytes.
const maxOpenClawLauncher = 64 << 10

// openclawTaskExecutor installs, upgrades and rolls back OpenClaw on Windows
// through the task \clawctl\openclaw-gateway that the Agent installer
// registers (ops/install-agent-windows.ps1). The task's action is fixed:
// cmd.exe runs gateway.cmd in AI-Intune's OpenClaw folder. The Agent may
// enable, start, end and disable the task, but Task Scheduler refuses it a
// new action, so the executor moves the gateway to a release by rewriting
// gateway.cmd. It shares the spec checks, the npm staging, the openclaw.json
// and database snapshot and the health check with the Linux and macOS
// executors.
//
// gateway.cmd names the Node runtime's release folder itself, not current:
// on Windows current is a file naming the release, not a link a path can go
// through.
type openclawTaskExecutor struct {
	deps execDeps
	// systemRoot is %SystemRoot%: where Windows PowerShell is, and how Task
	// Scheduler may show the task's cmd.exe.
	systemRoot string
	// powershell runs one Windows PowerShell command.
	powershell func(ctx context.Context, script string) (string, string, error)
	// processes lists the node.exe processes and their arguments.
	processes func() ([]probe.NodeProcess, error)
	// terminate ends a node.exe if its arguments still satisfy match.
	terminate func(pid int, match func(argv []string) bool) (bool, error)
	// portFree says whether nothing listens on the gateway's loopback port.
	portFree func(port int) error
}

func defaultOpenClawTaskExecutor(hubURL, token string) openclawTaskExecutor {
	return openclawTaskExecutor{
		deps:       defaultOpenClawExecutor(hubURL, token).deps,
		systemRoot: os.Getenv("SystemRoot"),
	}
}

func (e openclawTaskExecutor) withDefaults() openclawTaskExecutor {
	e.deps = (openclawExecutor{deps: e.deps}).withDefaults()
	e.deps.plainNPM = true
	e.deps.windows = true
	if e.powershell == nil {
		path := "powershell.exe"
		if e.systemRoot != "" {
			path = filepath.Join(e.systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		}
		run := e.deps.run
		e.powershell = func(ctx context.Context, script string) (string, string, error) {
			return run(ctx, path, "-NoProfile", "-NonInteractive", "-Command", script)
		}
	}
	if e.processes == nil {
		e.processes = probe.NodeCommandLines
	}
	if e.terminate == nil {
		e.terminate = probe.TerminateNodeProcess
	}
	if e.portFree == nil {
		e.portFree = loopbackPortFree
	}
	return e
}

// openClawTaskCmdlet is one ScheduledTasks cmdlet on the gateway's task.
// Enable and Disable print the task back; that output is dropped.
func openClawTaskCmdlet(verb string) string {
	script := verb + "-ScheduledTask -TaskPath '" + model.OpenClawWindowsTaskFolder +
		"' -TaskName '" + model.OpenClawWindowsTaskName + "' -ErrorAction Stop"
	if verb == "Enable" || verb == "Disable" {
		script += " | Out-Null"
	}
	return script
}

func (e openclawTaskExecutor) taskCmdlet(ctx context.Context, verb string) error {
	if _, stderr, err := e.powershell(ctx, openClawTaskCmdlet(verb)); err != nil {
		return fmt.Errorf("%s-ScheduledTask %s: %s", verb, model.OpenClawWindowsTask, commandErr(stderr, err))
	}
	return nil
}

// readTask asks Task Scheduler about the gateway's task with the probe's own
// query, so the executor and the Hub read the same facts.
func (e openclawTaskExecutor) readTask(ctx context.Context) (probe.OpenClawTask, error) {
	out, stderr, err := e.powershell(ctx, probe.OpenClawTaskQueryScript)
	if err != nil {
		return probe.OpenClawTask{}, fmt.Errorf("Get-ScheduledTask %s: %s", model.OpenClawWindowsTask, commandErr(stderr, err))
	}
	return probe.ParseOpenClawTask(out, e.deps.home, e.systemRoot)
}

func (e openclawTaskExecutor) launcherPath() string {
	return probe.OpenClawWindowsLauncherPath(e.deps.home)
}

func (e openclawTaskExecutor) nodeRuntimeRoot() string {
	return filepath.Join(e.deps.home, ".local", "share", "clawctl", "node-runtime")
}

// readLauncher reads gateway.cmd. exists is false when there is none; a file
// that is not one AI-Intune writes is an error, since the task would run it.
func (e openclawTaskExecutor) readLauncher() (body []byte, argv []string, exists bool, err error) {
	path := e.launcherPath()
	info, err := os.Lstat(e.deps.fsPath(path))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, true, errors.New(path + " is not a regular file")
	}
	f, err := os.Open(e.deps.fsPath(path))
	if err != nil {
		return nil, nil, true, err
	}
	defer f.Close()
	body, err = io.ReadAll(io.LimitReader(f, maxOpenClawLauncher+1))
	if err != nil {
		return nil, nil, true, err
	}
	argv, parseErr := model.ParseOpenClawWindowsLauncher(body)
	if parseErr != nil || len(body) > maxOpenClawLauncher {
		return nil, nil, true, errors.New(path + " is not a launcher AI-Intune writes")
	}
	return body, argv, true, nil
}

// launcherGateway splits a launcher's command into node.exe, the
// ...\dist\index.js it runs and the gateway's arguments.
func launcherGateway(argv []string) (node, indexJS string, args []string, ok bool) {
	for n, arg := range argv {
		if _, isIndex := probe.OpenClawGatewayIndexJS(arg); isIndex && n > 0 {
			return argv[0], arg, append([]string(nil), argv[n+1:]...), true
		}
	}
	return "", "", nil, false
}

// taskPlan is what the gate settled: the Node and npm to use, the gateway's
// arguments and port, and what Task Scheduler and the probe saw.
type taskPlan struct {
	spec           openClawRunSpec
	install        *model.OpenClawInstall
	task           probe.OpenClawTask
	launcherExists bool
	launcherBody   []byte
	launcherNode   string
	launcherIndex  string
	node           string
	npm            string
	args           []string
	port           int
}

func (e openclawTaskExecutor) Run(ctx context.Context, job model.JobResponse) ([]model.JobVerificationRequest, error) {
	e = e.withDefaults()
	d := e.deps
	plan, err := e.gate(ctx, job)
	if err != nil {
		return nil, err
	}

	release := filepath.Join(d.releasesDir(), plan.spec.Version)
	indexJS := filepath.Join(d.openClawPackageDir(release), "dist", "index.js")
	// A gateway.cmd an older Agent wrote runs the gateway once and does not
	// run it again when it exits, so it is rewritten even on the target
	// release.
	launcher, launcherErr := model.OpenClawWindowsLauncher(append([]string{plan.node, indexJS}, plan.args...))
	if plan.task.State == model.OpenClawTaskRunning && plan.launcherExists && launcherErr == nil &&
		bytes.Equal(plan.launcherBody, launcher) &&
		strings.EqualFold(plan.launcherIndex, indexJS) && strings.EqualFold(plan.launcherNode, plan.node) &&
		plan.install.MainPID > 0 && plan.install.ProcessMatchesUnit != nil && *plan.install.ProcessMatchesUnit {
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
// the release current names and the one this job could roll back to.
func (e openclawTaskExecutor) AfterSucceeded(ctx context.Context, job model.JobResponse) []string {
	return (openclawExecutor{deps: e.withDefaults().deps}).AfterSucceeded(ctx, job)
}

func (e openclawTaskExecutor) gate(ctx context.Context, job model.JobResponse) (taskPlan, error) {
	d := e.deps
	spec, err := validateOpenClawJob(job)
	plan := taskPlan{spec: spec}
	if err != nil {
		return plan, err
	}
	install := d.discover(ctx)
	if install == nil {
		return plan, rejectPrecondition("discover did not return OpenClawInstall")
	}
	plan.install = install
	plan.task, err = e.readTask(ctx)
	if err != nil {
		return plan, rejectPrecondition("cannot read the task " + model.OpenClawWindowsTask + ": " + err.Error())
	}
	if !plan.task.Found {
		return plan, rejectPrecondition("no scheduled task " + model.OpenClawWindowsTask +
			": install the current Agent, whose installer registers it")
	}
	if !plan.task.Managed {
		// ⚠ Only an administrator can change the task's action, so one that
		// is not the installer's is theirs; AI-Intune does not run it.
		return plan, rejectPrecondition("the task " + model.OpenClawWindowsTask +
			" does not run the launcher the Agent installer registers; AI-Intune does not run a task it did not register")
	}
	if plan.task.State == "" {
		return plan, rejectPrecondition(fmt.Sprintf("the task %s reports state %d, which Task Scheduler does not document",
			model.OpenClawWindowsTask, plan.task.RawState))
	}

	body, argv, exists, err := e.readLauncher()
	if err != nil {
		return plan, rejectPrecondition("cannot use " + e.launcherPath() + ": " + err.Error())
	}
	plan.launcherExists, plan.launcherBody = exists, body
	if exists {
		node, indexJS, args, ok := launcherGateway(argv)
		if !ok {
			return plan, rejectPrecondition(e.launcherPath() + " does not run ...\\dist\\index.js")
		}
		plan.launcherNode, plan.launcherIndex, plan.args = node, indexJS, args
		if install.MainPID > 0 && install.ProcessMatchesUnit != nil && !*install.ProcessMatchesUnit {
			return plan, rejectPrecondition("ProcessMatchesUnit=false: a node.exe runs another OpenClaw release than " +
				model.OpenClawWindowsLauncherName + " names; " + install.ProcessReason)
		}
	}
	if len(plan.args) == 0 {
		plan.args = []string{"gateway", "--port", strconv.Itoa(openClawDefaultPort)}
	}
	port, ok := gatewayPort(plan.args)
	if !ok {
		return plan, rejectPrecondition("GatewayArgs missing --port N")
	}
	plan.port = port
	if install.MainPID == 0 && plan.task.State != model.OpenClawTaskRunning {
		// Nothing of AI-Intune's listens yet, so anything on the port is a
		// program the gateway would fight with.
		if err := e.portFree(port); err != nil {
			return plan, rejectPrecondition(fmt.Sprintf("another program listens on 127.0.0.1:%d: %v", port, err))
		}
	}

	root := e.nodeRuntimeRoot()
	nodeRelease := managedinstall.CurrentPointer(d.fsPath(filepath.Join(root, "current")))
	if nodeRelease == "" {
		return plan, rejectPrecondition("AI-Intune's Node runtime has no current release at " +
			filepath.Join(root, "current") + " (install the Node runtime first)")
	}
	releaseDir := filepath.Join(root, "releases", nodeRelease)
	plan.node = filepath.Join(releaseDir, nodeRuntimeNodeRelative("windows"))
	plan.npm = filepath.Join(releaseDir, "lib", "node_modules", "npm", "bin", "npm-cli.js")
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
	return plan, nil
}

// switchRelease stops the gateway, snapshots openclaw.json and the database,
// points current at the new release, writes gateway.cmd for it and starts
// the task. The previous gateway.cmd and the task's state go into
// previous.json first, so a rollback can put both back.
func (e openclawTaskExecutor) switchRelease(ctx context.Context, job model.JobResponse, plan taskPlan,
	indexJS, release string) (switchSnapshot, error) {
	d := e.deps
	snapshot := switchSnapshot{
		dir: filepath.Join(d.snapshotsDir(), safeJobID(job.JobID)),
		previous: previousRelease{
			ExecStart:  plan.install.ExecStart,
			RunningDir: plan.install.RunningDir,
			TaskState:  plan.task.State,
		},
	}
	if plan.launcherExists {
		body, _, _, err := e.readLauncher()
		if err != nil {
			return snapshot, err
		}
		snapshot.previous.LauncherExisted = true
		snapshot.previous.Launcher = body
		if node, indexJS, _, ok := launcherGateway(mustParseLauncher(body)); ok {
			// The release gateway.cmd ran is the one to go back to, even if
			// no node.exe ran it when the job started.
			snapshot.previous.RunningDir = filepath.Dir(filepath.Dir(indexJS))
			snapshot.previous.ExecStart = node + " " + indexJS
		}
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

	if err := e.stopGateway(ctx); err != nil {
		return snapshot, err
	}
	if err := d.snapshotOpenClawState(&snapshot); err != nil {
		return snapshot, err
	}
	if err := d.configureLocalGateway(ctx, plan.node, indexJS); err != nil {
		return snapshot, err
	}
	if err := d.setCurrent(release); err != nil {
		return snapshot, fmt.Errorf("failed to switch current: %w", err)
	}
	body, err := model.OpenClawWindowsLauncher(append([]string{plan.node, indexJS}, plan.args...))
	if err != nil {
		return snapshot, err
	}
	launcher := e.launcherPath()
	if err := os.MkdirAll(d.fsPath(filepath.Dir(launcher)), 0o700); err != nil {
		return snapshot, err
	}
	if err := atomicWriteFile(d.fsPath(launcher), body, 0o644); err != nil {
		return snapshot, err
	}
	if plan.task.State == model.OpenClawTaskDisabled {
		if err := e.taskCmdlet(ctx, "Enable"); err != nil {
			return snapshot, err
		}
	}
	if err := e.taskCmdlet(ctx, "Start"); err != nil {
		return snapshot, err
	}
	return snapshot, nil
}

// mustParseLauncher reads back a launcher readLauncher has already accepted.
func mustParseLauncher(body []byte) []string {
	argv, _ := model.ParseOpenClawWindowsLauncher(body)
	return argv
}

// gatewayArgv says whether argv is a node.exe running OpenClaw's gateway
// from AI-Intune's OpenClaw folder: an index.js under root followed by
// "gateway". Other OpenClaw commands a person runs from that folder are left
// alone.
func gatewayArgv(argv []string, root string) bool {
	for n, arg := range argv {
		if n == 0 {
			continue
		}
		if _, ok := probe.OpenClawGatewayIndexJS(arg); ok && probe.PathUnderFold(arg, root) {
			return n+1 < len(argv) && strings.EqualFold(argv[n+1], "gateway")
		}
	}
	return false
}

// stopGateway ends the task and every node.exe running OpenClaw's gateway
// from AI-Intune's folder, and waits until none is left and the task no
// longer runs, so the database is copied from a stopped gateway. Ending the
// task ends cmd.exe, which does not take the node.exe it started with it.
func (e openclawTaskExecutor) stopGateway(ctx context.Context) error {
	root := e.deps.openClawRoot()
	match := func(argv []string) bool { return gatewayArgv(argv, root) }
	var last string
	acted := false
	for {
		task, err := e.readTask(ctx)
		if err != nil {
			return err
		}
		procs, err := e.processes()
		if err != nil {
			return fmt.Errorf("cannot list node.exe processes: %w", err)
		}
		running := task.State == model.OpenClawTaskRunning || task.State == model.OpenClawTaskQueued
		var left []probe.NodeProcess
		for _, p := range procs {
			if match(p.Argv) {
				left = append(left, p)
			}
		}
		if !running && len(left) == 0 {
			return nil
		}
		// Stop-ScheduledTask and TerminateProcess usually take effect at
		// once, so the first look after them comes without a wait.
		if acted {
			if err := e.deps.sleep(ctx, 500*time.Millisecond); err != nil {
				if last != "" {
					return fmt.Errorf("the gateway did not stop: %s", last)
				}
				return fmt.Errorf("the gateway did not stop: %w", err)
			}
		}
		acted = true
		if running {
			if err := e.taskCmdlet(ctx, "Stop"); err != nil {
				last = err.Error()
			}
		}
		for _, p := range left {
			if _, err := e.terminate(p.PID, match); err != nil {
				last = err.Error()
			}
		}
	}
}

// verify checks, in this order, that the gateway answers on its port, that
// Task Scheduler runs the task and gateway.cmd names the new release, that a
// node.exe really runs AI-Intune's Node with that release's index.js, and
// that the release reports the target version.
func (e openclawTaskExecutor) verify(ctx context.Context, nodePath, indexJS, version string, port int, note string) []model.JobVerificationRequest {
	d := e.deps
	health := d.health(ctx, port, "health")
	ctx, cancel := d.afterHealth(ctx, health)
	defer cancel()
	taskCheck := e.taskEvidence(ctx, indexJS, note)
	process := e.processEvidence(ctx, nodePath, indexJS)
	stdout, stderr, versionErr := d.run(ctx, nodePath, indexJS, "--version")
	versionCheck := d.verification("version", nodePath+" "+indexJS+" --version", excerpt(stdout, maxExecOutput),
		commandErr(stderr, versionErr), exitCode(versionErr), versionErr == nil && strings.Contains(stdout, version))
	return []model.JobVerificationRequest{taskCheck, health, process, versionCheck}
}

// taskEvidence reads the task back from Task Scheduler and gateway.cmd from
// disk: the task must be the installer's and running, and gateway.cmd must
// name the new release.
func (e openclawTaskExecutor) taskEvidence(ctx context.Context, indexJS, note string) model.JobVerificationRequest {
	const rule = "scheduled_task"
	command := "Get-ScheduledTask " + model.OpenClawWindowsTask
	for {
		task, err := e.readTask(ctx)
		_, argv, exists, launcherErr := e.readLauncher()
		summary := fmt.Sprintf("state=%s managed=%v launcher=%s", task.State, task.Managed, strings.Join(argv, " "))
		if note != "" {
			summary = note + "\n" + summary
		}
		_, launcherIndex, _, ok := launcherGateway(argv)
		switch {
		case err != nil:
			return e.deps.verification(rule, command, "", err.Error(), 1, false)
		case !task.Found:
			return e.deps.verification(rule, command, "", "Task Scheduler has no task "+model.OpenClawWindowsTask, 1, false)
		case !task.Managed:
			return e.deps.verification(rule, command, summary, "the task does not run the installer's launcher", 1, false)
		case launcherErr != nil:
			return e.deps.verification(rule, command, summary, launcherErr.Error(), 1, false)
		case !exists || !ok || !strings.EqualFold(launcherIndex, indexJS):
			return e.deps.verification(rule, command, summary, model.OpenClawWindowsLauncherName+" does not run "+indexJS, 1, false)
		case task.State == model.OpenClawTaskRunning:
			return e.deps.verification(rule, command, summary, "", 0, true)
		}
		if err := e.deps.sleep(ctx, time.Second); err != nil {
			return e.deps.verification(rule, command, summary, "timed out waiting for Task Scheduler to run the task: "+err.Error(), 1, false)
		}
	}
}

// processEvidence finds the node.exe that runs the new release: AI-Intune's
// Node as the program and the release's index.js as its script.
func (e openclawTaskExecutor) processEvidence(ctx context.Context, nodePath, indexJS string) model.JobVerificationRequest {
	const rule = "process_cmdline"
	command := "node.exe command lines"
	for {
		procs, err := e.processes()
		if err != nil {
			return e.deps.verification(rule, command, "", "cannot list node.exe processes: "+err.Error(), 1, false)
		}
		var others []string
		for _, p := range procs {
			if len(p.Argv) < 2 {
				continue
			}
			for _, arg := range p.Argv[1:] {
				if !strings.EqualFold(arg, indexJS) {
					continue
				}
				text := strings.Join(p.Argv, " ")
				if strings.EqualFold(p.Argv[0], nodePath) {
					return e.deps.verification(rule, command, "pid="+strconv.Itoa(p.PID)+"\n"+text, "", 0, true)
				}
				others = append(others, "pid "+strconv.Itoa(p.PID)+": "+text)
			}
		}
		if len(others) > 0 {
			return e.deps.verification(rule, command, strings.Join(others, "\n"),
				"the node.exe running "+indexJS+" is not "+nodePath, 1, false)
		}
		if err := e.deps.sleep(ctx, time.Second); err != nil {
			return e.deps.verification(rule, command, "", "timed out waiting for a node.exe running "+indexJS+": "+err.Error(), 1, false)
		}
	}
}

func (e openclawTaskExecutor) rollbackWithOwnBudget(parent context.Context, job model.JobResponse,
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

// rollback stops the new gateway, keeps its openclaw.json and database as
// failure evidence, puts the snapshot, current and the earlier gateway.cmd
// back, and leaves the task as it found it: running again, enabled, or
// disabled. A first install that failed leaves no gateway.cmd and the task
// disabled, as the installer registered it.
func (e openclawTaskExecutor) rollback(ctx context.Context, job model.JobResponse, snapshot switchSnapshot, port int) model.JobVerificationRequest {
	d := e.deps
	var problems []string
	if err := e.stopGateway(ctx); err != nil {
		problems = append(problems, "stop new gateway: "+err.Error())
	}
	problems = append(problems, d.restoreOpenClawState(job, snapshot)...)
	if problem := d.restoreCurrent(snapshot.previous.RunningDir); problem != "" {
		problems = append(problems, problem)
	}
	launcher := e.launcherPath()
	if snapshot.previous.LauncherExisted {
		if err := atomicWriteFile(d.fsPath(launcher), snapshot.previous.Launcher, 0o644); err != nil {
			problems = append(problems, "restore "+model.OpenClawWindowsLauncherName+": "+err.Error())
		}
	} else if err := os.Remove(d.fsPath(launcher)); err != nil && !errors.Is(err, os.ErrNotExist) {
		problems = append(problems, "delete "+model.OpenClawWindowsLauncherName+": "+err.Error())
	}

	var result model.JobVerificationRequest
	switch snapshot.previous.TaskState {
	case model.OpenClawTaskRunning, model.OpenClawTaskQueued:
		if err := e.taskCmdlet(ctx, "Start"); err != nil {
			problems = append(problems, "start previous gateway: "+err.Error())
		}
		result = d.health(ctx, port, "rollback")
	case model.OpenClawTaskReady:
		result = d.verification("rollback", "restore previous OpenClaw gateway task", "previous gateway was not running", "", 0, true)
	default:
		if err := e.taskCmdlet(ctx, "Disable"); err != nil {
			problems = append(problems, "disable the task again: "+err.Error())
		}
		stdout := "previous gateway task was disabled; it is disabled again"
		if !snapshot.previous.LauncherExisted {
			stdout = "first install removed; no " + model.OpenClawWindowsLauncherName + " left behind and the task is disabled again"
		}
		result = d.verification("rollback", "restore previous OpenClaw gateway task", stdout, "", 0, true)
	}
	if len(problems) > 0 {
		result.Passed = false
		result.ExitCode = 1
		result.StderrExcerpt = excerpt(strings.Join(append(problems, result.StderrExcerpt), "; "), maxExecOutput)
	}
	if !result.Passed {
		result.StderrExcerpt = excerpt("health still failing after rollback; "+result.StderrExcerpt, maxExecOutput)
		reportFailure(failureJob, "ERROR: job %s health still failing after rollback: %s", job.JobID, result.StderrExcerpt)
	}
	return result
}
