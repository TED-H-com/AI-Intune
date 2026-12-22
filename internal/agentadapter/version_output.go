package agentadapter

import "strings"

// VersionOutputReports says whether stdout, what an installed program printed
// for --version, names version. Each program words that output its own way.
// The Agent that ran the command and the Hub that judges the recorded output
// both read it here, so the two cannot disagree about an install.
//
// It is false for an executor kind whose install is not judged by --version
// output.
func VersionOutputReports(executorKind, stdout, version string) bool {
	if executorKind == ExecutorKindNodeRuntime {
		// v24.15.0, and nothing else in the whole output
		return strings.TrimSpace(stdout) == "v"+version
	}
	// The AI CLIs are read by their first line that is not blank.
	var line string
	for _, candidate := range strings.Split(stdout, "\n") {
		if line = strings.TrimSpace(candidate); line != "" {
			break
		}
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return false
	}
	switch executorKind {
	case ExecutorKindClaudeCode:
		// 2.1.353 (Claude Code)
		return fields[0] == version
	case ExecutorKindCodex:
		// codex-cli 0.155.1
		return fields[len(fields)-1] == version
	case ExecutorKindGrok:
		// grok 1.0.40 (eb1a2256660d) [stable]
		return len(fields) >= 2 && fields[0] == "grok" && fields[1] == version
	case ExecutorKindAntigravity:
		// 1.2.2
		return line == version
	}
	return false
}
