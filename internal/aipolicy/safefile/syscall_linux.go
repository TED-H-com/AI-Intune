package safefile

import "golang.org/x/sys/unix"

func renameNoReplace(d *Dir, from, to string) error {
	rename := unix.Renameat2
	if d.fs.renameat2 != nil {
		rename = d.fs.renameat2
	}
	err := rename(d.fd, from, d.fd, to, unix.RENAME_NOREPLACE)
	if err != unix.EINVAL {
		return err
	}
	// On filesystems without RENAME_NOREPLACE, linkat still reserves the
	// destination exclusively. Only unlink the source after that succeeds.
	if err := unix.Linkat(d.fd, from, d.fd, to, 0); err != nil {
		return err
	}
	return unix.Unlinkat(d.fd, from, 0)
}

// noAccessACL reports whether fd has no POSIX access ACL. With one, the
// group bits of the mode are the ACL mask, which also bounds named users
// and groups, so they no longer describe the owning group alone.
func noAccessACL(fd int) bool {
	_, err := unix.Fgetxattr(fd, "system.posix_acl_access", nil)
	return err == unix.ENODATA || err == unix.EOPNOTSUPP
}
