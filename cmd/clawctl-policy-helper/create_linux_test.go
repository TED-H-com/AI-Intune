//go:build unix

package main

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func checkSingleLink(t *testing.T, f *fixture, id string, data []byte) {
	t.Helper()
	f.clean(claude)
	f.check(f.target(claude), data)
	same(t, f.snapshot(claude).Identity, id)
	var st unix.Stat_t
	must(t, unix.Lstat(f.target(claude), &st))
	same(t, int(st.Nlink), 1)
}

func TestRecoverLinkedCreate(t *testing.T) {
	for _, kind := range []string{"create", "put-back"} {
		t.Run(kind, func(t *testing.T) {
			f := linux(t)
			var before helperState
			var want []byte
			if kind == "create" {
				want = f.deliver(1, "new").files[claude]
				f.crash("admitted")
			} else {
				f.initial()
				before = f.load()
				want = []byte(`{"edited":true}`)
				f.crashLostEdit("delete", "admitted", want)
			}
			j := f.journal()
			same(t, j.Op, "create")
			same(t, j.LostEdit, kind == "put-back")
			name := f.target(claude)
			temp := filepath.Join(filepath.Dir(name), j.Temp)
			must(t, os.Link(temp, name))
			f.disable()
			f.run("disabled")
			same(t, f.count("recovery_recorded"), 1)
			checkSingleLink(t, f, j.TempIdentity, want)
			if kind == "create" {
				checkRecord(t, f, claude, 0, false)
			} else {
				s := f.load()
				same(t, s.record(claude), before.record(claude))
				same(t, s.next(claude), 2)
				f.check(f.slot(claude, 1), want)
			}
		})
	}
}

func TestLostEditRecoveryUntouched(t *testing.T) {
	f := linux(t)
	f.initial()
	before := f.load()
	f.crashLostEdit("replace", "admitted", []byte(`{"edit":1}`))
	name := f.target(claude)
	foreign := []byte(`{"other":true}`)
	f.swap(name, foreign)
	f.disable()

	// Neither inspecting the target nor replacing it is part of recovery.
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	must(t, err)
	defer unix.Close(fd)
	_, err = unix.InotifyAddWatch(fd, name, unix.IN_OPEN|unix.IN_MODIFY|unix.IN_ATTRIB|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF)
	must(t, err)
	f.run("disabled")
	var events [4096]byte
	if _, err := unix.Read(fd, events[:]); err != unix.EAGAIN {
		t.Fatalf("expected no target activity, read returned %v", err)
	}
	f.check(name, foreign)
	f.clean(claude)
	same(t, f.count("recovery_recorded"), 1)
	after := f.load()
	same(t, after.record(claude), before.record(claude))
	same(t, after.next(claude), 2)
}

func TestCreateFallback(t *testing.T) {
	for _, kind := range []string{"EINVAL", "linked", "failed"} {
		t.Run(kind, func(t *testing.T) {
			f := linux(t)
			a := f.deliver(1, "new")
			f.put(f.target(roleID), a.files[roleID])
			var id string
			f.setFSHook("renameat2", func(src int, from string, dst int, to string, flags uint) error {
				id = f.journal().TempIdentity
				switch kind {
				case "EINVAL":
					return unix.EINVAL
				case "linked":
					must(t, unix.Linkat(src, from, dst, to, 0))
				}
				return unix.EIO
			})
			if kind == "failed" {
				f.run("partial", "write_failed", "adopted")
				f.check(f.target(claude), nil)
				f.clean(claude)
				same(t, f.count("committed"), 0)
			} else {
				f.run("applied", "applied", "adopted")
				checkSingleLink(t, f, id, a.files[claude])
				checkRecord(t, f, claude, 0, false)
				same(t, f.count("committed"), 1)
				same(t, f.count("flushed"), 1)
			}
			same(t, id != "", true)
		})
	}
}
