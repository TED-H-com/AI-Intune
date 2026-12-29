//go:build unix

package main

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

// Apply one target so a restart cannot hide the first admission result.
func (f *fixture) applyClaude(a assignment) string {
	f.t.Helper()
	r := runner{env: f.e, layout: f.layout}
	if !r.configure(f.read(f.config)) {
		f.t.Fatal("config rejected")
	}
	defer r.dir.Close()
	r.loadState()
	v, err := r.verify(a.raw, false)
	must(f.t, err)
	p := pass{runner: &r, v: v, token: aipolicy.ContentToken(r.key, a.raw), writeOK: true}
	f.events = nil
	target, _ := aipolicy.TargetByID(aipolicy.FileClaudeSettings)
	status, err := p.apply(target)
	must(f.t, err)
	return status.Result
}

func TestCommitRetry(t *testing.T) {
	for _, op := range []string{"create", "replace", "delete"} {
		t.Run(op, func(t *testing.T) {
			f := linux(t)
			var before []byte
			if op != "create" {
				before = f.initial().files[claude]
			}
			deny, want := "new", "applied"
			if op == "delete" {
				deny, want = "", "removed"
			}
			next := f.deliver(2, deny)
			checks, sleeps := 0, 0
			f.e.now = func() time.Time {
				checks++
				return f.now
			}
			f.e.sleep = func(d time.Duration) {
				same(t, d, 200*time.Millisecond)
				sleeps++
				f.check(f.target(claude), before)
			}
			f.hook = func(point string, n int) error {
				if point == "commit" && n < 5 {
					return safefile.ErrBusy
				}
				return nil
			}
			same(t, f.applyClaude(next), want)
			same(t, checks, 1+5) // verification and five expiry checks in admit
			same(t, sleeps, 4)
			same(t, f.count("commit"), 5)
			same(t, f.count("committed"), 1)
			f.check(f.target(claude), next.files[claude])
			f.clean(claude)
		})
	}
}

func TestCommitBusy(t *testing.T) {
	f := linux(t)
	before := f.initial()
	next := f.deliver(2, "new")
	sleeps := 0
	f.e.sleep = func(d time.Duration) {
		same(t, d, 200*time.Millisecond)
		sleeps++
	}
	f.hook = func(point string, n int) error {
		if point == "commit" {
			return safefile.ErrBusy
		}
		return nil
	}
	same(t, f.applyClaude(next), "write_failed")
	same(t, sleeps, 4)
	same(t, f.count("commit"), 5)
	same(t, f.count("committed"), 0)
	f.check(f.target(claude), before.files[claude])
	f.clean(claude)
}

func TestCommitReadmission(t *testing.T) {
	f := linux(t)
	before := f.initial()
	next := f.deliver(2, "new")
	f.e.sleep = func(d time.Duration) {
		same(t, d, 200*time.Millisecond)
		f.deliver(3, "changed")
	}
	f.hook = func(point string, n int) error {
		if point == "commit" && n == 1 {
			return safefile.ErrBusy
		}
		return nil
	}
	same(t, f.applyClaude(next), "out_of_date")
	same(t, f.count("commit"), 1)
	same(t, f.count("committed"), 0)
	f.check(f.target(claude), before.files[claude])
	f.clean(claude)
}

func TestDeleteByIdentity(t *testing.T) {
	f := linux(t)
	before := f.initial().files[claude]
	revoke := f.deliver(2, "")
	var replacement string
	f.hook = func(point string, n int) error {
		if point == "admitted" {
			f.swap(f.target(claude), before)
			replacement = f.snapshot(claude).Identity
		}
		return nil
	}
	same(t, f.applyClaude(revoke), "concurrent_change")
	same(t, f.count("committed"), 0)
	same(t, f.snapshot(claude).Identity, replacement)
	f.check(f.target(claude), before)
	f.clean(claude)
}
