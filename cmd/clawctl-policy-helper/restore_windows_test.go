//go:build windows

package main

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
)

func TestRestoreWindowsTakeover(t *testing.T) {
	f := newWindowsFixture(t)
	f.install()
	a := f.deliver(1, "old")
	f.put(f.target(claude), []byte("{}"))
	r := role("old")
	b, err := aipolicy.Canonical(*r)
	must(t, err)
	g := aipolicy.RestoreGrant{
		Schema: aipolicy.RestoreGrantSchema, KeyID: f.cfg.KeyID, MachineID: f.cfg.MachineID,
		JobID: "t1", RestoreID: "t2", FileID: aipolicy.FileClaudeSettings, Operation: "takeover",
		Precondition: f.snapshot(claude).Version(f.read(f.key)), TargetDigest: aipolicy.ClaudeTarget(r).Digest(),
		IssueRevision: 1, RoleDigest: aipolicy.Digest(b), IssuedAt: aipolicy.FormatTime(f.now),
		ExpiresAt: aipolicy.FormatTime(f.now.Add(3 * time.Minute)),
	}
	g.TupleDigest = g.Tuple().Digest()
	raw, err := aipolicy.SignRestoreGrant(f.priv, g)
	must(t, err)
	f.put(f.path(f.layout.Inbox, aipolicy.InboxGrantName), raw)
	status := f.run("applied", "applied", "applied")
	same(t, status.Files[0].Authority, "taken_over")
	f.check(f.target(claude), a.files[claude])
	var result aipolicy.RestoreResult
	must(t, aipolicy.DecodeStrict(f.read(f.path(f.layout.StatusDir, aipolicy.HelperRestoreName)), &result))
	must(t, aipolicy.ValidateRestoreResult(result))
	same(t, result.JobID, g.JobID)
	same(t, result.Outcome, "restored")
	same(t, result.VersionAfter, status.Files[0].Version)
	s := f.load()
	same(t, s.job(g.JobID).result(), result)
	same(t, s.record(claude).Authority, "taken_over")
}
