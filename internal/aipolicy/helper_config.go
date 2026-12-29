package aipolicy

import (
	"crypto/ed25519"
	"regexp"
	"slices"
	"strings"
)

// HelperConfigSchema names the policy helper's configuration document.
const (
	HelperConfigSchema   = "ai-policy-helper/v1"
	MaxHelperConfigBytes = 4 << 10
)

var helperSIDPattern = regexp.MustCompile(`^S-1-[0-9]{1,13}(-[0-9]{1,10}){1,15}$`)

// HelperConfig is the policy helper's configuration. The administrator's
// install command writes it; the helper and the Agent only read it.
type HelperConfig struct {
	Schema    string `json:"schema"`
	MachineID string `json:"machine_id"`
	KeyID     string `json:"key_id"`
	PublicKey string `json:"public_key"`
	AgentUser string `json:"agent_user"`
	Inbox     string `json:"inbox"`
	Enabled   bool   `json:"enabled"`
}

// ValidMachineID reports whether id has the form of a Hub machine id.
func ValidMachineID(id string) bool { return machineIDPattern.MatchString(id) }

// Printable reports whether s is 1 to maxBytes bytes of printable ASCII.
func Printable(s string, maxBytes int) bool {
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

// HelperInbox splits a stored inbox path for goos. Home is the leading part
// owned by the agent user: the home directory on Linux, the inbox itself on
// macOS and Windows.
func HelperInbox(goos, inbox string) (parts, home []string, ok bool) {
	rel, ok := strings.CutPrefix(inbox, "/")
	if !ok {
		return nil, nil, false
	}
	parts = strings.Split(rel, "/")
	for _, name := range parts {
		if name == "" || name == "." || name == ".." || strings.ContainsRune(name, 0) {
			return nil, nil, false
		}
	}
	switch goos {
	case "linux":
		suffix := LinuxInboxSuffix()
		n := len(parts) - len(suffix)
		if n > 0 && slices.Equal(parts[n:], suffix) {
			return parts, parts[:n], true
		}
	case "darwin", "windows":
		layout, _ := HelperLayout(goos)
		if slices.Equal(parts, layout.Inbox) {
			return parts, parts, true
		}
	}
	return nil, nil, false
}

// ParseHelperConfig accepts a configuration only when every field is valid
// for goos, and returns it with its public key.
func ParseHelperConfig(goos string, data []byte) (HelperConfig, ed25519.PublicKey, bool) {
	var cfg HelperConfig
	if len(data) > MaxHelperConfigBytes || DecodeStrict(data, &cfg) != nil ||
		cfg.Schema != HelperConfigSchema || !ValidMachineID(cfg.MachineID) || !Printable(cfg.AgentUser, 256) {
		return HelperConfig{}, nil, false
	}
	if goos == "windows" && !helperSIDPattern.MatchString(cfg.AgentUser) {
		return HelperConfig{}, nil, false
	}
	pub, err := ParsePublicKey(cfg.PublicKey)
	if err != nil || cfg.KeyID != KeyID(pub) {
		return HelperConfig{}, nil, false
	}
	if _, _, ok := HelperInbox(goos, cfg.Inbox); !ok {
		return HelperConfig{}, nil, false
	}
	return cfg, pub, true
}
