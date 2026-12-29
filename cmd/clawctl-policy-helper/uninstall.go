//go:build unix || windows

package main

import (
	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func (e *env) uninstall(layout aipolicy.Layout, config *safefile.Dir, purge bool) error {
	var cfg aipolicy.HelperConfig
	if purge {
		r := runner{env: e, layout: layout}
		if err := r.recoverForPurge(config); err != nil {
			return err
		}
		cfg = r.cfg
	}
	if err := e.removeTrigger(); err != nil {
		return err
	}
	parent, _ := splitPath(layout.Binary)
	bin, state := e.fs.OpenDir(parent, safefile.Rule{})
	switch state {
	case safefile.OK:
		defer bin.Close()
		if e.removeBinary(bin, layout.Binary) != nil {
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
	if e.goos == "windows" && cfg.AgentUser != "" {
		path, rule, _ := inboxPath(e.goos, cfg.Inbox, cfg.AgentUser)
		return e.purgeDir(path, rule, purgeInbox)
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
		cfg, _, valid := aipolicy.ParseHelperConfig(r.goos, f.Data)
		if !valid {
			return nil
		}
		r.cfg = cfg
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
	parentRule := rule
	if rule.Owner != "" {
		// Windows applies the SID only on a walk that reaches Home.
		parentRule = safefile.Rule{}
	}
	dir, state := e.fs.OpenDir(parent, parentRule)
	if state == safefile.Absent {
		return nil
	}
	if state != safefile.OK {
		return errWrite
	}
	defer dir.Close()
	if rule.Owner != "" {
		child, state := e.fs.OpenDir(path, rule)
		return purgeOpened(dir, name, child, state, clean)
	}
	return purgeChild(dir, name, clean)
}

func purgeChild(parent *safefile.Dir, name string, clean func(*safefile.Dir) error) error {
	dir, state := parent.Sub(name)
	return purgeOpened(parent, name, dir, state, clean)
}

func purgeOpened(parent *safefile.Dir, name string, dir *safefile.Dir, state safefile.State, clean func(*safefile.Dir) error) error {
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
	case nil, safefile.ErrNotExist, safefile.ErrNotEmpty:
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
