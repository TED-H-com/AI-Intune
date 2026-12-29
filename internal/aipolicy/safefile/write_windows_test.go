//go:build windows

package safefile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	testUserSID = "S-1-5-21-1-2-3-1001"
	usersSID    = "S-1-5-32-545"
	inheritBoth = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
)

func writeDir(t *testing.T) (*Dir, string) {
	t.Helper()
	tmp := testRoot(t)
	data := filepath.Join(tmp, "ProgramData")
	must(t, os.Mkdir(data, 0o700))
	must(t, os.Mkdir(filepath.Join(tmp, "ProgramFiles"), 0o700))
	return openDir(t, Rooted(tmp), Path{"ProgramData"}), data
}

func createFile(t *testing.T, d *Dir, name, data string) string {
	t.Helper()
	id, err := d.CreateFile(name, []byte(data), 0o600)
	must(t, err)
	if id == "" {
		t.Fatal("empty identity")
	}
	return id
}

func inspectState(t *testing.T, d *Dir, name string, want State) *File {
	t.Helper()
	f, err := d.Inspect(name)
	must(t, err)
	defer f.Close()
	checkState(t, f, want)
	return f
}

func checkFile(t *testing.T, d *Dir, name, data, id string) {
	t.Helper()
	f := inspectState(t, d, name, Regular)
	if string(f.Data) != data || f.Identity != id {
		t.Fatalf("%s has contents %q, identity %s, want %q, %s", name, f.Data, f.Identity, data, id)
	}
}

func checkProtectedDACL(t *testing.T, h windows.Handle, flags byte, extraSID string, extraMask windows.ACCESS_MASK) {
	t.Helper()
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	must(t, err)
	control, _, err := sd.Control()
	must(t, err)
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("DACL is not protected")
	}
	acl, _, err := sd.DACL()
	must(t, err)
	want := map[string]windows.ACCESS_MASK{
		"S-1-5-18":     0x1f01ff,
		"S-1-5-32-544": 0x1f01ff,
	}
	if extraSID != "" {
		want[extraSID] = extraMask
	}
	if acl == nil || int(acl.AceCount) != len(want) {
		t.Fatalf("expected exactly %d ACEs, got %+v", len(want), acl)
	}
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		must(t, windows.GetAce(acl, i, &ace))
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		mask, ok := want[sid]
		if !ok || ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != flags || ace.Mask != mask {
			t.Fatalf("unexpected ACE for %s: header %+v, mask %#x, want flags %#x, mask %#x", sid, ace.Header, ace.Mask, flags, mask)
		}
		delete(want, sid)
	}
}

func TestCreateFile(t *testing.T) {
	root, path := writeDir(t)
	must(t, root.Mkdir("private", 0o700))
	d := openDir(t, root.fs, Path{"ProgramData", "private"})
	id := createFile(t, d, "file", contents)
	checkFile(t, d, "file", contents, id)
	if _, err := d.CreateFile("file", []byte("replacement"), 0o644); err != ErrExist {
		t.Fatalf("taken name returned %v", err)
	}
	checkFile(t, d, "file", contents, id)
	acl := getDACL(t, filepath.Join(path, "private", "file"))
	if acl == nil || acl.AceCount != 2 {
		t.Fatal("file did not inherit the private directory DACL")
	}
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		must(t, windows.GetAce(acl, i, &ace))
		if (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String() == usersSID {
			t.Fatal("private file grants Users access")
		}
	}

	injected := errors.New("after create")
	d.fs.afterCreate = func() error {
		inspectState(t, d, "failed", Unreadable) // The new handle shares no access.
		return injected
	}
	if got, err := d.CreateFile("failed", nil, 0o600); got != "" || err != injected {
		t.Fatalf("failed create returned %q, %v", got, err)
	}
	inspectState(t, d, "failed", Absent)
}

func TestRename(t *testing.T) {
	d, _ := writeDir(t)
	createFile(t, d, "target", "old")
	id := createFile(t, d, "source", "new")
	held, err := d.Inspect("target")
	must(t, err)
	defer held.Close()
	checkState(t, held, Regular)
	must(t, d.Rename("source", "target"))
	if data, state := held.Reread(); state != Regular || string(data) != "old" {
		t.Fatalf("old handle returned %q, %s", data, state)
	}
	checkFile(t, d, "target", "new", id)
	if err := d.Rename("source", "target"); err != ErrNotExist {
		t.Fatalf("missing source returned %v", err)
	}
}

