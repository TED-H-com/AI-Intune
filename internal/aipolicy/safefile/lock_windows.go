//go:build windows

package safefile

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

// Lock holds byte zero of the lifecycle file until Release.
type Lock struct {
	handle windows.Handle
}

// Lock opens or creates a trusted lock file and makes at least one attempt
// to acquire its exclusive lock.
func (d *Dir) Lock(name string, wait time.Duration) (*Lock, error) {
	if !validName(name) {
		return nil, ErrInvalidName
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)")
	if err != nil {
		return nil, err
	}
	h, err := d.ntCreate(name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_OPEN_IF, windows.FILE_NON_DIRECTORY_FILE, sd)
	if err == windows.STATUS_FILE_IS_A_DIRECTORY {
		return nil, errors.New(string(UnsafePermissions))
	}
	if err != nil {
		return nil, err
	}
	info, state, _ := d.fs.check(h, name, objectRule{lock: true, delegate: d.delegate})
	if state != OK || info.NumberOfLinks != 1 {
		windows.CloseHandle(h)
		return nil, errors.New(string(UnsafePermissions))
	}
	deadline := time.Now().Add(wait)
	for {
		err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
		if err == nil {
			return &Lock{handle: h}, nil
		}
		if err != windows.ERROR_LOCK_VIOLATION {
			windows.CloseHandle(h)
			return nil, err
		}
		if remaining := time.Until(deadline); remaining > 0 {
			time.Sleep(min(remaining, 50*time.Millisecond))
		}
		if !time.Now().Before(deadline) {
			windows.CloseHandle(h)
			return nil, ErrLockTimeout
		}
	}
}

// Release unlocks and closes the handle, leaving the lock file in place.
func (l *Lock) Release() error {
	if l.handle == windows.InvalidHandle {
		return windows.ERROR_INVALID_HANDLE
	}
	err := windows.UnlockFileEx(l.handle, 0, 1, 0, &windows.Overlapped{})
	closeErr := windows.CloseHandle(l.handle)
	l.handle = windows.InvalidHandle
	if err != nil {
		return err
	}
	return closeErr
}
