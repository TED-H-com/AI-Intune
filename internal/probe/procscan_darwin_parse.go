package probe

import (
	"bytes"
	"encoding/binary"
	"sort"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// darwinProc is one row of macOS's kern.proc.all: the pid, the effective uid
// that owns it and the kernel's short name for it (at most 16 bytes).
type darwinProc struct {
	pid  int
	uid  int
	comm string
}

// maxProcArgsArgc bounds the argc read from kern.procargs2, so a damaged
// buffer cannot make the parser walk on into the environment strings.
const maxProcArgsArgc = 4096

// scanDarwinProcesses turns the macOS process list into the same procInfo
// rows the /proc scan gives on Linux. It lives in a file without a build tag
// so its rules are tested on every system.
//
// macOS lets a process read the command line only of processes of its own
// user (kern.procargs2 fails for the others unless it runs as root). The
// Agent runs as the signed-in user, and that is the user who runs the AI CLIs
// and OpenClaw's LaunchAgent, so those are the command lines that matter.
// Processes of other users still appear, by pid and short name only, so a
// tool started by another user can still be found by its name.
//
// The scan reads only argc arguments from kern.procargs2 and never the
// environment strings that follow them, because those can hold secrets.
func scanDarwinProcesses(list []darwinProc, self, euid int, procargs func(int) ([]byte, error)) ([]procInfo, string) {
	procs := make([]procInfo, 0, len(list))
	for _, p := range list {
		// pid 0 is the kernel_task; it has no command line and no binary.
		if p.pid <= 0 || p.pid == self {
			continue
		}
		info := procInfo{pid: p.pid, comm: p.comm}
		if p.uid == euid && procargs != nil {
			// A process that exited between the list and this read, or a
			// zombie, fails here. That is timing, not a narrower view, so it
			// keeps its short name and does not mark the scan restricted.
			if raw, err := procargs(p.pid); err == nil {
				info.exe, info.argv = parseProcArgs2(raw)
			}
		}
		if info.comm == "" && len(info.argv) == 0 {
			continue
		}
		procs = append(procs, info)
	}
	sort.Slice(procs, func(i, j int) bool { return procs[i].pid < procs[j].pid })
	if len(procs) < minPlausibleProcs {
		return procs, model.ProcessScanRestricted
	}
	return procs, model.ProcessScanComplete
}

// parseProcArgs2 reads the buffer of sysctl kern.procargs2: a 32-bit argc in
// the machine's byte order (little-endian on every Mac this Agent supports),
// the executable path ending in NUL, padding NULs, then argc arguments each
// ending in NUL, then the environment. It returns the executable path and at
// most maxArgv arguments, and stops before the environment.
func parseProcArgs2(raw []byte) (string, []string) {
	if len(raw) < 4 {
		return "", nil
	}
	argc := int(int32(binary.LittleEndian.Uint32(raw[:4])))
	rest := raw[4:]
	end := bytes.IndexByte(rest, 0)
	if end < 0 {
		return "", nil
	}
	exe := string(rest[:end])
	rest = rest[end:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	if argc <= 0 || argc > maxProcArgsArgc {
		return exe, nil
	}
	argv := make([]string, 0, min(argc, maxArgv))
	for n := 0; n < argc && len(rest) > 0; n++ {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			// The buffer was cut inside the last argument; keep what is there.
			end = len(rest)
		}
		if len(argv) < maxArgv {
			argv = append(argv, string(rest[:end]))
		}
		if end == len(rest) {
			break
		}
		rest = rest[end+1:]
	}
	return exe, argv
}

// cString reads a fixed-size, NUL-padded C string.
func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}
