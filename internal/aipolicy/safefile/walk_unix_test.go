//go:build unix

package safefile

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"golang.org/x/sys/unix"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func testRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	must(t, os.Chmod(root, 0o700))
	return root
}

func put(t *testing.T, path, data string) {
	t.Helper()
	must(t, os.WriteFile(path, []byte(data), 0o600))
}

func stat(t *testing.T, path string) unix.Stat_t {
	t.Helper()
	var st unix.Stat_t
	must(t, unix.Stat(path, &st))
	return st
}

func simulateOwners(t *testing.T, fs *FS, owners map[string]uint32) {
	t.Helper()
	byInode := make(map[uint64]uint32)
	for path, uid := range owners {
		byInode[stat(t, path).Ino] = uid
	}
	fs.owner = func(st *unix.Stat_t) uint32 {
		if owner, ok := byInode[st.Ino]; ok {
			return owner
		}
		return st.Uid
	}
}

func openDir(t *testing.T, fs *FS, path Path, r Rule) *Dir {
	t.Helper()
	d, state := fs.OpenDir(path, r)
	if state != OK || d == nil {
		t.Fatalf("OpenDir(%v) returned %s", path, state)
	}
	t.Cleanup(func() { must(t, d.Close()) })
	return d
}

func readState(t *testing.T, fs *FS, path Path, r Rule, want State) *File {
	t.Helper()
	f, err := fs.Read(path, r)
	must(t, err)
	t.Cleanup(func() { must(t, f.Close()) })
	if f.State != want {
		t.Fatalf("Read(%v) returned %s, want %s", path, f.State, want)
	}
	if want != Regular && (f.file != nil || f.Data != nil || f.Identity != "" || f.Size != 0 || f.ChangeTime != 0) {
		t.Fatalf("Read(%v) retained a descriptor or data for %s", path, want)
	}
	return f
}

func TestAllowed(t *testing.T) {
	const trusted, home = 10, 20
	for _, tc := range []struct {
		owner           uint32
		rootOK, inboxOK bool
	}{
		{trusted, true, true},
		{home, false, true},
		{30, false, false},
	} {
		for _, delegated := range []bool{false, true} {
			for _, mode := range []uint32{0o644, 0o664, 0o646, 0o666} {
				want := tc.rootOK
				if delegated {
					want = tc.inboxOK
				}
				if mode != 0o644 {
					want = false
				}
				if Allowed(tc.owner, trusted, home, mode, delegated) != want {
					t.Errorf("owner %d mode %o delegated %t, want %t", tc.owner, mode, delegated, want)
				}
			}
		}
	}
}

func TestRootRule(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "root")
	must(t, os.Mkdir(root, 0o700))
	must(t, os.Chmod(parent, 0o770))
	fs := Rooted(root)
	if fs.trusted != uint32(os.Getuid()) || System().trusted != 0 || System().root != "/" {
		t.Fatal("incorrect file system roots or trusted owners")
	}
	openDir(t, fs, nil, Rule{})
	link := filepath.Join(parent, "link")
	must(t, os.Symlink(root, link))
	for _, path := range []string{link, link + "/"} {
		if d, state := Rooted(path).OpenDir(nil, Rule{}); d != nil || state != Symlink {
			t.Fatalf("symlink root returned %s", state)
		}
	}
	must(t, os.Chmod(root, 0o770))
	if d, state := fs.OpenDir(nil, Rule{}); d != nil || state != UnsafePermissions {
		t.Fatalf("writable root returned %s", state)
	}
	must(t, os.Chmod(root, 0o700))
	simulateOwners(t, fs, map[string]uint32{root: fs.trusted + 1})
	readState(t, fs, Path{"missing"}, Rule{}, UnsafePermissions)
}

func TestWalkSymlinks(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	dir := filepath.Join(root, "a", "b")
	must(t, os.MkdirAll(dir, 0o700))
	target := filepath.Join(dir, "file")
	put(t, target, "readable")
	for index, path := range []Path{
		{"first", "b", "file"},
		{"a", "middle", "file"},
		{"a", "b", "leaf"},
	} {
		link := filepath.Join(root, filepath.Join(path[:index+1]...))
		must(t, os.Symlink(target, link))
		readState(t, fs, path, Rule{}, Symlink)
	}
	// Following a link to a directory would let the entire walk succeed.
	must(t, os.Symlink(dir, filepath.Join(root, "a", "linkdir")))
	readState(t, fs, Path{"a", "linkdir", "file"}, Rule{}, Symlink)
}

