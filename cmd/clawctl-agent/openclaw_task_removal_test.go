package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const openClawWindowsRemovalSpec = `{"kind":"package-removal","schema_version":1,"package_id":"openclaw","target_os":"windows"}`

// taskRemoval is the removal's Task Scheduler step on the fixture's machine.
func (f *taskFixture) taskRemoval() openClawTaskRemoval {
	return openClawTaskRemoval{executor: func(string) openclawTaskExecutor { return f.executor() },
		stopLimit: 50 * time.Millisecond}
}

// windowsRemoval is the whole removal on the fixture's machine, with no other
// program running from the OpenClaw folder.
func (f *taskFixture) windowsRemoval() packageRemovalExecutor {
	return packageRemovalExecutor{home: f.path(winHome), targetOS: "windows",
		now:             func() time.Time { return time.Date(2026, 12, 17, 5, 0, 0, 0, time.UTC) },
		runningPrograms: func() ([]runningProgram, error) { return nil, nil },
		task:            f.taskRemoval()}
}

func (f *taskFixture) remove() ([]model.JobVerificationRequest, error) {
	return f.windowsRemoval().Run(context.Background(), removalJob(openClawWindowsRemovalSpec, "openclaw", "openclaw"))
}

func wantTaskRejected(t *testing.T, changed bool, err error, want ...string) {
	t.Helper()
	var reject *rejectError
	if changed || !errors.As(err, &reject) || reject.Code != deploy.PreconditionFailed {
		t.Fatalf("prepare = %v, %v; want a precondition rejection that changed nothing", changed, err)
	}
	for _, part := range want {
		if !strings.Contains(reject.Detail, part) {
			t.Fatalf("rejection %q does not say %q", reject.Detail, part)
		}
	}
}

func TestOpenClawTaskRemovalStopsTheGatewayAndDisablesTheTask(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18789")
	changed, err := f.taskRemoval().prepare(context.Background(), winHome)
	if err != nil || !changed {
		t.Fatalf("prepare = %v, %v; want changed", changed, err)
	}
	if want := []string{"Stop", "terminate 650", "Disable"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls = %q, want %q", f.calls, want)
	}
	if f.state != taskDisabled || len(f.procs) != 0 {
		t.Fatalf("task state %d with %d gateways left; want disabled and none", f.state, len(f.procs))
	}
}

func TestOpenClawTaskRemovalDisablesAReadyTaskWithNoGateway(t *testing.T) {
	f := newTaskFixture(t)
	f.state = taskReady
	changed, err := f.taskRemoval().prepare(context.Background(), winHome)
	if err != nil || !changed {
		t.Fatalf("prepare = %v, %v; want changed", changed, err)
	}
	if want := []string{"Disable"}; !reflect.DeepEqual(f.calls, want) || f.state != taskDisabled {
		t.Fatalf("calls = %q, state %d; want only Disable", f.calls, f.state)
	}
}

func TestOpenClawTaskRemovalLeavesADisabledTaskAlone(t *testing.T) {
	f := newTaskFixture(t)
	changed, err := f.taskRemoval().prepare(context.Background(), winHome)
	if err != nil || changed || len(f.calls) != 0 {
		t.Fatalf("prepare = %v, %v, calls %q; want nothing changed", changed, err, f.calls)
	}
}

// Someone pointed the task at another program. It is not AI-Intune's to stop,
// even with AI-Intune's gateway running.
func TestOpenClawTaskRemovalRefusesATaskThatRunsSomethingElse(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18789")
	f.managed = false
	changed, err := f.taskRemoval().prepare(context.Background(), winHome)
	wantTaskRejected(t, changed, err, model.OpenClawWindowsTask, "Agent installer", "nothing was deleted")
	if len(f.calls) != 0 || len(f.procs) != 1 {
		t.Fatalf("calls = %q with %d gateways; want nothing touched", f.calls, len(f.procs))
	}
}

// With no task at all (an Agent installed before the task existed), a gateway
// still running from the folder is ended, and there is nothing to disable.
func TestOpenClawTaskRemovalEndsAGatewayWithNoTask(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18789")
	f.found = false
	changed, err := f.taskRemoval().prepare(context.Background(), winHome)
	if err != nil || !changed {
		t.Fatalf("prepare = %v, %v; want changed", changed, err)
	}
	if want := []string{"terminate 650"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls = %q, want %q", f.calls, want)
	}
}

// A node.exe running another OpenClaw command from the folder, or a gateway
// from somewhere else, is not AI-Intune's gateway and stays.
func TestOpenClawTaskRemovalLeavesOtherNodeProcessesAlone(t *testing.T) {
	f := newTaskFixture(t)
	f.procs = []winProcess{
		{pid: 700, argv: []string{f.node(), f.index(winOldVer), "doctor"}},
		{pid: 701, argv: []string{f.node(), `C:\Users\ann\openclaw\dist\index.js`, "gateway"}},
	}
	changed, err := f.taskRemoval().prepare(context.Background(), winHome)
	if err != nil || changed || len(f.calls) != 0 || len(f.procs) != 2 {
		t.Fatalf("prepare = %v, %v, calls %q, %d processes; want nothing touched", changed, err, f.calls, len(f.procs))
	}
}

