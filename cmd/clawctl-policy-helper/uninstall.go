//go:build unix

package main

import (
	"syscall"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func (e *env) uninstall(layout aipolicy.Layout, config *safefile.Dir, purge bool) error {
	if purge {
		r := runner{env: e, layout: layout}
		if err := r.recoverForPurge(config); err != nil {
			return err
		}
	}
	if err := e.removeTrigger(); err != nil {
		return err
	}
	parent, binary := splitPath(layout.Binary)
	bin, state := e.fs.OpenDir(parent, safefile.Rule{})
	switch state {
	case safefile.OK:
		defer bin.Close()
		if bin.RemoveDurable(binary) != nil {
			return errWrite
		}
	case safefile.Absent:
	default:
		return errUnsafe
	}
	if !purge {
		return nil
	}
	if err := purgeFiles(config, aipolicy.HelperConfigName); err != nil {
		return err
	}
	if err := e.purgeDir(layout.StateDir, safefile.Rule{}, purgeState); err != nil {
		return err
	}
	if err := e.purgeDir(layout.StatusDir, safefile.Rule{}, purgeStatus); err != nil {
		return err
	}
	if e.goos == "darwin" {
		return e.purgeDir(layout.Inbox, safefile.Rule{Home: layout.Inbox}, purgeInbox)
	}
	return nil
}

func (r *runner) recoverForPurge(config *safefile.Dir) error {
	f, _ := config.Inspect(aipolicy.HelperConfigName)
	defer f.Close()
	if f.State != safefile.Regular {
		return nil
	}
	if !r.configure(f.Data) {
		if _, _, valid := aipolicy.ParseHelperConfig(r.goos, f.Data); !valid {
			return nil
		}
		// A missing state directory or token is harmless only if there
		// is no journal that still identifies a transaction scratch file.
		j, _ := r.fs.Read(append(r.layout.StateDir, aipolicy.HelperJournalName), safefile.Rule{})
		defer j.Close()
		if j.State != safefile.Absent {
			return errWrite
		}
		return nil
	}
	defer r.dir.Close()
	r.loadState()
	if r.recoverJournal() != nil || r.halted {
		return errWrite
	}
	return nil
}

func (e *env) purgeDir(path safefile.Path, rule safefile.Rule, clean func(*safefile.Dir) error) error {
	parent, name := splitPath(path)
	dir, state := e.fs.OpenDir(parent, rule)
	if state == safefile.Absent {
		return nil
	}
	if state != safefile.OK {
		return errWrite
	}
	defer dir.Close()
	return purgeChild(dir, name, clean)
}

func purgeChild(parent *safefile.Dir, name string, clean func(*safefile.Dir) error) error {
	dir, state := parent.Sub(name)
	if state == safefile.Absent {
		return nil
	}
	if state != safefile.OK {
		return errWrite
	}
	err := clean(dir)
	dir.Close()
	if err != nil {
		return err
	}
	switch parent.RemoveDir(name) {
	case nil, safefile.ErrNotExist, syscall.ENOTEMPTY, syscall.EEXIST:
		return nil
	default:
		return errWrite
	}
}

func purgeFiles(dir *safefile.Dir, names ...string) error {
	for _, name := range names {
		if dir.RemoveDurable(name) != nil || dir.RemoveDurable(name+".new") != nil {
			return errWrite
		}
	}
	return nil
}

func purgeState(dir *safefile.Dir) error {
	if err := purgeFiles(dir, aipolicy.HelperStateName, aipolicy.HelperJournalName, aipolicy.HelperTokenKeyName); err != nil {
		return err
	}
	return purgeChild(dir, aipolicy.HelperBackupsName, purgeBackups)
}

func purgeBackups(dir *safefile.Dir) error {
	for _, target := range aipolicy.Targets() {
		if !target.Writable() {
			continue
		}
		for slot := range backupSlots {
			if err := purgeFiles(dir, backupName(string(target.ID), slot)); err != nil {
				return err
			}
		}
	}
	return nil
}

func purgeStatus(dir *safefile.Dir) error {
	return purgeFiles(dir, aipolicy.HelperStatusName, aipolicy.HelperRestoreName)
}

func purgeInbox(dir *safefile.Dir) error {
	if dir.RemoveDurable(aipolicy.InboxBundleName) != nil || dir.RemoveDurable(aipolicy.InboxGrantName) != nil {
		return errWrite
	}
	return nil
}
