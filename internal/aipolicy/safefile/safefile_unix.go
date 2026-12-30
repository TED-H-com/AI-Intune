//go:build unix

package safefile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"golang.org/x/sys/unix"
)

// FS is a file system view with a root directory and a trusted owner.
type FS struct {
	root    string
	trusted uint32

	// Per-view overrides used only by tests.
	owner       func(*unix.Stat_t) uint32
	renameat2   func(int, string, int, string, uint) error
	afterCreate func() error
}

// System starts at "/" and trusts uid 0.
func System() *FS {
	return &FS{root: "/"}
}

// Rooted starts at the absolute directory dir and trusts the current user.
func Rooted(dir string) *FS {
	// A trailing slash would make the kernel follow a final symlink
	// before applying O_NOFOLLOW.
	for len(dir) > 1 && strings.HasSuffix(dir, "/") {
		dir = dir[:len(dir)-1]
	}
	return &FS{root: dir, trusted: uint32(os.Getuid())}
}

// NativePath renders a path for external commands without opening it.
func (fs *FS) NativePath(p Path) (string, bool) {
	if !strings.HasPrefix(fs.root, "/") || !validPath(p) {
		return "", false
	}
	return filepath.Join(fs.root, filepath.Join(p...)), true
}

func (fs *FS) uid(st *unix.Stat_t) uint32 {
	if fs.owner != nil {
		return fs.owner(st)
	}
	return st.Uid
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

func validPath(p Path) bool {
	for _, name := range p {
		if !validName(name) {
			return false
		}
	}
	return true
}

// Dir holds the final descriptor of a checked directory walk.
type Dir struct {
	fd        int
	fs        *FS
	path      Path
	rule      Rule
	homeOwner uint32
	delegated bool
}

const dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// OpenDir checks the root and each directory down to p, holding only the
// last descriptor on success.
func (fs *FS) OpenDir(p Path, r Rule) (*Dir, State) {
	if r.Owner != "" || !strings.HasPrefix(fs.root, "/") || !validPath(p) || !validPath(r.Home) {
		return nil, Unreadable
	}
	fd, err := unix.Open(fs.root, dirFlags, 0)
	if err != nil {
		return nil, openFailure(unix.AT_FDCWD, fs.root, err)
	}
	d := &Dir{fd: fd, fs: fs, rule: Rule{Home: slices.Clone(r.Home), PrivateGroup: r.PrivateGroup}}
	d, state := d.check()
	if state != OK {
		return nil, state
	}
	for _, name := range p {
		next, state := d.Sub(name)
		d.Close()
		if state != OK {
			return nil, state
		}
		d = next
	}
	return d, OK
}

// Close releases the directory descriptor.
func (d *Dir) Close() error {
	err := unix.Close(d.fd)
	d.fd = -1
	return err
}

// Sub opens a checked child without closing d.
func (d *Dir) Sub(name string) (*Dir, State) {
	if !validName(name) {
		return nil, Unreadable
	}
	fd, err := unix.Openat(d.fd, name, dirFlags, 0)
	if err != nil {
		return nil, openFailure(d.fd, name, err)
	}
	child := *d
	child.fd = fd
	child.path = append(slices.Clip(d.path), name)
	return child.check()
}

func (d *Dir) check() (*Dir, State) {
	var st unix.Stat_t
	if err := unix.Fstat(d.fd, &st); err != nil {
		d.Close()
		return nil, Unreadable
	}
	owner := d.fs.uid(&st)
	if len(d.rule.Home) != 0 && slices.Equal(d.path, d.rule.Home) {
		d.homeOwner, d.delegated = owner, true
	}
	if !d.allowed(owner, &st, d.fd) {
		d.Close()
		return nil, UnsafePermissions
	}
	return d, OK
}

// allowed checks a component. fd is its open descriptor, or -1 when there
// is none; the private-group exception needs one.
func (d *Dir) allowed(owner uint32, st *unix.Stat_t, fd int) bool {
	mode := uint32(st.Mode)
	if Allowed(owner, d.fs.trusted, d.homeOwner, mode, d.delegated) {
		return true
	}
	return d.rule.PrivateGroup && d.delegated && owner == d.homeOwner && owner != d.fs.trusted &&
		mode&0o002 == 0 && fd >= 0 && noAccessACL(fd) && d.fs.privateGroup(st.Gid, owner)
}

// accountFileLimit bounds /etc/passwd and /etc/group.
const accountFileLimit = 1 << 20

// privateGroup reports whether gid is the private group of uid: exactly one
// group entry has gid and every member it lists names only accounts with
// uid, and every account whose primary group is gid has uid, with at least
// one. Both files are read with the root rule. Anything that does not parse
// fails.
func (fs *FS) privateGroup(gid, uid uint32) bool {
	passwd, ok := fs.accountFile("passwd", 7)
	if !ok {
		return false
	}
	group, ok := fs.accountFile("group", 4)
	if !ok {
		return false
	}
	// names reports, per account name, whether every account with that
	// name has uid.
	names := make(map[string]bool)
	primary := false
	for _, f := range passwd {
		u, uok := decimalID(f[2])
		g, gok := decimalID(f[3])
		if !uok || !gok {
			return false
		}
		only, seen := names[f[0]]
		names[f[0]] = u == uid && (only || !seen)
		if g == gid {
			if u != uid {
				return false
			}
			primary = true
		}
	}
	found := false
	for _, f := range group {
		g, ok := decimalID(f[2])
		if !ok {
			return false
		}
		if g != gid {
			continue
		}
		if found {
			return false
		}
		found = true
		if f[3] == "" {
			continue
		}
		for _, member := range strings.Split(f[3], ",") {
			if !names[member] {
				return false
			}
		}
	}
	return primary && found
}

// accountFile reads /etc/<name> below the view's root and splits each line
// into exactly n fields with a non-empty first field. Empty lines and lines
// starting with "#" are skipped; NIS compat lines ("+", "-") fail.
func (fs *FS) accountFile(name string, n int) ([][]string, bool) {
	f, err := fs.ReadLimit(Path{"etc", name}, Rule{}, accountFileLimit)
	if err != nil {
		return nil, false
	}
	f.Close()
	if f.State != Regular {
		return nil, false
	}
	var lines [][]string
	for _, line := range strings.Split(string(f.Data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) != n || fields[0] == "" || strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-") {
			return nil, false
		}
		lines = append(lines, fields)
	}
	return lines, true
}

