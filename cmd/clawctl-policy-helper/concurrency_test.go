//go:build unix

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

func TestAdmission(t *testing.T) {
	for _, kind := range []string{"rename", "rewrite", "foreign scratch"} {
		t.Run(kind, func(t *testing.T) {
			f := linux(t)
			a := f.initial()
			before := f.load()
			f.deliver(2, "new")
			name := f.target(claude)
			other := []byte(`{"edit":1}`)
			var scratch string
			f.hook = func(point string, n int) error {
				if point == "journal2" && n == 1 {
					if kind == "rename" {
						other = a.files[claude]
						f.swap(name, other)
					} else {
						f.put(name, other)
					}
					if kind == "foreign scratch" {
						scratch = filepath.Join(filepath.Dir(name), f.journal().Temp)
						f.swap(scratch, []byte("foreign"))
					}
				}
				return nil
			}
			s := f.run("partial", "concurrent_change", "applied")
			f.check(name, other)
			after := f.load()
			same(t, after.record(claude), before.record(claude))
			same(t, after.next(claude), 0)
			file := f.snapshot(claude)
			same(t, file.Identity == before.record(claude).Identity, kind != "rename")
			same(t, s.Files[0].Version, file.Version(f.read(f.key)))
			if kind == "foreign scratch" {
				f.check(scratch, []byte("foreign"))
				f.check(f.log, nil)
			} else {
				f.clean(claude)
			}
		})
	}
}

// Admission refuses a file that appears before it. The no-replace rename
// refuses one that appears after it.
func TestExclusiveCreate(t *testing.T) {
	for _, when := range []string{"journal2", "admitted"} {
		t.Run(when, func(t *testing.T) {
			f := linux(t)
			f.deliver(1, "old")
			other := []byte(`{"edit":true}`)
			f.hook = func(point string, n int) error {
				if point == when && n == 1 {
					f.put(f.target(claude), other)
				}
				return nil
			}
			s := f.run("partial", "concurrent_change", "applied")
			same(t, s.Files[0].Authority, "")
			// The role file is admitted in both cases.
			same(t, f.count("admitted"), map[string]int{"journal2": 1, "admitted": 2}[when])
			f.check(f.target(claude), other)
			f.clean(claude)
		})
	}
}

func TestTemporaryName(t *testing.T) {
	for _, when := range []string{"preexisting", "journal1", "afterCreate"} {
		t.Run(when, func(t *testing.T) {
			f := linux(t)
			old := f.initial()
			before := f.load()
			next := f.deliver(2, "new")
			// Allow the role to be adopted without a second transaction.
			f.swap(f.target(roleID), next.files[roleID])
			f.e.random = bytes.NewReader(make([]byte, 8))
			target := f.target(claude)
			temp := filepath.Join(filepath.Dir(target), "."+filepath.Base(target)+".clawctl-0000000000000000")
			foreign := []byte("foreign")
			switch when {
			case "preexisting":
				f.put(temp, foreign)
			case "journal1":
				f.hook = func(point string, n int) error {
					if point == "journal1" {
						f.put(temp, foreign)
					}
					return nil
				}
			case "afterCreate":
				f.setFSHook("afterCreate", func() error {
					f.check(temp, []byte{})
					return os.ErrClosed
				})
			}
			f.run("partial", "write_failed", "adopted")
			if when == "preexisting" {
				same(t, f.count("journal1"), 0)
			} else {
				same(t, f.count("journal1"), 1)
			}
			same(t, f.count("temp"), 0)
			if when == "afterCreate" {
				f.clean(claude)
			} else {
				f.check(temp, foreign)
			}
			f.check(f.log, nil)
			f.check(target, old.files[claude])
			after := f.load()
			same(t, after.record(claude), before.record(claude))
			same(t, after.next(claude), 0)
		})
	}
}

func TestInboxAdmission(t *testing.T) {
	f := linux(t)
	f.initial()
	f.deliver(2, "old2")
	newer := f.issue(3, role("new"), "managed")
	var commits [][]byte
	f.hook = func(point string, n int) error {
		if point == "temp" && n == 1 {
			f.swap(f.inbox, newer.raw)
		}
		if point == "committed" {
			commits = append(commits, f.read(f.target(claude)))
		}
		return nil
	}
	s := f.run("applied", "applied", "applied")
	same(t, s.IssueRevision, int64(3))
	same(t, len(commits), 2)
	for _, b := range commits {
		if !bytes.Equal(b, newer.files[claude]) {
			t.Fatal("superseded target committed")
		}
	}
	for _, id := range ids {
		f.check(f.target(id), newer.files[id])
		f.clean(id)
	}
}

