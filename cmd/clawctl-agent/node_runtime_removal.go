package main

import (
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
func userServiceOnManagedNode(home string) (string, error) {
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
			if strings.Contains(string(body), needle) {
				return file, nil
			}
		}
	}
	return "", nil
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
