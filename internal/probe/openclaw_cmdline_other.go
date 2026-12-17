//go:build !windows

package probe

// platformNodeCommandLines is nil off Windows: the systemd path reads
// /proc/<pid>/cmdline and the launchd path kern.procargs2.
var platformNodeCommandLines func() ([]processCommandLine, error)

// platformTerminateNodeProcess is nil off Windows, where the executors stop
// the gateway through systemd or launchd.
var platformTerminateNodeProcess func(pid int, match func(argv []string) bool) (bool, error)
