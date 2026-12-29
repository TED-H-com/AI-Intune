//go:build unix

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func TestCrashCreate(t *testing.T)  { crashMatrix(t, "create") }
func TestCrashReplace(t *testing.T) { crashMatrix(t, "replace") }
func TestCrashDelete(t *testing.T)  { crashMatrix(t, "delete") }

func crashMatrix(t *testing.T, op string) {
	points := []string{"bundle_stored"}
	if op != "create" {
		points = append(points, "backup")
	}
	points = append(points, "journal1")
	if op != "delete" {
		points = append(points, "temp", "journal2")
	}
	points = append(points, "admitted", "commit", "committed", "flushed", "recorded", "journal_removed")
	for i, point := range points {
		t.Run(point, func(t *testing.T) {
			checkCrash(t, op, points, i, false)
		})
		if point == "committed" || point == "recorded" {
			t.Run(point+"-recovery", func(t *testing.T) {
				checkCrash(t, op, points, i, true)
			})
		}
	}
}

func checkCrash(t *testing.T, op string, points []string, index int, twice bool) {
	f := linux(t)
	id := claude
	var before, after []byte
	next := 0
	switch op {
	case "create":
		after = f.deliver(1, "new").files[id]
	case "replace":
		before = f.initial().files[id]
		after = f.deliver(2, "new").files[id]
		next = 1
	case "delete":
		id = roleID
		f.put(f.target(claude), []byte("{}"))
		before = f.deliver(1, "old").files[id]
		f.run("partial", "takeover_required", "applied")
		f.deliver(2, "")
		next = 1
	}
	old := f.snapshot(id)
	point := points[index]
	f.crash(point)
	same(t, f.events, points[:index+1])
	committed := index >= slices.Index(points, "committed")
	if committed {
		f.check(f.target(id), after)
	} else {
		f.check(f.target(id), before)
	}
	if index >= slices.Index(points, "journal1") && point != "journal_removed" {
		j := f.journal()
		same(t, j.Op, op)
		same(t, j.FileID, id)
		same(t, j.Before, journalBefore{old.Identity, old.Version(f.read(f.key))})
		same(t, j.BackupsNext, next)
		if op != "delete" {
			same(t, j.RAfter.Identity, "")
			same(t, j.TempIdentity != "", index >= slices.Index(points, "journal2"))
			if committed {
				same(t, j.TempIdentity, f.snapshot(id).Identity)
			}
		} else {
			same(t, j.RAfter == nil, true)
			same(t, j.Temp, "")
		}
	} else {
		f.check(f.log, nil)
	}
	if index >= slices.Index(points, "recorded") {
		checkRecord(t, f, id, next, op == "delete")
	}
	if twice {
		f.crash("recovery_recorded")
		same(t, f.events, []string{"recovery_recorded"})
		f.journal()
		checkRecord(t, f, id, next, op == "delete")
	}
	if op == "delete" {
		result := "removed"
		if committed {
			result = "clear"
		}
		f.run("applied", "clear", result)
	} else {
		f.run("applied", "applied", "applied")
	}
	f.check(f.target(id), after)
	f.clean(id)
	checkRecord(t, f, id, next, op == "delete")
	if op != "create" {
		f.check(f.slot(id, 0), before)
		f.check(f.slot(id, 1), nil)
	}
}

func checkRecord(t *testing.T, f *fixture, id string, next int, deleted bool) {
	t.Helper()
	s := f.load()
	rec := s.record(id)
	if deleted {
		same(t, rec == nil, true)
	} else {
		if rec == nil {
			t.Fatal("record missing")
		}
		same(t, rec.Authority, "created")
		same(t, rec.Identity, f.snapshot(id).Identity)
		if rec.Owned == nil {
			t.Fatal("owned is null")
		}
	}
	if s.index(id) == nil {
		t.Fatal("backup index missing")
	}
	same(t, s.next(id), next)
}

func (f *fixture) disable() {
	f.cfg.Enabled = false
	f.put(f.config, encode(f.t, f.cfg))
}

func TestRecoveryDisabled(t *testing.T) {
	f := linux(t)
	a := f.deliver(1, "old")
	f.crash("journal2")
	j := f.journal()
	f.check(filepath.Join(filepath.Dir(f.target(claude)), j.Temp), a.files[claude])
	f.disable()
	s := f.run("disabled")
	same(t, s.IssueRevision, int64(1))
	same(t, s.EnvelopeDigest, a.digest)
	f.check(f.target(claude), nil)
	f.clean(claude)
}

func TestRecoveryForeign(t *testing.T) {
	f := linux(t)
	a := f.deliver(1, "old")
	f.crash("journal2")
	f.put(f.target(claude), a.files[claude])
	foreign := f.snapshot(claude).Identity
	f.disable()
	f.run("disabled")
	same(t, f.count("recovery_recorded"), 0)
	recovered := f.load()
	same(t, recovered.record(claude) == nil, true)
	f.clean(claude)
	same(t, f.snapshot(claude).Identity, foreign)
	f.cfg.Enabled = true
	f.put(f.config, encode(t, f.cfg))
	s := f.run("applied", "adopted", "applied")
	same(t, s.Files[0].Authority, "none")
	same(t, f.count("recovery_recorded"), 0)
	state := f.load()
	same(t, state.record(claude).Identity, foreign)
	same(t, state.record(claude).Authority, "none")
	f.clean(claude)
}

