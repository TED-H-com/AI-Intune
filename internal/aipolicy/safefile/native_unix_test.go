//go:build unix

package safefile

import "testing"

func TestNativePath(t *testing.T) {
	root := t.TempDir()
	fs := Rooted(root + "/")
	for _, tc := range []struct {
		fs   *FS
		path Path
		want string
	}{
		{System(), nil, "/"},
		{System(), Path{"etc", "clawctl"}, "/etc/clawctl"},
		{fs, nil, root},
		{fs, Path{"Library", "Application Support", "clawctl"}, root + "/Library/Application Support/clawctl"},
	} {
		if got, ok := tc.fs.NativePath(tc.path); !ok || got != tc.want {
			t.Errorf("NativePath(%q) = %q, %t, want %q", tc.path, got, ok, tc.want)
		}
	}
	for _, p := range []Path{{""}, {"."}, {"etc", ".."}, {"a/b"}, {"a\x00b"}} {
		if _, ok := fs.NativePath(p); ok {
			t.Errorf("accepted invalid path %q", p)
		}
	}
	for _, fs := range []*FS{{}, Rooted("relative")} {
		if _, ok := fs.NativePath(Path{"etc"}); ok {
			t.Errorf("accepted the relative root %q", fs.root)
		}
	}
}