func TestWalkPermissions(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	middle := filepath.Join(root, "a", "b")
	must(t, os.MkdirAll(middle, 0o700))
	leaf := filepath.Join(middle, "file")
	put(t, leaf, "data")
	path := Path{"a", "b", "file"}
	must(t, os.Chmod(middle, 0o770))
	readState(t, fs, path, Rule{}, UnsafePermissions)
	must(t, os.Chmod(middle, 0o700))
	must(t, os.Chmod(leaf, 0o602))
	readState(t, fs, path, Rule{}, UnsafePermissions)
	must(t, os.Chmod(leaf, 0o600))
	for _, foreign := range []string{middle, leaf} {
		simulateOwners(t, fs, map[string]uint32{foreign: fs.trusted + 1})
		readState(t, fs, path, Rule{}, UnsafePermissions)
	}
	fs.owner = nil
	readState(t, fs, path, Rule{}, Regular)
	t.Run("unreadable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("uid 0 can read a mode 000 file")
		}
		must(t, os.Chmod(leaf, 0))
		readState(t, fs, path, Rule{}, Unreadable)
	})
}

func TestWalkStates(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	dir := filepath.Join(root, "dir")
	must(t, os.Mkdir(dir, 0o700))
	must(t, unix.Mkfifo(filepath.Join(dir, "fifo"), 0o600))
	leaf := filepath.Join(dir, "file")
	put(t, leaf, "data")
	must(t, os.Link(leaf, filepath.Join(dir, "alias")))
	for _, tc := range []struct {
		path Path
		want State
	}{
		{Path{"dir", "fifo"}, NotRegular},
		{Path{"dir"}, NotRegular},
		{Path{"dir", "file", "child"}, NotRegular},
		{Path{"dir", "file"}, Alias},
		{Path{"dir", "missing"}, Absent},
		{Path{"dir", "missing", "file"}, Absent},
	} {
		readState(t, fs, tc.path, Rule{}, tc.want)
	}
	must(t, os.Chmod(leaf, 0o666))
	readState(t, fs, Path{"dir", "file"}, Rule{}, UnsafePermissions)
}

func TestReadLimit(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	name := filepath.Join(root, "file")
	data := bytes.Repeat([]byte{0xab}, MaxBytes)
	must(t, os.WriteFile(name, data, 0o600))
	f := readState(t, fs, Path{"file"}, Rule{}, Regular)
	if len(f.Data) != 64<<10 || !bytes.Equal(f.Data, data) {
		t.Fatal("incomplete read at the limit")
	}
	must(t, os.WriteFile(name, append(data, 1), 0o600))
	readState(t, fs, Path{"file"}, Rule{}, TooLarge)
	if data, state := f.Reread(); state != TooLarge || data != nil {
		t.Fatalf("reread after growth returned %s and %d bytes", state, len(data))
	}
}

func TestInspectGrowth(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	name := filepath.Join(root, "file")
	put(t, name, "small")
	// Grow the open file between fstat and the first read.
	fs.owner = func(st *unix.Stat_t) uint32 {
		if st.Mode&unix.S_IFMT == unix.S_IFREG {
			must(t, os.Truncate(name, MaxBytes+1))
		}
		return st.Uid
	}
	readState(t, fs, Path{"file"}, Rule{}, TooLarge)
}

func TestRejectExplicitOwner(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	must(t, os.Mkdir(filepath.Join(root, "inbox"), 0o700))
	put(t, filepath.Join(root, "inbox", "bundle"), "bundle")
	for _, home := range []Path{nil, {"inbox"}} {
		rule := Rule{Home: home, Owner: "S-1-5-18"}
		if d, state := fs.OpenDir(Path{"inbox"}, rule); d != nil || state != Unreadable {
			t.Fatalf("OpenDir with explicit owner returned (%v, %s)", d, state)
		}
		readState(t, fs, Path{"inbox", "bundle"}, rule, Unreadable)
	}
}

