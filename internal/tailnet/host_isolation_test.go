package tailnet

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A test binary must not ask the tailscale command of the machine it runs on.
// The answer would be that machine's real tailnet, so a page test would read
// one way on a workstation that has a tailnet and another way on a CI runner.
func TestQueryNeverRunsTheHostTailscaleInATestBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in command is a shell script")
	}
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	script := "#!/bin/sh\n: > '" + marker + "'\n" +
		`printf '%s' '{"Self":{"ID":"n1","HostName":"workstation","TailscaleIPs":["100.64.0.1"],"Online":true}}'` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "tailscale"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	status := Query(context.Background())

	if _, err := os.Stat(marker); err == nil {
		t.Fatal("Query ran the tailscale command found on PATH")
	}
	if status.Available || !status.NotInstalled {
		t.Fatalf("Query in a test binary = %+v, want the same status as a host without tailscale", status)
	}
}
