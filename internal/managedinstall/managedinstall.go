// Package managedinstall measures and removes the copy of a package that
// AI-Intune installed under the managed root, ~/.local/share/clawctl/<id>.
//
// The probe (measurement) and the Agent's removal executor share this code,
// so "present" means the same thing to the one that removes and to the one
// that confirms the removal. Nothing outside the managed root is read or
// touched: a package's sign-in state, OAuth tokens, API keys and settings
// live elsewhere (~/.claude, ~/.codex, ...) and stay.
package managedinstall

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// ArtifactMarker is the file an executor writes into each release it
// installed. Its presence is what makes a release AI-Intune's.
const ArtifactMarker = ".clawctl-artifact-sha256"

// managedParents are the directories between home and the managed root.
// Each must be a plain directory: a symbolic link there would point the
// managed root somewhere AI-Intune did not create.
var managedParents = []string{".local", "share", "clawctl"}

// ErrNotRemovable means the package has no removal support on this system.
var ErrNotRemovable = errors.New("managedinstall: package removal is not supported")

// Root is packageID's managed root under home.
func Root(home, packageID string) string {
	parts := append([]string{home}, managedParents...)
	return filepath.Join(append(parts, packageID)...)
}

// RootSuffix is the part of a managed root after the home directory, with
// a leading slash. The Hub checks evidence paths against it.
func RootSuffix(packageID string) string {
	return "/" + strings.Join(append(append([]string(nil), managedParents...), packageID), "/")
}

// Inspect measures packageID's managed root under home. It never follows a
// symbolic link out of the managed root. An empty root counts as absent: the
// Agent installer makes an empty OpenClaw folder on every Linux machine so
// that the OpenClaw unit can start once something is installed there, and
// an empty folder holds nothing AI-Intune installed.
func Inspect(home, packageID, goos string) model.ManagedPackage {
	m := model.ManagedPackage{PackageID: packageID, Root: Root(home, packageID)}
	if err := checkInputs(home, packageID, goos); err != nil {
		m.Error = err.Error()
		return m
	}
	present, err := rootPresent(home, packageID)
	if err != nil {
		m.Error = err.Error()
		return m
	}
	if !present {
		return m
	}
	empty, err := rootEmpty(m.Root)
	if err != nil {
		m.Error = err.Error()
		return m
	}
	if empty {
		return m
	}
	m.Present = true
	releases := filepath.Join(m.Root, "releases")
	if entries, err := os.ReadDir(releases); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if info, err := os.Lstat(filepath.Join(releases, entry.Name(), ArtifactMarker)); err == nil && info.Mode().IsRegular() {
				m.Releases++
			}
		}
	}
	if target, err := os.Readlink(filepath.Join(m.Root, "current")); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(m.Root, target)
		}
		target = filepath.Clean(target)
		if filepath.Dir(target) == releases {
			m.Current = filepath.Base(target)
		}
	}
	return m
}

// Remove deletes packageID's managed root under home and reports whether
// there was anything to delete. A missing root is not an error: the package
// is already absent. An empty root is deleted, which loses nothing. It
// refuses a root that is not a plain directory owned by this user, or that
// holds something but no releases directory, because then AI-Intune did not
// make it.
func Remove(home, packageID, goos string) (bool, error) {
	if err := checkInputs(home, packageID, goos); err != nil {
		return false, err
	}
	present, err := rootPresent(home, packageID)
	if err != nil || !present {
		return false, err
	}
	root := Root(home, packageID)
	info, err := os.Lstat(root)
	if err != nil {
		return false, err
	}
	if !ownedByCurrentUser(info) {
		return false, fmt.Errorf("%s is not owned by this user, so AI-Intune did not create it", root)
	}
	if empty, err := rootEmpty(root); err != nil {
		return false, err
	} else if empty {
		if err := os.Remove(root); err != nil {
			return false, fmt.Errorf("could not remove %s: %w", root, err)
		}
		return false, nil
	}
	releases, err := os.Lstat(filepath.Join(root, "releases"))
	if err != nil || !releases.IsDir() || releases.Mode()&fs.ModeSymlink != 0 {
		return false, fmt.Errorf("%s has no releases directory, so AI-Intune did not create it", root)
	}
	// Some installers seal their directories read-only (Antigravity seals its
	// bin directory). Unlinking needs write permission on the parent, so open
	// every real directory to its owner first. WalkDir does not follow links,
	// and only directories (never links) are changed.
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o700 != 0o700 {
			return os.Chmod(path, info.Mode().Perm()|0o700)
		}
		return nil
	}); err != nil {
		return true, fmt.Errorf("could not open %s for removal: %w", root, err)
	}
	if err := os.RemoveAll(root); err != nil {
		return true, fmt.Errorf("could not remove %s: %w", root, err)
	}
	return true, nil
}

func checkInputs(home, packageID, goos string) error {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" {
		return fmt.Errorf("home directory %q is not a clean absolute path", home)
	}
	if !agentadapter.RemovalSupported(packageID, goos) {
		return fmt.Errorf("%w: %s on %s", ErrNotRemovable, packageID, goos)
	}
	return nil
}

// rootPresent says whether the managed root exists, after checking that no
// directory on the way to it, and the root itself, is a symbolic link or
// something other than a directory.
func rootPresent(home, packageID string) (bool, error) {
	path := home
	for _, part := range append(append([]string(nil), managedParents...), packageID) {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("could not read %s: %w", path, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return false, fmt.Errorf("%s is not a plain directory", path)
		}
	}
	return true, nil
}

// rootEmpty says whether the managed root, already known to be a plain
// directory, holds nothing at all.
func rootEmpty(root string) (bool, error) {
	f, err := os.Open(root)
	if err != nil {
		return false, fmt.Errorf("could not read %s: %w", root, err)
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	if errors.Is(err, io.EOF) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("could not read %s: %w", root, err)
	}
	return len(names) == 0, nil
}
