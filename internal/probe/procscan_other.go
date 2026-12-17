//go:build !darwin

package probe

// scanPlatformProcesses reads /proc. On Windows there is no /proc, so the scan
// reports itself unavailable, as it always has.
func scanPlatformProcesses() ([]procInfo, string) {
	return scanProcessesIn("/proc")
}

// platformProcArgs is nil where there is no kern.procargs2; the systemd path
// reads /proc/<pid>/cmdline instead.
var platformProcArgs func(int) ([]byte, error)
