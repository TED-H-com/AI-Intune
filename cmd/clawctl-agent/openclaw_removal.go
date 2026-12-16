package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// prepareOpenClawRemoval takes OpenClaw out of systemd before AI-Intune's
// folder for it is deleted.
//
// Where OpenClaw runs on the openclaw-gateway.service that the Agent
// installer wrote (the unit file carries the installer's header), the unit is
// stopped and disabled, and AI-Intune's drop-in, which points it at
// AI-Intune's release, is deleted. The unit file stays; the installer owns it
// and writes it again, disabled, on the next install. Once the folder is gone
// the unit cannot start, because its ReadWritePaths names that folder.
//
// Where openclaw-gateway.service is the user's own unit, AI-Intune's drop-in
// replaced its ExecStart, and removal hands OpenClaw back to it (see
// handOpenClawBack): the drop-in is deleted, and a running OpenClaw is
// restarted on the user's own start command and must answer on its port. If
// it does not, the drop-in goes back and AI-Intune's release is started
// again. The user's ~/.openclaw and Hermes are never touched.
//
// The rows it returns are evidence of the hand-back, to be sent with the
// removal's own. A *rejectError means nothing was changed. Any other error
// means a step failed; the folder is kept so a later removal can finish.
func prepareOpenClawRemoval(ctx context.Context, home, targetOS string, systemctl execSystemctlFunc,
	hb openClawHandBack) ([]model.JobVerificationRequest, error) {
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	dropIn := filepath.Join(unitDir, openClawUnit+".d", openClawDropIn)
	dropInThere, err := openClawDropInPresent(dropIn)
	if err != nil {
		return nil, rejectPrecondition(err.Error())
	}
	out, stderr, err := systemctl(ctx, "--user", "show", openClawUnit, "-p", "FragmentPath")
	if err != nil {
		return nil, rejectPrecondition("could not ask systemd about " + openClawUnit + ", so OpenClaw was not removed: " +
			commandErr(stderr, err))
	}
	fragment := showProperty(out, "FragmentPath")
	if fragment == "" {
		// systemd has no such unit. Only a drop-in left from an earlier
		// install can remain; it starts nothing without its unit.
		if !dropInThere {
			return nil, nil
		}
		return nil, removeOpenClawDropIn(ctx, dropIn, systemctl)
	}
	managed, err := openClawUnitIsInstallers(fragment)
	if err != nil {
		return nil, rejectPrecondition(err.Error())
	}
	if !managed {
		measured := managedinstall.Inspect(home, agentadapter.ExecutorKindOpenClaw, targetOS)
		if measured.Error != "" {
			return nil, rejectPrecondition("could not measure OpenClaw's folder, so OpenClaw was not removed: " +
				measured.Error)
		}
		if !dropInThere && !measured.Present {
			return nil, nil
		}
		return handOpenClawBack(ctx, home, fragment, dropIn, dropInThere, systemctl, hb)
	}
	// A stop that fails changes nothing, so it is a rejection; a disable that
	// fails leaves OpenClaw stopped, part way.
	if _, stderr, err := systemctl(ctx, "--user", "stop", openClawUnit); err != nil {
		return nil, rejectPrecondition("stop " + openClawUnit + ": " + commandErr(stderr, err) +
			". OpenClaw was not removed, and nothing was deleted.")
	}
	if _, stderr, err := systemctl(ctx, "--user", "disable", openClawUnit); err != nil {
		return nil, errors.New("disable " + openClawUnit + ": " + commandErr(stderr, err) +
			"; OpenClaw's folder was kept")
	}
	// daemon-reload runs even without a drop-in: a removal that stopped
	// after deleting it last time may have left systemd holding the old one.
	return nil, removeOpenClawDropIn(ctx, dropIn, systemctl)
}

// openClawDropInPresent says whether AI-Intune's drop-in is there. The
// OpenClaw job writes it as a regular file; anything else at that path is not
// AI-Intune's, and removal stops before it changes anything.
func openClawDropInPresent(dropIn string) (bool, error) {
	info, err := os.Lstat(dropIn)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() {
		return false, fmt.Errorf("%s is not a file AI-Intune wrote, so OpenClaw was not removed. "+
			"Remove it, then remove OpenClaw again", dropIn)
	}
	return true, nil
}

func removeOpenClawDropIn(ctx context.Context, dropIn string, systemctl execSystemctlFunc) error {
	if err := os.Remove(dropIn); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete %s: %v; OpenClaw's folder was kept", dropIn, err)
	}
	if _, stderr, err := systemctl(ctx, "--user", "daemon-reload"); err != nil {
		return errors.New("daemon-reload: " + commandErr(stderr, err) + "; OpenClaw's folder was kept")
	}
	return nil
}

// openClawUnitIsInstallers reads the unit file systemd loaded and says
// whether the Agent installer wrote it.
func openClawUnitIsInstallers(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, fmt.Errorf("could not read %s, so OpenClaw was not removed: %v", path, err)
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, maxUnitFileBytes+1))
	if err != nil {
		return false, fmt.Errorf("could not read %s, so OpenClaw was not removed: %v", path, err)
	}
	if len(body) > maxUnitFileBytes {
		return false, nil
	}
	return model.IsManagedOpenClawUnit(body), nil
}

func showProperty(out, name string) string {
	for _, line := range strings.Split(out, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), name+"="); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