func TestOpenClawTaskRemovalKeepsTheFolderWhenTheGatewayDoesNotStop(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18789")
	f.stopLeavesTask = true
	got, err := f.remove()
	if err != nil || len(got) != 1 || got[0].Passed || !strings.Contains(got[0].StderrExcerpt, "the gateway did not stop") ||
		!strings.Contains(got[0].StderrExcerpt, "folder were kept") {
		t.Fatalf("Run = %+v, %v; want failed evidence that the gateway did not stop", got, err)
	}
	if strings.Contains(strings.Join(f.calls, ","), "Disable") {
		t.Fatalf("calls = %q; the task was disabled while it still ran", f.calls)
	}
	assertExists(t, f.path(f.index(winOldVer)), "AI-Intune's OpenClaw folder")
}

func TestOpenClawTaskRemovalChangesNothingWhenTheTaskWillNotDisable(t *testing.T) {
	f := newTaskFixture(t)
	f.state = taskReady
	e := f.executor()
	fake := e.powershell
	e.powershell = func(ctx context.Context, script string) (string, string, error) {
		if script == openClawTaskCmdlet("Disable") {
			return "", "Disable-ScheduledTask : Access is denied.", errors.New("exit status 1")
		}
		return fake(ctx, script)
	}
	r := openClawTaskRemoval{executor: func(string) openclawTaskExecutor { return e }}
	changed, err := r.prepare(context.Background(), winHome)
	wantTaskRejected(t, changed, err, "Disable-ScheduledTask", "Access is denied", "nothing was deleted")
}

func TestOpenClawTaskRemovalRefusesWhenTaskSchedulerCannotBeAsked(t *testing.T) {
	f := newTaskFixture(t)
	e := f.executor()
	e.powershell = func(context.Context, string) (string, string, error) {
		return "", "The Task Scheduler service is not available.", errors.New("exit status 1")
	}
	r := openClawTaskRemoval{executor: func(string) openclawTaskExecutor { return e }}
	changed, err := r.prepare(context.Background(), winHome)
	wantTaskRejected(t, changed, err, "could not ask Task Scheduler", "not removed")
}

// The whole removal on Windows: the gateway stops, the task is disabled as
// the installer left it, AI-Intune's folder (gateway.cmd, releases and
// rollback copies) goes, and ~/.openclaw stays.
func TestPackageRemovalExecutorRemovesOpenClawOnWindows(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18789")
	f.write(filepath.Join(winHome, ".local", "share", "clawctl", "openclaw", "snapshots", "job-0", "previous.json"),
		[]byte(`{}`), 0o600)
	got, err := f.remove()
	wantRemovalPassed(t, got, err)
	if f.state != taskDisabled || len(f.procs) != 0 {
		t.Fatalf("task state %d with %d gateways left; want disabled and none", f.state, len(f.procs))
	}
	assertGone(t, f.path(filepath.Join(winHome, ".local", "share", "clawctl", "openclaw")), "AI-Intune's OpenClaw folder")
	assertExists(t, f.path(filepath.Join(winHome, ".openclaw", "openclaw.json")), "the user's .openclaw")
	assertExists(t, f.path(filepath.Join(winHome, ".openclaw", "state", "openclaw.sqlite")), "the user's OpenClaw database")
	assertExists(t, f.path(f.node()), "AI-Intune's Node runtime")
}

// A program running from the folder still turns the removal down before
// Task Scheduler is touched.
func TestPackageRemovalOnWindowsChecksRunningProgramsBeforeTheTask(t *testing.T) {
	f := newTaskFixture(t)
	f.manageOld(winOldVer, f.node(), "18789")
	program := filepath.Join(f.path(winHome), ".local", "share", "clawctl", "openclaw", "releases", winOldVer, "tool.exe")
	e := f.windowsRemoval()
	e.runningPrograms = func() ([]runningProgram, error) {
		return []runningProgram{{pid: 77, path: program}}, nil
	}
	got, err := e.Run(context.Background(), removalJob(openClawWindowsRemovalSpec, "openclaw", "openclaw"))
	wantRemovalRejected(t, got, err, "tool.exe")
	if len(f.calls) != 0 || f.state != taskRunning {
		t.Fatalf("calls = %q, state %d; want Task Scheduler untouched", f.calls, f.state)
	}
	if _, statErr := os.Lstat(f.path(f.index(winOldVer))); statErr != nil {
		t.Fatalf("folder changed: %v", statErr)
	}
}
