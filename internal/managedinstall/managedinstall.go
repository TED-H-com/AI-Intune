// Package managedinstall measures and removes the copy of a package that
// AI-Intune installed under the managed root, ~/.local/share/clawctl/<id>.
//
// The probe (measurement) and the Agent's removal executor share this code,
// so "present" means the same thing to the one that removes and to the one
// that confirms the removal. Nothing outside the managed root is read or
// touched: a package's sign-in state, OAuth tokens, API keys and settings
// live elsewhere (~/.claude, ~/.codex, ...) and stay.
//
// Hermes Agent is the exception. Its folder, ~/.local/share/clawctl/hermes,
// holds the user's Hermes data, which stays when Hermes is removed. What
// AI-Intune installed for Hermes is named by ~/.config/clawctl/hermes.env:
// the image reference clawctl-hermes.service starts, which cannot start
// without it. That file is Hermes's managed root here (see Root).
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

// ErrNothingDeleted marks an error from Remove that came before it deleted
// anything: the managed root (for Hermes, hermes.env) is still all there. The
// error's own text is unchanged; test for it with errors.Is.
var ErrNothingDeleted = errors.New("managedinstall: nothing was deleted")

// nothingDeleted is an error from Remove that came before it deleted
// anything. It reads as the error it wraps.
type nothingDeleted struct{ err error }

func (e nothingDeleted) Error() string        { return e.err.Error() }
func (e nothingDeleted) Unwrap() error        { return e.err }
func (e nothingDeleted) Is(target error) bool { return target == ErrNothingDeleted }

func untouched(err error) error {
	if err == nil {
		return nil
	}
	return nothingDeleted{err}
}

// hermesParents are the directories between home and Hermes's environment
// file, and hermesEnvName is that file. The Hermes job writes it; the
// installer's clawctl-hermes.service reads it as its EnvironmentFile.
var hermesParents = []string{".config", "clawctl"}

const hermesEnvName = "hermes.env"

// maxHermesEnvBytes bounds the read of hermes.env; the job writes two short
// lines.
const maxHermesEnvBytes = 1024

// Root is packageID's managed root under home. For Hermes Agent it is the
// environment file ~/.config/clawctl/hermes.env, whose absence means
// AI-Intune's Hermes is gone while the user's Hermes data stays.
func Root(home, packageID string) string {
	if packageID == agentadapter.ExecutorKindHermes {
		parts := append([]string{home}, hermesParents...)
		return filepath.Join(append(parts, hermesEnvName)...)
	}
	parts := append([]string{home}, managedParents...)
	return filepath.Join(append(parts, packageID)...)
}

// RootSuffix is the part of a managed root after the home directory, with
// a leading slash. The Hub checks evidence paths against it.
func RootSuffix(packageID string) string {
	if packageID == agentadapter.ExecutorKindHermes {
		return "/" + strings.Join(append(append([]string(nil), hermesParents...), hermesEnvName), "/")
	}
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
	if packageID == agentadapter.ExecutorKindHermes {
		release, present, err := readHermesEnv(home)
		if err != nil {
			m.Error = err.Error()
			return m
		}
		m.Present, m.Current = present, release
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
	current := filepath.Join(m.Root, "current")
	if goos == "windows" {
		m.Current = currentPointer(current)
	} else if target, err := os.Readlink(current); err == nil {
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

// maxCurrentPointerBytes bounds the read of a Windows current pointer, which
// holds one short relative path.
const maxCurrentPointerBytes = 256

// currentPointer reads the release a Windows current pointer names. The
// Agent makes no links on Windows: current is a small file holding
// releases\<version>. Anything else names no release.
func currentPointer(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCurrentPointerBytes {
		return ""
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	target := strings.TrimSpace(string(body))
	release, found := strings.CutPrefix(target, "releases\\")
	if !found {
		release, found = strings.CutPrefix(target, "releases/")
	}
	if !found || release == "" || release == "." || release == ".." || strings.ContainsAny(release, "\\/:\r\n") {
		return ""
	}
	return release
}

// Remove deletes packageID's managed root under home and reports whether
// there was anything to delete. A missing root is not an error: the package
// is already absent. An empty root is deleted, which loses nothing. It
// refuses a root that is not a plain directory owned by this user, or that
// holds something but no releases directory, because then AI-Intune did not
// make it. An error from before anything was deleted matches
// ErrNothingDeleted; one from a removal that stopped part way does not.
func Remove(home, packageID, goos string) (bool, error) {
	if err := checkInputs(home, packageID, goos); err != nil {
		return false, untouched(err)
	}
	if packageID == agentadapter.ExecutorKindHermes {
		return removeHermesEnv(home)
	}
	present, err := rootPresent(home, packageID)
	if err != nil || !present {
		return false, untouched(err)
	}
	root := Root(home, packageID)
	info, err := os.Lstat(root)
	if err != nil {
		return false, untouched(err)
	}
	if !ownedByCurrentUser(root, info) {
		return false, untouched(fmt.Errorf("%s is not owned by this user, so AI-Intune did not create it", root))
	}
	if empty, err := rootEmpty(root); err != nil {
		return false, untouched(err)
	} else if empty {
		if err := os.Remove(root); err != nil {
			return false, untouched(fmt.Errorf("could not remove %s: %w", root, err))
		}
		return false, nil
	}
	releases, err := os.Lstat(filepath.Join(root, "releases"))
	if err != nil || !releases.IsDir() || releases.Mode()&fs.ModeSymlink != 0 {
		return false, untouched(fmt.Errorf("%s has no releases directory, so AI-Intune did not create it", root))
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
	return plainDirs(home, append(append([]string(nil), managedParents...), packageID))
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

// readHermesEnv reads Hermes's environment file. It reports the release the
// file names and whether the file is there. A file that is not a plain file
// owned by this user, or that does not read as the Hermes job writes it, is
// an error: AI-Intune did not write it.
func readHermesEnv(home string) (string, bool, error) {
	path := Root(home, agentadapter.ExecutorKindHermes)
	present, err := plainDirs(home, hermesParents)
	if err != nil || !present {
		return "", false, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("could not read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() || !ownedByCurrentUser(path, info) {
		return "", false, fmt.Errorf("%s is not a plain file owned by this user, so AI-Intune did not write it", path)
	}
	if info.Size() > maxHermesEnvBytes {
		return "", false, fmt.Errorf("%s is larger than the Hermes job writes, so AI-Intune did not write it", path)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", false, fmt.Errorf("could not read %s: %w", path, err)
	}
	_, release, err := model.ParseHermesEnvironment(string(body))
	if err != nil {
		return "", false, fmt.Errorf("%s is not the file the Hermes job writes (%v), so AI-Intune did not write it", path, err)
	}
	return release, true, nil
}

// removeHermesEnv deletes Hermes's environment file after reading it as
// Inspect does, so it deletes only a file AI-Intune wrote.
func removeHermesEnv(home string) (bool, error) {
	_, present, err := readHermesEnv(home)
	if err != nil || !present {
		return false, untouched(err)
	}
	path := Root(home, agentadapter.ExecutorKindHermes)
	if err := os.Remove(path); err != nil {
		return false, untouched(fmt.Errorf("could not remove %s: %w", path, err))
	}
	return true, nil
}

// plainDirs says whether every directory in parts exists under home, after
// checking that none is a symbolic link or something other than a directory.
func plainDirs(home string, parts []string) (bool, error) {
	path := home
	for _, part := range parts {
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

// CurrentPointer reads the release a Windows current pointer at path names,
// or "" when the file is missing or names no release.
func CurrentPointer(path string) string { return currentPointer(path) }
