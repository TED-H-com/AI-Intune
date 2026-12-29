//go:build unix

package safefile

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func checkContent(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	if string(data) != want {
		t.Fatalf("unexpected contents of %s", filepath.Base(path))
	}
}

func checkMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s should be absent, got %v", filepath.Base(path), err)
	}
}

func restrictiveUmask(t *testing.T) {
	t.Helper()
	old := unix.Umask(0o077)
	t.Cleanup(func() { unix.Umask(old) })
}

func TestDescriptorRelativity(t *testing.T) {
	root := testRoot(t)
	original, moved := filepath.Join(root, "dir"), filepath.Join(root, "moved")
	must(t, os.Mkdir(original, 0o700))
	put(t, filepath.Join(original, "file"), "original")
	d := openDir(t, Rooted(root), Path{"dir"}, Rule{})
	must(t, os.Rename(original, moved))
	must(t, os.Mkdir(original, 0o700))
	put(t, filepath.Join(original, "file"), "other")

	f, err := d.Inspect("file")
	must(t, err)
	must(t, f.Close())
	if f.State != Regular || string(f.Data) != "original" {
		t.Fatal("Inspect lost the original directory")
	}
	_, err = d.CreateFile("new", []byte("created"), 0o600)
	must(t, err)
	checkContent(t, filepath.Join(moved, "new"), "created")
	checkMissing(t, filepath.Join(original, "new"))
	put(t, filepath.Join(original, "new"), "untouched")
	must(t, d.Rename("new", "file"))
	checkContent(t, filepath.Join(moved, "file"), "created")
	checkMissing(t, filepath.Join(moved, "new"))
	checkContent(t, filepath.Join(original, "new"), "untouched")
	must(t, d.Remove("file"))
	checkMissing(t, filepath.Join(moved, "file"))
	checkContent(t, filepath.Join(original, "file"), "other")
	if err := d.Remove("file"); err != ErrNotExist {
		t.Fatalf("missing name returned %v", err)
	}
}

func TestCreateFile(t *testing.T) {
	root := testRoot(t)
	d := openDir(t, Rooted(root), nil, Rule{})
	restrictiveUmask(t)
	path := filepath.Join(root, "file")
	id, err := d.CreateFile("file", []byte("original"), 0o644)
	must(t, err)
	st := stat(t, path)
	if st.Mode&0o777 != 0o644 || id != fmt.Sprintf("u:%x:%x", st.Dev, st.Ino) {
		t.Fatal("wrong mode or identity")
	}
	must(t, os.Symlink(path, filepath.Join(root, "link")))
	must(t, os.Mkdir(filepath.Join(root, "dir"), 0o700))
	for _, name := range []string{"file", "link", "dir"} {
		if _, err := d.CreateFile(name, []byte("changed"), 0o600); err != ErrExist {
			t.Errorf("CreateFile on existing %s returned %v", name, err)
		}
		checkContent(t, path, "original")
	}
}

func TestRenameNoReplace(t *testing.T) {
	for _, variant := range []string{"native", "EINVAL"} {
		t.Run(variant, func(t *testing.T) {
			root := testRoot(t)
			fs := Rooted(root)
			calls := 0
			if variant == "EINVAL" {
				if runtime.GOOS != "linux" {
					t.Skip("renameat2 fallback is specific to Linux")
				}
				fs.renameat2 = func(int, string, int, string, uint) error {
					calls++
					return unix.EINVAL
				}
			}
			d := openDir(t, fs, nil, Rule{})
			src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
			put(t, src, "source")
			put(t, dst, "taken")
			before := stat(t, src)
			if err := d.RenameNoReplace("src", "dst"); err != ErrExist {
				t.Fatalf("taken name returned %v", err)
			}
			checkContent(t, src, "source")
			checkContent(t, dst, "taken")
			must(t, d.RenameNoReplace("src", "free"))
			checkMissing(t, src)
			free := filepath.Join(root, "free")
			checkContent(t, free, "source")
			after := stat(t, free)
			if after.Ino != before.Ino || after.Nlink != 1 {
				t.Fatal("wrong inode or link count after rename")
			}
			if variant == "EINVAL" && calls != 2 {
				t.Fatalf("renameat2 hook called %d times", calls)
			}
		})
	}
}

func TestRemoveIf(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	d := openDir(t, fs, nil, Rule{})
	check := func(name, id string, want bool) {
		t.Helper()
		removed, err := d.RemoveIf(name, id)
		must(t, err)
		if removed != want {
			t.Fatalf("RemoveIf(%s) returned %t", name, removed)
		}
	}
	check("missing", "", false)
	id, err := d.CreateFile("scratch", []byte("scratch"), 0o600)
	must(t, err)
	path := filepath.Join(root, "scratch")
	check("scratch", "u:0:0", false)
	checkContent(t, path, "scratch")
	link := filepath.Join(root, "link")
	must(t, os.Link(path, link))
	check("scratch", id, false)
	checkContent(t, path, "scratch")
	must(t, os.Remove(link))
	must(t, os.Symlink(path, link))
	check("link", "", false)
	if target, err := os.Readlink(link); err != nil || target != path {
		t.Fatal("symlink changed")
	}
	fifo := filepath.Join(root, "fifo")
	must(t, unix.Mkfifo(fifo, 0o600))
	check("fifo", "", false)
	if st := stat(t, fifo); st.Mode&unix.S_IFMT != unix.S_IFIFO {
		t.Fatal("fifo changed")
	}
	simulateOwners(t, fs, map[string]uint32{path: fs.trusted + 1})
	check("scratch", id, false)
	checkContent(t, path, "scratch")
	fs.owner = nil
	check("scratch", id, true)
	checkMissing(t, path)
	put(t, path, "new")
	check("scratch", "", true)
	checkMissing(t, path)
}

