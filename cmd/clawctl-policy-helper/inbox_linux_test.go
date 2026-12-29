//go:build unix

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// A handoff to our own uid and gid leaves the owner unchanged. Watch the
// parent for the chmod from Mkdir and the separate chown. Watching opens
// too keeps the kernel from coalescing the two attribute changes.
func TestMacInboxChown(t *testing.T) {
	f := installRoot(t, "darwin")
	inbox := filepath.Dir(f.inbox)
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	must(t, err)
	defer unix.Close(fd)
	_, err = unix.InotifyAddWatch(fd, filepath.Dir(inbox), unix.IN_OPEN|unix.IN_ATTRIB)
	must(t, err)
	for _, want := range []int{2, 0} {
		f.install()
		changes := 0
		var buf [8192]byte
		for {
			n, err := unix.Read(fd, buf[:])
			if errors.Is(err, unix.EAGAIN) {
				break
			}
			must(t, err)
			for events := buf[:n]; len(events) > 0; {
				mask := binary.NativeEndian.Uint32(events[4:])
				end := unix.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(events[12:]))
				name := bytes.TrimRight(events[unix.SizeofInotifyEvent:end], "\x00")
				if mask&unix.IN_ATTRIB != 0 && string(name) == filepath.Base(inbox) {
					changes++
				}
				events = events[end:]
			}
		}
		same(t, changes, want)
	}
}
