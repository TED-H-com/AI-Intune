//go:build windows

package safefile

import (
	"errors"
	"fmt"
	"io"
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fileRenameInformationEx = 65
	deleteAccess            = windows.DELETE | windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	renameAccess            = deleteAccess | windows.FILE_WRITE_DATA
)

// Native FILE_RENAME_INFORMATION with a variable-length UTF-16 name.
type fileRenameInformation struct {
	Flags          uint32
	RootDirectory  windows.Handle
	FileNameLength uint32
	FileName       [1]uint16
}

type fileDispositionInformationEx struct {
	Flags uint32
}

func writeError(err error) error {
	switch err {
	case nil:
		return nil
	case windows.ERROR_ALREADY_EXISTS, windows.ERROR_FILE_EXISTS, windows.STATUS_OBJECT_NAME_COLLISION:
		return ErrExist
	case windows.ERROR_SHARING_VIOLATION, windows.STATUS_SHARING_VIOLATION,
		windows.ERROR_ACCESS_DENIED, windows.STATUS_ACCESS_DENIED, windows.STATUS_CANNOT_DELETE:
		return ErrBusy
	case windows.ERROR_DIR_NOT_EMPTY, windows.STATUS_DIRECTORY_NOT_EMPTY:
		return ErrNotEmpty
	}
	if openFailure(err) == Absent {
		return ErrNotExist
	}
	return err
}

func deleteHandle(h windows.Handle) error {
	info := fileDispositionInformationEx{Flags: windows.FILE_DISPOSITION_DELETE | windows.FILE_DISPOSITION_POSIX_SEMANTICS}
	return windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{}, (*byte)(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)), windows.FileDispositionInformationEx)
}

// CreateFile exclusively creates and flushes a file with inherited permissions.
// A failed write removes the new file through the original handle.
func (d *Dir) CreateFile(name string, data []byte, perm uint32) (id string, err error) {
	if !validName(name) {
		return "", ErrInvalidName
	}
	h, err := d.ntCreate(name, windows.FILE_GENERIC_WRITE|deleteAccess, 0, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE, nil)
	if err != nil {
		if err == windows.STATUS_FILE_IS_A_DIRECTORY || writeError(err) == ErrExist {
			return "", ErrExist
		}
		return "", err
	}
	defer func() {
		if err == nil {
			err = windows.CloseHandle(h)
			if err == nil {
				return
			}
			id = ""
		}
		_ = deleteHandle(h)
		_ = windows.CloseHandle(h)
	}()
	if d.fs.afterCreate != nil {
		if err := d.fs.afterCreate(); err != nil {
			return "", err
		}
	}
	for len(data) > 0 {
		var n uint32
		if err := windows.WriteFile(h, data[:min(len(data), math.MaxInt32)], &n, nil); err != nil {
			return "", err
		}
		if n == 0 {
			return "", io.ErrShortWrite
		}
		data = data[n:]
	}
	if err := windows.FlushFileBuffers(h); err != nil {
		return "", err
	}
	return readIdentity(h)
}

// Rename atomically replaces to with from inside d.
func (d *Dir) Rename(from, to string) error {
	return d.rename(from, to, renameAccess, windows.FILE_RENAME_REPLACE_IF_EXISTS|windows.FILE_RENAME_POSIX_SEMANTICS)
}

// RenameNoReplace moves from to a free name in d.
func (d *Dir) RenameNoReplace(from, to string) error {
	return d.rename(from, to, renameAccess, windows.FILE_RENAME_POSIX_SEMANTICS)
}

// MoveAside renames a running executable without requesting write access
// or flushing its data. The destination must be free.
func (d *Dir) MoveAside(from, to string) error {
	return d.rename(from, to, windows.DELETE|windows.SYNCHRONIZE, windows.FILE_RENAME_POSIX_SEMANTICS)
}

func (d *Dir) rename(from, to string, access, flags uint32) error {
	if !validName(from) || !validName(to) {
		return ErrInvalidName
	}
	target, err := windows.NewNTUnicodeString(to)
	if err != nil {
		return err
	}
	h, err := d.ntCreate(from, access, leafShare, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE, nil)
	if err != nil {
		return writeError(err)
	}
	defer windows.CloseHandle(h)

	// Include space for the native structure's padding even for short names.
	buf := make([]byte, int(unsafe.Sizeof(fileRenameInformation{}))+int(target.Length))
	info := (*fileRenameInformation)(unsafe.Pointer(&buf[0]))
	info.Flags = flags
	info.RootDirectory = d.handle
	info.FileNameLength = uint32(target.Length)
	copy(unsafe.Slice(&info.FileName[0], target.Length/2), target.Slice())
	if err := windows.NtSetInformationFile(h, &windows.IO_STATUS_BLOCK{}, &buf[0], uint32(len(buf)), fileRenameInformationEx); err != nil {
		return writeError(err)
	}
	if access&windows.FILE_WRITE_DATA != 0 {
		return writeError(windows.FlushFileBuffers(h))
	}
	return nil
}