func TestRenameNoReplace(t *testing.T) {
	d, _ := writeDir(t)
	from := createFile(t, d, "from", "source")
	to := createFile(t, d, "to", "taken")
	if err := d.RenameNoReplace("from", "to"); err != ErrExist {
		t.Fatalf("taken target returned %v", err)
	}
	checkFile(t, d, "from", "source", from)
	checkFile(t, d, "to", "taken", to)
	must(t, d.RenameNoReplace("from", "free-\U0001f331"))
	inspectState(t, d, "from", Absent)
	checkFile(t, d, "free-\U0001f331", "source", from)
}

func TestRemove(t *testing.T) {
	root, path := writeDir(t)
	must(t, root.Mkdir("original", 0o700))
	d := openDir(t, root.fs, Path{"ProgramData", "original"})
	createFile(t, d, "file", contents)
	// Reusing the parent name catches deletion through a reconstructed path.
	must(t, os.Rename(filepath.Join(path, "original"), filepath.Join(path, "moved")))
	must(t, root.Mkdir("original", 0o700))
	decoy := filepath.Join(path, "original", "file")
	put(t, decoy, "kept")
	held, err := d.Inspect("file")
	must(t, err)
	defer held.Close()
	checkState(t, held, Regular)
	must(t, d.Remove("file"))
	inspectState(t, d, "file", Absent)
	if data, state := held.Reread(); state != Regular || string(data) != contents {
		t.Fatalf("held file returned %q, %s", data, state)
	}
	if err := d.Remove("file"); err != ErrNotExist {
		t.Fatalf("absent file returned %v", err)
	}
	if err := root.Remove("moved"); err == nil || err == ErrNotExist {
		t.Fatalf("directory returned %v", err)
	}
	if data, err := os.ReadFile(decoy); err != nil || string(data) != "kept" {
		t.Fatalf("replacement directory changed: %q, %v", data, err)
	}
}

func TestBusy(t *testing.T) {
	d, path := writeDir(t)
	id := createFile(t, d, "file", contents)
	source := createFile(t, d, "source", "new")
	h := openHandle(t, filepath.Join(path, "file"), windows.GENERIC_READ, windows.FILE_SHARE_READ, 0)
	defer windows.CloseHandle(h)
	if err := d.Remove("file"); err != ErrBusy {
		t.Errorf("Remove returned %v", err)
	}
	if removed, err := d.RemoveIf("file", id); removed || err != ErrBusy {
		t.Errorf("RemoveIf returned %t, %v", removed, err)
	}
	if err := d.Rename("source", "file"); err != ErrBusy {
		t.Errorf("Rename returned %v", err)
	}
	checkFile(t, d, "file", contents, id)
	checkFile(t, d, "source", "new", source)
}

func TestRemoveIf(t *testing.T) {
	d, path := writeDir(t)
	id := createFile(t, d, "scratch", contents)
	check := func(expected string, want bool) {
		t.Helper()
		removed, err := d.RemoveIf("scratch", expected)
		if err != nil || removed != want {
			t.Fatalf("RemoveIf returned %t, %v, want %t", removed, err, want)
		}
	}
	check("wrong", false)
	checkFile(t, d, "scratch", contents, id)
	alias := filepath.Join(path, "alias")
	must(t, os.Link(filepath.Join(path, "scratch"), alias))
	check(id, false)
	inspectState(t, d, "scratch", Alias)
	must(t, os.Remove(alias))
	untrusted, err := windows.StringToSid(testUserSID)
	must(t, err)
	d.fs.owner = func(string, *windows.SID) *windows.SID { return untrusted }
	check(id, false)
	d.fs.owner = nil
	checkFile(t, d, "scratch", contents, id)
	check(id, true)
	inspectState(t, d, "scratch", Absent)
	check(id, false)
}

func TestFinishLink(t *testing.T) {
	d, path := writeDir(t)
	id := createFile(t, d, "from", contents)
	other := createFile(t, d, "other", "different")
	check := func(from, to, expected string, want bool) {
		t.Helper()
		done, err := d.FinishLink(from, to, expected)
		if err != nil || done != want {
			t.Fatalf("FinishLink(%s, %s, %s) returned %t, %v", from, to, expected, done, err)
		}
	}
	check("from", "other", id, false)
	check("from", "from", id, false)
	checkFile(t, d, "from", contents, id)
	checkFile(t, d, "other", "different", other)
	must(t, os.Link(filepath.Join(path, "from"), filepath.Join(path, "to")))
	must(t, os.Link(filepath.Join(path, "other"), filepath.Join(path, "alias")))
	check("from", "missing", id, false)
	check("missing", "to", id, false)
	check("from", "other", id, false)
	check("from", "to", other, false)
	check("from", "to", "", false)
	untrusted, err := windows.StringToSid(testUserSID)
	must(t, err)
	d.fs.owner = func(name string, owner *windows.SID) *windows.SID {
		if name == "to" {
			return untrusted
		}
		return owner
	}
	check("from", "to", id, false)
	d.fs.owner = nil
	inspectState(t, d, "from", Alias)
	inspectState(t, d, "to", Alias)
	check("from", "to", id, true)
	inspectState(t, d, "from", Absent)
	checkFile(t, d, "to", contents, id)
}

