package processenv

import (
	"os/exec"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func configureCancellation(cmd *exec.Cmd) {
	cmd.WaitDelay = 5 * time.Second
	cmd.Cancel = func() error {
		// Use the original process handle even if the command has exited.
		_ = cmd.Process.WithHandle(func(handle uintptr) {
			if started, err := processStart(windows.Handle(handle)); err == nil {
				stopDescendants(uint32(cmd.Process.Pid), started)
			}
		})
		return cmd.Process.Kill()
	}
}

func processStart(h windows.Handle) (int64, error) {
	var start, exit, kernel, user windows.Filetime
	err := windows.GetProcessTimes(h, &start, &exit, &kernel, &user)
	return start.Nanoseconds(), err
}

func stopDescendants(root uint32, started int64) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(snapshot)
	cutoff := time.Now().UnixNano()
	children := make(map[uint32][]uint32)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err = windows.Process32First(snapshot, &p); err == nil; err = windows.Process32Next(snapshot, &p) {
		children[p.ParentProcessID] = append(children[p.ParentProcessID], p.ProcessID)
	}
	var walk func(uint32, int64)
	walk = func(parent uint32, since int64) {
		ids := children[parent]
		delete(children, parent)
		for _, id := range ids {
			if id == root {
				continue
			}
			h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, id)
			if err != nil {
				continue
			}
			// A child older than its reported parent belongs to an earlier
			// owner of the PID. Keep the checked handle through termination.
			if created, err := processStart(h); err == nil && created >= since && created <= cutoff {
				walk(id, created)
				_ = windows.TerminateProcess(h, 1)
			}
			windows.CloseHandle(h)
		}
	}
	walk(root, started)
}
