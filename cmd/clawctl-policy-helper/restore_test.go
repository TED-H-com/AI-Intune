//go:build unix

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"golang.org/x/sys/unix"
)

func (f *fixture) grantPath() string {
	return filepath.Join(filepath.Dir(f.inbox), aipolicy.InboxGrantName)
}

func (f *fixture) grant(id, op string) aipolicy.RestoreGrant {
	f.t.Helper()
	v, err := aipolicy.OpenBundle(f.read(f.inbox), f.priv.Public().(ed25519.PublicKey))
	must(f.t, err)
	must(f.t, aipolicy.CheckBundle(&v, f.cfg.MachineID, aipolicy.Watermark{}, f.now))
	digest := aipolicy.ClaudeTarget(v.Role).Digest()
	if id == roleID {
		b, err := aipolicy.RoleFileBytes(v)
		must(f.t, err)
		digest = aipolicy.Digest(b)
	}
	return aipolicy.RestoreGrant{
		Schema: aipolicy.RestoreGrantSchema, KeyID: f.cfg.KeyID, MachineID: f.cfg.MachineID,
		JobID: "t1", RestoreID: "t2", FileID: aipolicy.FileID(id), Operation: op,
		Precondition: f.snapshot(id).Version(f.read(f.key)), TargetDigest: digest,
		IssueRevision: v.Envelope.IssueRevision, RoleDigest: v.Envelope.RoleDigest,
		IssuedAt: aipolicy.FormatTime(f.now), ExpiresAt: aipolicy.FormatTime(f.now.Add(3 * time.Minute)),
	}
}

func (f *fixture) sendGrant(g aipolicy.RestoreGrant) {
	f.t.Helper()
	g.TupleDigest = g.Tuple().Digest()
	raw, err := aipolicy.SignRestoreGrant(f.priv, g)
	must(f.t, err)
	f.put(f.grantPath(), raw)
}

func (f *fixture) result(id, outcome, version string) {
	f.t.Helper()
	path := f.path(f.layout.StatusDir, aipolicy.HelperRestoreName)
	f.mode(path, 0o644)
	var result aipolicy.RestoreResult
	must(f.t, aipolicy.DecodeStrict(f.read(path), &result))
	must(f.t, aipolicy.ValidateRestoreResult(result))
	same(f.t, result, aipolicy.RestoreResult{Schema: aipolicy.RestoreResultSchema, JobID: id, Outcome: outcome, VersionAfter: version})
	s := f.load()
	job := s.job(id)
	if slices.Contains(aipolicy.RestoreTransientOutcomes, outcome) {
		same(f.t, job == nil, true)
	} else {
		if job == nil {
			f.t.Fatal("missing job record")
		}
		same(f.t, job.result(), result)
	}
}

func TestRestoreOperations(t *testing.T) {
	for _, tc := range []struct{ op, before, after string }{
		{"restore", "created", "created"}, {"restore", "taken_over", "taken_over"},
		{"takeover", "", "taken_over"}, {"takeover", "none", "taken_over"},
		{"recreate", "taken_over", "created"},
	} {
		t.Run(tc.op+"/"+tc.before, func(t *testing.T) {
			t.Parallel()
			f := linux(t)
			a := f.initial()
			name := f.target(claude)
			s := f.load()
			if tc.before == "" {
				s.setRecord(claude, nil)
			} else {
				s.record(claude).Authority = tc.before
			}
			f.put(f.state, encode(t, s))
			admin := []byte(`{"personal":42,"deniedMcpServers":[]}`)
			if tc.op == "recreate" {
				must(t, os.Remove(name))
			} else {
				f.put(name, admin)
			}
			f.sendGrant(f.grant(claude, tc.op))
			status := f.run("applied", "applied", "applied")
			same(t, f.count("committed"), 1)
			same(t, status.Files[0].Authority, tc.after)
			leaf := f.snapshot(claude)
			f.result("t1", "restored", leaf.Version(f.read(f.key)))
			s = f.load()
			rec := s.record(claude)
			same(t, rec.Authority, tc.after)
			same(t, rec.Identity, leaf.Identity)
			same(t, rec.Owned, aipolicy.ClaudeTarget(role("old")).Keys)
			same(t, rec.ProjectionDigest, aipolicy.ClaudeTarget(role("old")).Digest())
			if tc.op == "recreate" {
				f.check(name, a.files[claude])
			} else {
				f.check(f.slot(claude, 0), admin)
				f.check(name, bytes.Replace(a.files[claude], []byte("{\n"), []byte("{\n  \"personal\": 42,\n"), 1))
			}
			must(t, os.Remove(f.grantPath()))
			f.run("applied", "applied", "applied")
			same(t, f.count("committed"), 0)
		})
	}
}

