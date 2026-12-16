//go:build unix && !darwin

package probe

func bootID() string { return readTrimmed("/proc/sys/kernel/random/boot_id") }
