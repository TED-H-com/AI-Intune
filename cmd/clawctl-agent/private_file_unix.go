//go:build unix

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

// privateFileReadAttempts bounds how often readPrivateRegularFile starts over
// when another private regular file replaces the path between its Lstat and
// Open. The running Agent saves agent.json by rename on its first check-in and
// on every settings or execution policy change, so a concurrent reader such as
// verify can see one replacement.
const privateFileReadAttempts = 3

var errPrivateFileChanged = errors.New("credential file changed or became non-private while opening")

// lstatPrivateFile is os.Lstat. Tests replace it to swap the file between the
// Lstat and the Open.
var lstatPrivateFile = os.Lstat

func readPrivateRegularFile(path string) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		body, replaced, err := readPrivateRegularFileOnce(path)
		if !replaced {
			return body, err
		}
		if attempt == privateFileReadAttempts {
			return nil, errPrivateFileChanged
		}
	}
}

// readPrivateRegularFileOnce reports replaced when the path named one private
// regular file at Lstat and another one at Open.
func readPrivateRegularFileOnce(path string) ([]byte, bool, error) {
	before, err := lstatPrivateFile(path)
	if err != nil {
		return nil, false, err
	}
	if !privateRegularFile(before) {
		return nil, false, errPrivateRegularFile
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil {
		return nil, false, err
	}
	if !privateRegularFile(after) {
		return nil, false, errPrivateFileChanged
	}
	if !os.SameFile(before, after) {
		return nil, true, nil
	}
	body, err := io.ReadAll(file)
	return body, false, err
}

func privateRegularFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0o077 == 0
}

func writePrivateFile(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".clawctl-private-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}