func TestRestartBudget(t *testing.T) {
	f := linux(t)
	a := f.initial()
	f.deliver(2, "new")
	f.hook = func(point string, n int) error {
		if point == "temp" {
			if n > 3 {
				t.Fatal("restart budget exceeded")
			}
			b := f.issue(int64(n+2), role("new"+strconv.Itoa(n)), "managed")
			f.swap(f.inbox, b.raw)
		}
		return nil
	}
	s := f.run("partial", "out_of_date", "out_of_date")
	same(t, f.count("temp"), 3)
	same(t, f.count("committed"), 0)
	same(t, s.IssueRevision, int64(5))
	for _, id := range ids {
		f.check(f.target(id), a.files[id])
		f.clean(id)
	}
}

func TestRepeatOnce(t *testing.T) {
	f := linux(t)
	f.deliver(1, "old")
	newer := f.issue(2, role("new"), "managed")
	latest := f.issue(3, role("latest"), "managed")
	f.hook = func(point string, n int) error {
		if point == "journal_removed" {
			switch n {
			case 2:
				f.swap(f.inbox, newer.raw)
			case 4:
				f.swap(f.inbox, latest.raw)
			}
		}
		return nil
	}
	s := f.run("applied", "applied", "applied")
	same(t, s.IssueRevision, int64(2))
	same(t, f.count("committed"), 4)
	for _, id := range ids {
		f.check(f.target(id), newer.files[id])
	}
}

func TestAdmissionExpiry(t *testing.T) {
	f := linux(t)
	a := f.initial()
	f.deliver(2, "new")
	f.hook = func(point string, n int) error {
		if point == "temp" {
			f.now = f.now.Add(time.Hour + time.Second)
		}
		return nil
	}
	f.run("partial", "out_of_date", "out_of_date")
	same(t, f.count("temp"), 1)
	same(t, f.count("committed"), 0)
	for _, id := range ids {
		f.check(f.target(id), a.files[id])
		f.clean(id)
	}
}

func TestPostCommit(t *testing.T) {
	for _, kind := range []string{"foreign", "rewrite", "reread"} {
		t.Run(kind, func(t *testing.T) {
			f := linux(t)
			f.initial()
			before := f.load()
			a := f.deliver(2, "new")
			name := f.target(claude)
			want := a.files[claude]
			var writer *os.File
			f.hook = func(point string, n int) error {
				if point == "admitted" && n == 1 && kind == "reread" {
					var err error
					writer, err = os.OpenFile(name, os.O_WRONLY, 0)
					must(t, err)
				}
				if point == "flushed" && n == 1 {
					switch kind {
					case "foreign":
						f.swap(name, want)
					case "rewrite":
						want = []byte("{}")
						f.put(name, want)
					case "reread":
						must(t, writer.Truncate(safefile.MaxBytes+1))
						must(t, writer.Close())
					}
				}
				return nil
			}
			f.run("partial", "concurrent_change", "applied")
			s := f.load()
			same(t, s.record(claude), before.record(claude))
			same(t, s.next(claude), 1)
			f.check(name, want)
			f.clean(claude)
		})
	}
}

// Keep a writer open across the outer commit so the edit lands on the
// original inode even after the target name has changed.
func (f *fixture) editOnCommit(openPoint string, edited []byte, hook func(string, int) error) {
	var writer *os.File
	f.hook = func(point string, n int) error {
		switch {
		case point == openPoint && n == 1:
			var err error
			writer, err = os.OpenFile(f.target(claude), os.O_WRONLY, 0)
			must(f.t, err)
		case point == "committed" && n == 1:
			_, err := writer.WriteAt(edited, 0)
			must(f.t, err)
			must(f.t, writer.Truncate(int64(len(edited))))
			must(f.t, writer.Close())
		}
		return hook(point, n)
	}
}

