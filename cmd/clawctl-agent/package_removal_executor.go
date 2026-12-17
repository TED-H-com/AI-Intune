package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// packageRemovalExecutor removes the copy of a package that AI-Intune
// installed under ~/.local/share/clawctl/<id>. It never touches anything
// outside that managed root: sign-in state, OAuth tokens, API keys and
// settings stay where the user put them. BAT Server is the one package with
// a service: its user unit is stopped and disabled first (see
// stopBATServerService), and its token and data, which live in the managed
// root, go with it. The Node runtime is removed only while no user service
// runs on it (see userServiceOnManagedNode) and, on macOS and Windows, while
// no launchd job, Startup file, Run value or scheduled task starts from it
// (see nodeRuntimeInUse); otherwise nothing changes.
// OpenClaw on a Mac runs from AI-Intune's own LaunchAgent, which is booted out
// of launchd and deleted first; a LaunchAgent of the user's own stays (see
// openClawLaunchdRemoval.prepare).
// OpenClaw on Windows runs in the Agent installer's task
// \clawctl\openclaw-gateway, which is ended and disabled and whose gateway
// node.exe is ended first (see openClawTaskRemoval.prepare).
// OpenClaw on the installer's unit is stopped and disabled and loses
// AI-Intune's drop-in first; on the user's own unit it is handed back to the
// user's own start command, restarted if it was running, and must answer on
// its port (see prepareOpenClawRemoval); ~/.openclaw stays. Hermes Agent has no managed
// root: what AI-Intune keeps for it is ~/.config/clawctl/hermes.env, which is
// deleted only after its unit is stopped and disabled and its image deleted
// (see prepareHermesRemoval); the user's Hermes data stays.
//
// Its evidence is only that the managed root (for Hermes, hermes.env) is gone. The Hub counts the
// device as removed when a later observation measures the same root absent.
//
// A removal that stops before it deleted anything or left a service changed
// (a folder AI-Intune did not make, a service that would not stop, an OpenClaw
// hand-back it fully put back) is a rejection with the reason, not failed
// evidence. The Hub records a rejected job as not applied, so the device keeps
// its app and the removal can be sent again, where failed evidence on a
// removal reads as needing manual intervention.
type packageRemovalExecutor struct {
	home     string
	targetOS string
	now      func() time.Time
	// systemctl runs `systemctl` for BAT Server and OpenClaw, whose user
	// services are stopped and disabled before their folders go, and for the
	// Node runtime, to ask whether the installer's OpenClaw unit is stopped.
	// Nil runs the real one.
	systemctl execSystemctlFunc
	// run starts programs for Hermes Agent, whose image is asked about and
	// deleted through `systemd-run --user ... podman`. Nil runs the real one.
	run execRunFunc
	// handBack asks a restarted OpenClaw on the user's own unit whether it
	// answers. A nil httpGet asks the real 127.0.0.1.
	handBack openClawHandBack
	// startupDirs are the folders of launchd jobs (macOS) or Startup files
	// (Windows) read before the Node runtime is removed. Nil reads the real
	// ones (see defaultStartupDirs).
	startupDirs []startupDir
	// windowsStartup lists the registry Run values and scheduled tasks read
	// before the Node runtime is removed on Windows. Nil reads the real ones.
	windowsStartup func(context.Context) ([]startupEntry, error)
	// runningPrograms lists running processes and their program files,
	// read before anything is deleted on Windows. Nil reads the real ones.
	runningPrograms func() ([]runningProgram, error)
	// launchd takes AI-Intune's OpenClaw LaunchAgent out of launchd on a
	// Mac. The zero value asks the real launchctl and plutil.
	launchd openClawLaunchdRemoval
	// task takes OpenClaw out of the Agent installer's gateway task on
	// Windows. The zero value asks the real Task Scheduler.
	task openClawTaskRemoval
}

func defaultPackageRemovalExecutor(now func() time.Time) packageRemovalExecutor {
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return packageRemovalExecutor{home: home, targetOS: runtime.GOOS, now: now}
}

