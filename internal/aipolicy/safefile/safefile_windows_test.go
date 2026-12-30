//go:build windows

package safefile

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"unsafe"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"golang.org/x/sys/windows"
)

const (
	leafName = "file.json"
	contents = "original"
)

var testPath = Path{"ProgramData", "a", "b", leafName}

type tree struct {
	root, a, b, leaf string
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, path, data string) {
	t.Helper()
	must(t, os.WriteFile(path, []byte(data), 0o600))
}

func testRoot(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	// Give the test tree a predictable inherited DACL even in a shared TEMP.
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	must(t, err)
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	must(t, err)
	acl, _, err := sd.DACL()
	must(t, err)
	setDACL(t, tmp, acl)
	return tmp
}

func testTree(t *testing.T) (*FS, tree) {
	t.Helper()
	tmp := testRoot(t)
	var w tree
	w.root = filepath.Join(tmp, "ProgramData")
	w.a = filepath.Join(w.root, "a")
	w.b = filepath.Join(w.a, "b")
	w.leaf = filepath.Join(w.b, leafName)
	must(t, os.MkdirAll(w.b, 0o700))
	put(t, w.leaf, contents)
	t.Cleanup(func() { w.checkClosed(t) })
	return Rooted(tmp), w
}

func openHandle(t *testing.T, path string, access, share, flags uint32) windows.Handle {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	must(t, err)
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		t.Fatalf("CreateFile(%q, access %#x, share %#x): %v", path, access, share, err)
	}
	return h
}

// 10. An exclusive open fails while a read handle is still outstanding.
func checkExclusive(t *testing.T, path string) {
	t.Helper()
	h := openHandle(t, path, windows.GENERIC_READ, 0, windows.FILE_FLAG_BACKUP_SEMANTICS)
	must(t, windows.CloseHandle(h))
}

func (w tree) checkClosed(t *testing.T) {
	t.Helper()
	for _, path := range []string{w.leaf, w.b, w.a, w.root} {
		checkExclusive(t, path)
	}
}

func openDir(t *testing.T, fs *FS, p Path) *Dir {
	t.Helper()
	d, state := fs.OpenDir(p, Rule{})
	if d == nil || state != OK {
		t.Fatalf("OpenDir(%q) returned %s", p, state)
	}
	t.Cleanup(func() { must(t, d.Close()) })
	return d
}

func rejectDir(t *testing.T, fs *FS, p Path, r Rule, want State) {
	t.Helper()
	d, state := fs.OpenDir(p, r)
	if d != nil || state != want {
		t.Fatalf("OpenDir(%q, %v) returned (%v, %s), want (nil, %s)", p, r, d, state, want)
	}
}

func checkState(t *testing.T, f *File, want State) {
	t.Helper()
	if f == nil {
		t.Fatalf("got nil file, want %s", want)
	}
	if f.State != want {
		t.Fatalf("got %s, want %s", f.State, want)
	}
	if want == Regular {
		if f.file == nil {
			t.Fatal("regular file has no handle")
		}
	} else if f.file != nil || f.Data != nil || f.Identity != "" || f.Size != 0 || f.ChangeTime != 0 {
		t.Fatalf("%s retained a handle or file data", want)
	}
}

// Return the snapshot with the handle closed so another writer can open it.
func readState(t *testing.T, fs *FS, p Path, want State) *File {
	t.Helper()
	f, err := fs.Read(p, Rule{})
	must(t, err)
	checkState(t, f, want)
	must(t, f.Close())
	return f
}

