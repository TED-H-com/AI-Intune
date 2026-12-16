package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/managedinstall"
)

// maxUnitFileBytes bounds how much of one unit file the check reads. Unit
// files and drop-ins are a few hundred bytes; a larger file is skipped.
const maxUnitFileBytes = 64 << 10

// managedOpenClawUnitHeader is the line ops/install-agent.sh looks for to
// tell its own openclaw-gateway.service from one the user wrote.
const managedOpenClawUnitHeader = "# AI-Intune managed OpenClaw unit v1"

// userServiceOnManagedNode returns the first user service file (a unit or a
// drop-in under ~/.config/systemd/user) that starts something from
// AI-Intune's Node runtime, or "" when none does.
//
// The Hub refuses the removal when its last measurement saw OpenClaw's
// gateway on that Node, but the measurement can be minutes old and a service
// set up by hand is never measured at all. Deleting the runtime under such a
// service would stop it at its next start, so the Agent looks again, right
// before it deletes anything. The path can be written out in full or with
// systemd's %h for the home directory.
//
// One file is passed over: the openclaw-gateway.service that the Agent
// installer writes, disabled, on every Linux machine. It always names
// AI-Intune's Node, but while systemd says the unit is neither running nor
// enabled nothing starts from it. AI-Intune's drop-in for that unit is not
// passed over: it is there only after OpenClaw was installed, and OpenClaw
// goes first.
func userServiceOnManagedNode(ctx context.Context, home string, systemctl execSystemctlFunc) (string, error) {
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	root := managedinstall.Root(home, agentadapter.ExecutorKindNodeRuntime)
	needles := []string{
		root + "/",
		"%h" + managedinstall.RootSuffix(agentadapter.ExecutorKindNodeRuntime) + "/",
	}
	var files []string
	entries, err := os.ReadDir(unitDir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("could not read %s to check for services on AI-Intune's Node runtime: %w", unitDir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case strings.HasSuffix(name, ".service"):
			files = append(files, filepath.Join(unitDir, name))
		case strings.HasSuffix(name, ".service.d") && entry.IsDir():
			dropIns, err := os.ReadDir(filepath.Join(unitDir, name))
			if err != nil {
				return "", fmt.Errorf("could not read %s to check for services on AI-Intune's Node runtime: %w",
					filepath.Join(unitDir, name), err)
			}
			for _, dropIn := range dropIns {
				if strings.HasSuffix(dropIn.Name(), ".conf") {
					files = append(files, filepath.Join(unitDir, name, dropIn.Name()))
				}
			}
		}
	}
	sort.Strings(files)
	for _, file := range files {
		// Stat follows a link, as systemd does: `systemctl --user link`
		// leaves the unit as a link to a file elsewhere.
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxUnitFileBytes {
			continue
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("could not read %s to check for services on AI-Intune's Node runtime: %w", file, err)
		}
		for _, needle := range needles {
			if !strings.Contains(string(body), needle) {
				continue
			}
			if file == filepath.Join(unitDir, openClawUnit) && isManagedOpenClawUnit(body) &&
				userUnitIsStopped(ctx, systemctl, openClawUnit) {
				break
			}
			return file, nil
		}
	}
	return "", nil
}

// isManagedOpenClawUnit reports whether a unit file is the one the Agent
// installer wrote, by the same header line the installer checks.
func isManagedOpenClawUnit(body []byte) bool {
	for _, line := range strings.Split(string(body), "\n") {
		if strings.TrimRight(line, "\r") == managedOpenClawUnitHeader {
			return true
		}
	}
	return false
}

// userUnitIsStopped reports whether systemd says a user unit is neither
// running nor enabled. Anything else, an error included, counts as in use.
func userUnitIsStopped(ctx context.Context, systemctl execSystemctlFunc, unit string) bool {
	if systemctl == nil {
		return false
	}
	// Both commands exit non-zero for the answers wanted here, so the answer
	// is read from what they print.
	active, _, _ := systemctl(ctx, "--user", "is-active", unit)
	switch strings.TrimSpace(active) {
	case "inactive", "failed":
	default:
		return false
	}
	enabled, _, _ := systemctl(ctx, "--user", "is-enabled", unit)
	return strings.TrimSpace(enabled) == "disabled"
}

// nodeRuntimeInUseDetail is the refusal the Agent reports when a user service
// still runs on AI-Intune's Node runtime. Nothing has been changed.
func nodeRuntimeInUseDetail(file string) string {
	unit := filepath.Base(file)
	if parent := filepath.Base(filepath.Dir(file)); strings.HasSuffix(parent, ".service.d") {
		unit = strings.TrimSuffix(parent, ".d")
	}
	return fmt.Sprintf("%s still runs on AI-Intune's Node runtime (%s), so Node runtime was not removed. "+
		"Move that service to another Node, or remove it, first.", unit, file)
}
