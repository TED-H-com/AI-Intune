package probe

import "golang.org/x/sys/unix"

func memInfo() (total, available int64) {
	size, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return 0, 0
	}
	level, err := unix.SysctlUint32("kern.memorystatus_level")
	if err != nil {
		return 0, 0
	}
	return darwinMemoryBytes(size, level)
}
