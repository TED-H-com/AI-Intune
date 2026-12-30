//go:build unix || windows

package main

import (
	"encoding/json"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

// inboxPath is the stored inbox as a safefile path and the rule that lets
// the agent user own its home part.
func inboxPath(goos, inbox, agentUser string) (safefile.Path, safefile.Rule, bool) {
	parts, home, ok := aipolicy.HelperInbox(goos, inbox)
	rule := safefile.Rule{Home: home}
	switch goos {
	case "linux":
		rule.PrivateGroup = true
	case "windows":
		rule.Owner = agentUser
	}
	return parts, rule, ok
}

func readConfig(dir *safefile.Dir, goos string) (aipolicy.HelperConfig, error) {
	f, _ := dir.Inspect(aipolicy.HelperConfigName)
	defer f.Close()
	if f.State == safefile.Absent {
		return aipolicy.HelperConfig{}, errNotInstalled
	}
	cfg, _, ok := aipolicy.ParseHelperConfig(goos, f.Data)
	if f.State != safefile.Regular || !ok {
		return aipolicy.HelperConfig{}, errConfig
	}
	return cfg, nil
}

func writeConfig(dir *safefile.Dir, cfg aipolicy.HelperConfig) error {
	data, err := json.Marshal(cfg)
	if err != nil || dir.WriteDurable(aipolicy.HelperConfigName, append(data, '\n'), 0o644) != nil {
		return errWrite
	}
	return nil
}

func (r *runner) configure(data []byte) bool {
	cfg, pub, ok := aipolicy.ParseHelperConfig(r.goos, data)
	if !ok {
		return false
	}
	path, rule, _ := inboxPath(r.goos, cfg.Inbox, cfg.AgentUser)
	dir, state := r.fs.OpenDir(r.layout.StateDir, safefile.Rule{})
	if state != safefile.OK {
		return false
	}
	key, err := dir.Inspect(aipolicy.HelperTokenKeyName)
	if err != nil || key.State != safefile.Regular || len(key.Data) != 32 {
		if key != nil {
			key.Close()
		}
		dir.Close()
		return false
	}
	key.Close()
	r.cfg, r.publicKey, r.key = cfg, pub, key.Data
	r.inbox, r.rule, r.dir = append(path, aipolicy.InboxBundleName), rule, dir
	return true
}
