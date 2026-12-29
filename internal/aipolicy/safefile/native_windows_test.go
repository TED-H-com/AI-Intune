//go:build windows

package safefile

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestNativePath(t *testing.T) {
	root := t.TempDir()
	fs := Rooted(root)
	for _, tc := range []struct {
		path Path
		want string
	}{
		{Path{"ProgramData"}, root + `\ProgramData`},
		{Path{"ProgramData", "a", "b"}, root + `\ProgramData\a\b`},
		{Path{"ProgramFiles", "clawctl", "helper.exe.old"}, root + `\ProgramFiles\clawctl\helper.exe.old`},
	} {
		if got, ok := fs.NativePath(tc.path); !ok || got != tc.want {
			t.Errorf("NativePath(%q) = %q, %t, want %q", tc.path, got, ok, tc.want)
		}
	}
	for _, p := range []Path{
		nil, {"Windows"}, {"programdata"}, {"ProgramData", ""}, {"ProgramData", ".."},
		{"ProgramFiles", `a\b`}, {"ProgramFiles", "a/b"}, {"ProgramFiles", "a:b"},
	} {
		if _, ok := fs.NativePath(p); ok {
			t.Errorf("accepted invalid path %q", p)
		}
	}
}

func TestMoveAside(t *testing.T) {
	d, path := writeDir(t)
	if err := d.MoveAside("..", "old"); err != ErrInvalidName {
		t.Fatalf("invalid source returned %v", err)
	}
	if err := d.MoveAside("file", "a/b"); err != ErrInvalidName {
		t.Fatalf("invalid destination returned %v", err)
	}
	if err := d.MoveAside("missing", "old"); err != ErrNotExist {
		t.Fatalf("missing source returned %v", err)
	}
	id := createFile(t, d, "file", contents)
	old := createFile(t, d, "old", "taken")
	if err := d.MoveAside("file", "old"); err != ErrExist {
		t.Fatalf("taken destination returned %v", err)
	}
	checkFile(t, d, "file", contents, id)
	checkFile(t, d, "old", "taken", old)
	h := openHandle(t, filepath.Join(path, "file"), windows.GENERIC_READ, windows.FILE_SHARE_READ, 0)
	defer windows.CloseHandle(h)
	if err := d.MoveAside("file", "free"); err != ErrBusy {
		t.Fatalf("busy source returned %v", err)
	}
}

func TestMoveAsideHelperProcess(t *testing.T) {
	if os.Getenv("CLAWCTL_MOVE_ASIDE_CHILD") != "1" {
		return
	}
	_, err := os.Stdout.WriteString("ready")
	must(t, err)
	_, err = io.Copy(io.Discard, os.Stdin)
	must(t, err)
}

func TestMoveAsideRunning(t *testing.T) {
	d, path := writeDir(t)
	self, err := os.Executable()
	must(t, err)
	data, err := os.ReadFile(self)
	must(t, err)
	const name = "helper.exe"
	exe := filepath.Join(path, name)
	must(t, os.WriteFile(exe, data, 0o755))
	cmd := exec.Command(exe, "-test.run=^TestMoveAsideHelperProcess$")
	cmd.Env = append(os.Environ(), "CLAWCTL_MOVE_ASIDE_CHILD=1")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	must(t, err)
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, cmd.Start())
	defer func() {
		in.Close()
		must(t, cmd.Wait())
	}()
	var ready [5]byte
	_, err = io.ReadFull(out, ready[:])
	must(t, err)
	if string(ready[:]) != "ready" {
		t.Fatal("helper process did not start")
	}
	if err := d.Remove(name); err != ErrBusy {
		t.Fatalf("Remove on a running executable returned %v", err)
	}
	must(t, d.MoveAside(name, name+".old"))
	inspectState(t, d, name, Absent)
	info, err := os.Stat(exe + ".old")
	must(t, err)
	if !info.Mode().IsRegular() || info.Size() != int64(len(data)) {
		t.Fatal("moved executable missing or truncated")
	}
}