func (e packageRemovalExecutor) Run(ctx context.Context, job model.JobResponse) ([]model.JobVerificationRequest, error) {
	spec, err := e.gate(job)
	if err != nil {
		return nil, err
	}
	now := time.Now
	if e.now != nil {
		now = e.now
	}
	root := managedinstall.Root(e.home, spec.PackageID)
	// prior holds evidence of steps taken before the folder is deleted (an
	// OpenClaw hand-back); it goes ahead of the removal's own row.
	var prior []model.JobVerificationRequest
	evidence := model.JobVerificationRequest{
		RuleID:  model.PackageRemovalVerificationRuleID,
		Command: model.PackageRemovalVerificationCommand(root),
	}
	if spec.PackageID == agentadapter.ExecutorKindNodeRuntime {
		detail, err := e.nodeRuntimeInUse(ctx, spec.TargetOS)
		if err != nil {
			return nil, rejectPrecondition(err.Error())
		}
		if detail != "" {
			return nil, rejectPrecondition(detail)
		}
	}
	if spec.TargetOS == "windows" {
		list := e.runningPrograms
		if list == nil {
			list = listRunningPrograms
		}
		programs, err := list()
		if err != nil {
			return nil, rejectPrecondition(nothingDeletedDetail(spec.PackageID, err))
		}
		if found := runningFromFolder(programs, longPath(root)); len(found) > 0 {
			return nil, rejectPrecondition(runningProgramsDetail(removalTitle(spec.PackageID), found))
		}
	}
	if spec.PackageID == agentadapter.ExecutorKindBATServer {
		systemctl := e.systemctl
		if systemctl == nil {
			systemctl = realSystemctl
		}
		if err := stopBATServerService(ctx, e.home, systemctl); err != nil {
			var rejected *rejectError
			if errors.As(err, &rejected) {
				return nil, err
			}
			evidence.ExitCode, evidence.StderrExcerpt = 1, truncateRemovalDetail(err.Error())
			evidence.VerifiedAt = now().UTC()
			return []model.JobVerificationRequest{evidence}, nil
		}
	}
	// serviceChanged says whether a step before the delete changed a
	// service; a folder that was already gone then is not "nothing changed".
	serviceChanged := removalHasServiceStep(spec.PackageID)
	if spec.PackageID == agentadapter.ExecutorKindOpenClaw && (spec.TargetOS == "darwin" || spec.TargetOS == "windows") {
		prepare := e.launchd.prepare
		if spec.TargetOS == "windows" {
			prepare = e.task.prepare
		}
		changed, err := prepare(ctx, e.home)
		if err != nil {
			var rejected *rejectError
			if errors.As(err, &rejected) {
				return nil, err
			}
			evidence.ExitCode, evidence.StderrExcerpt = 1, truncateRemovalDetail(err.Error())
			evidence.VerifiedAt = now().UTC()
			return []model.JobVerificationRequest{evidence}, nil
		}
		serviceChanged = changed
	} else if spec.PackageID == agentadapter.ExecutorKindOpenClaw {
		systemctl := e.systemctl
		if systemctl == nil {
			systemctl = realSystemctl
		}
		handBack := e.handBack
		if handBack.httpGet == nil {
			handBack = defaultOpenClawHandBack(now)
		}
		extra, err := prepareOpenClawRemoval(ctx, e.home, spec.TargetOS, systemctl, handBack)
		if err != nil {
			var rejected *rejectError
			if errors.As(err, &rejected) {
				return nil, err
			}
			evidence.ExitCode, evidence.StderrExcerpt = 1, truncateRemovalDetail(err.Error())
			evidence.VerifiedAt = now().UTC()
			return append(extra, evidence), nil
		}
		prior = extra
	}
	if spec.PackageID == agentadapter.ExecutorKindHermes {
		systemctl, run := e.systemctl, e.run
		if systemctl == nil {
			systemctl = realSystemctl
		}
		if run == nil {
			run = runExecutorCommand
		}
		if err := prepareHermesRemoval(ctx, e.home, job.JobID, systemctl, run); err != nil {
			var rejected *rejectError
			if errors.As(err, &rejected) {
				return nil, err
			}
			evidence.ExitCode, evidence.StderrExcerpt = 1, truncateRemovalDetail(err.Error())
			evidence.VerifiedAt = now().UTC()
			return []model.JobVerificationRequest{evidence}, nil
		}
	}
	if _, err := managedinstall.Remove(e.home, spec.PackageID, spec.TargetOS); err != nil {
		if errors.Is(err, managedinstall.ErrNothingDeleted) && !serviceChanged {
			// Nothing on the device changed: report a rejection, which the Hub
			// reads as not applied, so the removal can be offered again.
			return nil, rejectPrecondition(nothingDeletedDetail(spec.PackageID, err))
		}
		evidence.ExitCode, evidence.StderrExcerpt = 1, truncateRemovalDetail(err.Error())
		evidence.VerifiedAt = now().UTC()
		return append(prior, evidence), nil
	}
	measured := managedinstall.Inspect(e.home, spec.PackageID, spec.TargetOS)
	evidence.VerifiedAt = now().UTC()
	switch {
	case measured.Error != "":
		evidence.ExitCode, evidence.StderrExcerpt = 1, truncateRemovalDetail(measured.Error)
	case measured.Present:
		evidence.ExitCode, evidence.StderrExcerpt = 1, "the managed root is still present"
	default:
		evidence.StdoutExcerpt, evidence.Passed = model.PackageRemovalVerificationStdout, true
	}
	return append(prior, evidence), nil
}

