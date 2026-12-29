package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Apply the optional size limit to the same handle whose privacy was checked.
func readPrivateFileBody(file *os.File, limit []int64) ([]byte, error) {
	if len(limit) == 0 {
		return io.ReadAll(file)
	}
	body, err := io.ReadAll(io.LimitReader(file, limit[0]+1))
	if int64(len(body)) > limit[0] {
		return nil, errors.New("private file exceeds size limit")
	}
	return body, err
}

// The caller creates the private temporary file and cleans up its name.
func commitPrivateFile(tmp *os.File, path string, body []byte) error {
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replaceFileDurably(tmp.Name(), path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}