// 1. Identity, change time, contents and versions.
func TestRead(t *testing.T) {
	fs, w := testTree(t)
	f := readState(t, fs, testPath, Regular)
	if string(f.Data) != contents || f.Size != int64(len(contents)) {
		t.Fatalf("read %q, size %d", f.Data, f.Size)
	}
	if !regexp.MustCompile("^w:[0-9a-f]+:[0-9a-f]{32}$").MatchString(f.Identity) {
		t.Fatalf("bad identity %q", f.Identity)
	}
	// Read the native volume, low ID and high ID words independently.
	h := openHandle(t, w.leaf, windows.GENERIC_READ, 0, 0)
	var words [3]uint64
	err := windows.GetFileInformationByHandleEx(h, windows.FileIdInfo,
		(*byte)(unsafe.Pointer(&words)), uint32(unsafe.Sizeof(words)))
	must(t, windows.CloseHandle(h))
	must(t, err)
	if want := fmt.Sprintf("w:%x:%016x%016x", words[0], words[2], words[1]); f.Identity != want {
		t.Fatalf("identity = %q, want %q", f.Identity, want)
	}
	if readState(t, fs, testPath, Regular).Identity != f.Identity {
		t.Fatal("identity changed between reads")
	}
	other := filepath.Join(w.b, "other.json")
	put(t, other, contents)
	if readState(t, fs, Path{"ProgramData", "a", "b", "other.json"}, Regular).Identity == f.Identity {
		t.Fatal("two different files have the same identity")
	}
	checkExclusive(t, other)
	key := bytes.Repeat([]byte{0x5a}, 32)
	if f.Version(key) != aipolicy.Version(key, f.Identity, f.ChangeTime, f.Size, f.Data) {
		t.Fatal("wrong regular version")
	}
	put(t, w.leaf, "modified")
	rewrite := readState(t, fs, testPath, Regular)
	if rewrite.Identity != f.Identity || rewrite.Size != f.Size || rewrite.Version(key) == f.Version(key) {
		t.Fatal("expected a new version of the same file after a same-length edit")
	}

	const changeTime = 0x01DB000000000000
	h = openHandle(t, w.leaf, windows.FILE_WRITE_ATTRIBUTES, 0, 0)
	basic := fileBasicInfo{ChangeTime: changeTime}
	err = windows.SetFileInformationByHandle(h, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic)))
	must(t, windows.CloseHandle(h))
	must(t, err)
	if got := readState(t, fs, testPath, Regular).ChangeTime; got != changeTime {
		t.Fatalf("ChangeTime = %#x, want %#x", got, changeTime)
	}

	missing := readState(t, fs, Path{"ProgramData", "a", "b", "missing"}, Absent)
	if missing.Version(key) != aipolicy.VersionAbsent {
		t.Fatal("wrong absent version")
	}
	if data, state := missing.Reread(); data != nil || state != Unreadable {
		t.Fatalf("reread without handle returned %q, %s", data, state)
	}
	readState(t, fs, Path{"ProgramData", "a", "missing", leafName}, Absent)
	rejectDir(t, fs, Path{"ProgramData", "a", "missing"}, Rule{}, Absent)
}

func TestIdentityEncoding(t *testing.T) {
	id := fileIDInfo{
		VolumeSerialNumber: 0x123456789ab,
		FileID:             [16]byte{0x90, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0xab, 0xcd, 0xef},
	}
	if got := id.identity(); got != "w:123456789ab:000000efcdab09080706050403020190" {
		t.Fatalf("unexpected identity %q", got)
	}
}

func TestReadFailures(t *testing.T) {
	fs, w := testTree(t)
	d := openDir(t, fs, testPath[:3])
	if _, state, _ := fs.check(windows.InvalidHandle, leafName, objectRule{}); state != Unreadable {
		t.Fatalf("invalid handle returned %s", state)
	}
	if _, err := readIdentity(windows.InvalidHandle); err == nil {
		t.Fatal("FileIdInfo query accepted an invalid handle")
	}
	if _, state := readChangeTime(windows.InvalidHandle); state != Unreadable {
		t.Fatalf("failed FileBasicInfo query returned %s", state)
	}
	// Without READ_CONTROL the security query fails. Without FILE_READ_DATA
	// the metadata is accessible but reading the contents fails.
	h := openHandle(t, w.leaf, windows.FILE_READ_ATTRIBUTES, 0, 0)
	checkState(t, d.inspectHandle(h, leafName, MaxBytes), UnsafePermissions)
	h = openHandle(t, w.leaf, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.SYNCHRONIZE, 0, 0)
	checkState(t, d.inspectHandle(h, leafName, MaxBytes), Unreadable)
}

