package safefile

import "golang.org/x/sys/unix"

func renameNoReplace(d *Dir, from, to string) error {
	return unix.RenameatxNp(d.fd, from, d.fd, to, unix.RENAME_EXCL)
}

// The private-group exception is Linux only (SDS 9.4).
func noAccessACL(int) bool { return false }