func TestInboxRule(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	agent := fs.trusted + 1
	path := Path{"h", "u", ".config", "clawctl", "ai-policy", "bundle.json"}
	rule := Rule{Home: Path{"h", "u"}}
	leaf := filepath.Join(root, filepath.Join(path...))
	must(t, os.MkdirAll(filepath.Dir(leaf), 0o700))
	put(t, leaf, "bundle")
	owners := make(map[string]uint32)
	for i := len(rule.Home); i <= len(path); i++ {
		owners[filepath.Join(root, filepath.Join(path[:i]...))] = agent
	}
	simulateOwners(t, fs, owners)
	readState(t, fs, path, rule, Regular)
	readState(t, fs, path, Rule{}, UnsafePermissions)
	readState(t, fs, path, Rule{Home: Path{"h", "v"}}, UnsafePermissions)

	t.Run("above home", func(t *testing.T) {
		above := filepath.Join(root, "h")
		owners[above] = agent
		simulateOwners(t, fs, owners)
		readState(t, fs, path, rule, UnsafePermissions)
		if fs.trusted != 0 {
			// The zero value of homeOwner before Home is not a grant.
			owners[above] = 0
			simulateOwners(t, fs, owners)
			readState(t, fs, path, rule, UnsafePermissions)
		}
		delete(owners, above)
	})
	below := filepath.Join(root, "h", "u", ".config")
	for _, foreign := range []string{below, leaf} {
		owners[foreign] = agent + 1
		simulateOwners(t, fs, owners)
		readState(t, fs, path, rule, UnsafePermissions)
		owners[foreign] = agent
	}
	owners[below] = fs.trusted
	simulateOwners(t, fs, owners)
	readState(t, fs, path, rule, Regular)
	owners[below] = agent
	simulateOwners(t, fs, owners)
	must(t, os.Chmod(below, 0o770))
	readState(t, fs, path, rule, UnsafePermissions)
}

func TestSiblingPaths(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	agent := fs.trusted + 1
	owners := make(map[string]uint32)
	for _, dir := range []string{"x", "y"} {
		leaf := filepath.Join(root, "a", "b", "c", dir, "z")
		must(t, os.MkdirAll(leaf, 0o700))
		owners[leaf] = agent
	}
	simulateOwners(t, fs, owners)
	d := openDir(t, fs, Path{"a", "b", "c"}, Rule{Home: Path{"a", "b", "c", "y", "z"}})
	x, state := d.Sub("x")
	if state != OK {
		t.Fatalf("Sub(x) returned %s", state)
	}
	defer x.Close()
	y, state := d.Sub("y")
	if state != OK {
		t.Fatalf("Sub(y) returned %s", state)
	}
	defer y.Close()
	// x/z is outside Home, so the agent may not own it.
	if z, state := x.Sub("z"); z != nil || state != UnsafePermissions {
		t.Fatalf("a sibling walk changed the rule for x/z: %s", state)
	}
	z, state := y.Sub("z")
	if state != OK {
		t.Fatalf("Home returned %s", state)
	}
	must(t, z.Close())
}

func TestRuleIsCopied(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	home := filepath.Join(root, "h", "u")
	must(t, os.MkdirAll(home, 0o700))
	simulateOwners(t, fs, map[string]uint32{home: fs.trusted + 1})
	rule := Rule{Home: Path{"h", "u"}}
	d := openDir(t, fs, Path{"h"}, rule)
	rule.Home[1] = "v"
	u, state := d.Sub("u")
	if state != OK {
		t.Fatalf("a later change to the caller's rule altered the walk: %s", state)
	}
	must(t, u.Close())
}

func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	must(t, err)
	return len(entries)
}

func TestInspectReleasesDescriptors(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	d := openDir(t, fs, nil, Rule{})
	must(t, unix.Mkfifo(filepath.Join(root, "fifo"), 0o600))
	put(t, filepath.Join(root, "file"), "data")
	must(t, os.Link(filepath.Join(root, "file"), filepath.Join(root, "alias")))
	put(t, filepath.Join(root, "open"), "data")
	must(t, os.Chmod(filepath.Join(root, "open"), 0o666))
	must(t, os.WriteFile(filepath.Join(root, "large"), make([]byte, MaxBytes+1), 0o600))
	before := openDescriptors(t)
	for range 32 {
		for _, name := range []string{"fifo", "alias", "open", "large"} {
			f, err := d.Inspect(name)
			must(t, err)
			if f.State == Regular {
				t.Fatalf("%s inspected as regular", name)
			}
		}
	}
	if after := openDescriptors(t); after > before+8 {
		t.Fatalf("rejected inspections kept %d descriptors", after-before)
	}
}

