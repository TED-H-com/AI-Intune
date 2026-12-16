//go:build windows

package main

import "golang.org/x/sys/windows"

// replaceFileDurably renames a fully written and synced temp file over path,
// and asks Windows not to return until the rename is on disk.
func replaceFileDurably(tmp, path string) error {
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

// syncDirectory does nothing on Windows. A directory that os.Open returns is
// read-only, and FlushFileBuffers refuses such a handle with "Access is
// denied", which made the Agent refuse every job before it ran. NTFS logs the
// rename's metadata itself, and replaceFileDurably writes it through.
func syncDirectory(string) error {
	return nil
}
