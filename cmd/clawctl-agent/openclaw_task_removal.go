package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// openClawTaskStopLimit bounds the wait for AI-Intune's gateway to stop on
// Windows, so a node.exe that will not end leaves time to report it within
// the removal's own timeout.
const openClawTaskStopLimit = time.Minute

// openClawTaskRemoval takes AI-Intune's OpenClaw out of the installer's task
// \clawctl\openclaw-gateway on Windows before its folder is deleted. The
// zero value asks the real Task Scheduler and process table, as the Agent's
// account.
type openClawTaskRemoval struct {
	// executor drives the task and the node.exe processes the way the
	// OpenClaw job does; nil uses the real ones for home.
	executor  func(home string) openclawTaskExecutor
	stopLimit time.Duration
}

// prepare stops AI-Intune's gateway and disables the task, so the folder can
// go.
//
// The Agent installer registers \clawctl\openclaw-gateway on every Windows
// device, disabled, with one fixed action: cmd.exe runs gateway.cmd in
// AI-Intune's OpenClaw folder. The Agent may end, disable and enable the
// task but cannot unregister it, so removal ends the task, ends every
// node.exe still running OpenClaw's gateway from that folder (ending the
// task does not end the node.exe cmd.exe started) and disables the task, as
// the installer left it. gateway.cmd goes with the folder, and a later
// install writes it again and enables the task. A task whose action is no
// longer the installer's is not AI-Intune's to stop, so the removal is
// turned down. ~/.openclaw is never touched.
//
// changed says whether Task Scheduler or a process was changed. A
// *rejectError means nothing was; any other error means something was and
// the folder must stay so a later removal can finish.
func (r openClawTaskRemoval) prepare(ctx context.Context, home string) (changed bool, err error) {
	var e openclawTaskExecutor
	if r.executor != nil {
		e = r.executor(home)
	} else {
		e = openclawTaskExecutor{deps: execDeps{home: home}, systemRoot: os.Getenv("SystemRoot")}
	}
	e = e.withDefaults()
	stopLimit := r.stopLimit
	if stopLimit <= 0 {
		stopLimit = openClawTaskStopLimit
	}

	task, err := e.readTask(ctx)
	if err != nil {
		return false, rejectPrecondition("could not ask Task Scheduler about " + model.OpenClawWindowsTask +
			", so OpenClaw was not removed: " + err.Error())
	}
	if task.Found && !task.Managed {
		return false, rejectPrecondition(model.OpenClawWindowsTask + " no longer runs the " +
			model.OpenClawWindowsLauncherName + " the Agent installer registered, so AI-Intune does not stop it. " +
			"OpenClaw was not removed, and nothing was deleted. Run the Agent installer again to put the task back, " +
			"then remove OpenClaw again.")
	}
	procs, err := e.processes()
	if err != nil {
		return false, rejectPrecondition("could not list node.exe processes, so OpenClaw was not removed: " + err.Error())
	}
	root := e.deps.openClawRoot()
	gateways := 0
	for _, p := range procs {
		if gatewayArgv(p.Argv, root) {
			gateways++
		}
	}
	running := task.State == model.OpenClawTaskRunning || task.State == model.OpenClawTaskQueued || gateways > 0
	enabled := task.Found && task.State != model.OpenClawTaskDisabled
	if !running && !enabled {
		return false, nil
	}

	if running {
		stopCtx, cancel := context.WithTimeout(ctx, stopLimit)
		stopErr := e.stopGateway(stopCtx)
		cancel()
		if stopErr != nil {
			return true, fmt.Errorf("OpenClaw's gateway did not stop: %v; %s and OpenClaw's folder were kept",
				stopErr, model.OpenClawWindowsTask)
		}
	}
	if enabled {
		if err := e.taskCmdlet(ctx, "Disable"); err != nil {
			if !running {
				return false, rejectPrecondition(err.Error() + ". OpenClaw was not removed, and nothing was deleted.")
			}
			return true, fmt.Errorf("%v; OpenClaw was stopped, and its folder was kept", err)
		}
	}
	return true, nil
}
