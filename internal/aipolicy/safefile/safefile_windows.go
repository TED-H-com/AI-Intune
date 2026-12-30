//go:build windows

package safefile

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"golang.org/x/sys/windows"
)

// FS starts each walk at one of the two Windows known folders.
type FS struct {
	roots map[aipolicy.WindowsRoot]string
	user  *windows.SID

	// Per-view overrides used only by in-package tests.
	owner       func(name string, owner *windows.SID) *windows.SID
	afterCreate func() error
}

// System resolves the known folders once. A failed lookup leaves that
// root empty, so OpenDir cannot start a walk there.
func System() *FS {
	data, _ := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	files, _ := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	return &FS{roots: map[aipolicy.WindowsRoot]string{
		aipolicy.WindowsProgramData:  data,
		aipolicy.WindowsProgramFiles: files,
	}}
}

// Rooted uses the known-folder names below dir and also trusts the process user.
func Rooted(dir string) *FS {
	fs := &FS{roots: map[aipolicy.WindowsRoot]string{
		aipolicy.WindowsProgramData:  filepath.Join(dir, string(aipolicy.WindowsProgramData)),
		aipolicy.WindowsProgramFiles: filepath.Join(dir, string(aipolicy.WindowsProgramFiles)),
	}}
	if user, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil {
		fs.user = user.User.Sid
	}
	return fs
}

// NativePath renders a path for the task scheduler or a reboot deletion.
func (fs *FS) NativePath(p Path) (string, bool) {
	if len(p) == 0 || !validPath(p) {
		return "", false
	}
	root := fs.roots[aipolicy.WindowsRoot(p[0])]
	if root == "" {
		return "", false
	}
	return filepath.Join(root, filepath.Join(p[1:]...)), true
}

func validName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `<>:"/\|?*`) {
		return false
	}
	for _, c := range name {
		if c < 0x20 {
			return false
		}
	}
	return true
}

func validPath(p Path) bool {
	for _, name := range p {
		if !validName(name) {
			return false
		}
	}
	return true
}

// Dir holds the final handle of a checked directory walk.
type Dir struct {
	fs       *FS
	handle   windows.Handle
	delegate *windows.SID
}

const (
	dirAccess  = windows.FILE_LIST_DIRECTORY | windows.FILE_TRAVERSE | windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE
	dirShare   = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	leafAccess = windows.FILE_READ_DATA | windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL | windows.SYNCHRONIZE
	leafShare  = windows.FILE_SHARE_READ | windows.FILE_SHARE_DELETE
)

// OpenDir opens the root by path and each subsequent directory by handle.
func (fs *FS) OpenDir(p Path, r Rule) (*Dir, State) {
	if r.PrivateGroup || len(p) == 0 || !validPath(p) || len(r.Home) > len(p) || !slices.Equal(p[:len(r.Home)], r.Home) {
		return nil, Unreadable
	}
	var delegate *windows.SID
	if len(r.Home) != 0 {
		sid, err := windows.StringToSid(r.Owner)
		if err != nil {
			return nil, Unreadable
		}
		delegate = sid
	}
	root := fs.roots[aipolicy.WindowsRoot(p[0])]
	if root == "" {
		return nil, Unreadable
	}
	path, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return nil, Unreadable
	}
	h, err := windows.CreateFile(path, dirAccess, dirShare, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, openFailure(err)
	}
	d := &Dir{fs: fs, handle: h}
	for i, name := range p {
		if i != 0 {
			h, err = d.open(name, dirAccess, dirShare)
			d.Close()
			if err != nil {
				return nil, openFailure(err)
			}
			d.handle = h
		}
		if i == len(r.Home)-1 {
			d.delegate = delegate
		}
		if state := d.checkDir(name); state != OK {
			d.Close()
			return nil, state
		}
	}
	return d, OK
}

// Close releases the directory handle.
func (d *Dir) Close() error {
	err := windows.CloseHandle(d.handle)
	d.handle = windows.InvalidHandle
	return err
}

// Sub opens a checked child without closing d.
func (d *Dir) Sub(name string) (*Dir, State) {
	if !validName(name) {
		return nil, Unreadable
	}
	h, err := d.open(name, dirAccess, dirShare)
	if err != nil {
		return nil, openFailure(err)
	}
	child := &Dir{fs: d.fs, handle: h, delegate: d.delegate}
	if state := child.checkDir(name); state != OK {
		child.Close()
		return nil, state
	}
	return child, OK
}

// Leave the type unrestricted until we have checked for a reparse point.
func (d *Dir) open(name string, access, share uint32) (windows.Handle, error) {
	return d.ntCreate(name, access, share, windows.FILE_OPEN, 0, nil)
}

func (d *Dir) ntCreate(name string, access, share, disposition, options uint32, sd *windows.SECURITY_DESCRIPTOR) (windows.Handle, error) {
	component, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{
		Length:             uint32(unsafe.Sizeof(windows.OBJECT_ATTRIBUTES{})),
		RootDirectory:      d.handle,
		ObjectName:         component,
		Attributes:         windows.OBJ_CASE_INSENSITIVE,
		SecurityDescriptor: sd,
	}
	var h windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, access, &oa, &status, nil, 0, share, disposition,
		options|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return h, err
}

