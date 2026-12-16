package main

import (
	"os/exec"
	"runtime"
	"strings"
)

// ownerReport says, on Windows, who owns the managed root and who the run
// is, since the Agent removes only a folder that its own account owns. It
// returns nothing elsewhere, where the Agent's log already says enough.
func ownerReport(root string) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	script := "(Get-Acl -LiteralPath $env:CLAWCTL_ACCEPTANCE_ROOT).Owner; " +
		"whoami /user /fo csv /nh; " +
		"whoami /groups /fo csv /nh | Select-String -SimpleMatch 'S-1-5-32-544'"
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(cmd.Environ(), "CLAWCTL_ACCEPTANCE_ROOT="+root)
	out, err := cmd.CombinedOutput()
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	if err != nil {
		lines = append(lines, "owner check: "+err.Error())
	}
	return lines
}