func decimalID(s string) (uint32, bool) {
	id, err := strconv.ParseUint(s, 10, 32)
	return uint32(id), err == nil
}

// Classify only a failed open. Metadata from a name is never used to
// authorize a subsequent open.
func openFailure(parent int, name string, err error) State {
	switch err {
	case unix.ENOENT:
		return Absent
	case unix.ELOOP, unix.EMLINK, unix.ENOTDIR:
		var st unix.Stat_t
		if unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
			return Symlink
		}
		return NotRegular
	default:
		return Unreadable
	}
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

func identity(st *unix.Stat_t) string {
	return fmt.Sprintf("u:%x:%x", st.Dev, st.Ino)
}

// Inspect opens name once and uses the same descriptor for all checks and
// reads. The caller closes a Regular file.
func (d *Dir) Inspect(name string) (*File, error) {
	return d.InspectLimit(name, MaxBytes)
}

// InspectLimit is Inspect with another size limit. Reread of the returned
// file uses the same limit.
func (d *Dir) InspectLimit(name string, limit int64) (*File, error) {
	if !validName(name) {
		return nil, ErrInvalidName
	}
	fd, err := unix.Openat(d.fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return &File{State: openFailure(d.fd, name, err)}, nil
	}
	var st unix.Stat_t
	var state State
	switch {
	case unix.Fstat(fd, &st) != nil:
		state = Unreadable
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		state = NotRegular
	case !d.allowed(d.fs.uid(&st), &st, fd):
		state = UnsafePermissions
	case st.Nlink > 1:
		state = Alias
	case st.Size > limit:
		state = TooLarge
	default:
		f := &File{
			State:      Regular,
			Identity:   identity(&st),
			ChangeTime: st.Ctim.Nano(),
			Size:       st.Size,
			file:       os.NewFile(uintptr(fd), name),
			limit:      limit,
		}
		f.Data, state = f.Reread()
		if state == Regular {
			return f, nil
		}
		f.Close()
		return &File{State: state}, nil
	}
	unix.Close(fd)
	return &File{State: state}, nil
}

