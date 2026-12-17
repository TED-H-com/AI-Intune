//go:build darwin

package probe

import (
	"os/exec"
	"reflect"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// TestDarwinScanFindsAChildByItsCommandLine runs on a real Mac (CI's macOS
// job): it starts a child process and expects the sysctl scan to list it with
// its executable and its full command line.
func TestDarwinScanFindsAChildByItsCommandLine(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "37")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	var found *procInfo
	deadline := time.Now().Add(5 * time.Second)
	for found == nil && time.Now().Before(deadline) {
		procs, status := scanProcesses()
		if status != model.ProcessScanComplete {
			t.Fatalf("scan status = %q with %d processes, want complete", status, len(procs))
		}
		for i := range procs {
			if procs[i].pid == cmd.Process.Pid {
				found = &procs[i]
			}
		}
		if found == nil {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if found == nil {
		t.Fatalf("pid %d was not listed", cmd.Process.Pid)
	}
	if found.exe != "/bin/sleep" || found.comm != "sleep" {
		t.Fatalf("exe = %q, comm = %q", found.exe, found.comm)
	}
	if want := []string{"/bin/sleep", "37"}; !reflect.DeepEqual(found.argv, want) {
		t.Fatalf("argv = %q, want %q", found.argv, want)
	}
}
