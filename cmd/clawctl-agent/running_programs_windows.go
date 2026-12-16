//go:build windows

package main

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// listRunningPrograms lists every process this user can ask for its program
// file. A process it cannot open (another user's, or a protected one) is
// passed over: it cannot hold a file in this user's folder open without
// this user being able to see it.
func listRunningPrograms() ([]runningProgram, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("could not list running programs: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var programs []runningProgram
	buf := make([]uint16, windows.MAX_LONG_PATH)
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == 0 {
			continue
		}
		process, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
		if openErr != nil {
			continue
		}
		size := uint32(len(buf))
		queryErr := windows.QueryFullProcessImageName(process, 0, &buf[0], &size)
		windows.CloseHandle(process)
		if queryErr != nil {
			continue
		}
		programs = append(programs, runningProgram{pid: entry.ProcessID, path: windows.UTF16ToString(buf[:size])})
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("could not list running programs: %w", err)
	}
	return programs, nil
}

// longPath expands 8.3 short names in path, so a folder given as
// C:\Users\RUNNER~1\... matches the long form a process's program file is
// reported in. A path it cannot expand is returned as it is.
func longPath(path string) string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) > len(buf) {
		return path
	}
	return windows.UTF16ToString(buf[:n])
}
