//go:build windows

package main

import (
	"errors"

	"golang.org/x/sys/windows"
)

// releaseRenameTransient reports whether Windows refused a folder move only
// because a file in it was still open.
func releaseRenameTransient(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
