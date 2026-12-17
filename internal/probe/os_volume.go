package probe

// OSVolumeUsage reports the caller-available and total bytes of the volume
// the Agent's disk finding is about: "/" on Linux and macOS, the Windows
// directory's volume on Windows. Both are zero when the volume cannot be read.
//
// ops/acceptance reads it on the machine under test, so a run whose own disk
// is at the warning line can tell that disk warning from a real fault.
func OSVolumeUsage() (free, total int64) {
	return diskUsage("/")
}