func TestIdentityAndVersion(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	name := filepath.Join(root, "file")
	put(t, name, "contents")
	f := readState(t, fs, Path{"file"}, Rule{}, Regular)
	st := stat(t, name)
	if f.Identity != fmt.Sprintf("u:%x:%x", st.Dev, st.Ino) ||
		f.ChangeTime != st.Ctim.Sec*1e9+st.Ctim.Nsec || f.Size != st.Size {
		t.Fatal("inspection metadata differs from stat")
	}
	key := bytes.Repeat([]byte{0x5a}, 32)
	if f.Version(key) != aipolicy.Version(key, f.Identity, f.ChangeTime, f.Size, f.Data) {
		t.Fatal("wrong regular version")
	}
	if readState(t, fs, Path{"missing"}, Rule{}, Absent).Version(key) != aipolicy.VersionAbsent {
		t.Fatal("wrong absent version")
	}
	put(t, name, "rewrite")
	if readState(t, fs, Path{"file"}, Rule{}, Regular).Identity != f.Identity {
		t.Fatal("in-place rewrite changed identity")
	}
	other := filepath.Join(root, "other")
	put(t, other, "contents")
	must(t, os.Rename(other, name))
	if readState(t, fs, Path{"file"}, Rule{}, Regular).Identity == f.Identity {
		t.Fatal("replacement kept identity")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("version accepted an unsafe state")
		}
	}()
	(&File{State: Symlink}).Version(key)
}

func TestReread(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	name, other := filepath.Join(root, "file"), filepath.Join(root, "other")
	put(t, name, "old")
	put(t, other, "replacement")
	f := readState(t, fs, Path{"file"}, Rule{}, Regular)
	writer, err := os.OpenFile(name, os.O_WRONLY|os.O_APPEND, 0)
	must(t, err)
	must(t, os.Rename(other, name))
	_, err = writer.WriteString(" appended")
	must(t, err)
	must(t, writer.Close())
	if data, state := f.Reread(); state != Regular || string(data) != "old appended" {
		t.Fatalf("reread lost changes to the inspected file, state %s", state)
	}
	if string(f.Data) != "old" || string(readState(t, fs, Path{"file"}, Rule{}, Regular).Data) != "replacement" {
		t.Fatal("wrong snapshot or replacement")
	}
	d := openDir(t, fs, nil, Rule{})
	closed, err := d.Inspect("file")
	must(t, err)
	must(t, closed.Close())
	if data, state := closed.Reread(); state != Unreadable || data != nil {
		t.Fatalf("reread after close returned %s and %d bytes", state, len(data))
	}
}

