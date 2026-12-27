package signin

import "strings"

// commands are the sign-in commands each CLI runs on the machine, as an
// operator would type them there.
var commands = map[string]string{
	"codex":  "codex login --device-auth",
	"agy":    "agy",
	"claude": "claude setup-token",
	"grok":   "grok login --oauth",
	"gh":     "gh auth login --hostname github.com --git-protocol https --web --skip-ssh-key && gh auth setup-git",
}

// Command is the command a sign-in for cli runs on the machine, or "" for a
// CLI the Hub does not sign in.
func Command(cli string) string {
	return commands[cli]
}

// commandArgs is Command as an argument list. gh's two steps run in a shell.
func commandArgs(cli string) []string {
	command := commands[cli]
	if cli == "gh" {
		return []string{"/bin/sh", "-c", command}
	}
	return strings.Fields(command)
}
