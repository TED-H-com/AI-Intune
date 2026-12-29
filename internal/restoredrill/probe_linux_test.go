package restoredrill

import (
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestBackupProbeDoesNotOpenFiles(t *testing.T) {
	dir := t.TempDir()
	r := Runner{BackupsDir: dir}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	now := time.Now()
	for i, name := range []string{"clawctl-older.sqlite", "clawctl-newest.sqlite"} {
		path := testBackup(t, dir, name, 1, now.Add(time.Duration(i)*time.Second))
		if _, err := unix.InotifyAddWatch(fd, path, unix.IN_OPEN); err != nil {
			t.Fatal(err)
		}
	}
	if !r.HasBackup() {
		t.Fatal("backup was not detected")
	}
	var buf [4096]byte
	if n, err := unix.Read(fd, buf[:]); !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("probe opened a backup: %d bytes of open events, %v", n, err)
	}
	if _, err := r.Preview(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n, err := unix.Read(fd, buf[:]); err != nil || n == 0 {
		t.Fatalf("preview open was not detected: %d bytes, %v", n, err)
	}
}