func TestWriteDurable(t *testing.T) {
	d, path := writeDir(t)
	write := func(data string) string {
		t.Helper()
		must(t, d.WriteDurable("state", []byte(data), 0o600))
		inspectState(t, d, "state.new", Absent)
		f := inspectState(t, d, "state", Regular)
		if string(f.Data) != data {
			t.Fatalf("state = %q, want %q", f.Data, data)
		}
		return f.Identity
	}
	id := write("first")
	if write("second") == id {
		t.Fatal("state changed in place")
	}
	createFile(t, d, "state.new", "stale longer data")
	id = write("third")
	must(t, os.Link(filepath.Join(path, "state"), filepath.Join(path, "state.new")))
	if err := d.WriteDurable("state", []byte("unsafe"), 0o600); err == nil {
		t.Fatal("accepted a hard-linked leftover")
	}
	inspectState(t, d, "state.new", Alias)
	must(t, os.Remove(filepath.Join(path, "state.new")))
	checkFile(t, d, "state", "third", id)
	must(t, d.RemoveDurable("state"))
	inspectState(t, d, "state", Absent)
	must(t, d.RemoveDurable("state"))
	must(t, d.Sync())
}

func TestMkdir(t *testing.T) {
	d, _ := writeDir(t)
	checkPublic := func() {
		t.Helper()
		child, state := d.Sub("public")
		if state != OK {
			t.Fatalf("open public directory returned %s", state)
		}
		defer child.Close()
		checkProtectedDACL(t, child.handle, inheritBoth, usersSID, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_EXECUTE)
	}
	must(t, d.Mkdir("public", 0o755))
	checkPublic()
	must(t, d.Mkdir("public", 0o700))
	checkPublic()
	must(t, d.Mkdir("private", 0o700))
	private := openDir(t, d.fs, Path{"ProgramData", "private"})
	checkProtectedDACL(t, private.handle, inheritBoth, "", 0)
	if err := d.Mkdir("invalid", 0o644); err == nil {
		t.Fatal("invalid permissions accepted")
	}
	inspectState(t, d, "invalid", Absent)
	id := createFile(t, d, "file", contents)
	if err := d.Mkdir("file", 0o700); err != ErrExist {
		t.Fatalf("existing file returned %v", err)
	}
	checkFile(t, d, "file", contents, id)
}

func TestMkdirDelegated(t *testing.T) {
	d, _ := writeDir(t)
	must(t, d.MkdirDelegated("inbox", testUserSID))
	home := Path{"ProgramData", "inbox"}
	child, state := d.fs.OpenDir(home, Rule{Home: home, Owner: testUserSID})
	if state != OK {
		t.Fatalf("open delegated directory returned %s", state)
	}
	defer child.Close()
	checkProtectedDACL(t, child.handle, inheritBoth, testUserSID,
		windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.FILE_GENERIC_EXECUTE|windows.DELETE)
	if err := d.MkdirDelegated("invalid", "bad-sid"); err == nil {
		t.Fatal("invalid SID accepted")
	}
	inspectState(t, d, "invalid", Absent)
}

