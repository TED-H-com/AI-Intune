//go:build unix

package main

import (
	"bytes"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"golang.org/x/sys/unix"
)

// Count the actual replacements too, in case two writes both precede
// bundle_stored. Watch both halves of each rename to separate the events.
func TestSingleStateWrite(t *testing.T) {
	f := linux(t)
	f.initial()
	f.deliver(300, "new")
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	must(t, err)
	defer unix.Close(fd)
	_, err = unix.InotifyAddWatch(fd, f.path(f.layout.StateDir), unix.IN_MOVED_FROM|unix.IN_MOVED_TO)
	must(t, err)
	f.crash("bundle_stored")
	var events [4096]byte
	n, err := unix.Read(fd, events[:])
	must(t, err)
	same(t, bytes.Count(events[:n], []byte(aipolicy.HelperStateName+"\x00")), 1)
}
