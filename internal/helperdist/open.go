package helperdist

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// OpenNoFollow opens a single bootstrap release entry. Only a missing
// entry, never a missing or unsafe release directory, returns ErrNotExist.
func OpenNoFollow(dir, name string) (*os.File, error) {
	if strings.TrimSpace(dir) == "" || !filepath.IsLocal(name) || filepath.Base(name) != name {
		return nil, errors.New("invalid release path")
	}
	parent, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errors.New("release directory cannot be opened")
	}
	defer parent.Close()
	info, err := parent.Stat()
	if err != nil || info.Mode().Perm()&0o022 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, errors.New("invalid release directory owner or permissions")
	}
	file, err := openEntry(parent, name)
	if err != nil {
		return nil, err
	}
	info, err = file.Stat()
	if err == nil && info.Mode().IsRegular() {
		stat := info.Sys().(*syscall.Stat_t)
		if stat.Nlink == 1 && stat.Uid == uint32(os.Geteuid()) {
			return file, nil
		}
	}
	file.Close()
	return nil, errors.New("invalid release file or owner")
}
