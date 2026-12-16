//go:build !windows

package main

import "os"

// replaceFileDurably renames a fully written and synced temp file over path.
// syncDirectory then makes the rename itself durable.
func replaceFileDurably(tmp, path string) error {
	return os.Rename(tmp, path)
}

// syncDirectory flushes a directory, so a rename inside it survives a crash.
func syncDirectory(dir string) error {
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
