package probe

import "golang.org/x/sys/unix"

// macOS has no /proc/loadavg; the vm.loadavg sysctl holds the same averages.
func load1m() *float64 {
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil {
		return nil
	}
	return darwinLoad1m(raw)
}
