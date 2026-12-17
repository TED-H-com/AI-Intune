package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/probe"
)

// openClawLaunchdStopLimit bounds the wait for AI-Intune's gateway to leave
// launchd and exit after launchctl bootout, so a stuck job leaves time to
// report it within the removal's own timeout.
const openClawLaunchdStopLimit = time.Minute

// openClawLaunchdRemoval takes AI-Intune's OpenClaw out of launchd on a Mac
// before its folder is deleted. The zero value uses the real launchctl,
// plutil and process table of the user the Agent runs as.
type openClawLaunchdRemoval struct {
	uid       int
	launchctl execSystemctlFunc
	// run asks plutil about a plist.
	run       execRunFunc
	procArgv  func(pid int) ([]string, error)
	sleep     func(context.Context, time.Duration) error
	stopLimit time.Duration
	// set says uid was given; the zero uid is root's, not "unset".
	set bool
}

func (r openClawLaunchdRemoval) withDefaults() openClawLaunchdRemoval {
	if !r.set {
		r.uid = os.Getuid()
	}
	if r.launchctl == nil {
		r.launchctl = func(ctx context.Context, args ...string) (string, string, error) {
			return runExecutorCommand(ctx, probe.LaunchctlPath, args...)
		}
	}
	if r.run == nil {
		r.run = runExecutorCommand
	}
	if r.procArgv == nil {
		r.procArgv = probe.ProcessArgv
	}
	if r.sleep == nil {
		r.sleep = sleepWithContext
	}
	if r.stopLimit <= 0 {
		r.stopLimit = openClawLaunchdStopLimit
	}
	return r
}

// prepare stops AI-Intune's gateway and deletes its LaunchAgent, so the
// folder can go.
//
// AI-Intune writes ~/Library/LaunchAgents/ai.openclaw.gateway.plist with its
// marker (EnvironmentVariables.CLAWCTL_MANAGED = openclaw-v1) and never
// takes over a LaunchAgent it did not write. So where launchd runs AI-Intune's
// job, removal boots it out, waits for the gateway to exit and deletes the
// plist. Where the LaunchAgent is the user's own (upstream's installer
// writes one with the same label), it is left as it is, and the removal is
// turned down only when that LaunchAgent starts something in AI-Intune's
// folder, which deleting the folder would break. ~/.openclaw is never
// touched, and neither is the gateway's log.
//
// changed says whether launchd or the LaunchAgents folder was changed. A
// *rejectError means nothing was; any other error means the gateway was
// stopped and the folder must stay so a later removal can finish.
func (r openClawLaunchdRemoval) prepare(ctx context.Context, home string) (changed bool, err error) {
	r = r.withDefaults()
	e := openclawLaunchdExecutor{deps: execDeps{home: home, sleep: r.sleep}, uid: r.uid,
		launchctl: r.launchctl, procArgv: r.procArgv}
	plist := e.plistPath()
	root := managedinstall.Root(home, agentadapter.ExecutorKindOpenClaw)

	plistThere := false
	if info, err := os.Lstat(plist); err == nil {
		if !info.Mode().IsRegular() {
			return false, rejectPrecondition(plist + " is not a file AI-Intune wrote, so OpenClaw was not removed. " +
				"Remove it, then remove OpenClaw again.")
		}
		plistThere = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, rejectPrecondition("could not read " + plist + ", so OpenClaw was not removed: " + err.Error())
	}
	job, loaded, err := e.launchdState(ctx)
	if err != nil {
		return false, rejectPrecondition("could not ask launchd about " + model.OpenClawLaunchdLabel +
			", so OpenClaw was not removed: " + err.Error())
	}
	if !loaded && !plistThere {
		return false, nil
	}
	marked := false
	if plistThere {
		if marked, err = r.marked(ctx, plist); err != nil {
			return false, rejectPrecondition(err.Error())
		}
	}

	if loaded {
		fromPlist := job.Path == "" || samePath(job.Path, plist)
		if !fromPlist || !marked {
			// The user's own job: it stays loaded and its file stays.
			where := job.Path
			if where == "" {
				where = plist
			}
			if startsFrom(job.Arguments, root) {
				return false, ownLaunchAgentRejection(where, root)
			}
			if !fromPlist && marked {
				// launchd runs the user's job from another file; AI-Intune's
				// own plist next to it is not loaded and goes.
				if err := os.Remove(plist); err != nil && !errors.Is(err, os.ErrNotExist) {
					return false, rejectPrecondition("delete " + plist + ": " + err.Error() +
						". OpenClaw was not removed, and nothing was deleted.")
				}
				return true, nil
			}
			return false, nil
		}
		stopCtx, cancel := context.WithTimeout(ctx, r.stopLimit)
		stopErr := e.unload(stopCtx, job.PID)
		cancel()
		if stopErr != nil {
			if _, still, stateErr := e.launchdState(ctx); stateErr == nil && still {
				return false, rejectPrecondition("launchctl bootout " + e.launchdTarget() + ": " + stopErr.Error() +
					". OpenClaw was not removed, and nothing was deleted.")
			}
			return true, fmt.Errorf("OpenClaw left launchd but did not exit: %v; %s and OpenClaw's folder were kept",
				stopErr, plist)
		}
		if err := os.Remove(plist); err != nil && !errors.Is(err, os.ErrNotExist) {
			return true, fmt.Errorf("delete %s: %v; OpenClaw was stopped, and its folder was kept", plist, err)
		}
		return true, nil
	}

	// launchd has no such job, so nothing runs from the plist now.
	if !marked {
		args, err := r.programArguments(ctx, plist)
		if err != nil {
			return false, rejectPrecondition(err.Error())
		}
		if startsFrom(args, root) {
			return false, ownLaunchAgentRejection(plist, root)
		}
		return false, nil
	}
	if err := os.Remove(plist); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, rejectPrecondition("delete " + plist + ": " + err.Error() +
			". OpenClaw was not removed, and nothing was deleted.")
	}
	return true, nil
}