func TestRestoreReplay(t *testing.T) {
	f := linux(t)
	a := f.initial()
	name := f.target(roleID)
	f.put(name, bytes.TrimSpace(a.files[roleID]))
	g := f.grant(roleID, "restore")
	f.sendGrant(g)
	f.run("applied", "applied", "applied")
	f.check(name, a.files[roleID])
	version := f.snapshot(roleID).Version(f.read(f.key))
	f.result("t1", "restored", version)
	before := f.read(f.state)
	f.put(name, []byte("{}"))
	f.put(f.path(f.layout.StatusDir, aipolicy.HelperRestoreName), nil)
	for _, elapsed := range []time.Duration{0, 3 * time.Minute} {
		f.now = f.now.Add(elapsed)
		f.run("partial", "applied", "drifted")
		f.result("t1", "restored", version)
		f.check(f.state, before)
		f.check(name, []byte("{}"))
		same(t, f.count("journal1"), 0)
	}
}

func TestRestoreTransient(t *testing.T) {
	f := linux(t)
	f.initial()
	f.put(f.target(claude), []byte("{}"))
	g := f.grant(claude, "restore")
	g.MachineID = "m2"
	f.sendGrant(g)
	f.run("partial", "drifted", "applied")
	f.result("t1", "grant_invalid", "")
	g.MachineID = f.cfg.MachineID
	_, other, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	g.TupleDigest = g.Tuple().Digest()
	f.put(f.grantPath(), encode(t, aipolicy.Sign(other, aipolicy.DomainRestoreGrant, encode(t, g))))
	f.run("partial", "drifted", "applied")
	f.result("t1", "grant_invalid", "")
	f.sendGrant(g)
	f.now = f.now.Add(3 * time.Minute)
	f.run("partial", "drifted", "applied")
	f.result("t1", "grant_expired", "")
	f.sendGrant(f.grant(claude, "restore"))
	f.run("applied", "applied", "applied")
	f.result("t1", "restored", f.snapshot(claude).Version(f.read(f.key)))
}

func TestRestoreAssignment(t *testing.T) {
	for _, tc := range []struct{ change, outcome string }{
		{"expiry", "assignment_changed"}, {"revision", "assignment_changed"}, {"role", "assignment_changed"},
		{"monitor", "monitor_only"}, {"revocation", "assignment_changed"}, {"target", "target_changed"},
	} {
		t.Run(tc.change, func(t *testing.T) {
			t.Parallel()
			f := linux(t)
			f.deliver(1, "old")
			if tc.change == "expiry" {
				f.now = f.now.Add(time.Hour)
			}
			g := f.grant(claude, "recreate")
			state, first, second := "partial", "out_of_date", "applied"
			switch tc.change {
			case "expiry":
				state, second = "expired", "out_of_date"
			case "revision":
				g.IssueRevision++
			case "role":
				g.RoleDigest = aipolicy.Digest(nil)
			case "monitor":
				f.put(f.inbox, f.issue(1, role("old"), "monitor_only").raw)
				state, second = "monitor_only", "out_of_date"
			case "revocation":
				// A real revocation has an empty role digest, so the
				// assignment comparison takes precedence over no_role.
				f.deliver(1, "")
				state, first, second = "applied", "clear", "clear"
			case "target":
				g.TargetDigest = aipolicy.Digest(nil)
			}
			f.sendGrant(g)
			f.run(state, first, second)
			f.check(f.target(claude), nil)
			f.result("t1", tc.outcome, "")
		})
	}
}