// checkedLink holds a matching file open, or returns a zero handle for
// absence or a mismatch. A two-link recovery always requires an identity.
// READ_CONTROL lets the check read the owner and DACL through this handle.
func (d *Dir) checkedLink(name string, access, links uint32, expected string) (windows.Handle, error) {
	h, err := d.ntCreate(name, access|windows.READ_CONTROL, dirShare, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE, nil)
	if err != nil {
		if openFailure(err) == Absent || err == windows.STATUS_FILE_IS_A_DIRECTORY {
			return 0, nil
		}
		return 0, writeError(err)
	}
	info, state, err := d.fs.check(h, name, objectRule{delegate: d.delegate})
	if state != OK || info.NumberOfLinks != links {
		windows.CloseHandle(h)
		return 0, writeError(err)
	}
	if expected != "" || links == 2 {
		id, err := readIdentity(h)
		if err != nil || id != expected {
			windows.CloseHandle(h)
			return 0, writeError(err)
		}
	}
	return h, nil
}

// FinishLink removes from only when both names refer to the same allowed
// regular file with two links and the expected volume and file ID.
func (d *Dir) FinishLink(from, to, expected string) (bool, error) {
	if !validName(from) || !validName(to) {
		return false, ErrInvalidName
	}
	const access = windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	for _, name := range []string{from, to} {
		h, err := d.checkedLink(name, access, 2, expected)
		if h == 0 {
			return false, err
		}
		defer windows.CloseHandle(h)
	}
	// Check the source again on the very handle that will delete it.
	return d.removeLink(from, 2, expected)
}

// Remove unlinks a single non-directory name.
func (d *Dir) Remove(name string) error {
	if !validName(name) {
		return ErrInvalidName
	}
	h, err := d.ntCreate(name, deleteAccess, dirShare, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE, nil)
	if err != nil {
		return writeError(err)
	}
	defer windows.CloseHandle(h)
	return writeError(deleteHandle(h))
}

// RemoveIf removes only a single-link regular scratch file with a permitted
// owner and DACL and, when supplied, the expected identity.
func (d *Dir) RemoveIf(name, expected string) (bool, error) {
	if !validName(name) {
		return false, ErrInvalidName
	}
	return d.removeLink(name, 1, expected)
}

func (d *Dir) removeLink(name string, links uint32, expected string) (bool, error) {
	h, err := d.checkedLink(name, deleteAccess, links, expected)
	if h == 0 {
		return false, err
	}
	defer windows.CloseHandle(h)
	err = deleteHandle(h)
	return err == nil, writeError(err)
}

// Sync needs no directory flush because NTFS logs metadata and each write flushes its own handle.
func (d *Dir) Sync() error {
	return nil
}

// WriteDurable flushes a sibling .new file before replacing name and
// flushing the renamed file.
func (d *Dir) WriteDurable(name string, data []byte, perm uint32) error {
	if !validName(name) {
		return ErrInvalidName
	}
	temp := name + ".new"
	if _, err := d.RemoveIf(temp, ""); err != nil {
		return err
	}
	// Exclusive creation also rejects a leftover that failed the checks.
	if _, err := d.CreateFile(temp, data, perm); err != nil {
		return err
	}
	return d.Rename(temp, name)
}

// RemoveDurable ensures name is absent.
func (d *Dir) RemoveDurable(name string) error {
	err := d.Remove(name)
	if err == ErrNotExist {
		return nil
	}
	return err
}

const privateDirectoryDACL = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// Mkdir creates a directory with a protected DACL and leaves existing
// directories unchanged for the caller to check with Sub.
func (d *Dir) Mkdir(name string, perm uint32) error {
	if !validName(name) {
		return ErrInvalidName
	}
	switch perm {
	case 0o700:
		return d.mkdir(name, privateDirectoryDACL)
	case 0o755:
		return d.mkdir(name, privateDirectoryDACL+"(A;OICI;FRFX;;;BU)")
	default:
		return errors.New("safefile: invalid directory permissions")
	}
}

// MkdirDelegated creates an inbox that also grants the user read, write,
// execute and delete access to the directory and its children.
func (d *Dir) MkdirDelegated(name, sid string) error {
	if !validName(name) {
		return ErrInvalidName
	}
	user, err := windows.StringToSid(sid)
	if err != nil {
		return err
	}
	const mask = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.FILE_GENERIC_EXECUTE | windows.DELETE
	return d.mkdir(name, privateDirectoryDACL+fmt.Sprintf("(A;OICI;0x%x;;;%s)", mask, user.String()))
}

func (d *Dir) mkdir(name, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	const access = windows.FILE_READ_ATTRIBUTES | windows.SYNCHRONIZE
	h, err := d.ntCreate(name, access, dirShare, windows.FILE_CREATE, windows.FILE_DIRECTORY_FILE, sd)
	if err == nil {
		return windows.CloseHandle(h)
	}
	if err == windows.STATUS_NOT_A_DIRECTORY {
		return ErrExist
	}
	if writeError(err) != ErrExist {
		return err
	}
	h, err = d.open(name, access, dirShare)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY {
		return ErrExist
	}
	return nil
}

// RemoveDir removes an empty directory, returning ErrNotEmpty if it has entries.
func (d *Dir) RemoveDir(name string) error {
	if !validName(name) {
		return ErrInvalidName
	}
	h, err := d.ntCreate(name, deleteAccess, dirShare, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE, nil)
	if err != nil {
		return writeError(err)
	}
	defer windows.CloseHandle(h)
	return writeError(deleteHandle(h))
}
