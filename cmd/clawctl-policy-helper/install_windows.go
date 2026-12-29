//go:build windows

package main

import (
	"slices"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func (e *env) prepareTriggerAndInbox(layout aipolicy.Layout, agent agentAccount) (*safefile.Dir, error) {
	return nil, e.installWindowsInbox(layout.Inbox, agent.name)
}

func (e *env) installWindowsInbox(path safefile.Path, sid string) error {
	parent, name := splitPath(path)
	dir, state := e.fs.OpenDir(parent, safefile.Rule{})
	if state != safefile.OK {
		return errUnsafe
	}
	// An existing delegated inbox can fail the root rule. Only use Sub
	// to detect absence, then check the inbox with its delegated rule.
	child, state := dir.Sub(name)
	if child != nil {
		child.Close()
	}
	if state == safefile.Absent && dir.MkdirDelegated(name, sid) != nil {
		dir.Close()
		return errUnsafe
	}
	dir.Close()
	inbox, state := e.fs.OpenDir(path, safefile.Rule{Home: path, Owner: sid})
	if state != safefile.OK {
		return errUnsafe
	}
	inbox.Close()
	return nil
}

func (e *env) installBinary(dir *safefile.Dir, path safefile.Path, data []byte) error {
	_, name := splitPath(path)
	old := name + ".old"
	switch dir.Remove(old) {
	case nil, safefile.ErrNotExist, safefile.ErrBusy:
	default:
		return errWrite
	}
	moveErr := dir.MoveAside(name, old)
	if moveErr != nil && moveErr != safefile.ErrNotExist {
		return errWrite
	}
	if err := dir.WriteDurable(name, data, 0o755); err != nil {
		if moveErr == nil {
			_ = dir.MoveAside(old, name)
		}
		return errWrite
	}
	return e.removeOldBinary(dir, path)
}

func (e *env) removeBinary(dir *safefile.Dir, path safefile.Path) error {
	_, name := splitPath(path)
	switch dir.Remove(name) {
	case nil, safefile.ErrNotExist:
		return e.removeOldBinary(dir, path)
	case safefile.ErrBusy:
		if err := e.removeOldBinary(dir, path); err != nil {
			return err
		}
		if dir.MoveAside(name, name+".old") != nil {
			return errWrite
		}
		e.scheduleOldBinary(path)
		return nil
	default:
		return errWrite
	}
}

func (e *env) removeOldBinary(dir *safefile.Dir, path safefile.Path) error {
	_, name := splitPath(path)
	switch dir.Remove(name + ".old") {
	case nil, safefile.ErrNotExist:
		return nil
	case safefile.ErrBusy:
		e.scheduleOldBinary(path)
		return nil
	default:
		return errWrite
	}
}

func (e *env) scheduleOldBinary(path safefile.Path) {
	old := slices.Clone(path)
	old[len(old)-1] += ".old"
	if native, ok := e.fs.NativePath(old); ok {
		_ = e.deleteAtReboot(native)
	}
}