// 2. Test each reparse point with an otherwise readable target.
func TestWalkSymlinks(t *testing.T) {
	for i, component := range testPath {
		t.Run(component, func(t *testing.T) {
			fs, w := testTree(t)
			path := []string{w.root, w.a, w.b, w.leaf}[i]
			target := path + ".target"
			must(t, os.Rename(path, target))
			must(t, os.Symlink(target, path))
			readState(t, fs, testPath, Symlink)
			if i < len(testPath)-1 {
				rejectDir(t, fs, testPath[:3], Rule{}, Symlink)
			} else {
				// A file link in a directory position still gives Symlink.
				rejectDir(t, fs, testPath, Rule{}, Symlink)
			}
			// Check the link itself in addition to the target checked at cleanup.
			h := openHandle(t, path, windows.GENERIC_READ, 0,
				windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT)
			must(t, windows.CloseHandle(h))
		})
	}
}

// 3. Link count takes precedence over size.
func TestAlias(t *testing.T) {
	fs, w := testTree(t)
	must(t, os.Link(w.leaf, filepath.Join(w.b, "alias")))
	readState(t, fs, testPath, Alias)
	f, err := fs.ReadLimit(testPath, Rule{}, 1)
	must(t, err)
	checkState(t, f, Alias)
	defer func() {
		if recover() == nil {
			t.Fatal("Version accepted an alias")
		}
	}()
	f.Version(make([]byte, 32))
}

// 4. Both inspection and subsequent reads enforce the supplied bound.
func TestLimits(t *testing.T) {
	fs, w := testTree(t)
	d := openDir(t, fs, testPath[:3])
	data := bytes.Repeat([]byte{0xab}, MaxBytes+1)
	must(t, os.WriteFile(w.leaf, data, 0o600))
	readState(t, fs, testPath, TooLarge)
	// Size must be checked before the first read, which this handle denies.
	h := openHandle(t, w.leaf, windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.SYNCHRONIZE, 0, 0)
	checkState(t, d.inspectHandle(h, leafName, MaxBytes), TooLarge)
	f, err := fs.ReadLimit(testPath, Rule{}, MaxBytes+1)
	must(t, err)
	checkState(t, f, Regular)
	must(t, f.Close())
	if !bytes.Equal(f.Data, data) {
		t.Fatal("incomplete read at the limit")
	}

	put(t, w.leaf, contents)
	const limit = int64(len(contents))
	f, err = d.InspectLimit(leafName, limit-1)
	must(t, err)
	checkState(t, f, TooLarge)
	f, err = d.InspectLimit(leafName, limit)
	must(t, err)
	checkState(t, f, Regular)
	must(t, f.Close())
	if f.limit != limit {
		t.Fatalf("held limit = %d, want %d", f.limit, limit)
	}

	// Inspect excludes other writers. Give the test's own handle write
	// access so it can grow the file without opening a second handle.
	h = openHandle(t, w.leaf, leafAccess|windows.FILE_WRITE_DATA, leafShare, 0)
	held := d.inspectHandle(h, leafName, limit)
	checkState(t, held, Regular)
	defer held.Close()
	must(t, held.file.Truncate(limit+1))
	if data, state := held.Reread(); data != nil || state != TooLarge {
		t.Fatalf("reread after growth returned %q, %s", data, state)
	}
}