// Close releases the inspected descriptor, if any.
func (f *File) Close() error {
	if f.file == nil {
		return nil
	}
	return f.file.Close()
}

// Reread reads from offset zero even after the inspected name is replaced
// or removed. The file may have grown since the original fstat.
func (f *File) Reread() ([]byte, State) {
	if f.file == nil {
		return nil, Unreadable
	}
	data, err := io.ReadAll(io.NewSectionReader(f.file, 0, f.limit+1))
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

// CreateFile exclusively creates and flushes a file, leaving the directory
// flush to the caller. On error, the call has left no file at name.
func (d *Dir) CreateFile(name string, data []byte, perm uint32) (string, error) {
	if !validName(name) {
		return "", ErrInvalidName
	}
	return d.writeFile(name, data, perm, unix.O_EXCL)
}

func (d *Dir) writeFile(name string, data []byte, perm uint32, flag int) (id string, err error) {
	fd, err := unix.Openat(d.fd, name, unix.O_CREAT|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|flag, 0o600)
	if err != nil {
		if err == unix.EEXIST {
			return "", ErrExist
		}
		return "", err
	}
	f := os.NewFile(uintptr(fd), name)
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			id, err = "", closeErr
		}
		if err != nil && flag == unix.O_EXCL {
			unix.Unlinkat(d.fd, name, 0)
		}
	}()
	if flag == unix.O_EXCL && d.fs.afterCreate != nil {
		if err := d.fs.afterCreate(); err != nil {
			return "", err
		}
	}
	if err := unix.Fchmod(fd, perm); err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if flag == unix.O_EXCL {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return "", err
		}
		return identity(&st), nil
	}
	return "", nil
}

// Rename atomically replaces to with from inside d.
func (d *Dir) Rename(from, to string) error {
	if !validName(from) || !validName(to) {
		return ErrInvalidName
	}
	return unix.Renameat(d.fd, from, d.fd, to)
}

// RenameNoReplace moves from to a free name in d.
func (d *Dir) RenameNoReplace(from, to string) error {
	if !validName(from) || !validName(to) {
		return ErrInvalidName
	}
	err := renameNoReplace(d, from, to)
	if err == unix.EEXIST {
		return ErrExist
	}
	return err
}

