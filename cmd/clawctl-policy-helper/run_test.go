//go:build unix

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"golang.org/x/sys/unix"
)

func TestStatus(t *testing.T) {
	for _, goos := range []string{"linux", "darwin"} {
		t.Run(goos, func(t *testing.T) {
			f := setup(t, goos)
			s := f.run("no_bundle")
			same(t, s.IssueRevision, int64(0))
			same(t, s.EnvelopeDigest, "")
			f.check(f.state, nil)
			a := f.deliver(1, "old")
			s = f.run("applied", "applied", "applied")
			same(t, s.IssueRevision, int64(1))
			same(t, s.EnvelopeDigest, a.digest)
			same(t, s.RejectedDigest, "")
			b := f.read(f.status)
			f.command(0, string(b), "", "status")
			for i, id := range ids {
				f.check(f.target(id), a.files[id])
				same(t, s.Files[i].Authority, "created")
				v := f.snapshot(id).Version(f.read(f.key))
				same(t, s.Files[i].Version, v)
				if !strings.HasPrefix(v, "ver:") {
					t.Fatal("missing version")
				}
				target, _ := aipolicy.TargetByID(aipolicy.FileID(id))
				if bytes.Contains(b, []byte(target.DisplayPath(goos))) {
					t.Fatal("target path in status")
				}
				h := sha256.Sum256(a.files[id])
				digest := hex.EncodeToString(h[:])
				for j := 0; j+16 <= len(digest); j++ {
					if bytes.Contains(b, []byte(digest[j:j+16])) {
						t.Fatal("raw content hash in status")
					}
				}
			}
			for name, mode := range map[string]os.FileMode{
				f.state: 0o600, f.status: 0o644, f.target(claude): 0o644, f.target(roleID): 0o644,
			} {
				info, err := os.Stat(name)
				must(t, err)
				same(t, info.Mode().Perm(), mode)
			}
			f.run("applied", "applied", "applied")
			same(t, len(f.events), 0)
		})
	}
}

func TestRejectedDigest(t *testing.T) {
	f := linux(t)
	stored := f.initial()
	same(t, rejectedDigest(stored.raw), stored.digest)
	for _, raw := range []string{
		`{"envelope":{"payload":""}}`,
		`{"envelope":{}}`,
		`{"envelope":{"payload":"\r\n"}}`,
		`{"envelope":{"payload":null}}`,
		`{"envelope":{"payload":0}}`,
	} {
		same(t, rejectedDigest([]byte(raw)), "")
		f.put(f.inbox, []byte(raw))
		s := f.run("rejected")
		same(t, s.RejectedDigest, "")
		same(t, s.IssueRevision, int64(1))
		same(t, s.EnvelopeDigest, stored.digest)
	}
}

func TestVerification(t *testing.T) {
	f := linux(t)
	a := f.deliver(100, "old")
	f.run("applied", "applied", "applied")
	// A replacement with matching bytes would be adopted on inspection.
	f.swap(f.target(claude), a.files[claude])
	// Make an absent, untracked target that a fallback pass would create.
	s := f.load()
	s.setRecord(roleID, nil)
	f.put(f.state, encode(t, s))
	must(t, os.Remove(f.target(roleID)))
	state := f.read(f.state)
	reject := func(code string, b assignment) {
		t.Helper()
		f.put(f.inbox, b.raw)
		status := f.run("rejected")
		same(t, status.Error, code)
		same(t, status.RejectedDigest, b.digest)
		same(t, status.IssueRevision, int64(100))
		same(t, status.EnvelopeDigest, a.digest)
		same(t, len(f.events), 0)
		f.check(f.state, state)
		f.check(f.target(claude), a.files[claude])
		f.check(f.target(roleID), nil)
	}
	priv := f.priv
	_, other, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	f.priv = other
	wrongKey := f.issue(101, role("new"), "managed")
	f.priv = priv
	reject("key_mismatch", wrongKey)
	bad := f.issue(101, role("new"), "managed")
	var b aipolicy.Bundle
	must(t, aipolicy.DecodeStrict(bad.raw, &b))
	b.Envelope.Signature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	bad.raw = encode(t, b)
	reject("signature_invalid", bad)
	f.cfg.MachineID = "m2"
	wrongMachine := f.issue(101, role("new"), "managed")
	f.cfg.MachineID = "m1"
	reject("machine_mismatch", wrongMachine)
	reject("revision_rollback", f.issue(99, role("old"), "managed"))
	reject("revision_rollback", f.issue(100, role("new"), "managed"))
	f.now = f.now.Add(10*time.Minute + time.Second)
	future := f.issue(101, role("new"), "managed")
	f.now = f.now.Add(-10*time.Minute - time.Second)
	reject("not_yet_valid", future)
	reject("bundle_invalid", assignment{raw: []byte("x")})
	reject("bundle_invalid", assignment{raw: []byte(`{"envelope":{"payload":"!"}}`)})
	reject("bundle_invalid", assignment{raw: append([]byte(`{"extra":0,`), a.raw[1:]...), digest: a.digest})

	must(t, os.Remove(f.inbox))
	f.now = f.now.Add(-time.Hour)
	status := f.run("applied", "adopted", "applied")
	same(t, status.EnvelopeDigest, a.digest)
	f.check(f.target(roleID), a.files[roleID])
	f.cfg.MachineID = "m2"
	f.put(f.config, encode(t, f.cfg))
	f.run("no_bundle")
}