// marked asks plutil for the one key that marks AI-Intune's plist, as the
// probe does. A plist without it is the user's own; one plutil cannot read
// is an error, since AI-Intune cannot tell whose it is.
func (r openClawLaunchdRemoval) marked(ctx context.Context, plist string) (bool, error) {
	out, stderr, err := r.run(ctx, probe.PlutilPath, "-extract",
		"EnvironmentVariables."+model.OpenClawLaunchdMarkerKey, "raw", "-o", "-", plist)
	if err == nil {
		return strings.TrimSpace(out) == model.OpenClawLaunchdMarker, nil
	}
	if plutilNoValue(out, stderr) {
		return false, nil
	}
	return false, fmt.Errorf("could not read %s, so OpenClaw was not removed: %s", plist, commandErr(stderr, err))
}

// programArguments reads the command a LaunchAgent that launchd has not
// loaded would start. It never reads the plist's environment.
func (r openClawLaunchdRemoval) programArguments(ctx context.Context, plist string) ([]string, error) {
	var args []string
	for _, key := range []string{"ProgramArguments", "Program"} {
		out, stderr, err := r.run(ctx, probe.PlutilPath, "-extract", key, "json", "-o", "-", plist)
		if err != nil {
			if plutilNoValue(out, stderr) {
				continue
			}
			return nil, fmt.Errorf("could not read %s, so OpenClaw was not removed: %s", plist, commandErr(stderr, err))
		}
		if key == "Program" {
			var program string
			if json.Unmarshal([]byte(out), &program) != nil {
				return nil, fmt.Errorf("%s has a Program that is not a string, so OpenClaw was not removed", plist)
			}
			args = append(args, program)
			continue
		}
		var list []string
		if json.Unmarshal([]byte(out), &list) != nil {
			return nil, fmt.Errorf("%s has ProgramArguments that are not a list of strings, so OpenClaw was not removed", plist)
		}
		args = append(args, list...)
	}
	return args, nil
}

func plutilNoValue(stdout, stderr string) bool {
	return strings.Contains(stdout+stderr, "No value at that key path")
}

// startsFrom says whether a command names root or a path in it.
func startsFrom(args []string, root string) bool {
	for _, arg := range args {
		if samePath(arg, root) || underDir(arg, root) {
			return true
		}
	}
	return false
}

func ownLaunchAgentRejection(plist, root string) error {
	return rejectPrecondition(fmt.Sprintf("OpenClaw runs from your own LaunchAgent %s, which starts AI-Intune's copy in %s. "+
		"AI-Intune does not change a LaunchAgent it did not write, so OpenClaw was not removed, and nothing was deleted. "+
		"Point that LaunchAgent at your own OpenClaw, then remove OpenClaw again.", plist, root))
}