// 5. Check both kinds of type mismatch.
func TestNotRegular(t *testing.T) {
	fs, w := testTree(t)
	must(t, os.Remove(w.leaf))
	must(t, os.Mkdir(w.leaf, 0o700))
	readState(t, fs, testPath, NotRegular)
	checkExclusive(t, w.leaf)
	must(t, os.Remove(w.leaf))
	put(t, w.leaf, contents)
	must(t, os.Rename(w.b, w.b+".dir"))
	put(t, w.b, contents)
	readState(t, fs, testPath, NotRegular)
	rejectDir(t, fs, testPath[:3], Rule{}, NotRegular)
	checkExclusive(t, w.b)
	must(t, os.Remove(w.b))
	must(t, os.Rename(w.b+".dir", w.b))
}

func getDACL(t *testing.T, path string) *windows.ACL {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	must(t, err)
	if sd == nil {
		t.Fatalf("missing security descriptor on %q", path)
	}
	acl, _, err := sd.DACL()
	must(t, err)
	return acl
}

func setDACL(t *testing.T, path string, acl *windows.ACL) {
	t.Helper()
	must(t, windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil))
}

func allowEveryone(t *testing.T, path string, mask windows.ACCESS_MASK, flags uint32) {
	t.Helper()
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	must(t, err)
	var pinner runtime.Pinner
	pinner.Pin(everyone)
	defer pinner.Unpin()
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: mask,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       flags,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(everyone),
		},
	}}, getDACL(t, path))
	must(t, err)
	setDACL(t, path, acl)
}

// 6. Exercise the actual ACL at each position in the walk.
func TestDACL(t *testing.T) {
	for _, tc := range []struct {
		name  string
		index int
		mask  windows.ACCESS_MASK
		flags uint32
		want  State
	}{
		{"root delete child", 0, fileDeleteChild, 0, UnsafePermissions},
		{"directory delete", 1, windows.DELETE, 0, UnsafePermissions},
		{"file write", 3, windows.FILE_WRITE_DATA, 0, UnsafePermissions},
		{"directory create", 1, fileAddFile | fileAddSubdirectory, 0, Regular},
		{"inherit only", 2, windows.GENERIC_ALL, windows.CONTAINER_INHERIT_ACE | windows.INHERIT_ONLY_ACE, Regular},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, w := testTree(t)
			path := []string{w.root, w.a, w.b, w.leaf}[tc.index]
			allowEveryone(t, path, tc.mask, tc.flags)
			readState(t, fs, testPath, tc.want)
			if tc.want == UnsafePermissions && tc.index < 3 {
				rejectDir(t, fs, testPath[:3], Rule{}, UnsafePermissions)
			}
		})
	}
	t.Run("NULL", func(t *testing.T) {
		fs, w := testTree(t)
		setDACL(t, w.leaf, nil)
		if getDACL(t, w.leaf) != nil {
			t.Fatal("expected a NULL DACL")
		}
		readState(t, fs, testPath, UnsafePermissions)
		must(t, os.Link(w.leaf, filepath.Join(w.b, "alias")))
		readState(t, fs, testPath, UnsafePermissions)
	})
}