func openFailure(err error) State {
	switch err {
	case windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND,
		windows.STATUS_OBJECT_NAME_NOT_FOUND, windows.STATUS_OBJECT_PATH_NOT_FOUND:
		return Absent
	default:
		return Unreadable
	}
}

func (d *Dir) checkDir(name string) State {
	_, state, _ := d.fs.check(d.handle, name, objectRule{directory: true, delegate: d.delegate})
	return state
}

// Reads report a typed state. Writers also need the native error to
// distinguish a busy handle from a permission mismatch.
func (fs *FS) check(h windows.Handle, name string, rule objectRule) (*windows.ByHandleFileInformation, State, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, Unreadable, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return nil, Symlink, nil
	}
	if (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != rule.directory {
		return nil, NotRegular, nil
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || sd == nil || !fs.allowed(name, sd, rule) {
		return nil, UnsafePermissions, err
	}
	return &info, OK, nil
}

// Read opens the parent of p, inspects the leaf and closes the parent.
func (fs *FS) Read(p Path, r Rule) (*File, error) {
	return fs.ReadLimit(p, r, MaxBytes)
}

// ReadLimit is Read with another size limit.
func (fs *FS) ReadLimit(p Path, r Rule, limit int64) (*File, error) {
	if len(p) == 0 || !validPath(p) || !validPath(r.Home) {
		return nil, ErrInvalidName
	}
	d, state := fs.OpenDir(p[:len(p)-1], r)
	if state != OK {
		return &File{State: state}, nil
	}
	defer d.Close()
	return d.InspectLimit(p[len(p)-1], limit)
}

// File holds the inspection result and, for Regular, the open file.
type File struct {
	State      State
	Data       []byte
	Identity   string
	ChangeTime int64
	Size       int64
	file       *os.File
	limit      int64
}

// Native FILE_ID_INFO and FILE_BASIC_INFO for GetFileInformationByHandleEx.
type fileIDInfo struct {
	VolumeSerialNumber uint64
	FileID             [16]byte
}

type fileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_              uint32
}

func (id fileIDInfo) identity() string {
	// FileID is a little-endian 128-bit integer. Print its high byte first.
	slices.Reverse(id.FileID[:])
	return fmt.Sprintf("w:%x:%x", id.VolumeSerialNumber, id.FileID)
}

func readIdentity(h windows.Handle) (string, error) {
	var id fileIDInfo
	err := windows.GetFileInformationByHandleEx(h, windows.FileIdInfo,
		(*byte)(unsafe.Pointer(&id)), uint32(unsafe.Sizeof(id)))
	if err != nil {
		return "", err
	}
	return id.identity(), nil
}

func readChangeTime(h windows.Handle) (int64, State) {
	var basic fileBasicInfo
	err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic)))
	if err != nil {
		return 0, Unreadable
	}
	return basic.ChangeTime, OK
}

// Inspect opens name once and holds a regular file without sharing writes.
func (d *Dir) Inspect(name string) (*File, error) {
	return d.InspectLimit(name, MaxBytes)
}

// InspectLimit is Inspect with another size limit, also used for Reread.
func (d *Dir) InspectLimit(name string, limit int64) (*File, error) {
	if !validName(name) {
		return nil, ErrInvalidName
	}
	h, err := d.open(name, leafAccess, leafShare)
	if err != nil {
		return &File{State: openFailure(err)}, nil
	}
	return d.inspectHandle(h, name, limit), nil
}

// inspectHandle takes ownership of h. Only a regular file keeps it open.
func (d *Dir) inspectHandle(h windows.Handle, name string, limit int64) *File {
	reject := func(state State) *File {
		windows.CloseHandle(h)
		return &File{State: state}
	}
	info, state, _ := d.fs.check(h, name, objectRule{delegate: d.delegate})
	if state != OK {
		return reject(state)
	}
	if info.NumberOfLinks > 1 {
		return reject(Alias)
	}
	size := int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	if size > limit {
		return reject(TooLarge)
	}
	id, err := readIdentity(h)
	if err != nil {
		return reject(Unreadable)
	}
	changeTime, state := readChangeTime(h)
	if state != OK {
		return reject(state)
	}
	f := &File{
		State:      Regular,
		Identity:   id,
		ChangeTime: changeTime,
		Size:       size,
		file:       os.NewFile(uintptr(h), name),
		limit:      limit,
	}
	f.Data, state = f.Reread()
	if state != Regular {
		f.Close()
		return &File{State: state}
	}
	return f
}

// Close releases the inspected handle, if any.
func (f *File) Close() error {
	if f.file == nil {
		return nil
	}
	return f.file.Close()
}

// Reread starts at offset zero on the held handle even after name removal.
func (f *File) Reread() ([]byte, State) {
	if f.file == nil {
		return nil, Unreadable
	}
	n := min(f.limit, math.MaxInt64-1) + 1
	data, err := io.ReadAll(io.NewSectionReader(f.file, 0, n))
	if err != nil {
		return nil, Unreadable
	}
	if int64(len(data)) > f.limit {
		return nil, TooLarge
	}
	return data, Regular
}

// Version returns the version captured by the inspection.
func (f *File) Version(key []byte) string {
	switch f.State {
	case Regular:
		return aipolicy.Version(key, f.Identity, f.ChangeTime, f.Size, f.Data)
	case Absent:
		return aipolicy.VersionAbsent
	default:
		panic("safefile: version requires a regular or absent file")
	}
}
