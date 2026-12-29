//go:build unix

package main

import (
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func splitPath(path safefile.Path) (safefile.Path, string) {
	last := len(path) - 1
	return path[:last], path[last]
}

func (e *env) createConfigDir(path safefile.Path) (*safefile.Dir, error) {
	parent, name := splitPath(path)
	dir, state := e.fs.OpenDir(parent, safefile.Rule{})
	if state != safefile.OK {
		return nil, errUnsafe
	}
	defer dir.Close()
	if dir.Mkdir(name, 0o755) != nil {
		return nil, errUnsafe
	}
	config, state := dir.Sub(name)
	if state != safefile.OK {
		return nil, errUnsafe
	}
	return config, nil
}

// Keep the descriptor used to check the final component for subsequent writes.
func (e *env) installDir(path safefile.Path, mode uint32) (*safefile.Dir, error) {
	dir, state := e.fs.OpenDir(nil, safefile.Rule{})
	if state != safefile.OK {
		return nil, errUnsafe
	}
	for i, name := range path {
		next, state := dir.Sub(name)
		if state == safefile.Absent {
			perm := uint32(0o755)
			if i == len(path)-1 {
				perm = mode
			}
			if dir.Mkdir(name, perm) == nil {
				next, state = dir.Sub(name)
			}
		}
		dir.Close()
		if state != safefile.OK {
			return nil, errUnsafe
		}
		dir = next
	}
	return dir, nil
}

func (e *env) installMacInbox(path safefile.Path, uid, gid int) error {
	parent, name := splitPath(path)
	dir, state := e.fs.OpenDir(parent, safefile.Rule{})
	if state != safefile.OK {
		return errUnsafe
	}
	defer dir.Close()
	info, err := os.Lstat(filepath.Join(e.root, filepath.Join(path...)))
	if os.IsNotExist(err) {
		if dir.Mkdir(name, 0o700) != nil || dir.Chown(name, uid, gid) != nil {
			return errUnsafe
		}
	} else if err != nil || !info.IsDir() || int(info.Sys().(*syscall.Stat_t).Uid) != uid {
		return errUnsafe
	}
	inbox, state := e.fs.OpenDir(path, safefile.Rule{Home: path})
	if state != safefile.OK {
		return errUnsafe
	}
	inbox.Close()
	return nil
}

func (e *env) installToken(dir *safefile.Dir) error {
	f, _ := dir.Inspect(aipolicy.HelperTokenKeyName)
	defer f.Close()
	if f.State != safefile.Absent {
		if f.State != safefile.Regular || len(f.Data) != 32 {
			return errUnsafe
		}
		return nil
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(e.random, key); err != nil {
		return errWrite
	}
	if _, err := dir.CreateFile(aipolicy.HelperTokenKeyName, key, 0o600); err != nil || dir.Sync() != nil {
		return errWrite
	}
	return nil
}

func (e *env) install(layout aipolicy.Layout, config *safefile.Dir, cfg aipolicy.HelperConfig) error {
	agent, err := e.lookupAgent(cfg.AgentUser)
	if err != nil {
		return err
	}
	cfg.AgentUser = agent.name
	cfg.Inbox, err = e.installInboxPath(layout, agent.home)
	if err != nil {
		return err
	}

	state, err := e.installDir(layout.StateDir, 0o700)
	if err != nil {
		return err
	}
	defer state.Close()
	status, err := e.installDir(layout.StatusDir, 0o755)
	if err != nil {
		return err
	}
	status.Close()
	for _, target := range aipolicy.Targets() {
		if !target.Writable() {
			continue
		}
		path, _ := target.Path(e.goos)
		parent, _ := splitPath(path)
		dir, err := e.installDir(parent, 0o755)
		if err != nil {
			return err
		}
		dir.Close()
	}
	parent, binary := splitPath(layout.Binary)
	bin, err := e.installDir(parent, 0o755)
	if err != nil {
		return err
	}
	defer bin.Close()
	trigger, err := e.installDir(triggerDir(e.goos), 0o755)
	if err != nil {
		return err
	}
	defer trigger.Close()
	if e.goos == "darwin" {
		if err := e.installMacInbox(layout.Inbox, agent.uid, agent.gid); err != nil {
			return err
		}
	}

	if err := e.installToken(state); err != nil {
		return err
	}
	data, err := e.self()
	if err != nil || bin.WriteDurable(binary, data, 0o755) != nil {
		return errWrite
	}
	if prior, err := readConfig(config, e.goos); err == nil {
		cfg.Enabled = prior.Enabled
		if prior.MachineID != cfg.MachineID || prior.KeyID != cfg.KeyID {
			r := runner{env: e, layout: layout, dir: state}
			r.loadState()
			if r.state.Bundle != "" {
				r.state.Bundle = ""
				if err := r.saveState(true); err != nil {
					return err
				}
			}
		}
	}
	if err := writeConfig(config, cfg); err != nil {
		return err
	}
	return e.installTrigger(trigger, layout, cfg.Inbox)
}
