//go:build windows

package probe

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// maxCommandLineBytes bounds one process's command line; Windows caps a
// command line at 32767 UTF-16 characters.
const maxCommandLineBytes = 1 << 16

// platformNodeCommandLines lists the node.exe processes this user can ask
// for their command line, with that command line split into arguments. A
// process it cannot open (another user's, or a protected one) is passed
// over, as the Agent's running-program check does.
var platformNodeCommandLines = func() ([]processCommandLine, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("could not list processes: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var out []processCommandLine
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == 0 || !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "node.exe") {
			continue
		}
		line, ok := processCommandLineOf(entry.ProcessID)
		if !ok {
			continue
		}
		argv, splitErr := windows.DecomposeCommandLine(line)
		if splitErr != nil || len(argv) == 0 {
			continue
		}
		out = append(out, processCommandLine{pid: int(entry.ProcessID), argv: argv})
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("could not list processes: %w", err)
	}
	return out, nil
}

// processCommandLineOf asks Windows for one process's command line
// (ProcessCommandLineInformation, which needs only limited query rights).
func processCommandLineOf(pid uint32) (string, bool) {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(process)
	size := uint32(4096)
	for size <= maxCommandLineBytes {
		buf := make([]byte, size)
		var need uint32
		status := windows.NtQueryInformationProcess(process, windows.ProcessCommandLineInformation,
			unsafe.Pointer(&buf[0]), size, &need)
		if status == nil {
			// The string's characters follow the header in buf, which
			// must stay alive until they are copied out.
			line := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String()
			runtime.KeepAlive(buf)
			return line, true
		}
		if !errors.Is(status, windows.STATUS_INFO_LENGTH_MISMATCH) &&
			!errors.Is(status, windows.STATUS_BUFFER_TOO_SMALL) &&
			!errors.Is(status, windows.STATUS_BUFFER_OVERFLOW) {
			return "", false
		}
		if need <= size {
			need = size * 2
		}
		size = need
	}
	return "", false
}