func TestWriteDurable(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	d := openDir(t, fs, nil, Rule{})
	restrictiveUmask(t)
	path := filepath.Join(root, "state")
	put(t, path, "old")
	put(t, path+".new", "stale longer data")
	old := readState(t, fs, Path{"state"}, Rule{}, Regular)
	must(t, d.WriteDurable("state", []byte("updated"), 0o644))
	checkContent(t, path, "updated")
	checkMissing(t, path+".new")
	if stat(t, path).Mode&0o777 != 0o644 {
		t.Fatal("wrong durable file mode")
	}
	if data, state := old.Reread(); state != Regular || string(data) != "old" {
		t.Fatal("durable write changed the old file in place")
	}

	target := filepath.Join(root, "target")
	put(t, target, "unchanged")
	must(t, os.Symlink(target, path+".new"))
	if err := d.WriteDurable("state", []byte("refused"), 0o600); err == nil {
		t.Fatal("durable write accepted a .new symlink")
	}
	checkContent(t, target, "unchanged")
	checkContent(t, path, "updated")
	must(t, d.RemoveDurable("state"))
	checkMissing(t, path)
	must(t, d.RemoveDurable("state"))
}

func TestMkdir(t *testing.T) {
	root := testRoot(t)
	d := openDir(t, Rooted(root), nil, Rule{})
	restrictiveUmask(t)
	path := filepath.Join(root, "dir")
	must(t, d.Mkdir("dir", 0o755))
	if st := stat(t, path); st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&0o777 != 0o755 {
		t.Fatal("wrong directory type or mode")
	}
	must(t, d.Mkdir("dir", 0o700))
	if stat(t, path).Mode&0o777 != 0o755 {
		t.Fatal("existing directory mode changed")
	}
	put(t, filepath.Join(root, "file"), "file")
	must(t, os.Symlink(path, filepath.Join(root, "link")))
	for _, name := range []string{"file", "link"} {
		if err := d.Mkdir(name, 0o700); err != ErrExist {
			t.Fatalf("Mkdir on existing %s returned %v", name, err)
		}
	}
	if err := d.Remove("dir"); err == nil {
		t.Fatal("Remove accepted a directory")
	}
}

func TestChown(t *testing.T) {
	root := testRoot(t)
	d := openDir(t, Rooted(root), nil, Rule{})
	uid, gid := os.Getuid(), os.Getgid()
	dir, link, file := filepath.Join(root, "dir"), filepath.Join(root, "link"), filepath.Join(root, "file")
	must(t, d.Mkdir("dir", 0o700))
	must(t, d.Chown("dir", uid, gid))
	st := stat(t, dir)
	if int(st.Uid) != uid || int(st.Gid) != gid {
		t.Fatal("wrong directory owner")
	}
	must(t, os.Symlink(dir, link))
	put(t, file, "kept")
	for name, path := range map[string]string{"link": dir, "file": file} {
		before := stat(t, path)
		if err := d.Chown(name, uid, gid); err == nil {
			t.Fatalf("Chown accepted %s", name)
		}
		after := stat(t, path)
		if after.Ino != before.Ino || after.Ctim != before.Ctim || after.Mode != before.Mode {
			t.Fatalf("Chown changed %s", name)
		}
	}
	if target, err := os.Readlink(link); err != nil || target != dir {
		t.Fatal("symlink changed")
	}
	checkContent(t, file, "kept")
	if err := d.Chown("dir/.", uid, gid); err != ErrInvalidName {
		t.Fatalf("invalid name returned %v", err)
	}
}

func TestRemoveDir(t *testing.T) {
	root := testRoot(t)
	d := openDir(t, Rooted(root), nil, Rule{})
	dir, link := filepath.Join(root, "dir"), filepath.Join(root, "link")
	must(t, d.Mkdir("dir", 0o700))
	must(t, os.Symlink(dir, link))
	if err := d.RemoveDir("link"); err == nil {
		t.Fatal("RemoveDir accepted a symlink")
	}
	if target, err := os.Readlink(link); err != nil || target != dir {
		t.Fatal("symlink changed")
	}
	file := filepath.Join(dir, "file")
	put(t, file, "kept")
	if err := d.RemoveDir("dir"); err != ErrNotEmpty {
		t.Fatalf("non-empty directory returned %v, want ErrNotEmpty", err)
	}
	checkContent(t, file, "kept")
	must(t, os.Remove(file))
	must(t, d.RemoveDir("dir"))
	checkMissing(t, dir)
	if err := d.RemoveDir("dir"); err != ErrNotExist {
		t.Fatalf("absent directory returned %v", err)
	}
	if err := d.RemoveDir(".."); err != ErrInvalidName {
		t.Fatalf("invalid name returned %v", err)
	}
}

