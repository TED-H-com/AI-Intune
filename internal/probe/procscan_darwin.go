//go:build darwin

package probe

import (
	"os"

	"golang.org/x/sys/unix"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// scanPlatformProcesses lists processes on macOS through sysctl, without
// spawning ps: kern.proc.all gives every pid with its owner and short name,
// and kern.procargs2 gives the executable and command line of the processes
// the Agent's own user owns.
func scanPlatformProcesses() ([]procInfo, string) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, model.ProcessScanUnavailable
	}
	list := make([]darwinProc, 0, len(kps))
	for i := range kps {
		list = append(list, darwinProc{
			pid:  int(kps[i].Proc.P_pid),
			uid:  int(kps[i].Eproc.Ucred.Uid),
			comm: cString(kps[i].Proc.P_comm[:]),
		})
	}
	return scanDarwinProcesses(list, os.Getpid(), os.Geteuid(), platformProcArgs)
}

// platformProcArgs reads one pid's executable and arguments on macOS.
var platformProcArgs = func(pid int) ([]byte, error) {
	return unix.SysctlRaw("kern.procargs2", pid)
}