func TestInboxStates(t *testing.T) {
	codes := map[string]string{
		"symlink": "inbox_unsafe", "alias": "bundle_invalid", "fifo": "bundle_invalid",
		"too_large": "bundle_invalid", "unsafe": "inbox_unsafe", "unsafe folder": "inbox_unsafe",
	}
	for _, name := range []string{"symlink", "alias", "fifo", "too_large", "unsafe", "unsafe folder", "unreadable"} {
		t.Run(name, func(t *testing.T) {
			f := linux(t)
			a := f.initial()
			must(t, os.Remove(f.inbox))
			switch name {
			case "symlink":
				must(t, os.Symlink(f.config, f.inbox))
			case "alias":
				f.put(f.inbox+".other", a.raw)
				must(t, os.Link(f.inbox+".other", f.inbox))
			case "fifo":
				must(t, unix.Mkfifo(f.inbox, 0o600))
			case "too_large":
				f.put(f.inbox, make([]byte, aipolicy.MaxBundleBytes+1))
			case "unsafe":
				f.put(f.inbox, a.raw)
				must(t, os.Chmod(f.inbox, 0o660))
			case "unsafe folder":
				f.put(f.inbox, a.raw)
				must(t, os.Chmod(filepath.Dir(filepath.Dir(f.inbox)), 0o775))
			case "unreadable":
				if os.Geteuid() == 0 {
					t.Skip("root can read mode 000")
				}
				f.put(f.inbox, []byte("invalid"))
				must(t, os.Chmod(f.inbox, 0))
				f.run("applied", "applied", "applied")
				return
			}
			s := f.run("rejected")
			same(t, s.Error, codes[name])
			same(t, s.RejectedDigest, "")
			same(t, s.EnvelopeDigest, a.digest)
			same(t, len(f.events), 0)
		})
	}
}

// R131: an unsafe inbox path rejects the pass and keeps the held envelope.
// Here the agent's home belongs to the view's trusted owner, which keeps the
// root rule, so a group-writable folder is unsafe whatever its group.
func TestInboxUnsafeKeepsEnvelope(t *testing.T) {
	f := linux(t)
	a := f.deliver(1, "old")
	f.run("applied", "applied", "applied")
	config := f.path([]string{"home", "agent", ".config"})
	var st unix.Stat_t
	must(t, unix.Stat(config, &st))
	f.put(f.path([]string{"etc"}, "passwd"), []byte(fmt.Sprintf("agent:x:%d:%d::/home/agent:/bin/sh\n", os.Getuid(), st.Gid)))
	f.put(f.path([]string{"etc"}, "group"), []byte(fmt.Sprintf("agent:x:%d:\n", st.Gid)))
	must(t, os.Chmod(config, 0o775))
	s := f.run("rejected")
	same(t, s.Error, "inbox_unsafe")
	same(t, s.EnvelopeDigest, a.digest)
	same(t, len(f.events), 0)
	must(t, os.Chmod(config, 0o700))
	same(t, f.run("applied", "applied", "applied").EnvelopeDigest, a.digest)
}

func TestFloors(t *testing.T) {
	f := linux(t)
	set := func(n int, rev int64) {
		t.Helper()
		f.cfg.MachineID = "m" + strconv.Itoa(n)
		f.put(f.config, encode(t, f.cfg))
		f.deliver(rev, "old")
	}
	set(1, 100)
	f.run("applied", "applied", "applied")
	set(2, 50)
	f.run("applied", "applied", "applied")
	set(1, 60)
	same(t, f.run("rejected").Error, "revision_rollback")
	for n := 3; n <= 9; n++ {
		set(n, 1)
		f.run("applied", "applied", "applied")
	}
	s := f.load()
	same(t, len(s.Floors), 8)
	for i, floor := range s.Floors {
		same(t, floor.MachineID, "m"+strconv.Itoa(9-i))
	}
	set(2, 51)
	f.run("applied", "applied", "applied")
	same(t, f.load().Floors[0].MachineID, "m2")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	f.cfg.KeyID, f.cfg.PublicKey, f.priv = aipolicy.KeyID(pub), aipolicy.FormatPublicKey(pub), priv
	set(2, 1)
	f.run("applied", "applied", "applied")
	s = f.load()
	same(t, s.Floors[0].KeyID, f.cfg.KeyID)
	same(t, s.Floors[1].IssueRevision, int64(51))
}

func TestBundleStored(t *testing.T) {
	f := linux(t)
	f.deliver(100, "old")
	f.run("applied", "applied", "applied")
	status := f.read(f.status)
	a := f.deliver(300, "new")
	f.crash("bundle_stored")
	f.check(f.status, status)
	s := f.load()
	same(t, s.Bundle, base64.StdEncoding.EncodeToString(a.raw))
	same(t, s.Floors, []floor{{"m1", f.cfg.KeyID, 300, a.digest}})
	f.deliver(200, "other")
	rejected := f.run("rejected")
	same(t, rejected.Error, "revision_rollback")
	same(t, rejected.IssueRevision, int64(300))
	must(t, os.Remove(f.inbox))
	f.run("applied", "applied", "applied")
	f.check(f.target(claude), a.files[claude])
}

func TestLargeState(t *testing.T) {
	f := linux(t)
	a := f.deliver(100, "old")
	raw := append(a.raw, bytes.Repeat([]byte(" "), aipolicy.MaxBundleBytes-len(a.raw))...)
	f.put(f.inbox, raw)
	f.run("applied", "applied", "applied")
	if len(f.read(f.state)) <= 64<<10 {
		t.Fatal("expected large state")
	}
	must(t, os.Remove(f.inbox))
	f.run("applied", "applied", "applied")
	f.deliver(50, "old")
	same(t, f.run("rejected").Error, "revision_rollback")
}