func TestRestoreNoRole(t *testing.T) {
	f := linux(t)
	f.deliver(1, "old")
	g := f.grant(claude, "restore")
	// Exercise the null-role check in isolation after the digest check.
	p := pass{runner: &runner{env: f.e}}
	p.v.Envelope = aipolicy.Envelope{
		IssueRevision: g.IssueRevision, RoleDigest: g.RoleDigest, Execution: "managed", ExpiresAt: g.ExpiresAt,
	}
	outcome, version, err := p.activeRestore(&g)
	must(t, err)
	same(t, outcome, "no_role")
	same(t, version, "")
}

func TestRestorePreconditions(t *testing.T) {
	for _, tc := range []struct{ change, op, outcome, status string }{
		{"fits", "restore", "precondition_changed", "applied"},
		{"owned", "takeover", "precondition_changed", "applied"},
		{"present", "recreate", "precondition_changed", "applied"},
		{"none", "restore", "precondition_changed", "takeover_required"},
		{"replaced", "restore", "precondition_changed", "takeover_required"},
		{"new version", "restore", "precondition_changed", "drifted"},
		{"in effect", "restore", "not_needed", "applied"},
		{"adopted", "restore", "precondition_changed", "adopted"},
		{"parse", "restore", "parse_failed", "parse_failed"},
		{"env", "takeover", "parse_failed", "parse_failed"},
	} {
		t.Run(tc.change, func(t *testing.T) {
			t.Parallel()
			f := linux(t)
			f.initial()
			name := f.target(claude)
			switch tc.change {
			case "none", "adopted":
				s := f.load()
				s.record(claude).Authority = "none"
				f.put(f.state, encode(t, s))
				if tc.change == "none" {
					f.put(name, []byte("{}"))
				}
			case "replaced":
				f.swap(name, []byte("{}"))
			case "parse":
				f.put(name, []byte("["))
			case "env":
				f.put(name, []byte(`{"env":null}`))
			}
			g := f.grant(claude, tc.op)
			switch tc.change {
			case "in effect", "adopted":
				g.Precondition = "absent"
			case "new version":
				f.put(name, []byte("{}"))
			}
			f.sendGrant(g)
			before := f.snapshot(claude).Version(f.read(f.key))
			state := "partial"
			if tc.status == "applied" || tc.status == "adopted" {
				state = "applied"
			}
			f.run(state, tc.status, "applied")
			same(t, f.count("journal1"), 0)
			same(t, f.snapshot(claude).Version(f.read(f.key)), before)
			if tc.outcome == "not_needed" {
				f.result("t1", tc.outcome, before)
			} else {
				f.result("t1", tc.outcome, "")
			}
		})
	}
}

func TestRestoreUnsafe(t *testing.T) {
	for _, outcome := range []string{"symlink", "alias", "not_regular", "too_large", "unsafe_permissions", "unreadable"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			f := linux(t)
			f.initial()
			f.sendGrant(f.grant(claude, "restore"))
			name := f.target(claude)
			switch outcome {
			case "symlink":
				must(t, os.Remove(name))
				must(t, os.Symlink(f.config, name))
			case "alias":
				must(t, os.Link(name, name+".alias"))
			case "not_regular":
				must(t, os.Remove(name))
				must(t, unix.Mkfifo(name, 0o600))
			case "too_large":
				must(t, os.Truncate(name, 65537))
			case "unsafe_permissions":
				must(t, os.Chmod(name, 0o660))
			case "unreadable":
				if os.Geteuid() == 0 {
					t.Skip("root can read mode 000")
				}
				must(t, os.Chmod(name, 0))
			}
			f.run("partial", outcome, "applied")
			f.result("t1", outcome, "")
			same(t, f.count("backup"), 0)
		})
	}
}

