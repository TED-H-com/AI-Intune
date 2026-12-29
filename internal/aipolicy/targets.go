package aipolicy

import "strings"

type FileID string

const (
	FileClaudeSettings    FileID = "claude-code/managed-settings"
	FileCodexRequirements FileID = "codex/requirements"
	FileRole              FileID = "clawctl/ai-role"
)

type Mode string

const (
	ModeOwnedKeys  Mode = "owned_keys"
	ModeVerifyOnly Mode = "verify_only"
	ModeOwnedFile  Mode = "owned_file"
)

type WindowsRoot string

const (
	WindowsProgramFiles WindowsRoot = "ProgramFiles"
	WindowsProgramData  WindowsRoot = "ProgramData"
)

// Target paths consist of components relative to / or the Windows known folder.
type Target struct {
	ID          FileID
	Mode        Mode
	Linux       []string
	Darwin      []string
	WindowsRoot WindowsRoot
	Windows     []string
}

// Targets returns a fresh table in policy order.
func Targets() []Target {
	return []Target{
		{
			ID: FileClaudeSettings, Mode: ModeOwnedKeys,
			Linux:       []string{"etc", "claude-code", "managed-settings.json"},
			Darwin:      []string{"Library", "Application Support", "ClaudeCode", "managed-settings.json"},
			WindowsRoot: WindowsProgramFiles,
			Windows:     []string{"ClaudeCode", "managed-settings.json"},
		},
		{
			ID: FileCodexRequirements, Mode: ModeVerifyOnly,
			Linux:       []string{"etc", "codex", "requirements.toml"},
			Darwin:      []string{"private", "etc", "codex", "requirements.toml"},
			WindowsRoot: WindowsProgramData,
			Windows:     []string{"OpenAI", "Codex", "requirements.toml"},
		},
		{
			ID: FileRole, Mode: ModeOwnedFile,
			Linux:       []string{"etc", "clawctl", "ai-role.json"},
			Darwin:      []string{"Library", "Application Support", "clawctl", "ai-role.json"},
			WindowsRoot: WindowsProgramData,
			Windows:     []string{"clawctl", "ai-role.json"},
		},
	}
}

func TargetByID(id FileID) (Target, bool) {
	for _, t := range Targets() {
		if t.ID == id {
			return t, true
		}
	}
	return Target{}, false
}

func (t Target) Writable() bool {
	return t.Mode == ModeOwnedKeys || t.Mode == ModeOwnedFile
}

func (t Target) DisplayPath(goos string) string {
	switch goos {
	case "linux":
		return "/" + strings.Join(t.Linux, "/")
	case "darwin":
		return "/" + strings.Join(t.Darwin, "/")
	case "windows":
		return "%" + string(t.WindowsRoot) + `%\` + strings.Join(t.Windows, `\`)
	default:
		return ""
	}
}