// Test the masks before Windows has a chance to expand generic rights.
func TestAccessMasks(t *testing.T) {
	for generic, want := range map[windows.ACCESS_MASK]windows.ACCESS_MASK{
		windows.GENERIC_ALL:     0x1F01FF,
		windows.GENERIC_WRITE:   windows.FILE_GENERIC_WRITE,
		windows.GENERIC_READ:    windows.FILE_GENERIC_READ,
		windows.GENERIC_EXECUTE: windows.FILE_GENERIC_EXECUTE,
	} {
		if got := fileMask(generic | windows.WRITE_OWNER); got != want|windows.WRITE_OWNER {
			t.Errorf("mapping %#x with WRITE_OWNER gave %#x", generic, got)
		}
	}

	fs := &FS{}
	sd, err := windows.SecurityDescriptorFromString("O:SYD:(A;;FA;;;WD)")
	must(t, err)
	acl, _, err := sd.DACL()
	must(t, err)
	var ace *windows.ACCESS_ALLOWED_ACE
	must(t, windows.GetAce(acl, 0, &ace))
	for _, tc := range []struct {
		mask      windows.ACCESS_MASK
		dir, leaf bool
	}{
		{windows.DELETE, false, false},
		{windows.WRITE_OWNER, false, false},
		{windows.WRITE_DAC, false, false},
		{fileDeleteChild, false, true},
		{windows.FILE_WRITE_DATA, true, false},
		{windows.FILE_APPEND_DATA, true, false},
		{windows.FILE_WRITE_EA, true, false},
		{windows.FILE_WRITE_ATTRIBUTES, true, false},
		{windows.GENERIC_ALL, false, false},
		{windows.GENERIC_WRITE, true, false},
		{windows.GENERIC_READ | windows.GENERIC_EXECUTE, true, true},
	} {
		ace.Mask = tc.mask
		if fs.allowedACE(ace, objectRule{directory: true}) != tc.dir || fs.allowedACE(ace, objectRule{}) != tc.leaf {
			t.Errorf("wrong permissions for Everyone mask %#x", tc.mask)
		}
	}
	ace.Header.AceType = 2 // SYSTEM_AUDIT_ACE_TYPE
	if fs.allowedACE(ace, objectRule{}) {
		t.Fatal("unexpected ACE type accepted")
	}
	ace.Header.AceFlags = windows.INHERIT_ONLY_ACE
	if !fs.allowedACE(ace, objectRule{}) {
		t.Fatal("inherit-only ACE applied to the object")
	}
}

func TestSecurityDescriptors(t *testing.T) {
	fs := &FS{}
	for _, tc := range []struct {
		sddl string
		want bool
	}{
		{"O:SY", false},               // no DACL
		{"O:SYD:", true},              // empty DACL
		{"D:(A;;FR;;;WD)", false},     // no owner
		{"O:WDD:(A;;FR;;;WD)", false}, // untrusted owner
		{"O:SYD:(D;;FA;;;WD)", true},
		{"O:BAD:(A;;FA;;;BA)(A;;FA;;;SY)", true},
		{"O:SYD:(A;;FA;;;S-1-3-4)(A;;FA;;;S-1-3-0)(A;;FA;;;S-1-3-1)", true},
		{"O:SYD:(A;;FR;;;WD)(A;;FA;;;WD)", false},
	} {
		sd, err := windows.SecurityDescriptorFromString(tc.sddl)
		must(t, err)
		if fs.allowed(leafName, sd, objectRule{}) != tc.want {
			t.Errorf("wrong permissions for %q", tc.sddl)
		}
	}
}

// 7. An untrusted owner at any depth stops the walk.
func TestOwner(t *testing.T) {
	fs, _ := testTree(t)
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	must(t, err)
	for _, component := range testPath {
		fs.owner = func(name string, owner *windows.SID) *windows.SID {
			if name == component {
				return everyone
			}
			return owner
		}
		readState(t, fs, testPath, UnsafePermissions)
		if component != leafName {
			rejectDir(t, fs, testPath[:3], Rule{}, UnsafePermissions)
		}
	}
}