func TestRestoreAdmission(t *testing.T) {
	for _, outcome := range []string{"grant_expired", "assignment_changed", "concurrent_change", "write_failed"} {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			f := linux(t)
			f.initial()
			name := f.target(claude)
			f.put(name, []byte("{}"))
			if outcome == "assignment_changed" {
				// The envelope expires during the write; the grant does not.
				f.now = f.now.Add(59 * time.Minute)
			}
			g := f.grant(claude, "restore")
			f.sendGrant(g)
			f.e.sleep = func(time.Duration) {}
			f.hook = func(point string, n int) error {
				if point == "journal2" {
					switch outcome {
					case "grant_expired":
						f.now = f.now.Add(3 * time.Minute)
					case "assignment_changed":
						f.now = f.now.Add(2 * time.Minute)
					case "concurrent_change":
						f.put(name, []byte(`{"edit":true}`))
					}
				}
				return nil
			}
			if outcome == "write_failed" {
				f.put(f.path(f.layout.StateDir, aipolicy.HelperBackupsName), nil)
			}
			f.run("partial", "drifted", "applied")
			f.result("t1", outcome, "")
			same(t, f.count("committed"), 0)
			f.clean(claude)
			if outcome == "grant_expired" {
				f.check(name, []byte("{}"))
				same(t, f.snapshot(claude).Version(f.read(f.key)), g.Precondition)
				f.hook = nil
				f.sendGrant(f.grant(claude, "restore"))
				f.run("applied", "applied", "applied")
				f.result("t1", "restored", f.snapshot(claude).Version(f.read(f.key)))
			}
		})
	}
}

func TestRestoreJournalJob(t *testing.T) {
	f := linux(t)
	f.initial()
	f.put(f.target(claude), []byte("{}"))
	f.sendGrant(f.grant(claude, "restore"))
	f.crash("journal2")
	j := f.journal()
	decodes := func(c journal) bool {
		raw, err := json.Marshal(c)
		must(t, err)
		var d journal
		return d.decode(raw, f.e.goos)
	}
	same(t, decodes(j), true)
	for name, change := range map[string]func(*journal){
		"job id":       func(c *journal) { c.Job.JobID = "T1" },
		"tuple digest": func(c *journal) { c.Job.TupleDigest = "sha256:00" },
		"no record":    func(c *journal) { c.RAfter = nil },
	} {
		c := j
		job, rec := *j.Job, *j.RAfter
		c.Job, c.RAfter = &job, &rec
		change(&c)
		if decodes(c) {
			t.Errorf("%s: journal accepted", name)
		}
	}
}

func TestRestoreRecovery(t *testing.T) {
	for _, point := range []string{"journal2", "committed", "recorded", "missing"} {
		t.Run(point, func(t *testing.T) {
			t.Parallel()
			f := linux(t)
			f.initial()
			f.put(f.target(claude), []byte("{}"))
			g := f.grant(claude, "restore")
			f.sendGrant(g)
			if point == "missing" {
				// Keep the original inode allocated through both renames.
				old, err := os.Open(f.target(claude))
				must(t, err)
				defer old.Close()
				f.crash("committed")
				f.swap(f.target(claude), []byte("{}"))
			} else {
				f.crash(point)
			}
			j := f.journal()
			same(t, j.Job, &journalJob{"t1", g.Tuple().Digest()})
			f.check(f.path(f.layout.StatusDir, aipolicy.HelperRestoreName), nil)
			if point == "missing" {
				f.run("partial", "takeover_required", "applied")
				f.result("t1", "concurrent_change", "")
				same(t, f.count("committed"), 0)
				return
			}
			if point == "recorded" {
				s := f.load()
				same(t, s.job("t1").Outcome, "restored")
				same(t, s.record(claude).Identity, j.TempIdentity)
			}
			f.run("applied", "applied", "applied")
			if point == "journal2" {
				same(t, f.count("committed"), 1)
			} else {
				same(t, f.count("committed"), 0)
				same(t, f.snapshot(claude).Identity, j.TempIdentity)
			}
			f.result("t1", "restored", f.snapshot(claude).Version(f.read(f.key)))
			same(t, len(f.load().Jobs), 1)
			f.clean(claude)
		})
	}
}

