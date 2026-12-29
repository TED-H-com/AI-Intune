//go:build unix

package main

import (
	"crypto/ed25519"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

type helperConfig struct {
	Schema    string `json:"schema"`
	MachineID string `json:"machine_id"`
	KeyID     string `json:"key_id"`
	PublicKey string `json:"public_key"`
	AgentUser string `json:"agent_user"`
	Inbox     string `json:"inbox"`
	Enabled   bool   `json:"enabled"`
}

var machinePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func printable(s string, maxBytes int) bool {
	if len(s) == 0 || len(s) > maxBytes {
		return false
	}
	for i := range len(s) {
		if s[i] < ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

func inboxPath(goos, inbox string) (safefile.Path, safefile.Rule, bool) {
	rel, ok := strings.CutPrefix(inbox, "/")
	if !ok {
		return nil, safefile.Rule{}, false
	}
	parts := strings.Split(rel, "/")
	for _, name := range parts {
		if name == "" || name == "." || name == ".." || strings.ContainsRune(name, 0) {
			return nil, safefile.Rule{}, false
		}
	}
	switch goos {
	case "linux":
		suffix := aipolicy.LinuxInboxSuffix()
		n := len(parts) - len(suffix)
		if n > 0 && slices.Equal(parts[n:], suffix) {
			return parts, safefile.Rule{Home: parts[:n]}, true
		}
	case "darwin":
		layout, _ := aipolicy.HelperLayout(goos)
		if slices.Equal(parts, layout.Inbox) {
			return parts, safefile.Rule{Home: layout.Inbox}, true
		}
	}
	return nil, safefile.Rule{}, false
}

func parseConfig(goos string, data []byte) (helperConfig, ed25519.PublicKey, bool) {
	var cfg helperConfig
	if len(data) > 4<<10 || aipolicy.DecodeStrict(data, &cfg) != nil ||
		cfg.Schema != "ai-policy-helper/v1" || !machinePattern.MatchString(cfg.MachineID) ||
		!printable(cfg.AgentUser, 256) {
		return helperConfig{}, nil, false
	}
	pub, err := aipolicy.ParsePublicKey(cfg.PublicKey)
	if err != nil || cfg.KeyID != aipolicy.KeyID(pub) {
		return helperConfig{}, nil, false
	}
	if _, _, ok := inboxPath(goos, cfg.Inbox); !ok {
		return helperConfig{}, nil, false
	}
	return cfg, pub, true
}

func readConfig(dir *safefile.Dir, goos string) (helperConfig, error) {
	f, _ := dir.Inspect(aipolicy.HelperConfigName)
	defer f.Close()
	if f.State == safefile.Absent {
		return helperConfig{}, errNotInstalled
	}
	cfg, _, ok := parseConfig(goos, f.Data)
	if f.State != safefile.Regular || !ok {
		return helperConfig{}, errConfig
	}
	return cfg, nil
}

func writeConfig(dir *safefile.Dir, cfg helperConfig) error {
	data, err := json.Marshal(cfg)
	if err != nil || dir.WriteDurable(aipolicy.HelperConfigName, append(data, '\n'), 0o644) != nil {
		return errWrite
	}
	return nil
}

func (r *runner) configure(data []byte) bool {
	cfg, pub, ok := parseConfig(r.goos, data)
	if !ok {
		return false
	}
	path, rule, _ := inboxPath(r.goos, cfg.Inbox)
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
