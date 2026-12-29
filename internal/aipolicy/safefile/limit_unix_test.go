//go:build unix

package safefile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCustomLimit(t *testing.T) {
	const limit = 256 << 10
	root := testRoot(t)
	fs := Rooted(root)
	name := filepath.Join(root, "file")
	data := bytes.Repeat([]byte{0xab}, MaxBytes+1)
	must(t, os.WriteFile(name, data, 0o600))
	f, err := fs.ReadLimit(Path{"file"}, Rule{}, limit)
	must(t, err)
	defer f.Close()
	if f.State != Regular || !bytes.Equal(f.Data, data) {
		t.Fatal("incomplete read with larger limit")
	}
	must(t, os.Truncate(name, limit+1))
	if data, state := f.Reread(); state != TooLarge || data != nil {
		t.Fatal("reread ignored the larger limit")
	}
	d := openDir(t, fs, nil, Rule{})
	checkLarge := func() {
		t.Helper()
		f, err := d.InspectLimit("file", limit)
		must(t, err)
		defer f.Close()
		if f.State != TooLarge || f.Data != nil {
			t.Fatalf("got %s, want too_large", f.State)
		}
	}
	checkLarge()
	must(t, os.Truncate(name, limit))
	fs.owner = func(st *unix.Stat_t) uint32 {
		if st.Mode&unix.S_IFMT == unix.S_IFREG {
			must(t, os.Truncate(name, limit+1))
		}
		return st.Uid
	}
	checkLarge()
}
