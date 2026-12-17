//go:build !windows

package main

// releaseRenameTransient is false on Linux and macOS, where an open file does
// not stop its folder from moving.
func releaseRenameTransient(error) bool {
	return false
}
