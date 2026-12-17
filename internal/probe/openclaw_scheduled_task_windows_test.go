//go:build windows

package probe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func requireWindowsLive(t *testing.T) {
	t.Helper()
	if os.Getenv("CLAWCTL_WINDOWS_LIVE_TEST") != "1" {
		t.Skip("set CLAWCTL_WINDOWS_LIVE_TEST=1 to run on a real Windows machine")
	}
}

// TestWindowsLiveNodeCommandLines starts a real node.exe whose arguments hold
// a path with a space and checks that the lister reads them back whole.
func TestWindowsLiveNodeCommandLines(t *testing.T) {
	requireWindowsLive(t)
	node, err := exec.LookPath("node.exe")
	if err != nil {
		t.Fatalf("node.exe is not on PATH: %v", err)
	}
	index := filepath.Join(t.TempDir(), "Open Claw", "dist", "index.js")
	cmd := exec.Command(node, "-e", "setTimeout(()=>{},60000)", index, "gateway", "--port", "18789")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	deadline := time.Now().Add(10 * time.Second)
	for {
		procs, err := platformNodeCommandLines()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range procs {
			if p.pid != cmd.Process.Pid {
				continue
			}
			want := []string{"-e", "setTimeout(()=>{},60000)", index, "gateway", "--port", "18789"}
			if len(p.argv) < 1 || !slices.Equal(p.argv[1:], want) {
				t.Fatalf("argv = %q, want node.exe then %q", p.argv, want)
			}
			found, at := findGatewayProcess([]processCommandLine{p}, func(string) bool { return true })
			if found == nil || at != index {
				t.Fatalf("the gateway match missed %q in %q", index, p.argv)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("pid %d is not among %d node.exe processes", cmd.Process.Pid, len(procs))
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestWindowsLiveOpenClawTaskQuery runs the task query through PowerShell
// and checks that its report parses, whether or not the task is registered.
func TestWindowsLiveOpenClawTaskQuery(t *testing.T) {
	requireWindowsLive(t)
	out, stderr, err := run(context.Background(), cmdTimeout, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-Command", openClawTaskQueryScript)
	if err != nil {
		t.Fatalf("query failed: %v (%s %s)", err, out, stderr)
	}
	report, err := parseOpenClawTaskReport(out)
	if err != nil {
		t.Fatalf("report %q: %v", out, err)
	}
	t.Logf("found=%v state=%d actions=%d", report.found, report.state, report.actions)
	if report.found {
		if _, ok := openClawTaskState(report.state); !ok {
			t.Fatalf("state %d is not one Task Scheduler documents", report.state)
		}
	}
}
