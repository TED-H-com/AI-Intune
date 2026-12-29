//go:build unix

package main

import (
	"os"
	"slices"
	"testing"
	"time"
)

func (f *fixture) crashLostEdit(op, stop string, edited []byte) []byte {
	f.t.Helper()
	deny, openPoint := "new", "journal2"
	if op == "delete" {
		deny, openPoint = "", "journal1"
	}
	next := f.deliver(2, deny)
	f.editOnCommit(openPoint, edited, func(point string, n int) error {
		// An outer delete has no temp or journal2 event.
		if f.count("lost_edit_journal") != 0 && point == stop {
			return os.ErrClosed
		}
		return nil
	})
	f.command(1, "", "", "run")
	f.hook = nil
	same(f.t, f.events[len(f.events)-1], stop)
	return next.files[claude]
}

func lostEditCrashes(t *testing.T) {
	points := []string{
		"lost_edit_journal", "lost_edit_kept", "journal1", "temp", "journal2",
		"admitted", "commit", "committed", "flushed", "recorded", "journal_removed",
	}
	for _, op := range []string{"replace", "delete"} {
		for i, point := range points {
			t.Run(op+"/"+point, func(t *testing.T) {
				f := linux(t)
				old := f.initial()
				before := f.load()
				edited := []byte(`{"deniedMcpServers":[]}`)
				want := f.crashLostEdit(op, point, edited)
				start := slices.Index(f.events, "lost_edit_journal")
				same(t, f.events[start:], points[:i+1])
				if i >= slices.Index(points, "committed") {
					want = edited
				}
				f.check(f.target(claude), want)
				version := f.snapshot(claude).Version(f.read(f.key))
				if point == "journal_removed" {
					f.check(f.log, nil)
				} else {
					j := f.journal()
					same(t, j.LostEdit, true)
					same(t, j.RAfter, before.record(claude))
					same(t, j.BackupsNext, 2)
					wantOp := op
					if op == "delete" && i >= slices.Index(points, "journal1") {
						wantOp = "create"
					}
					same(t, j.Op, wantOp)
				}
				var kept []byte
				if point != "lost_edit_journal" {
					kept = edited
				}
				f.check(f.slot(claude, 1), kept)
				f.disable()
				f.run("disabled")
				records := 1
				if point == "journal_removed" {
					records = 0
				}
				same(t, f.count("recovery_recorded"), records)
				f.clean(claude)
				after := f.load()
				same(t, encode(t, after.record(claude)), encode(t, before.record(claude)))
				same(t, after.next(claude), 2)
				f.check(f.slot(claude, 0), old.files[claude])
				f.check(f.slot(claude, 1), kept)
				f.check(f.target(claude), want)
				same(t, f.snapshot(claude).Version(f.read(f.key)), version)
			})
		}
	}
}

func TestPutBackAdmission(t *testing.T) {
	for _, change := range []string{"expiry", "inbox"} {
		t.Run(change, func(t *testing.T) {
			f := linux(t)
			f.initial()
			before := f.load()
			next := f.deliver(2, "new")
			edited := []byte(`{"deniedMcpServers":[]}`)
			checkRecord := func() {
				t.Helper()
				s := f.load()
				same(t, s.record(claude), before.record(claude))
				same(t, s.next(claude), 2)
			}
			f.editOnCommit("journal2", edited, func(point string, n int) error {
				switch {
				case point == "lost_edit_kept":
					if change == "expiry" {
						f.now = f.now.Add(time.Hour + time.Second)
					} else {
						f.deliver(3, "newer")
					}
				case point == "recorded" && n == 1:
					same(t, f.count("journal2"), 2)
					same(t, f.count("committed"), 1)
					checkRecord()
					same(t, f.journal().LostEdit, true)
				case point == "bundle_stored" && n == 2:
					same(t, f.count("journal_removed"), 1)
					checkRecord()
				}
				if f.count("committed") > 0 {
					f.check(f.target(claude), next.files[claude])
				}
				return nil
			})
			if change == "expiry" {
				f.run("partial", "concurrent_change", "out_of_date")
				checkRecord()
			} else {
				status := f.run("partial", "takeover_required", "applied")
				same(t, status.IssueRevision, int64(3))
				same(t, f.count("bundle_stored"), 2)
				s := f.load()
				same(t, s.next(claude) >= 2, true)
			}
			same(t, f.count("lost_edit_kept"), 1)
			f.check(f.target(claude), next.files[claude])
			f.check(f.slot(claude, 1), edited)
			f.clean(claude)
		})
	}
}

func TestLostEditBackupFailure(t *testing.T) {
	f := linux(t)
	f.initial()
	before := f.load()
	next := f.deliver(2, "new")
	f.editOnCommit("journal2", []byte(`{"edit":1}`), func(point string, n int) error {
		if point == "lost_edit_journal" {
			must(t, os.Mkdir(f.slot(claude, 1)+".new", 0o700))
		}
		if point == "recorded" && n == 1 {
			same(t, f.journal().LostEdit, true)
		}
		return nil
	})
	f.run("partial", "write_failed", "applied")
	same(t, f.count("lost_edit_kept"), 0)
	same(t, f.count("recorded"), 2)
	same(t, f.count("journal_removed"), 2)
	f.clean(claude)
	f.check(f.target(claude), next.files[claude])
	f.check(f.slot(claude, 1), nil)
	after := f.load()
	same(t, after.record(claude), before.record(claude))
	same(t, after.next(claude), 2)
}