// gate accepts only the v1 spec for a package this Agent can remove here,
// on the job resource the install of that package uses.
func (e packageRemovalExecutor) gate(job model.JobResponse) (model.PackageRemovalSpec, error) {
	var spec model.PackageRemovalSpec
	decoder := json.NewDecoder(bytes.NewReader(job.Spec))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&spec); err != nil {
		return spec, rejectPrecondition("package removal spec is not a valid v1 document: " + err.Error())
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return spec, rejectPrecondition("package removal spec contains trailing data")
	}
	if spec.Kind != model.PackageRemovalJobKind || spec.SchemaVersion != model.PackageRemovalSpecSchemaVersion {
		return spec, rejectPrecondition("package removal accepts only the v1 spec")
	}
	contract, ok := agentadapter.ContractForPackage(spec.PackageID)
	if !ok || job.ResourceKind != contract.ExecutorKind || job.ResourceID != spec.PackageID {
		return spec, rejectPrecondition("package removal job resource does not match its package")
	}
	if spec.TargetOS != e.targetOS {
		return spec, rejectPrecondition("package removal target does not match this system")
	}
	if !agentadapter.RemovalSupported(spec.PackageID, spec.TargetOS) {
		return spec, rejectPrecondition("removing " + spec.PackageID + " is not supported on " + spec.TargetOS)
	}
	return spec, nil
}

// removalHasServiceStep says whether the removal of packageID stops or hands
// back a service before its folder goes. When it does, a folder that could not
// be deleted leaves the device part way, which a rejection would not say.
func removalHasServiceStep(packageID string) bool {
	switch packageID {
	case agentadapter.ExecutorKindBATServer, agentadapter.ExecutorKindOpenClaw, agentadapter.ExecutorKindHermes:
		return true
	}
	return false
}

func nothingDeletedDetail(packageID string, err error) string {
	return strings.TrimSuffix(truncateRemovalDetail(err.Error()), ".") + ". " + removalTitle(packageID) +
		" was not removed, and nothing was deleted."
}

// removalTitle is the package's name as the console shows it.
func removalTitle(packageID string) string {
	if contract, ok := agentadapter.ContractForPackage(packageID); ok {
		return contract.Title
	}
	return packageID
}

func truncateRemovalDetail(detail string) string {
	const limit = 512
	if len(detail) <= limit {
		return detail
	}
	return detail[:limit]
}