func TestLock(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	first := openDir(t, fs, nil, Rule{})
	second := openDir(t, fs, nil, Rule{})
	held, err := first.Lock("lock", 0)
	must(t, err)
	path := filepath.Join(root, "lock")
	before := stat(t, path)
	if before.Mode&0o777 != 0o600 || before.Mode&unix.S_IFMT != unix.S_IFREG {
		t.Error("incorrect lock type or permissions")
	}

	// Bound the test even if a blocking flock is used by mistake.
	result := make(chan error, 1)
	go func() {
		l, err := second.Lock("lock", 0)
		if l != nil {
			l.Release()
		}
		result <- err
	}()
	select {
	case err := <-result:
		if err != ErrLockTimeout {
			t.Errorf("contended lock returned %v", err)
		}
	case <-time.After(time.Second):
		t.Error("zero-wait lock blocked")
	}
	must(t, held.Release())
	again, err := second.Lock("lock", 0)
	must(t, err)
	must(t, again.Release())
	if stat(t, path).Ino != before.Ino {
		t.Fatal("lock file was replaced")
	}
}

func TestLockWait(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	first := openDir(t, fs, nil, Rule{})
	second := openDir(t, fs, nil, Rule{})
	held, err := first.Lock("lock", 0)
	must(t, err)
	const wait = 200 * time.Millisecond
	start := time.Now()
	if l, err := second.Lock("lock", wait); l != nil || err != ErrLockTimeout {
		t.Fatalf("contended lock returned %v", err)
	}
	if elapsed := time.Since(start); elapsed < wait {
		t.Fatalf("contended lock gave up after %v", elapsed)
	}
	released := make(chan error, 1)
	go func() {
		time.Sleep(100 * time.Millisecond)
		released <- held.Release()
	}()
	l, err := second.Lock("lock", 10*time.Second)
	must(t, err)
	must(t, <-released)
	must(t, l.Release())
}

func TestLockRefusesUnsafeNames(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	d := openDir(t, fs, nil, Rule{})
	foreign := filepath.Join(root, "foreign")
	put(t, foreign, "file")
	simulateOwners(t, fs, map[string]uint32{foreign: fs.trusted + 1})
	target := filepath.Join(root, "target")
	put(t, target, "file")
	must(t, os.Symlink(target, filepath.Join(root, "link")))
	original := filepath.Join(root, "original")
	put(t, original, "file")
	must(t, os.Link(original, filepath.Join(root, "alias")))
	must(t, unix.Mkfifo(filepath.Join(root, "fifo"), 0o600))
	must(t, os.Mkdir(filepath.Join(root, "dir"), 0o700))
	for _, name := range []string{"link", "alias", "foreign", "fifo", "dir"} {
		l, err := d.Lock(name, 0)
		if l != nil || err == nil || err == ErrLockTimeout {
			t.Errorf("Lock(%s) returned %v", name, err)
		}
		if l != nil {
			must(t, l.Release())
		}
	}
}

func TestInvalidName(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	d := openDir(t, fs, nil, Rule{})
	if _, err := fs.Read(nil, Rule{}); err != ErrInvalidName {
		t.Fatalf("empty file path returned %v", err)
	}
	for _, name := range []string{"", ".", "..", "a/b", "a\x00b"} {
		if sub, state := d.Sub(name); sub != nil || state != Unreadable {
			t.Errorf("Sub(%q) returned %s", name, state)
		}
		if dir, state := fs.OpenDir(Path{name}, Rule{}); dir != nil || state != Unreadable {
			t.Errorf("OpenDir(%q) returned %s", name, state)
		}
		_, read := fs.Read(Path{"missing", name, "file"}, Rule{})
		_, inspect := d.Inspect(name)
		_, create := d.CreateFile(name, nil, 0o600)
		_, removeIf := d.RemoveIf(name, "")
		_, lock := d.Lock(name, 0)
		for op, err := range map[string]error{
			"Read":                 read,
			"Inspect":              inspect,
			"CreateFile":           create,
			"Rename from":          d.Rename(name, "dst"),
			"Rename to":            d.Rename("src", name),
			"RenameNoReplace from": d.RenameNoReplace(name, "dst"),
			"RenameNoReplace to":   d.RenameNoReplace("src", name),
			"Remove":               d.Remove(name),
			"RemoveIf":             removeIf,
			"WriteDurable":         d.WriteDurable(name, nil, 0o600),
			"RemoveDurable":        d.RemoveDurable(name),
			"Mkdir":                d.Mkdir(name, 0o700),
			"Lock":                 lock,
		} {
			if err != ErrInvalidName {
				t.Errorf("%s with %q returned %v", op, name, err)
			}
		}
	}
}
