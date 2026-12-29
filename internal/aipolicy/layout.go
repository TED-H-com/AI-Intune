package aipolicy

import "slices"

// Layout holds the helper's fixed locations on one OS (SDS 9.3). Components
// start below "/" on Unix and with the known folder on Windows.
type Layout struct {
	Binary    []string
	ConfigDir []string
	StateDir  []string
	StatusDir []string
	Inbox     []string // nil on Linux, where the inbox is under the agent's home
}

const (
	HelperConfigName   = "ai-policy-helper.json"
	HelperLockName     = "ai-policy-helper.lock"
	HelperStateName    = "state.json"
	HelperJournalName  = "journal.json"
	HelperTokenKeyName = "token.key"
	HelperBackupsName  = "backups"
	HelperStatusName   = "status.json"
	HelperRestoreName  = "restore-result.json"
	InboxBundleName    = "bundle.json"
	InboxGrantName     = "restore-grant.json"
)

// HelperLayout returns fresh component lists for a supported OS.
func HelperLayout(goos string) (Layout, bool) {
	switch goos {
	case "linux":
		return Layout{
			Binary:    []string{"usr", "local", "libexec", "clawctl", "clawctl-policy-helper"},
			ConfigDir: []string{"etc", "clawctl"},
			StateDir:  []string{"var", "lib", "clawctl-policy"},
			StatusDir: []string{"var", "lib", "clawctl-policy-status"},
		}, true
	case "darwin":
		return Layout{
			Binary:    []string{"usr", "local", "libexec", "clawctl", "clawctl-policy-helper"},
			ConfigDir: []string{"Library", "Application Support", "clawctl"},
			StateDir:  []string{"Library", "Application Support", "clawctl-policy"},
			StatusDir: []string{"Library", "Application Support", "clawctl-policy-status"},
			Inbox:     []string{"Library", "Application Support", "clawctl-policy-inbox"},
		}, true
	case "windows":
		return Layout{
			Binary:    []string{"ProgramFiles", "clawctl", "clawctl-policy-helper.exe"},
			ConfigDir: []string{"ProgramData", "clawctl"},
			StateDir:  []string{"ProgramData", "clawctl-policy"},
			StatusDir: []string{"ProgramData", "clawctl-policy-status"},
			Inbox:     []string{"ProgramData", "clawctl-policy-inbox"},
		}, true
	default:
		return Layout{}, false
	}
}

// LinuxInboxSuffix is appended to the agent's home directory on Linux.
func LinuxInboxSuffix() []string {
	return []string{".config", "clawctl", "ai-policy"}
}

// Path returns fresh components relative to the same root as HelperLayout.
func (t Target) Path(goos string) ([]string, bool) {
	switch goos {
	case "linux":
		return slices.Clone(t.Linux), true
	case "darwin":
		return slices.Clone(t.Darwin), true
	case "windows":
		return append([]string{string(t.WindowsRoot)}, t.Windows...), true
	default:
		return nil, false
	}
}
