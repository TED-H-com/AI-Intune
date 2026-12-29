package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func detachConsole() {
	// FreeConsole also succeeds when the GUI process has no console.
	windows.NewLazySystemDLL("kernel32.dll").NewProc("FreeConsole").Call()
}

// The unnamed job handle is non-inheritable. Only process teardown closes it
// on success, including when Task Scheduler forcibly ends the agent.
func containAgent() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
	}
	if err != nil {
		windows.CloseHandle(job)
	}
	return err
}
