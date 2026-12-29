//go:build !linux

package helperdist

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// Darwin's syscall package has no Openat. Pin the directory, then require
// the no-follow descriptor to name the very same entry in that directory.
func openEntry(parent *os.File, name string) (*os.File, error) {
	root, err := os.OpenRoot(parent.Name())
	if err != nil {
		return nil, errors.New("release directory cannot be opened")
	}
	defer root.Close()
	dir, err := root.Stat(".")
	want, statErr := parent.Stat()
	if err != nil || statErr != nil || !os.SameFile(dir, want) {
		return nil, errors.New("release directory changed")
	}
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, errors.New("invalid release file")
	}
	f, err := os.OpenFile(filepath.Join(parent.Name(), name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("release file cannot be opened")
	}
	got, err := f.Stat()
	if err != nil || !os.SameFile(entry, got) {
		f.Close()
		return nil, errors.New("release file changed")
	}
	return f, nil
}