func TestInboxRule(t *testing.T) {
	d, path := writeDir(t)
	fs := d.fs
	home := Path{"ProgramData", "inbox"}
	leaf := append(home, "bundle")
	rule := Rule{Home: home, Owner: testUserSID}
	sid, err := windows.StringToSid(testUserSID)
	must(t, err)
	must(t, os.Mkdir(filepath.Join(path, "inbox"), 0o700))
	put(t, filepath.Join(path, "inbox", "bundle"), contents)
	check := func(r Rule, want State) {
		t.Helper()
		f, err := fs.Read(leaf, r)
		must(t, err)
		defer f.Close()
		checkState(t, f, want)
	}
	fs.owner = func(name string, owner *windows.SID) *windows.SID {
		if name == "inbox" || name == "bundle" {
			return sid
		}
		return owner
	}
	check(rule, Regular)
	fs.owner = func(string, *windows.SID) *windows.SID { return sid }
	check(rule, UnsafePermissions)
	fs.owner = func(name string, owner *windows.SID) *windows.SID {
		if name == "bundle" {
			return sid
		}
		return owner
	}
	check(Rule{}, UnsafePermissions)
	for _, invalid := range []Rule{
		{Home: Path{"ProgramData", "other"}, Owner: testUserSID},
		{Home: leaf, Owner: testUserSID},
		{Home: home},
		{Home: home, Owner: "bad-sid"},
	} {
		rejectDir(t, fs, home, invalid, Unreadable)
		check(invalid, Unreadable)
	}

	// The delegated ACE is inherited by children and applies to both
	// inspection and conditional removal through a checked subdirectory.
	fs.owner = nil
	must(t, d.MkdirDelegated("delegated", testUserSID))
	nested := filepath.Join(path, "delegated", "nested")
	must(t, os.Mkdir(nested, 0o700))
	rule.Home = Path{"ProgramData", "delegated"}
	rejectDir(t, fs, rule.Home, Rule{}, UnsafePermissions)
	inbox, state := fs.OpenDir(rule.Home, rule)
	if state != OK {
		t.Fatalf("open inbox returned %s", state)
	}
	defer inbox.Close()
	child, state := inbox.Sub("nested")
	if state != OK {
		t.Fatalf("open nested directory returned %s", state)
	}
	defer child.Close()
	id := createFile(t, child, "bundle", contents)
	checkFile(t, child, "bundle", contents, id)
	if removed, err := child.RemoveIf("bundle", id); !removed || err != nil {
		t.Fatalf("delegated RemoveIf returned %t, %v", removed, err)
	}
}

func TestLock(t *testing.T) {
	root, path := writeDir(t)
	must(t, root.Mkdir("config", 0o755))
	first := openDir(t, root.fs, Path{"ProgramData", "config"})
	second := openDir(t, root.fs, Path{"ProgramData", "config"})
	held, err := first.Lock("lock", 0)
	must(t, err)
	defer func() {
		if held.handle != windows.InvalidHandle {
			must(t, held.Release())
		}
	}()
	checkProtectedDACL(t, held.handle, 0, "", 0)
	for _, wait := range []time.Duration{0, 5 * time.Millisecond, 200 * time.Millisecond} {
		start := time.Now()
		l, err := second.Lock("lock", wait)
		if l != nil {
			l.Release()
			t.Fatal("lock acquired twice")
		}
		if elapsed := time.Since(start); err != ErrLockTimeout || elapsed < wait {
			t.Fatalf("Lock(%s) returned %v after %s", wait, err, elapsed)
		}
	}
	must(t, held.Release())
	if err := held.Release(); err == nil {
		t.Fatal("second release succeeded")
	}
	before := inspectState(t, first, "lock", Regular)
	again, err := second.Lock("lock", 0)
	must(t, err)
	must(t, again.Release())
	checkFile(t, first, "lock", "", before.Identity)

	refuse := func(t *testing.T, d *Dir, name string) {
		t.Helper()
		l, err := d.Lock(name, 0)
		if l != nil {
			l.Release()
			t.Fatalf("Lock accepted %s", name)
		}
		if err == nil || !strings.Contains(err.Error(), string(UnsafePermissions)) {
			t.Fatalf("Lock(%s) returned %v", name, err)
		}
	}
	// The config directory grants Users read data on ordinary children.
	id := createFile(t, first, "readable", contents)
	checkFile(t, first, "readable", contents, id)
	refuse(t, first, "readable")
	createFile(t, root, "target", contents)
	target := filepath.Join(path, "target")
	must(t, os.Link(target, filepath.Join(path, "alias")))
	refuse(t, root, "alias")
	must(t, os.Remove(filepath.Join(path, "alias")))
	t.Run("symlink", func(t *testing.T) {
		err := os.Symlink(target, filepath.Join(path, "symlink"))
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Skip("creating symlinks is not permitted")
		}
		must(t, err)
		refuse(t, root, "symlink")
	})
}

func TestRemoveDir(t *testing.T) {
	d, path := writeDir(t)
	must(t, d.Mkdir("dir", 0o700))
	file := filepath.Join(path, "dir", "file")
	put(t, file, contents)
	if err := d.RemoveDir("dir"); err != ErrNotEmpty {
		t.Fatalf("non-empty directory returned %v", err)
	}
	must(t, os.Remove(file))
	must(t, d.RemoveDir("dir"))
	inspectState(t, d, "dir", Absent)
	if err := d.RemoveDir("dir"); err != ErrNotExist {
		t.Fatalf("missing directory returned %v", err)
	}
}