func TestLostEdit(t *testing.T) {
	for _, kind := range []string{"replace", "delete", "foreign", "rewrite", "nested admission", "nested recovery"} {
		t.Run(kind, func(t *testing.T) {
			f := linux(t)
			a := f.initial()
			before := f.load()
			name := f.target(claude)
			edited := []byte(`{"deniedMcpServers":[{"serverName":"edited"}]}`)
			want := edited
			deny, openPoint := "new", "journal2"
			if kind == "delete" {
				deny, openPoint = "", "journal1"
			}
			b := f.deliver(2, deny)
			f.editOnCommit(openPoint, edited, func(point string, n int) error {
				switch {
				case point == "lost_edit_kept":
					switch kind {
					case "foreign":
						want = b.files[claude]
						f.swap(name, want)
					case "rewrite":
						want = []byte(`{"other":true}`)
						f.put(name, want)
					}
				case point == "journal2" && n == 2 && kind == "nested admission":
					want = []byte(`{"concurrent":true}`)
					f.put(name, want)
				case point == "committed" && n == 2 && kind == "nested recovery":
					return os.ErrClosed
				}
				return nil
			})
			if kind == "nested recovery" {
				f.command(1, "", "", "run")
				same(t, f.journal().RAfter, before.record(claude))
				f.hook = nil
				f.disable()
				f.run("disabled")
				same(t, f.count("recovery_recorded"), 1)
			} else {
				second := "applied"
				if kind == "delete" {
					second = "removed"
				}
				s := f.run("partial", "concurrent_change", second)
				same(t, s.Files[0].Version, f.snapshot(claude).Version(f.read(f.key)))
				same(t, f.count("lost_edit_kept"), 1)
				if kind == "foreign" || kind == "rewrite" {
					same(t, f.count("journal1"), 2)
				}
			}
			f.check(name, want)
			f.check(f.slot(claude, 0), a.files[claude])
			f.check(f.slot(claude, 1), edited)
			s := f.load()
			same(t, s.next(claude), 2)
			same(t, s.record(claude), before.record(claude))
			f.clean(claude)
			if kind == "replace" {
				f.hook = nil
				f.run("partial", "takeover_required", "applied")
				f.check(name, edited)
			}
		})
	}
	t.Run("crash", lostEditCrashes)
}

func TestCheckNew(t *testing.T) {
	f := linux(t)
	a := f.initial()
	b := f.deliver(2, "new")
	r := runner{env: f.e, layout: f.layout}
	if !r.configure(f.read(f.config)) {
		t.Fatal("config rejected")
	}
	defer r.dir.Close()
	r.loadState()
	v, err := r.verify(b.raw, false)
	must(t, err)
	p := pass{runner: &r, v: v, token: aipolicy.ContentToken(r.key, b.raw), writeOK: true}
	for _, id := range ids {
		target, _ := aipolicy.TargetByID(aipolicy.FileID(id))
		path, _ := target.Path("linux")
		d, state := r.fs.OpenDir(path[:len(path)-1], safefile.Rule{})
		same(t, state, safefile.OK)
		defer d.Close()
		file := targetFile{pass: &p, id: id, mode: target.Mode, parent: d, name: path[len(path)-1]}
		leaf := file.inspect()
		defer leaf.Close()
		t.Run(id+"/too_large", func(t *testing.T) {
			state := f.read(f.state)
			oversized := append(bytes.Clone(b.files[id]), bytes.Repeat([]byte(" "), safefile.MaxBytes+1-len(b.files[id]))...)
			for _, op := range []string{"create", "replace"} {
				var original *safefile.File
				var before *fileRecord
				if op == "replace" {
					original, before = leaf, r.state.record(id)
				}
				f.events = nil
				result, err := file.write(original, op, oversized, before, nil)
				must(t, err)
				same(t, result, "too_large")
				same(t, len(f.events), 0)
				same(t, encode(t, r.state), state)
				f.check(f.state, state)
				f.check(f.slot(id, 0), nil)
				f.check(f.target(id), a.files[id])
				f.clean(id)
			}
		})
		for _, invalid := range [][]byte{[]byte("{"), []byte("{}"), a.files[id]} {
			f.events = nil
			result, err := file.write(leaf, "replace", invalid, r.state.record(id), nil)
			must(t, err)
			same(t, result, "write_failed")
			same(t, len(f.events), 0)
			f.check(f.slot(id, 0), nil)
			f.check(f.target(id), a.files[id])
			f.clean(id)
		}
	}
}
