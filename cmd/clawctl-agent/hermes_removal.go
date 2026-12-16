package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// prepareHermesRemoval takes Hermes Agent out of systemd and deletes the image
// AI-Intune loaded for it, before its settings file, ~/.config/clawctl/
// hermes.env, is deleted.
//
// Everything it touches is AI-Intune's own: clawctl-hermes.service is stopped
// and disabled (the unit file stays; the installer owns it and writes it
// again, disabled, on the next install), the clawctl-hermes container is
// removed if one is left, the one image hermes.env names is deleted from the
// user's rootless Podman, and staging folders an interrupted install left are
// deleted. The user's Hermes data in ~/.local/share/clawctl/hermes/data, the
// user's other images and OpenClaw are never touched. Once hermes.env is gone
// the unit cannot start: it reads its image from that file.
//
// It asks systemd and Podman before it changes anything, and a *rejectError
// means nothing was changed. Any other error means a step failed partway;
// hermes.env is kept so a later removal can finish.
func prepareHermesRemoval(ctx context.Context, home, jobID string, systemctl execSystemctlFunc, run execRunFunc) error {
	measured := managedinstall.Inspect(home, agentadapter.ExecutorKindHermes, "linux")
	if measured.Error != "" {
		return rejectPrecondition(measured.Error + ". Hermes Agent was not removed, and nothing was changed.")
	}
	unit, err := hermesUnitState(ctx, systemctl)
	if err != nil {
		return rejectPrecondition("could not ask systemd about " + hermesUnit +
			", so Hermes Agent was not removed: " + err.Error())
	}
	image, imagePresent := "", false
	if measured.Present {
		image = model.HermesImagePrefix + measured.Current
		imagePresent, err = hermesImageExists(ctx, run, "clawctl-hermes-remove-check-"+safeJobID(jobID), image)
		if err != nil {
			return rejectPrecondition("could not ask Podman whether Hermes Agent's image " + image +
				" is there, so Hermes Agent was not removed: " + err.Error())
		}
	}

	if unit.loaded || unit.running() || unit.enabled() {
		// A stop that fails changes nothing, so it is a rejection; a disable
		// that fails leaves Hermes stopped, part way.
		if _, stderr, err := systemctl(ctx, "--user", "stop", hermesUnit); err != nil {
			return rejectPrecondition("stop " + hermesUnit + ": " + commandErr(stderr, err) +
				". Hermes Agent was not removed, and nothing was deleted.")
		}
		if _, stderr, err := systemctl(ctx, "--user", "disable", hermesUnit); err != nil {
			return errors.New("disable " + hermesUnit + ": " + commandErr(stderr, err) + hermesKeptNote)
		}
		after, err := hermesUnitState(ctx, systemctl)
		if err != nil {
			return errors.New("check " + hermesUnit + ": " + err.Error() + hermesKeptNote)
		}
		if after.running() || after.enabled() {
			return errors.New(hermesUnit + " is still running or enabled after it was stopped and disabled" +
				hermesKeptNote)
		}
	}
	if measured.Present {
		if _, stderr, err := hermesPodman(ctx, run, "clawctl-hermes-remove-container-"+safeJobID(jobID),
			"rm", "--force", "--ignore", hermesContainer); err != nil {
			return errors.New("remove the " + hermesContainer + " container: " + errorText(stderr, err) + hermesKeptNote)
		}
	}
	if imagePresent {
		if _, stderr, err := hermesPodman(ctx, run, "clawctl-hermes-remove-image-"+safeJobID(jobID),
			"rmi", image); err != nil {
			return errors.New("delete image " + image + ": " + errorText(stderr, err) + hermesKeptNote)
		}
		still, err := hermesImageExists(ctx, run, "clawctl-hermes-remove-gone-"+safeJobID(jobID), image)
		if err != nil {
			return errors.New("check image " + image + ": " + err.Error() + hermesKeptNote)
		}
		if still {
			return errors.New("image " + image + " is still in Podman after it was deleted" + hermesKeptNote)
		}
	}
	if err := removeHermesStaging(home); err != nil {
		return errors.New(err.Error() + hermesKeptNote)
	}
	return nil
}

const hermesKeptNote = "; Hermes Agent's settings were kept, so removing it again can finish"

// hermesUnitStatus is what systemd says about clawctl-hermes.service.
type hermesUnitStatus struct {
	loaded                     bool
	activeState, unitFileState string
}

func (s hermesUnitStatus) running() bool {
	return s.activeState != "inactive" && s.activeState != "failed"
}

func (s hermesUnitStatus) enabled() bool {
	return s.unitFileState == "enabled" || s.unitFileState == "enabled-runtime"
}

func hermesUnitState(ctx context.Context, systemctl execSystemctlFunc) (hermesUnitStatus, error) {
	out, stderr, err := systemctl(ctx, "--user", "show", hermesUnit,
		"-p", "LoadState", "-p", "ActiveState", "-p", "UnitFileState")
	if err != nil {
		return hermesUnitStatus{}, errors.New(commandErr(stderr, err))
	}
	load, active := showProperty(out, "LoadState"), showProperty(out, "ActiveState")
	if load == "" || active == "" {
		return hermesUnitStatus{}, errors.New("systemd did not say whether " + hermesUnit + " runs")
	}
	return hermesUnitStatus{
		loaded:        load != "not-found",
		activeState:   active,
		unitFileState: showProperty(out, "UnitFileState"),
	}, nil
}

// hermesPodman runs Podman in its own transient user service, as the Hermes
// job loads the image, so rootless Podman runs in the user's session.
func hermesPodman(ctx context.Context, run execRunFunc, unit string, args ...string) (string, string, error) {
	wrapped := append([]string{"--user", "--wait", "--pipe", "--quiet", "--collect", "--service-type=exec",
		"--unit=" + unit, "--", hermesPodmanPath}, args...)
	return run(ctx, "systemd-run", wrapped...)
}

// hermesImageExists runs `podman image exists`, which exits 0 when the image
// is there and 1, saying nothing, when it is not. Anything else, including
// systemd-run failing to start Podman, is an error rather than "absent".
func hermesImageExists(ctx context.Context, run execRunFunc, unit, image string) (bool, error) {
	_, stderr, err := hermesPodman(ctx, run, unit, "image", "exists", image)
	switch {
	case err == nil:
		return true, nil
	case exitCode(err) == 1 && strings.TrimSpace(stderr) == "":
		return false, nil
	default:
		return false, errors.New(errorText(stderr, err))
	}
}

// removeHermesStaging deletes the .staging-* folders an interrupted Hermes
// install left in ~/.local/share/clawctl/hermes. A folder on the way there
// that is a link, or not a folder, is not AI-Intune's, and nothing in it is
// touched; only plain folders named .staging-* are deleted.
func removeHermesStaging(home string) error {
	dir := home
	for _, part := range []string{".local", "share", "clawctl", "hermes"} {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("could not read %s: %v", dir, err)
		}
		if !info.IsDir() {
			return nil
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("could not read %s: %v", dir, err)
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".staging-") || entry.Type()&os.ModeType != os.ModeDir {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return fmt.Errorf("delete %s: %v", filepath.Join(dir, entry.Name()), err)
		}
	}
	return nil
}