func TestRestoreLostEdit(t *testing.T) {
	f := linux(t)
	f.initial()
	f.swap(f.target(claude), []byte("{}"))
	f.sendGrant(f.grant(claude, "takeover"))
	edit := []byte(`{"user":1}`)
	f.editOnCommit("journal2", edit, func(point string, n int) error {
		if point == "lost_edit_kept" {
			same(t, f.journal().Job.JobID, "t1")
		}
		return nil
	})
	f.run("partial", "takeover_required", "applied")
	f.result("t1", "concurrent_change", "")
	f.check(f.target(claude), edit)
	f.check(f.slot(claude, 1), edit)
	f.clean(claude)
}

func TestRestoreRepeat(t *testing.T) {
	f := linux(t)
	f.deliver(1, "old")
	f.put(f.target(claude), []byte("{}"))
	g := f.grant(claude, "takeover")
	f.hook = func(point string, n int) error {
		if point == "committed" {
			g.JobID = "t" + strconv.Itoa(n)
			f.sendGrant(g)
		}
		return nil
	}
	f.run("applied", "applied", "applied")
	same(t, f.count("committed"), 2)
	f.result("t1", "restored", f.snapshot(claude).Version(f.read(f.key)))
	same(t, len(f.load().Jobs), 1)
}

func TestRestoreUnanswered(t *testing.T) {
	f := linux(t)
	f.deliver(1, "old")
	f.sendGrant(f.grant(claude, "recreate"))
	out := f.path(f.layout.StatusDir, aipolicy.HelperRestoreName)
	before := []byte("unchanged")
	f.put(out, before)
	must(t, os.Remove(f.inbox))
	f.run("no_bundle")
	f.check(out, before)
	f.put(f.inbox, []byte("bad"))
	f.run("rejected")
	f.check(out, before)
	f.deliver(1, "old")
	f.disable()
	f.run("disabled")
	f.check(out, before)
	f.cfg.Enabled = true
	f.put(f.config, encode(t, f.cfg))
	must(t, os.Remove(f.grantPath()))
	must(t, os.Symlink(f.inbox, f.grantPath()))
	f.run("applied", "applied", "applied")
	f.check(out, before)
}

func TestRestoreJobs(t *testing.T) {
	f := linux(t)
	f.initial()
	r := runner{env: f.e, layout: f.layout}
	same(t, r.configure(f.read(f.config)), true)
	defer r.dir.Close()
	r.loadState()
	add := func(id string, age time.Duration) {
		r.state.Jobs = append(r.state.Jobs, jobRecord{id, "alias", "", aipolicy.FormatTime(f.now.Add(-age))})
	}
	add("t1", 24*time.Hour)
	add("t2", 24*time.Hour+time.Second)
	add("t3", 24*time.Hour-time.Second)
	must(t, r.saveState(false))
	s := f.load()
	same(t, len(s.Jobs), 2)
	same(t, s.job("t2") == nil, true)
	for i := 64; i > 0; i-- {
		add("t"+strconv.Itoa(i+10), time.Duration(65-i)*time.Second)
	}
	add("t100", 0)
	same(t, r.state.valid(), false)
	must(t, r.saveState(true))
	s = f.load()
	same(t, len(s.Jobs), 64)
	same(t, s.job("t11") == nil, true)
	same(t, s.job("t100") != nil, true)
	stamp := aipolicy.FormatTime(f.now)
	for _, invalid := range []jobRecord{
		{"invalid", "alias", "", stamp}, {"t1", "grant_expired", "", stamp},
		{"t1", "helper_timeout", "", stamp}, {"t1", "bogus", "", stamp},
		{"t1", "restored", "", stamp}, {"t1", "not_needed", "absent", stamp},
		{"t1", "alias", "absent", stamp}, {"t1", "alias", "", "2026-12-01T10:00:00.0Z"},
		{"t100", "alias", "", stamp},
	} {
		s.Jobs[0] = invalid
		same(t, s.valid(), false)
		f.put(f.state, encode(t, s))
		r.loadState()
		same(t, r.state, emptyState())
	}
}
