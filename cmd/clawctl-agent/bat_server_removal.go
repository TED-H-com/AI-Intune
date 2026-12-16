package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// stopBATServerService takes AI-Intune's BAT Server unit out of systemd
// before its folder is deleted, so no service is left running a deleted
// binary or pointing at a missing unit file.
//
// It acts only on clawctl-bat-server.service, the unit name AI-Intune chose.
// A bat-server.service the user runs is a different unit and is never
// touched. The install never writes under ~/.config/systemd/user itself, and
// neither does this: `systemctl --user disable` removes the link that
// `systemctl --user link` made, along with the enable link.
//
// A problem found before it changed anything (a link AI-Intune did not make,
// a stop that failed) is a rejection: BAT Server is as it was, and removing
// it again can finish once that is fixed. A problem after the service was
// stopped is an error, because the device is then part way.
func stopBATServerService(ctx context.Context, home string, systemctl execSystemctlFunc) error {
	link := filepath.Join(home, ".config", "systemd", "user", model.BATServerUnit)
	linked, err := batServerLinked(home, link)
	if err != nil {
		return rejectPrecondition(err.Error() + ". Nothing was deleted.")
	}
	if !linked {
		// Without the link systemd cannot load the unit from AI-Intune's
		// folder, so there is nothing to disable. Stop it only if it still
		// runs from an earlier load.
		state, _, _ := systemctl(ctx, "--user", "is-active", model.BATServerUnit)
		if !batServerUnitRunning(state) {
			return nil
		}
		if _, stderr, err := systemctl(ctx, "--user", "stop", model.BATServerUnit); err != nil {
			return rejectPrecondition(batServerNotStopped(stderr, err))
		}
		return nil
	}
	if _, stderr, err := systemctl(ctx, "--user", "stop", model.BATServerUnit); err != nil {
		return rejectPrecondition(batServerNotStopped(stderr, err))
	}
	for _, step := range [][]string{
		{"--user", "disable", model.BATServerUnit},
		{"--user", "daemon-reload"},
	} {
		if _, stderr, err := systemctl(ctx, step...); err != nil {
			return errors.New(strings.Join(step[1:], " ") + ": " + commandErr(stderr, err))
		}
	}
	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s is still there after systemctl --user disable, so BAT Server's folder was kept", link)
	}
	return nil
}

func batServerNotStopped(stderr string, err error) string {
	return "stop " + model.BATServerUnit + ": " + commandErr(stderr, err) +
		". BAT Server was not removed, and nothing was deleted."
}

// batServerLinked says whether systemd's link to AI-Intune's unit file is in
// place. Anything else at that path is not AI-Intune's: removal stops before
// it changes anything, as the install does.
func batServerLinked(home, link string) (bool, error) {
	info, err := os.Lstat(link)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	foreign := fmt.Errorf("%s is not a link created by AI-Intune, so BAT Server was not removed. "+
		"Remove that file, then remove BAT Server again", link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false, foreign
	}
	if target, err := os.Readlink(link); err != nil || target != model.BATServerUnitFile(home) {
		return false, foreign
	}
	return true, nil
}

func batServerUnitRunning(state string) bool {
	switch strings.TrimSpace(state) {
	case "active", "activating", "deactivating", "reloading":
		return true
	}
	return false
}
