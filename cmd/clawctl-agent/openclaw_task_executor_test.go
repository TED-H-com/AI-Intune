package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
)

const (
	winHome        = "/home/ann"
	winOldVer      = "2026.6.6"
	winNodeVersion = "24.15.0"
	winOldNode     = "24.10.0"
)

// Task Scheduler's TASK_STATE numbers.
const (
	taskDisabled = 1
	taskQueued   = 2
	taskReady    = 3
	taskRunning  = 4
)

type winProcess struct {
	pid  int
	argv []string
}

// taskFixture stands in for one Windows machine: a file system under root,
// Task Scheduler's view of \clawctl\openclaw-gateway, the node.exe processes
// and the gateway's health. Start-ScheduledTask reads the gateway.cmd the
// executor wrote, the way cmd.exe does, and starts the node.exe it names;
// ending the task leaves that node.exe running, as on Windows.
type taskFixture struct {
	t        *testing.T
	root     string
	body     []byte
	install  *model.OpenClawInstall
	found    bool
	managed  bool
	state    int
	procs    []winProcess
	nextPID  int
	calls    []string
	npmCalls int
	// healthy says whether a gateway node.exe with these arguments answers
	// /health.
	healthy func(argv []string) bool
	// stopLeavesTask keeps the task running after Stop-ScheduledTask.
	stopLeavesTask bool
	startErr       error
	portErr        error
}