// 8. The leaf shares reads and deletion, and excludes writers in both directions.
func TestShareMode(t *testing.T) {
	fs, w := testTree(t)
	openDir(t, fs, testPath[:1])
	d := openDir(t, fs, testPath[:3])
	for _, path := range []string{w.root, w.b} {
		h := openHandle(t, path, windows.FILE_LIST_DIRECTORY|fileAddFile|windows.DELETE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_FLAG_BACKUP_SEMANTICS)
		must(t, windows.CloseHandle(h))
	}
	writer, err := os.OpenFile(w.leaf, os.O_WRONLY, 0)
	must(t, err)
	f, err := d.Inspect(leafName)
	must(t, writer.Close())
	must(t, err)
	checkState(t, f, Unreadable)
	checkExclusive(t, w.leaf)

	f, err = d.Inspect(leafName)
	must(t, err)
	checkState(t, f, Regular)
	readState(t, fs, testPath, Regular)
	writer, err = os.OpenFile(w.leaf, os.O_WRONLY, 0)
	if err == nil {
		writer.Close()
		t.Fatal("writer opened a held file")
	}
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("unexpected writer error: %v", err)
	}
	must(t, os.Remove(w.leaf))
	data, state := f.Reread()
	must(t, f.Close())
	if state != Regular || string(data) != contents {
		t.Fatalf("reread after deletion returned %q, %s", data, state)
	}
	if data, state := f.Reread(); data != nil || state != Unreadable {
		t.Fatalf("reread after close returned %q, %s", data, state)
	}
	// Reusing the name requires the delete-pending handle to be closed.
	put(t, w.leaf, contents)
}

