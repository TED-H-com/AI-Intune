//go:build unix

package safefile

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCreateFileFailure(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	d := openDir(t, fs, nil, Rule{})
	path := filepath.Join(root, "file")
	calls := 0
	fs.afterCreate = func() error {
		calls++
		checkContent(t, path, "")
		return unix.EIO
	}
	if id, err := d.CreateFile("file", []byte("new"), 0o644); id != "" || err != unix.EIO {
		t.Fatalf("failed create returned %q, %v", id, err)
	}
	checkMissing(t, path)
	put(t, path, "original")
	if _, err := d.CreateFile("file", []byte("new"), 0o644); err != ErrExist {
		t.Fatalf("existing file returned %v", err)
	}
	checkContent(t, path, "original")
	if calls != 1 {
		t.Fatalf("afterCreate called %d times", calls)
	}
}

func TestFinishLink(t *testing.T) {
	root := testRoot(t)
	fs := Rooted(root)
	d := openDir(t, fs, nil, Rule{})
	path := func(name string) string { return filepath.Join(root, name) }
	create := func(name string) string {
		t.Helper()
		id, err := d.CreateFile(name, []byte(name), 0o600)
		must(t, err)
		return id
	}
	id := create("from")
	must(t, os.Link(path("from"), path("to")))
	create("other")
	must(t, os.Link(path("other"), path("alias")))
	must(t, os.Symlink("from", path("symlink")))
	single := create("single")
	triple := create("triple")
	must(t, os.Link(path("triple"), path("second")))
	must(t, os.Link(path("triple"), path("third")))
	for _, tc := range []struct {
		name, from, to, expected string
		wantErr                  error
	}{
		{"from absent", "missing", "to", id, nil},
		{"to absent", "from", "missing", id, nil},
		{"different inodes", "from", "other", id, nil},
		{"identity mismatch", "from", "to", single, nil},
		{"empty identity", "from", "to", "", nil},
		{"one link", "single", "single", single, nil},
		{"three links", "triple", "second", triple, nil},
		{"from symlink", "symlink", "to", id, nil},
		{"to symlink", "from", "symlink", id, nil},
		{"untrusted", "from", "to", id, nil},
		{"invalid from", "..", "to", id, ErrInvalidName},
		{"invalid to", "from", "a/b", id, ErrInvalidName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "untrusted" {
				simulateOwners(t, fs, map[string]uint32{path("from"): fs.trusted + 1})
				defer func() { fs.owner = nil }()
			}
			before, err := os.ReadDir(root)
			must(t, err)
			if done, err := d.FinishLink(tc.from, tc.to, tc.expected); done || err != tc.wantErr {
				t.Fatalf("FinishLink returned %t, %v", done, err)
			}
			for _, entry := range before {
				_, err := os.Lstat(path(entry.Name()))
				must(t, err)
			}
		})
	}
	done, err := d.FinishLink("from", "to", id)
	must(t, err)
	if !done {
		t.Fatal("link pair left unfinished")
	}
	checkMissing(t, path("from"))
	checkContent(t, path("to"), "from")
	if st := stat(t, path("to")); st.Nlink != 1 || identity(&st) != id {
		t.Fatal("unexpected link count or identity")
	}
}