func newTaskFixture(t *testing.T) *taskFixture {
	t.Helper()
	f := &taskFixture{t: t, root: t.TempDir(), body: []byte("openclaw tarball"), nextPID: 900,
		found: true, managed: true, state: taskDisabled, healthy: func([]string) bool { return true }}
	f.install = &model.OpenClawInstall{Service: model.OpenClawServiceScheduledTask, UnitFound: true, UnitManaged: true,
		UnitPath: model.OpenClawWindowsTask, TaskState: model.OpenClawTaskDisabled,
		RunningDirReason: "AI-Intune has not written gateway.cmd yet, so the task has nothing to run"}
	for _, dir := range []string{
		filepath.Join(winHome, ".local", "share"),
		filepath.Join(winHome, ".openclaw", "state"),
	} {
		if err := os.MkdirAll(f.path(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.nodeRuntime(winNodeVersion)
	f.write(filepath.Join(winHome, ".openclaw", "openclaw.json"), []byte(`{"token":"never print this"}`), 0o600)
	f.write(filepath.Join(winHome, ".openclaw", "state", "openclaw.sqlite"), []byte("old-db"), 0o600)
	return f
}

// nodeRuntime installs AI-Intune's Node runtime release version and points
// its current file at it, as the Node runtime job does on Windows.
func (f *taskFixture) nodeRuntime(version string) {
	f.write(f.nodeOf(version), []byte("node"), 0o755)
	f.write(f.npmOf(version), []byte("npm"), 0o644)
	f.write(filepath.Join(winHome, ".local", "share", "clawctl", "node-runtime", "current"),
		[]byte(`releases\`+version+"\n"), 0o600)
}

func (f *taskFixture) path(logical string) string {
	return filepath.Join(f.root, strings.TrimPrefix(filepath.Clean(logical), string(filepath.Separator)))
}

func (f *taskFixture) write(logical string, b []byte, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(f.path(logical)), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.path(logical), b, mode); err != nil {
		f.t.Fatal(err)
	}
}

func (f *taskFixture) read(logical string) string {
	f.t.Helper()
	b, err := os.ReadFile(f.path(logical))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}

func (f *taskFixture) nodeOf(version string) string {
	return filepath.Join(winHome, ".local", "share", "clawctl", "node-runtime", "releases", version, "bin", "node.exe")
}

func (f *taskFixture) npmOf(version string) string {
	return filepath.Join(winHome, ".local", "share", "clawctl", "node-runtime", "releases", version,
		"lib", "node_modules", "npm", "bin", "npm-cli.js")
}

func (f *taskFixture) node() string { return f.nodeOf(winNodeVersion) }

func (f *taskFixture) launcher() string { return probe.OpenClawWindowsLauncherPath(winHome) }

func (f *taskFixture) releasePkg(version string) string {
	return filepath.Join(winHome, ".local", "share", "clawctl", "openclaw", "releases", version, "node_modules", "openclaw")
}

func (f *taskFixture) index(version string) string {
	return filepath.Join(f.releasePkg(version), "dist", "index.js")
}

func (f *taskFixture) current() string {
	return filepath.Join(winHome, ".local", "share", "clawctl", "openclaw", "current")
}

func (f *taskFixture) job() model.JobResponse {
	sum := sha256.Sum256(f.body)
	digest := hex.EncodeToString(sum[:])
	spec := fmt.Sprintf(`{"kind":"openclaw","version":%q,"artifact":{"sha256":%q,"size":%d,"url":"/v1/artifacts/%s","engines_node":">=22.22.3 <23 || >=24.10.0 <25 || >=25.9.0"}}`,
		testVersion, digest, len(f.body), digest)
	return model.JobResponse{JobID: "job-1", ResourceKind: agentadapter.ExecutorKindOpenClaw,
		ResourceID: agentadapter.ExecutorKindOpenClaw, Spec: []byte(spec), ArtifactDigest: "sha256:" + digest,
		ExecutionTimeout: 1}
}

// manageOld makes this machine run release version on Node node from a
// gateway.cmd AI-Intune wrote earlier, with the task running.
func (f *taskFixture) manageOld(version, node, port string) {
	f.write(filepath.Join(f.releasePkg(version), "package.json"), []byte(`{"version":"`+version+`"}`), 0o644)
	f.write(f.index(version), []byte("index"), 0o644)
	f.write(f.current(), []byte(`releases\`+version+"\n"), 0o600)
	argv := []string{node, f.index(version), "gateway", "--port", port}
	body, err := model.OpenClawWindowsLauncher(argv)
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(f.launcher(), body, 0o644)
	f.state = taskRunning
	f.procs = append(f.procs, winProcess{pid: 650, argv: argv})
	matched := true
	f.install = &model.OpenClawInstall{Service: model.OpenClawServiceScheduledTask, UnitFound: true, UnitManaged: true,
		UnitPath: model.OpenClawWindowsTask, TaskState: model.OpenClawTaskRunning, MainPID: 650,
		ExecStart: strings.Join(argv, " "), NodePath: node, RunningDir: f.releasePkg(version),
		GatewayArgs: []string{"gateway", "--port", port}, ProcessMatchesUnit: &matched}
}

func (f *taskFixture) executor() openclawTaskExecutor {
	d := execDeps{home: winHome, fsRoot: f.root, hubURL: "https://hub.example", token: "secret",
		now: func() time.Time { return jobsTestNow },
		// Every wait ends at once: the fake Task Scheduler and process table
		// answer at once, so only a check that would wait for ever reaches
		// here.
		sleep:    func(context.Context, time.Duration) error { return context.DeadlineExceeded },
		discover: func(context.Context) *model.OpenClawInstall { c := *f.install; return &c },
		dbDir: func() (string, string, bool) {
			return filepath.Join(winHome, ".openclaw", "state"), "consolidated", true
		},
		httpGet: func(ctx context.Context, rawURL string) (*http.Response, error) {
			if strings.Contains(rawURL, "/v1/artifacts/") {
				return response(http.StatusOK, f.body), nil
			}
			for _, p := range f.procs {
				if gatewayArgv(p.argv, filepath.Join(winHome, ".local", "share", "clawctl", "openclaw")) && f.healthy(p.argv) &&
					strings.HasSuffix(rawURL, ":"+p.argv[len(p.argv)-1]+"/health") {
					return response(http.StatusOK, []byte(`{"ok":true}`)), nil
				}
			}
			return nil, errors.New("connection refused")
		},
		run:    f.run,
		runEnv: f.runEnv,
	}
	return openclawTaskExecutor{deps: d, systemRoot: `C:\Windows`, powershell: f.powershell,
		processes: func() ([]probe.NodeProcess, error) {
			out := make([]probe.NodeProcess, 0, len(f.procs))
			for _, p := range f.procs {
				out = append(out, probe.NodeProcess{PID: p.pid, Argv: p.argv})
			}
			return out, nil
		},
		terminate: func(pid int, match func([]string) bool) (bool, error) {
			for n, p := range f.procs {
				if p.pid == pid && match(p.argv) {
					f.calls = append(f.calls, fmt.Sprintf("terminate %d", pid))
					f.procs = append(f.procs[:n], f.procs[n+1:]...)
					return true, nil
				}
			}
			return false, nil
		},
		portFree: func(int) error { return f.portErr },
	}
}

func (f *taskFixture) runEnv(ctx context.Context, env []string, name string, args ...string) (string, string, error) {
	if len(env) != 1 || !strings.HasPrefix(env[0], "PATH="+filepath.Dir(f.node())+string(os.PathListSeparator)) ||
		name != f.node() || len(args) < 5 || args[0] != f.npmOf(winNodeVersion) {
		return "", "", fmt.Errorf("npm not run by AI-Intune's Node: %v %s %v", env, name, args)
	}
	f.npmCalls++
	prefix := args[4]
	// npm's global prefix on Windows keeps packages in node_modules, with no
	// lib folder.
	pkg := filepath.Join(prefix, "node_modules", "openclaw")
	f.write(filepath.Join(pkg, "package.json"), []byte(fmt.Sprintf(`{"version":%q}`, testVersion)), 0o644)
	f.write(filepath.Join(pkg, "dist", "index.js"), []byte("index"), 0o644)
	return "installed", "", nil
}

func (f *taskFixture) run(ctx context.Context, name string, args ...string) (string, string, error) {
	if name != f.node() && name != f.nodeOf(winOldNode) {
		return "", "", fmt.Errorf("unexpected run: %s %v", name, args)
	}
	switch {
	case reflect.DeepEqual(args, []string{"--version"}):
		return "v" + winNodeVersion + "\n", "", nil
	case len(args) == 5 && args[1] == "config":
		f.calls = append(f.calls, "config set "+args[0])
		return "Updated gateway.mode.\n", "", nil
	case len(args) == 2 && args[1] == "--version":
		version := testVersion
		if strings.Contains(args[0], string(filepath.Separator)+winOldVer+string(filepath.Separator)) {
			version = winOldVer
		}
		return "OpenClaw " + version + "\n", "", nil
	}
	return "", "", fmt.Errorf("unexpected node run: %v", args)
}

func (f *taskFixture) powershell(ctx context.Context, script string) (string, string, error) {
	if script == probe.OpenClawTaskQueryScript {
		if !f.found {
			return "found=0\n", "", nil
		}
		execute, arguments := model.OpenClawWindowsTaskCommand, model.OpenClawWindowsTaskArguments(f.launcher())
		if !f.managed {
			arguments = `/c C:\somewhere\else.cmd`
		}
		b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
		return fmt.Sprintf("found=1\nstate=%d\nactions=1\nexecute=%s\narguments=%s\nlastrun=0001-01-01T00:00:00Z\n",
			f.state, b64(execute), b64(arguments)), "", nil
	}
	for _, verb := range []string{"Enable", "Start", "Stop", "Disable"} {
		if script != openClawTaskCmdlet(verb) {
			continue
		}
		f.calls = append(f.calls, verb)
		switch verb {
		case "Enable":
			if f.state == taskDisabled {
				f.state = taskReady
			}
		case "Disable":
			f.state = taskDisabled
		case "Stop":
			if !f.stopLeavesTask && (f.state == taskRunning || f.state == taskQueued) {
				f.state = taskReady
			}
		case "Start":
			if f.state == taskDisabled {
				return "", "Start-ScheduledTask : The task is disabled.", errors.New("exit status 1")
			}
			if f.startErr != nil {
				return "", "Start-ScheduledTask : failed", f.startErr
			}
			argv, err := model.ParseOpenClawWindowsLauncher([]byte(f.read(f.launcher())))
			if err != nil {
				return "", "", err
			}
			f.state = taskRunning
			f.procs = append(f.procs, winProcess{pid: f.nextPID, argv: argv})
			f.nextPID++
		}
		return "", "", nil
	}
	return "", "", fmt.Errorf("unexpected PowerShell: %s", script)
}

func (f *taskFixture) launcherArgv() []string {
	f.t.Helper()
	argv, err := model.ParseOpenClawWindowsLauncher([]byte(f.read(f.launcher())))
	if err != nil {
		f.t.Fatalf("gateway.cmd is not one AI-Intune writes: %v", err)
	}
	return argv
}

func (f *taskFixture) previous() previousRelease {
	f.t.Helper()
	var previous previousRelease
	path := filepath.Join(winHome, ".local", "share", "clawctl", "openclaw", "snapshots", "job-1", "previous.json")
	if err := json.Unmarshal([]byte(f.read(path)), &previous); err != nil {
		f.t.Fatal(err)
	}
	return previous
}

func TestTaskFirstInstallWritesTheLauncherAndStartsTheTask(t *testing.T) {
	f := newTaskFixture(t)
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"scheduled_task=true", "health=true", "process_cmdline=true", "version=true"}
	if got := ruleIDs(vs); !reflect.DeepEqual(got, want) {
		t.Fatalf("verifications=%v want %v\n%+v", got, want, vs)
	}
	wantArgv := []string{f.node(), f.index(testVersion), "gateway", "--port", "18789"}
	if got := f.launcherArgv(); !reflect.DeepEqual(got, wantArgv) {
		t.Fatalf("gateway.cmd runs %v, want %v", got, wantArgv)
	}
	if f.state != taskRunning || len(f.procs) != 1 || !reflect.DeepEqual(f.procs[0].argv, wantArgv) {
		t.Fatalf("task state=%d processes=%v", f.state, f.procs)
	}
	if got := strings.Join(f.calls, ","); got != "config set "+f.index(testVersion)+",Enable,Start" {
		t.Fatalf("calls=%s", got)
	}
	if got := f.read(f.current()); got != filepath.Join("releases", testVersion)+"\n" {
		t.Fatalf("current=%q", got)
	}
	if f.npmCalls != 1 {
		t.Fatalf("npm calls=%d", f.npmCalls)
	}
	if previous := f.previous(); previous.LauncherExisted || previous.TaskState != model.OpenClawTaskDisabled || previous.RunningDir != "" {
		t.Fatalf("previous=%+v", previous)
	}
}

func TestTaskUpgradeStopsTheOldGatewayAndCarriesItsPort(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18790")
	// A person runs another OpenClaw command from the old release, and a
	// gateway runs from somewhere that is not AI-Intune's.
	status := winProcess{pid: 651, argv: []string{f.node(), f.index(winOldVer), "status"}}
	foreign := winProcess{pid: 652, argv: []string{f.node(), "/opt/elsewhere/dist/index.js", "gateway", "--port", "18800"}}
	f.procs = append(f.procs, status, foreign)
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil || !allPassed(vs) || len(vs) != 4 {
		t.Fatalf("verifications=%v err=%v\n%+v", ruleIDs(vs), err, vs)
	}
	wantArgv := []string{f.node(), f.index(testVersion), "gateway", "--port", "18790"}
	if got := f.launcherArgv(); !reflect.DeepEqual(got, wantArgv) {
		t.Fatalf("gateway.cmd runs %v, want %v", got, wantArgv)
	}
	got := strings.Join(f.calls, ",")
	if !strings.HasPrefix(got, "Stop,terminate 650,config set ") || strings.Contains(got, "Enable") {
		t.Fatalf("the old gateway was not stopped before openclaw.json changed, or the enabled task was enabled again: %s", got)
	}
	want := []winProcess{status, foreign, {pid: 900, argv: wantArgv}}
	if !reflect.DeepEqual(f.procs, want) {
		t.Fatalf("processes=%v want %v", f.procs, want)
	}
	if previous := f.previous(); !previous.LauncherExisted || previous.TaskState != model.OpenClawTaskRunning ||
		previous.RunningDir != f.releasePkg(winOldVer) {
		t.Fatalf("previous=%+v", previous)
	}
	for _, v := range vs {
		if strings.Contains(v.StdoutExcerpt+v.StderrExcerpt, "never print this") {
			t.Fatalf("evidence carries a secret: %+v", v)
		}
	}
}

func TestTaskUpgradeRollsBackWhenTheNewGatewayIsUnhealthy(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18790")
	oldLauncher := f.read(f.launcher())
	f.healthy = func(argv []string) bool { return len(argv) > 1 && argv[1] == f.index(winOldVer) }
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"scheduled_task=true", "health=false", "process_cmdline=true", "version=true", "rollback=true"}
	if got := ruleIDs(vs); !reflect.DeepEqual(got, want) {
		t.Fatalf("verifications=%v want %v\n%+v", got, want, vs)
	}
	if got := f.read(f.launcher()); got != oldLauncher {
		t.Fatalf("gateway.cmd after rollback:\n%s\nwant the earlier one:\n%s", got, oldLauncher)
	}
	if f.state != taskRunning || len(f.procs) != 1 || f.procs[0].argv[1] != f.index(winOldVer) {
		t.Fatalf("after rollback task state=%d processes=%v", f.state, f.procs)
	}
	if got := f.read(f.current()); got != filepath.Join("releases", winOldVer)+"\n" {
		t.Fatalf("current=%q", got)
	}
	if got := f.read(filepath.Join(winHome, ".openclaw", "state", "openclaw.sqlite")); got != "old-db" {
		t.Fatalf("database after rollback=%q", got)
	}
	if got := f.read(filepath.Join(winHome, ".openclaw", "openclaw.json")); got != `{"token":"never print this"}` {
		t.Fatalf("openclaw.json after rollback=%q", got)
	}
}

func TestTaskFailedFirstInstallLeavesTheTaskDisabledAndNoLauncher(t *testing.T) {
	f := newTaskFixture(t)
	f.healthy = func([]string) bool { return false }
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	last := vs[len(vs)-1]
	if last.RuleID != "rollback" || !last.Passed || !strings.Contains(last.StdoutExcerpt, "no gateway.cmd left behind") {
		t.Fatalf("rollback=%+v", last)
	}
	if _, err := os.Lstat(f.path(f.launcher())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("gateway.cmd left behind: %v", err)
	}
	if _, err := os.Lstat(f.path(f.current())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("current left behind: %v", err)
	}
	if f.state != taskDisabled || len(f.procs) != 0 {
		t.Fatalf("after rollback task state=%d processes=%v", f.state, f.procs)
	}
}

func TestTaskStartFailureRollsBack(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18789")
	oldLauncher := f.read(f.launcher())
	f.startErr = errors.New("exit status 1")
	e := f.executor()
	powershell := e.powershell
	e.powershell = func(ctx context.Context, script string) (string, string, error) {
		// The new launcher fails to start; the earlier one starts again.
		if script == openClawTaskCmdlet("Start") && f.read(f.launcher()) == oldLauncher {
			f.startErr = nil
		}
		return powershell(ctx, script)
	}
	vs, err := e.Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	if got := ruleIDs(vs); !reflect.DeepEqual(got, []string{"switch=false", "rollback=true"}) {
		t.Fatalf("verifications=%v\n%+v", got, vs)
	}
	if !strings.Contains(vs[0].StderrExcerpt, "Start-ScheduledTask") {
		t.Fatalf("switch evidence=%+v", vs[0])
	}
	if f.read(f.launcher()) != oldLauncher || f.state != taskRunning || f.procs[0].argv[1] != f.index(winOldVer) {
		t.Fatalf("after rollback state=%d processes=%v", f.state, f.procs)
	}
}

// A gateway on an older Node runtime release moves to the current one even
// when its OpenClaw release is already the target, since gateway.cmd names
// the Node release folder itself.
func TestTaskSameReleaseOnAnOlderNodeMovesToTheCurrentNode(t *testing.T) {
	f := newTaskFixture(t)
	f.write(f.nodeOf(winOldNode), []byte("node"), 0o755)
	f.manageOld(testVersion, f.nodeOf(winOldNode), "18789")
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil || !allPassed(vs) {
		t.Fatalf("verifications=%v err=%v\n%+v", ruleIDs(vs), err, vs)
	}
	if got := f.launcherArgv()[0]; got != f.node() {
		t.Fatalf("gateway.cmd runs %s, want the current Node runtime %s", got, f.node())
	}
	if f.npmCalls != 0 || !strings.Contains(vs[0].StdoutExcerpt, "reused existing release") {
		t.Fatalf("npm calls=%d task evidence=%+v", f.npmCalls, vs[0])
	}
}

func TestTaskAlreadyOnTargetOnlyVerifies(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(testVersion, f.node(), "18789")
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil || !allPassed(vs) || len(vs) != 4 {
		t.Fatalf("verifications=%v err=%v\n%+v", ruleIDs(vs), err, vs)
	}
	if !strings.Contains(vs[0].StdoutExcerpt, "already on target release") || len(f.calls) != 0 || f.npmCalls != 0 {
		t.Fatalf("task evidence=%+v calls=%v npm=%d", vs[0], f.calls, f.npmCalls)
	}
}

// A gateway.cmd an Agent before launcher v2 wrote ran the gateway once, so
// a job on the release it already runs still rewrites it to run the gateway
// again when it exits.
func TestTaskOlderLauncherOnTargetIsRewrittenToRestartTheGateway(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(testVersion, f.node(), "18789")
	argv := f.launcherArgv()
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = `"` + arg + `"`
	}
	v1 := "@echo off\r\nrem AI-Intune managed OpenClaw launcher v1\r\n" +
		`set "PATH=` + filepath.Dir(argv[0]) + `;%PATH%"` + "\r\n" + strings.Join(quoted, " ") + "\r\n"
	f.write(f.launcher(), []byte(v1), 0o644)
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil || !allPassed(vs) {
		t.Fatalf("verifications=%v err=%v\n%+v", ruleIDs(vs), err, vs)
	}
	if body := f.read(f.launcher()); !strings.Contains(body, "launcher v2") || !strings.Contains(body, "goto gateway") {
		t.Fatalf("gateway.cmd =\n%s\nwant the v2 launcher that runs the gateway again", body)
	}
	if f.npmCalls != 0 || !strings.Contains(vs[0].StdoutExcerpt, "reused existing release") {
		t.Fatalf("npm calls=%d task evidence=%+v", f.npmCalls, vs[0])
	}
}

func TestTaskProcessOnAnotherNodeFails(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(testVersion, f.node(), "18789")
	f.procs[0].argv[0] = `C:\Program Files\nodejs\node.exe`
	vs := f.executor().verify(context.Background(), f.node(), f.index(testVersion), testVersion, 18789, "")
	if vs[2].RuleID != "process_cmdline" || vs[2].Passed || !strings.Contains(vs[2].StderrExcerpt, "is not "+f.node()) {
		t.Fatalf("process evidence=%+v", vs[2])
	}
}

// Stop-ScheduledTask that does not end the task, or a gateway that cannot be
// ended, leaves the switch failing on its own wait, and nothing of the old
// release's state is copied while it still runs.
func TestTaskSwitchFailsWhenTheGatewayDoesNotStop(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18789")
	f.stopLeavesTask = true
	vs, err := f.executor().Run(context.Background(), f.job())
	if err != nil {
		t.Fatal(err)
	}
	if vs[0].RuleID != "switch" || vs[0].Passed || !strings.Contains(vs[0].StderrExcerpt, "the gateway did not stop") {
		t.Fatalf("verifications=%v\n%+v", ruleIDs(vs), vs)
	}
	if strings.Contains(strings.Join(f.calls, ","), "config set") {
		t.Fatalf("openclaw.json changed while the gateway still ran: %v", f.calls)
	}
}

func TestTaskGateRefusesWithoutWriting(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *taskFixture)
		want  string
	}{
		{"no task", func(f *taskFixture) { f.found = false }, "installer registers it"},
		{"changed action", func(f *taskFixture) { f.managed = false }, "does not run the launcher the Agent installer registers"},
		{"undocumented state", func(f *taskFixture) { f.state = 9 }, "reports state 9"},
		{"foreign launcher", func(f *taskFixture) {
			f.write(f.launcher(), []byte("@echo off\r\nnode C:\\x\\dist\\index.js gateway\r\n"), 0o644)
		}, "is not a launcher AI-Intune writes"},
		{"no Node runtime", func(f *taskFixture) {
			if err := os.Remove(f.path(filepath.Join(winHome, ".local", "share", "clawctl", "node-runtime", "current"))); err != nil {
				f.t.Fatal(err)
			}
		}, "install the Node runtime first"},
		{"no npm", func(f *taskFixture) {
			if err := os.Remove(f.path(f.npmOf(winNodeVersion))); err != nil {
				f.t.Fatal(err)
			}
		}, "has no npm"},
		{"port taken", func(f *taskFixture) { f.portErr = errors.New("address in use") }, "another program listens on 127.0.0.1:18789"},
		{"launcher changed without a restart", func(f *taskFixture) {
			f.manageOld(winOldVer, f.node(), "18789")
			matched := false
			f.install.ProcessMatchesUnit = &matched
		}, "ProcessMatchesUnit=false"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTaskFixture(t)
			tc.setup(f)
			before := f.state
			_, err := f.executor().Run(context.Background(), f.job())
			var rejected *rejectError
			if !errors.As(err, &rejected) || rejected.Code != deploy.PreconditionFailed || !strings.Contains(rejected.Detail, tc.want) {
				t.Fatalf("err=%v want precondition containing %q", err, tc.want)
			}
			if len(f.calls) != 0 || f.npmCalls != 0 || f.state != before {
				t.Fatalf("a refused job changed something: calls=%v npm=%d state=%d", f.calls, f.npmCalls, f.state)
			}
		})
	}
}

func TestGatewayArgvMatchesOnlyAIIntunesGateway(t *testing.T) {
	root := `C:\Users\Ann\.local\share\clawctl\openclaw`
	index := root + `\releases\2026.6.10\node_modules\openclaw\dist\index.js`
	cases := []struct {
		argv []string
		want bool
	}{
		{[]string{"node.exe", index, "gateway", "--port", "18789"}, true},
		{[]string{"node.exe", strings.ToUpper(index), "GATEWAY"}, true},
		{[]string{"node.exe", index, "status"}, false},
		{[]string{"node.exe", index}, false},
		{[]string{"node.exe", `C:\elsewhere\dist\index.js`, "gateway"}, false},
		{[]string{index, "gateway"}, false},
	}
	for _, tc := range cases {
		if filepath.Separator != '\\' {
			// probe.PathUnderFold compares with the host's separator.
			for n := range tc.argv {
				tc.argv[n] = strings.ReplaceAll(tc.argv[n], `\`, "/")
			}
		}
		r := root
		if filepath.Separator != '\\' {
			r = strings.ReplaceAll(root, `\`, "/")
		}
		if got := gatewayArgv(tc.argv, r); got != tc.want {
			t.Errorf("gatewayArgv(%v) = %v, want %v", tc.argv, got, tc.want)
		}
	}
}

func TestOpenClawTaskCmdletNamesOnlyTheGatewayTask(t *testing.T) {
	if got := openClawTaskCmdlet("Start"); got != `Start-ScheduledTask -TaskPath '\clawctl\' -TaskName 'openclaw-gateway' -ErrorAction Stop` {
		t.Fatalf("Start = %s", got)
	}
	if got := openClawTaskCmdlet("Disable"); !strings.HasSuffix(got, "-ErrorAction Stop | Out-Null") {
		t.Fatalf("Disable = %s", got)
	}
}