// 9. Only the two exact root names are recognized.
func TestRoots(t *testing.T) {
	fs, w := testTree(t)
	for _, p := range []Path{nil, {"Windows"}, {"programdata"}, {"PROGRAMFILES"}, {"ProgramData", ".."}} {
		rejectDir(t, fs, p, Rule{}, Unreadable)
	}
	rejectDir(t, fs, testPath[:3], Rule{Home: Path{"a"}}, Unreadable)
	rejectDir(t, fs, Path{"ProgramData"}, Rule{PrivateGroup: true}, Unreadable)
	rejectDir(t, &FS{}, Path{"ProgramData"}, Rule{}, Unreadable)
	rejectDir(t, fs, Path{"ProgramFiles"}, Rule{}, Absent)
	w.checkClosed(t)

	files := filepath.Join(filepath.Dir(w.root), "ProgramFiles")
	put(t, files, contents)
	rejectDir(t, fs, Path{"ProgramFiles"}, Rule{}, NotRegular)
	checkExclusive(t, files)
	must(t, os.Remove(files))
	must(t, os.Mkdir(files, 0o700))
	openDir(t, fs, Path{"ProgramFiles"})

	system := System()
	for _, name := range []string{"ProgramData", "ProgramFiles"} {
		openDir(t, system, Path{name})
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	must(t, err)
	if !fs.trusted(user.User.Sid) || system.user != nil {
		t.Fatal("only Rooted should add the process token user")
	}
	for _, text := range []string{
		"S-1-5-18", "S-1-5-32-544",
		"S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464",
	} {
		sid, err := windows.StringToSid(text)
		must(t, err)
		if !system.trusted(sid) || !fs.trusted(sid) {
			t.Errorf("unrecognized trusted SID %s", text)
		}
	}
}

func TestInvalidName(t *testing.T) {
	fs, _ := testTree(t)
	d := openDir(t, fs, testPath[:3])
	if f, err := fs.Read(Path{}, Rule{}); f != nil || err != ErrInvalidName {
		t.Fatalf("empty path returned (%v, %v)", f, err)
	}
	f, err := fs.Read(testPath, Rule{Home: Path{"a"}})
	must(t, err)
	checkState(t, f, Unreadable)
	names := []string{"", ".", ".."}
	for c := rune(0); c < 0x20; c++ {
		names = append(names, "bad"+string(c)+"name")
	}
	for _, c := range "<>:\"/\\|?*" {
		names = append(names, "bad"+string(c)+"name")
	}
	for _, name := range names {
		rejectDir(t, fs, Path{"ProgramData", name}, Rule{}, Unreadable)
		if sub, state := d.Sub(name); sub != nil || state != Unreadable {
			t.Errorf("Sub(%q) returned (%v, %s)", name, sub, state)
		}
		if f, err := d.Inspect(name); f != nil || err != ErrInvalidName {
			t.Errorf("Inspect(%q) returned (%v, %v)", name, f, err)
		}
		if f, err := fs.Read(Path{"ProgramData", name, leafName}, Rule{}); f != nil || err != ErrInvalidName {
			t.Errorf("Read with component %q returned (%v, %v)", name, f, err)
		}
		if f, err := fs.Read(testPath, Rule{Home: Path{name}}); f != nil || err != ErrInvalidName {
			t.Errorf("Read with Home %q returned (%v, %v)", name, f, err)
		}
		_, create := d.CreateFile(name, nil, 0o600)
		_, finishFrom := d.FinishLink(name, "to", "")
		_, finishTo := d.FinishLink("from", name, "")
		_, removeIf := d.RemoveIf(name, "")
		_, lock := d.Lock(name, 0)
		for op, err := range map[string]error{
			"CreateFile":           create,
			"Rename from":          d.Rename(name, "to"),
			"Rename to":            d.Rename("from", name),
			"RenameNoReplace from": d.RenameNoReplace(name, "to"),
			"RenameNoReplace to":   d.RenameNoReplace("from", name),
			"FinishLink from":      finishFrom,
			"FinishLink to":        finishTo,
			"Remove":               d.Remove(name),
			"RemoveIf":             removeIf,
			"WriteDurable":         d.WriteDurable(name, nil, 0o600),
			"RemoveDurable":        d.RemoveDurable(name),
			"Mkdir":                d.Mkdir(name, 0o644),
			"MkdirDelegated":       d.MkdirDelegated(name, "bad-sid"),
			"RemoveDir":            d.RemoveDir(name),
			"Lock":                 lock,
		} {
			if err != ErrInvalidName {
				t.Errorf("%s with %q returned %v", op, name, err)
			}
		}
	}
}

func TestOpenFailure(t *testing.T) {
	for _, err := range []error{
		windows.ERROR_FILE_NOT_FOUND, windows.ERROR_PATH_NOT_FOUND,
		windows.STATUS_OBJECT_NAME_NOT_FOUND, windows.STATUS_OBJECT_PATH_NOT_FOUND,
	} {
		if openFailure(err) != Absent {
			t.Errorf("%v should give Absent", err)
		}
	}
	for _, err := range []error{
		windows.ERROR_ACCESS_DENIED, windows.ERROR_SHARING_VIOLATION,
		windows.STATUS_ACCESS_DENIED, windows.STATUS_SHARING_VIOLATION,
	} {
		if openFailure(err) != Unreadable {
			t.Errorf("%v should give Unreadable", err)
		}
		if writeError(err) != ErrBusy {
			t.Errorf("%v should give ErrBusy on write", err)
		}
	}
}

// 10. Check a failed open after the walk has already acquired parent handles.
func TestOpenDirSharingViolation(t *testing.T) {
	fs, w := testTree(t)
	h := openHandle(t, w.b, windows.GENERIC_READ, 0, windows.FILE_FLAG_BACKUP_SEMANTICS)
	defer windows.CloseHandle(h)
	rejectDir(t, fs, testPath[:3], Rule{}, Unreadable)
}

func TestHandleRelativeWalk(t *testing.T) {
	fs, w := testTree(t)
	d, state := fs.OpenDir(testPath[:2], Rule{})
	if state != OK {
		t.Fatalf("OpenDir returned %s", state)
	}
	checkExclusive(t, w.root)
	// Rename the held directory. A fresh lookup by the old name would fail.
	moved := w.a + ".moved"
	must(t, os.Rename(w.a, moved))
	for range 2 {
		sub, state := d.Sub("B")
		if state != OK {
			t.Fatalf("Sub after rename returned %s", state)
		}
		f, err := sub.Inspect("FILE.JSON")
		must(t, err)
		checkState(t, f, Regular)
		must(t, f.Close())
		must(t, sub.Close())
	}
	must(t, d.Close())
	must(t, os.Rename(moved, w.a))
}