// R131: a group-writable folder at or below the home passes only when its
// group is the agent's private group in /etc/passwd and /etc/group.
func TestInboxPrivateGroup(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	agent := fs.trusted + 1
	path := Path{"h", "u", ".config", "clawctl", "ai-policy", "bundle.json"}
	rule := Rule{Home: Path{"h", "u"}, PrivateGroup: true}
	leaf := filepath.Join(root, filepath.Join(path...))
	must(t, os.MkdirAll(filepath.Dir(leaf), 0o700))
	put(t, leaf, "bundle")
	owners := make(map[string]uint32)
	for i := len(rule.Home); i <= len(path); i++ {
		owners[filepath.Join(root, filepath.Join(path[:i]...))] = agent
	}
	simulateOwners(t, fs, owners)
	config := filepath.Join(root, "h", "u", ".config")
	must(t, os.Chmod(config, 0o770))
	gid := stat(t, config).Gid
	etc := filepath.Join(root, "etc")
	must(t, os.Mkdir(etc, 0o755))
	passwdPath, groupPath := filepath.Join(etc, "passwd"), filepath.Join(etc, "group")
	passwd := fmt.Sprintf("# accounts\n\nother:x:%d:%d::/h/v:/bin/sh\nu:x:%d:%d::/h/u:/bin/sh\n", agent+1, gid+1, agent, gid)
	group := fmt.Sprintf("other:x:%d:\nu:x:%d:\n", gid+1, gid)
	files := func(p, g string) {
		t.Helper()
		for path, data := range map[string]string{passwdPath: p, groupPath: g} {
			must(t, os.RemoveAll(path))
			if data != "-" {
				put(t, path, data)
			}
		}
	}
	files(passwd, group)
	if runtime.GOOS != "linux" {
		// The exception is Linux only.
		readState(t, fs, path, rule, UnsafePermissions)
		return
	}
	readState(t, fs, path, rule, Regular)
	readState(t, fs, path, Rule{Home: rule.Home}, UnsafePermissions)

	member := fmt.Sprintf("other:x:%d:\nu:x:%d:u\n", gid+1, gid)
	files(passwd, member)
	readState(t, fs, path, rule, Regular)
	// A second account with the member's name and the agent's uid.
	files(passwd+fmt.Sprintf("u:x:%d:%d::/h/x:/bin/sh\n", agent, gid+2), member)
	readState(t, fs, path, rule, Regular)
	reused := fmt.Sprintf("u:x:%d:%d::/h/x:/bin/sh\n", agent+2, gid+2)

	for name, c := range map[string]struct{ passwd, group string }{
		"second member":     {passwd, fmt.Sprintf("u:x:%d:u,other\n", gid)},
		"member name first": {reused + passwd, member},
		"member name last":  {passwd + reused, member},
		"unknown member":    {passwd, fmt.Sprintf("u:x:%d:nobody\n", gid)},
		"second primary":    {fmt.Sprintf("other:x:%d:%d::/h/v:/bin/sh\nu:x:%d:%d::/h/u:/bin/sh\n", agent+1, gid, agent, gid), group},
		"no primary":        {fmt.Sprintf("u:x:%d:%d::/h/u:/bin/sh\n", agent, gid+1), member},
		"duplicate gid":     {passwd, group + fmt.Sprintf("dup:x:%d:\n", gid)},
		"no group entry":    {passwd, fmt.Sprintf("other:x:%d:\n", gid+1)},
		"short passwd":      {passwd + "bad:x:1:1::/h/b\n", group},
		"short group":       {passwd, group + "bad:x:1\n"},
		"long passwd":       {passwd + "bad:x:1:1::/h/b:/bin/sh:extra\n", group},
		"long group":        {passwd, group + "bad:x:1::extra\n"},
		"non-decimal uid":   {passwd + "bad:x:-1:1::/h/b:/bin/sh\n", group},
		"non-decimal gid":   {passwd, group + "bad:x:0x1:\n"},
		"empty name":        {passwd, group + fmt.Sprintf(":x:%d:\n", gid+2)},
		"compat plus":       {passwd + fmt.Sprintf("+nis:x:%d:%d::/h/w:/bin/sh\n", agent+5, gid+5), group},
		"compat minus":      {passwd, group + "-bad:x:1:\n"},
		"no passwd":         {"-", group},
		"no group":          {passwd, "-"},
		"oversized passwd":  {passwd + strings.Repeat("#", 1<<20+1-len(passwd)), group},
		"oversized group":   {passwd, group + strings.Repeat("#", 1<<20+1-len(group))},
	} {
		t.Run(name, func(t *testing.T) {
			files(c.passwd, c.group)
			readState(t, fs, path, rule, UnsafePermissions)
		})
	}
	files(passwd+strings.Repeat("#", 1<<20-len(passwd)), group)
	readState(t, fs, path, rule, Regular)
	files(passwd, group)
	readState(t, fs, path, rule, Regular)

	t.Run("account files", func(t *testing.T) {
		for _, p := range []string{passwdPath, groupPath} {
			must(t, os.Chmod(p, 0o620))
			readState(t, fs, path, rule, UnsafePermissions)
			must(t, os.Chmod(p, 0o600))
			must(t, os.Rename(p, p+".real"))
			must(t, os.Symlink(p+".real", p))
			readState(t, fs, path, rule, UnsafePermissions)
			must(t, os.Remove(p))
			must(t, os.Rename(p+".real", p))
			must(t, os.Link(p, p+".alias"))
			readState(t, fs, path, rule, UnsafePermissions)
			must(t, os.Remove(p+".alias"))
			if os.Getuid() != 0 {
				must(t, os.Chmod(p, 0))
				readState(t, fs, path, rule, UnsafePermissions)
				must(t, os.Chmod(p, 0o600))
			}
			readState(t, fs, path, rule, Regular)
		}
	})
	t.Run("home", func(t *testing.T) {
		home := filepath.Join(root, "h", "u")
		must(t, os.Chmod(home, 0o770))
		readState(t, fs, path, rule, Regular)
		readState(t, fs, path, Rule{Home: rule.Home}, UnsafePermissions)
		// A home the trusted owner holds keeps the root rule, also with that
		// owner's private group.
		for p := range owners {
			owners[p] = fs.trusted
		}
		simulateOwners(t, fs, owners)
		files(fmt.Sprintf("t:x:%d:%d::/h/u:/bin/sh\n", fs.trusted, gid), fmt.Sprintf("t:x:%d:\n", gid))
		readState(t, fs, path, rule, UnsafePermissions)
		must(t, os.Chmod(home, 0o700))
		readState(t, fs, path, rule, UnsafePermissions)
		for p := range owners {
			owners[p] = agent
		}
		simulateOwners(t, fs, owners)
		files(passwd, group)
		readState(t, fs, path, rule, Regular)
	})
	t.Run("no descriptor", func(t *testing.T) {
		// RemoveIf checks a name, so the exception never applies.
		must(t, os.Chmod(leaf, 0o660))
		d, state := fs.OpenDir(path[:len(path)-1], rule)
		if state != OK {
			t.Fatalf("open inbox: %s", state)
		}
		removed, err := d.RemoveIf(path[len(path)-1], "")
		must(t, d.Close())
		must(t, err)
		if removed {
			t.Fatal("RemoveIf removed a file that only the exception admits")
		}
		readState(t, fs, path, rule, Regular)
		must(t, os.Chmod(leaf, 0o600))
	})
	t.Run("write by other", func(t *testing.T) {
		must(t, os.Chmod(config, 0o772))
		readState(t, fs, path, rule, UnsafePermissions)
		must(t, os.Chmod(config, 0o770))
	})
	t.Run("leaf", func(t *testing.T) {
		must(t, os.Chmod(leaf, 0o660))
		readState(t, fs, path, rule, Regular)
		must(t, os.Chmod(leaf, 0o606))
		readState(t, fs, path, rule, UnsafePermissions)
		must(t, os.Chmod(leaf, 0o600))
	})
	t.Run("access ACL", func(t *testing.T) {
		// With an access ACL the group bits are its mask, which also covers
		// a named user with write.
		must(t, os.Chmod(leaf, 0o660))
		for p, perm := range map[string]uint16{config: 7, leaf: 6} {
			must(t, unix.Setxattr(p, "system.posix_acl_access", accessACL(perm, uint32(os.Getuid())+1), 0))
			readState(t, fs, path, rule, UnsafePermissions)
			must(t, unix.Removexattr(p, "system.posix_acl_access"))
			readState(t, fs, path, rule, Regular)
		}
		must(t, os.Chmod(leaf, 0o600))
	})
	t.Run("other owners", func(t *testing.T) {
		for _, owner := range []uint32{agent + 1, fs.trusted} {
			owners[config] = owner
			simulateOwners(t, fs, owners)
			readState(t, fs, path, rule, UnsafePermissions)
			// Also when the group is that owner's own private group.
			files(fmt.Sprintf("o:x:%d:%d::/h/o:/bin/sh\nu:x:%d:%d::/h/u:/bin/sh\n", owner, gid, agent, gid+1), fmt.Sprintf("o:x:%d:\n", gid))
			readState(t, fs, path, rule, UnsafePermissions)
			files(passwd, group)
		}
		owners[config] = agent
		simulateOwners(t, fs, owners)
		readState(t, fs, path, rule, Regular)
	})
	t.Run("above home", func(t *testing.T) {
		above := filepath.Join(root, "h")
		must(t, os.Chmod(above, 0o770))
		readState(t, fs, path, rule, UnsafePermissions)
		owners[above] = agent
		simulateOwners(t, fs, owners)
		readState(t, fs, path, rule, UnsafePermissions)
		// Above the home only the root rule applies, even for a group that
		// is uid 0's private group.
		must(t, os.Chmod(config, 0o700))
		owners[above] = 0
		simulateOwners(t, fs, owners)
		files(fmt.Sprintf("root:x:0:%d::/root:/bin/sh\nu:x:%d:%d::/h/u:/bin/sh\n", gid, agent, gid+1), fmt.Sprintf("root:x:%d:\n", gid))
		readState(t, fs, path, rule, UnsafePermissions)
		delete(owners, above)
		simulateOwners(t, fs, owners)
		must(t, os.Chmod(above, 0o700))
		readState(t, fs, path, rule, Regular)
		must(t, os.Chmod(config, 0o770))
		files(passwd, group)
	})
	readState(t, fs, path, rule, Regular)
}

// accessACL encodes a POSIX access ACL (xattr version 2) that gives the
// owner, the owning group, the mask and the named user perm, and other none.
func accessACL(perm uint16, user uint32) []byte {
	const undefined = ^uint32(0)
	b := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range []struct {
		tag uint16
		id  uint32
	}{{0x01, undefined}, {0x02, user}, {0x04, undefined}, {0x10, undefined}, {0x20, undefined}} {
		p := perm
		if e.tag == 0x20 {
			p = 0
		}
		b = binary.LittleEndian.AppendUint16(b, e.tag)
		b = binary.LittleEndian.AppendUint16(b, p)
		b = binary.LittleEndian.AppendUint32(b, e.id)
	}
	return b
}
