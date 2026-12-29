//go:build unix

package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

var unitComponent = regexp.MustCompile(`^[A-Za-z0-9._@+-]+$`)

func (e *env) serviceUser() (string, error) {
	path := safefile.Path{"etc", "systemd", "system", "clawctl-agent.service"}
	f, err := e.fs.Read(path, safefile.Rule{})
	if err != nil {
		return "", errAgentUser
	}
	defer f.Close()
	if f.State != safefile.Regular {
		return "", errAgentUser
	}
	var name string
	inService := false
	for line := range strings.SplitSeq(string(f.Data), "\n") {
		line = strings.Trim(line, " \t")
		if strings.HasPrefix(line, "[") {
			inService = line == "[Service]"
			continue
		}
		if value, ok := strings.CutPrefix(line, "User="); inService && ok {
			if name != "" || value == "" {
				return "", errAgentUser
			}
			name = value
		}
	}
	if name == "" {
		return "", errAgentUser
	}
	return name, nil
}

func (e *env) launchAgentUID() (int, error) {
	users := filepath.Join(e.root, "Users")
	entries, err := os.ReadDir(users)
	if err != nil {
		return 0, errAgentUser
	}
	uid := -1
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		plist := filepath.Join(users, entry.Name(), "Library", "LaunchAgents", "com.clawctl.agent.plist")
		info, err := os.Lstat(plist)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if uid != -1 {
			return 0, errAgentUser
		}
		uid = int(info.Sys().(*syscall.Stat_t).Uid)
	}
	if uid == -1 {
		return 0, errAgentUser
	}
	return uid, nil
}

type agentAccount struct {
	name, home string
	uid, gid   int
}

func (e *env) lookupAgent(user *string) (agentAccount, error) {
	owner := -1
	var name string
	if user != nil {
		name = *user
	} else {
		var err error
		if e.goos == "linux" {
			name, err = e.serviceUser()
		} else {
			owner, err = e.launchAgentUID()
			if err == nil {
				name, err = e.lookupID(owner)
			}
		}
		if err != nil {
			return agentAccount{}, errAgentUser
		}
	}
	uid, gid, home, err := e.lookup(name)
	if err != nil {
		return agentAccount{}, errAgentUser
	}
	if owner != -1 {
		uid = owner
	}
	return agentAccount{name: name, home: home, uid: uid, gid: gid}, nil
}

func (e *env) installInboxPath(layout aipolicy.Layout, agent agentAccount) (string, error) {
	inbox := "/" + strings.Join(layout.Inbox, "/")
	if e.goos == "linux" {
		if !filepath.IsAbs(agent.home) {
			return "", errConfig
		}
		resolved, err := e.resolve(agent.home)
		if err != nil {
			return "", errConfig
		}
		inbox = resolved + "/" + strings.Join(aipolicy.LinuxInboxSuffix(), "/")
	}
	path, _, ok := inboxPath(e.goos, inbox, agent.name)
	if !ok {
		return "", errConfig
	}
	if e.goos == "linux" {
		for _, part := range path {
			if !unitComponent.MatchString(part) {
				return "", errConfig
			}
		}
	}
	return inbox, nil
}
