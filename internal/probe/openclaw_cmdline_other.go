//go:build !windows

package probe

// platformNodeCommandLines is nil off Windows: the systemd path reads
// /proc/<pid>/cmdline and the launchd path kern.procargs2.
var platformNodeCommandLines func() ([]processCommandLine, error)
