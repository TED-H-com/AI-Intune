//go:build unix

package main

import (
	"os"
	"path/filepath"
	"syscall"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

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

func (e *env) prepareTriggerAndInbox(layout aipolicy.Layout, agent agentAccount) (*safefile.Dir, error) {
	trigger, err := e.installDir(triggerDir(e.goos), 0o755)
	if err != nil {
		return nil, err
	}
	if e.goos == "darwin" {
		if err := e.installMacInbox(layout.Inbox, agent.uid, agent.gid); err != nil {
			trigger.Close()
			return nil, err
		}
	}
	return trigger, nil
}

func (e *env) installBinary(dir *safefile.Dir, path safefile.Path, data []byte) error {
	return dir.WriteDurable(path[len(path)-1], data, 0o755)
}

func (e *env) removeBinary(dir *safefile.Dir, path safefile.Path) error {
	return dir.RemoveDurable(path[len(path)-1])
}