// FinishLink completes a rename that stopped between link and unlink: when
// from and to name the same allowed regular file with exactly two links and
// identity expected, it removes from and flushes d. It reports whether it
// removed from.
func (d *Dir) FinishLink(from, to, expected string) (bool, error) {
	if !validName(from) || !validName(to) {
		return false, ErrInvalidName
	}
	var src, dst unix.Stat_t
	if unix.Fstatat(d.fd, from, &src, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		unix.Fstatat(d.fd, to, &dst, unix.AT_SYMLINK_NOFOLLOW) != nil {
		return false, nil
	}
	for _, st := range []*unix.Stat_t{&src, &dst} {
		if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 2 || !d.allowed(d.fs.uid(st), st, -1) {
			return false, nil
		}
	}
	if src.Dev != dst.Dev || src.Ino != dst.Ino || identity(&src) != expected {
		return false, nil
	}
	if err := unix.Unlinkat(d.fd, from, 0); err != nil {
		return false, err
	}
	if err := unix.Fsync(d.fd); err != nil {
		return false, err
	}
	return true, nil
}

// Remove unlinks a single non-directory name.
func (d *Dir) Remove(name string) error {
	if !validName(name) {
		return ErrInvalidName
	}
	err := unix.Unlinkat(d.fd, name, 0)
	if err == unix.ENOENT {
		return ErrNotExist
	}
	return err
}

// RemoveIf removes only a single-link regular scratch file with a permitted
// owner and, when supplied, the expected identity.
func (d *Dir) RemoveIf(name, expected string) (bool, error) {
	if !validName(name) {
		return false, ErrInvalidName
	}
	var st unix.Stat_t
	err := unix.Fstatat(d.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if err == unix.ENOENT {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || !d.allowed(d.fs.uid(&st), &st, -1) ||
		(expected != "" && identity(&st) != expected) {
		return false, nil
	}
	err = d.Remove(name)
	if err == ErrNotExist {
		return false, nil
	}
	return err == nil, err
}

// Sync flushes the held directory.
func (d *Dir) Sync() error {
	return unix.Fsync(d.fd)
}

// WriteDurable flushes a sibling .new file before replacing name and
// flushing the directory.
func (d *Dir) WriteDurable(name string, data []byte, perm uint32) error {
	if !validName(name) {
		return ErrInvalidName
	}
	temp := name + ".new"
	if _, err := d.writeFile(temp, data, perm, unix.O_TRUNC); err != nil {
		return err
	}
	if err := d.Rename(temp, name); err != nil {
		return err
	}
	return d.Sync()
}

// RemoveDurable ensures name is absent and flushes the directory.
func (d *Dir) RemoveDurable(name string) error {
	if err := d.Remove(name); err != nil && err != ErrNotExist {
		return err
	}
	return d.Sync()
}

// Mkdir sets the requested permissions on a new directory. Existing
// directories are left unchanged for the caller to check with Sub.
func (d *Dir) Mkdir(name string, perm uint32) error {
	if !validName(name) {
		return ErrInvalidName
	}
	err := unix.Mkdirat(d.fd, name, 0o700)
	if err == unix.EEXIST {
		var st unix.Stat_t
		if err := unix.Fstatat(d.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return ErrExist
		}
		return nil
	}
	if err != nil {
		return err
	}
	fd, err := unix.Openat(d.fd, name, dirFlags, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return unix.Fchmod(fd, perm)
}

// Chown hands the directory name to uid and gid. It never follows a link
// and refuses anything that is not a directory.
func (d *Dir) Chown(name string, uid, gid int) error {
	if !validName(name) {
		return ErrInvalidName
	}
	fd, err := unix.Openat(d.fd, name, dirFlags, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return unix.Fchown(fd, uid, gid)
}

// RemoveDir removes the empty directory name. It returns ErrNotExist when
// name is absent and ErrNotEmpty when the directory still has entries.
func (d *Dir) RemoveDir(name string) error {
	if !validName(name) {
		return ErrInvalidName
	}
	err := unix.Unlinkat(d.fd, name, unix.AT_REMOVEDIR)
	switch err {
	case unix.ENOENT:
		return ErrNotExist
	case unix.ENOTEMPTY, unix.EEXIST:
		return ErrNotEmpty
	case nil:
		return d.Sync()
	default:
		return err
	}
}

// Lock holds an exclusive flock until Release.
type Lock struct {
	fd int
}

// Lock opens or creates a trusted lock file and makes at least one attempt
// to acquire its exclusive lock.
func (d *Dir) Lock(name string, wait time.Duration) (*Lock, error) {
	if !validName(name) {
		return nil, ErrInvalidName
	}
	const flags = unix.O_RDWR | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
	fd, err := unix.Openat(d.fd, name, flags|unix.O_CREAT|unix.O_EXCL, 0o600)
	created := err == nil
	if err == unix.EEXIST {
		fd, err = unix.Openat(d.fd, name, flags, 0)
	}
	if err != nil {
		return nil, err
	}
	if err := d.acquire(fd, created, wait); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return &Lock{fd: fd}, nil
}

func (d *Dir) acquire(fd int, created bool, wait time.Duration) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 ||
		!Allowed(d.fs.uid(&st), d.fs.trusted, 0, uint32(st.Mode), false) {
		return errors.New(string(UnsafePermissions))
	}
	if created {
		if err := unix.Fchmod(fd, 0o600); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(wait)
	for {
		err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB)
		if err != unix.EWOULDBLOCK {
			return err
		}
		if remaining := time.Until(deadline); remaining > 0 {
			time.Sleep(min(remaining, 50*time.Millisecond))
		}
		if !time.Now().Before(deadline) {
			return ErrLockTimeout
		}
	}
}

// Release unlocks and closes the descriptor, leaving the lock file in place.
func (l *Lock) Release() error {
	err := unix.Flock(l.fd, unix.LOCK_UN)
	closeErr := unix.Close(l.fd)
	l.fd = -1
	if err != nil {
		return err
	}
	return closeErr
}