func TestRecoveryUnsafeParent(t *testing.T) {
	f := linux(t)
	old := f.initial()
	next := f.deliver(2, "new")
	f.crash("committed")
	j := f.journal()
	state := f.read(f.state)
	parent := filepath.Dir(f.target(claude))
	must(t, os.Chmod(parent, 0o775))
	f.run("partial", "unsafe_permissions", "out_of_date")
	same(t, len(f.events), 0)
	f.check(f.log, encode(t, j))
	f.check(f.state, state)
	f.check(f.target(claude), next.files[claude])
	f.check(f.target(roleID), old.files[roleID])
	f.check(f.slot(roleID, 0), nil)

	must(t, os.Chmod(parent, 0o755))
	f.run("applied", "applied", "applied")
	same(t, f.count("recovery_recorded"), 1)
	f.clean(claude)
	checkRecord(t, f, claude, 1, false)
	same(t, f.snapshot(claude).Identity, j.TempIdentity)
	f.check(f.target(roleID), next.files[roleID])
}

func TestRecoveryAbsentParent(t *testing.T) {
	for _, op := range []string{"create", "replace", "delete", "lost edit"} {
		t.Run(op, func(t *testing.T) {
			f := linux(t)
			if op != "create" {
				f.initial()
			}
			switch op {
			case "create", "replace":
				f.deliver(2, "new")
				f.crash("journal2")
			case "delete":
				f.deliver(2, "")
				f.crash("committed")
			case "lost edit":
				f.crashLostEdit("replace", "lost_edit_kept", []byte(`{"edit":1}`))
			}
			before := f.load()
			parent := filepath.Dir(f.target(claude))
			must(t, os.RemoveAll(parent))
			f.disable()
			f.run("disabled")
			f.check(f.log, nil)
			f.check(parent, nil)
			after := f.load()
			switch op {
			case "delete":
				same(t, f.count("recovery_recorded"), 1)
				checkRecord(t, f, claude, 1, true)
			case "lost edit":
				same(t, f.count("recovery_recorded"), 1)
				same(t, after.record(claude), before.record(claude))
				same(t, after.next(claude), 2)
			default:
				same(t, f.count("recovery_recorded"), 0)
				same(t, after, before)
			}
		})
	}
}

func TestRecoveryJournal(t *testing.T) {
	t.Run("missing parent", func(t *testing.T) {
		f := linux(t)
		f.deliver(1, "old")
		f.crash("journal1")
		must(t, os.Remove(filepath.Dir(f.target(claude))))
		f.disable()
		f.run("disabled")
		f.check(f.log, nil)
		same(t, len(f.load().Files), 0)
	})
	t.Run("absolute next", func(t *testing.T) {
		f := linux(t)
		f.initial()
		f.deliver(2, "new")
		f.crash("committed")
		j := f.journal()
		j.BackupsNext = 4
		f.put(f.log, encode(t, j))
		f.disable()
		f.run("disabled")
		checkRecord(t, f, claude, 4, false)
		f.clean(claude)
	})
	t.Run("invalid", func(t *testing.T) {
		f := linux(t)
		f.deliver(1, "old")
		f.crash("committed")
		j := f.journal()
		f.disable()
		for _, edit := range []func(*journal){
			func(j *journal) { j.Schema = "" },
			func(j *journal) { j.Txn = "1234567890ABCDEF" },
			func(j *journal) { j.Op = "other" },
			func(j *journal) { j.FileID = string(aipolicy.FileCodexRequirements) },
			func(j *journal) { j.Temp += "/other" },
			func(j *journal) { j.Before.Identity = "other" },
			func(j *journal) { j.Before.Version = "" },
			func(j *journal) { j.Op = "replace" },
			func(j *journal) { j.RAfter.Authority = "other" },
			func(j *journal) { j.RAfter.FileID = roleID },
			func(j *journal) { j.LostEdit = true },
			func(j *journal) { j.LostEdit, j.RAfter = true, nil },
			func(j *journal) { j.BackupsNext = 5 },
			func(j *journal) { j.BackupsNext = -1 },
		} {
			bad := j
			rec := *j.RAfter
			bad.RAfter = &rec
			edit(&bad)
			f.put(f.log, encode(t, bad))
			f.run("disabled")
			f.check(f.log, nil)
			same(t, len(f.load().Files), 0)
			same(t, f.count("recovery_recorded"), 0)
		}
	})
	t.Run("foreign scratch", func(t *testing.T) {
		f := linux(t)
		f.deliver(1, "old")
		f.crash("journal2")
		temp := filepath.Join(filepath.Dir(f.target(claude)), f.journal().Temp)
		f.swap(temp, []byte("foreign"))
		f.disable()
		f.run("disabled")
		f.check(temp, []byte("foreign"))
		f.check(f.log, nil)
	})
}

func TestBackupRotation(t *testing.T) {
	f := linux(t)
	a := f.initial()
	for i := range 6 {
		b := f.deliver(int64(i+2), "new"+strconv.Itoa(i))
		f.run("applied", "applied", "applied")
		s := f.load()
		for _, id := range ids {
			f.check(f.slot(id, i%5), a.files[id])
			same(t, s.next(id), (i+1)%5)
		}
		a = b
	}
	dir := filepath.Dir(f.slot(claude, 0))
	entries, err := os.ReadDir(dir)
	must(t, err)
	same(t, len(entries), 10)
	info, err := os.Stat(dir)
	must(t, err)
	same(t, info.Mode().Perm(), os.FileMode(0o700))
	for _, entry := range entries {
		info, err := entry.Info()
		must(t, err)
		same(t, info.Mode().Perm(), os.FileMode(0o600))
	}
}

func TestBackupFailure(t *testing.T) {
	f := linux(t)
	a := f.initial()
	f.put(f.path(f.layout.StateDir, aipolicy.HelperBackupsName), []byte("file"))
	f.deliver(2, "new")
	f.run("partial", "write_failed", "write_failed")
	same(t, f.count("journal1"), 0)
	for _, id := range ids {
		f.check(f.target(id), a.files[id])
		same(t, f.snapshot(id).State, safefile.Regular)
	}
}
