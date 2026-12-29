//go:build unix

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/aipolicy/safefile"
)

const (
	claude = string(aipolicy.FileClaudeSettings)
	roleID = string(aipolicy.FileRole)
)

var ids = []string{claude, roleID}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func same(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	must(t, err)
	return b
}

func role(deny string) *aipolicy.Role {
	if deny == "" {
		return nil
	}
	r := &aipolicy.Role{Schema: aipolicy.RoleSchema, Role: "client", Revision: 1}
	r.Requirements.MCP.Deny = []aipolicy.MCPEntry{{ID: "deny", Name: deny}}
	return r
}

type fixture struct {
	t      *testing.T
	e      *env
	root   string
	layout aipolicy.Layout
	cfg    helperConfig
	priv   ed25519.PrivateKey
	now    time.Time
	config string
	key    string
	inbox  string
	state  string
	status string
	log    string
	events []string
	hook   func(string, int) error
}

func setup(t *testing.T, goos string) *fixture {
	t.Helper()
	root := t.TempDir()
	must(t, os.Chmod(root, 0o755))
	layout, _ := aipolicy.HelperLayout(goos)
	f := &fixture{t: t, root: root, layout: layout, now: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	f.e = &env{
		fs:         safefile.Rooted(root),
		goos:       goos,
		now:        func() time.Time { return f.now },
		random:     rand.Reader,
		version:    "test.1",
		privileged: func() bool { return true },
		failpoint: func(point string) error {
			f.events = append(f.events, point)
			if f.hook != nil {
				return f.hook(point, f.count(point))
			}
			return nil
		},
	}
	inbox := layout.Inbox
	if goos == "linux" {
		inbox = append([]string{"home", "agent"}, aipolicy.LinuxInboxSuffix()...)
	}
	for _, dir := range [][]string{layout.ConfigDir, layout.StateDir, layout.StatusDir, inbox} {
		must(t, os.MkdirAll(f.path(dir), 0o755))
	}
	must(t, os.Chmod(f.path(layout.StateDir), 0o700))
	for _, id := range ids {
		must(t, os.MkdirAll(filepath.Dir(f.target(id)), 0o755))
	}
	f.config = f.path(layout.ConfigDir, aipolicy.HelperConfigName)
	f.inbox = f.path(inbox, aipolicy.InboxBundleName)
	f.key = f.path(layout.StateDir, aipolicy.HelperTokenKeyName)
	f.state = f.path(layout.StateDir, aipolicy.HelperStateName)
	f.log = f.path(layout.StateDir, aipolicy.HelperJournalName)
	f.status = f.path(layout.StatusDir, aipolicy.HelperStatusName)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	must(t, err)
	f.priv = priv
	f.cfg = helperConfig{
		Schema: "ai-policy-helper/v1", MachineID: "m1", KeyID: aipolicy.KeyID(pub),
		PublicKey: aipolicy.FormatPublicKey(pub), AgentUser: "agent", Inbox: "/" + strings.Join(inbox, "/"), Enabled: true,
	}
	f.put(f.config, encode(t, f.cfg))
	f.put(f.key, bytes.Repeat([]byte{123}, 32))
	return f
}

func linux(t *testing.T) *fixture { return setup(t, "linux") }

// Keep safefile's fault hooks private. Only change the fixture's own view.
func (f *fixture) setFSHook(name string, hook any) {
	field := reflect.ValueOf(f.e.fs).Elem().FieldByName(name)
	reflect.NewAt(field.Type(), field.Addr().UnsafePointer()).Elem().Set(reflect.ValueOf(hook))
}

func (f *fixture) path(dir []string, names ...string) string {
	return filepath.Join(f.root, filepath.Join(dir...), filepath.Join(names...))
}

func (f *fixture) target(id string) string {
	target, _ := aipolicy.TargetByID(aipolicy.FileID(id))
	path, _ := target.Path(f.e.goos)
	return f.path(path)
}

func (f *fixture) snapshot(id string) *safefile.File {
	f.t.Helper()
	target, _ := aipolicy.TargetByID(aipolicy.FileID(id))
	path, _ := target.Path(f.e.goos)
	file, err := f.e.fs.Read(path, safefile.Rule{})
	must(f.t, err)
	must(f.t, file.Close())
	return file
}

func (f *fixture) slot(id string, n int) string {
	return f.path(f.layout.StateDir, aipolicy.HelperBackupsName, strings.ReplaceAll(id, "/", "_")+"."+strconv.Itoa(n))
}

func (f *fixture) put(name string, data []byte) {
	f.t.Helper()
	must(f.t, os.WriteFile(name, data, 0o600))
}

func (f *fixture) swap(name string, data []byte) {
	f.t.Helper()
	f.put(name+".other", data)
	must(f.t, os.Rename(name+".other", name))
}

func (f *fixture) read(name string) []byte {
	f.t.Helper()
	data, err := os.ReadFile(name)
	must(f.t, err)
	return data
}

func (f *fixture) check(name string, want []byte) {
	f.t.Helper()
	if want == nil {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			f.t.Fatalf("%s should be absent", filepath.Base(name))
		}
	} else if !bytes.Equal(f.read(name), want) {
		f.t.Fatalf("%s has unexpected contents", filepath.Base(name))
	}
}

func (f *fixture) clean(id string) {
	f.t.Helper()
	f.check(f.log, nil)
	path := f.target(id)
	entries, err := os.ReadDir(filepath.Dir(path))
	must(f.t, err)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "."+filepath.Base(path)+".clawctl-") {
			f.t.Fatal("scratch file left behind")
		}
	}
}

func (f *fixture) load() helperState {
	f.t.Helper()
	var s helperState
	must(f.t, aipolicy.DecodeStrict(f.read(f.state), &s))
	if !s.valid() {
		f.t.Fatal("invalid state")
	}
	return s
}

func (f *fixture) journal() journal {
	f.t.Helper()
	var j journal
	if !j.decode(f.read(f.log), f.e.goos) {
		f.t.Fatal("invalid journal")
	}
	return j
}

type assignment struct {
	raw    []byte
	digest string
	files  map[string][]byte
}

func (f *fixture) issue(rev int64, r *aipolicy.Role, execution string) assignment {
	f.t.Helper()
	e := aipolicy.Envelope{
		Schema: aipolicy.EnvelopeSchema, KeyID: aipolicy.KeyID(f.priv.Public().(ed25519.PublicKey)),
		MachineID: f.cfg.MachineID, IssueRevision: rev, Execution: execution,
		IssuedAt: aipolicy.FormatTime(f.now), ExpiresAt: aipolicy.FormatTime(f.now.Add(time.Hour)),
	}
	var b []byte
	var err error
	if r != nil {
		b, err = aipolicy.Canonical(*r)
		must(f.t, err)
		e.Role, e.RoleRevision, e.RoleDigest = &r.Role, r.Revision, aipolicy.Digest(b)
		e.Scope, e.ScopeID, e.AssignmentRevision = "machine", e.MachineID, 1
	}
	_, signed, digest, err := aipolicy.IssueEnvelope(f.priv, e)
	must(f.t, err)
	raw, err := aipolicy.MarshalBundle(signed, b)
	must(f.t, err)
	a := assignment{raw, digest, map[string][]byte{}}
	if r != nil {
		doc := &aipolicy.Object{}
		must(f.t, aipolicy.MergeOwned(doc, aipolicy.ClaudeTarget(r), nil))
		a.files[claude], err = doc.Bytes()
		must(f.t, err)
		a.files[roleID], err = aipolicy.RoleFileBytes(aipolicy.Verified{Envelope: e, Role: r, RoleBytes: b})
		must(f.t, err)
	}
	return a
}

func (f *fixture) deliver(rev int64, deny string) assignment {
	f.t.Helper()
	a := f.issue(rev, role(deny), aipolicy.ExecutionManaged)
	f.put(f.inbox, a.raw)
	return a
}

func (f *fixture) count(point string) int {
	n := 0
	for _, p := range f.events {
		if p == point {
			n++
		}
	}
	return n
}

func (f *fixture) command(code int, out, diagnostic string, args ...string) {
	f.t.Helper()
	var stdout, stderr bytes.Buffer
	f.events = nil
	same(f.t, helperMain(args, f.e, &stdout, &stderr), code)
	same(f.t, stderr.String(), diagnostic)
	same(f.t, stdout.String(), out)
}

func (f *fixture) run(state string, results ...string) helperStatus {
	f.t.Helper()
	f.command(0, "", "", "run")
	var s helperStatus
	b := f.read(f.status)
	must(f.t, aipolicy.DecodeStrict(b, &s))
	if s.Files == nil || !bytes.HasSuffix(b, []byte("\n")) {
		f.t.Fatal("status must contain a files array and end in a newline")
	}
	same(f.t, s.Schema, "ai-policy-status/v2")
	same(f.t, s.HelperVersion, "test.1")
	same(f.t, s.CheckedAt, aipolicy.FormatTime(f.now))
	same(f.t, s.State, state)
	same(f.t, s.Error != "", state == "rejected")
	if s.Error != "config_invalid" {
		same(f.t, s.Enabled, f.cfg.Enabled)
		same(f.t, s.MachineID, f.cfg.MachineID)
		same(f.t, s.KeyID, f.cfg.KeyID)
	}
	same(f.t, len(s.Files), len(results))
	for i, result := range results {
		same(f.t, s.Files[i].FileID, ids[i])
		same(f.t, s.Files[i].Result, result)
	}
	return s
}

func (f *fixture) crash(point string) {
	f.t.Helper()
	f.hook = func(p string, n int) error {
		if p == point {
			return errors.New("stop")
		}
		return nil
	}
	f.command(1, "", "", "run")
	f.hook = nil
	if len(f.events) == 0 || f.events[len(f.events)-1] != point {
		f.t.Fatalf("expected to stop at %s, got %v", point, f.events)
	}
}

func (f *fixture) initial() assignment {
	f.t.Helper()
	a := f.deliver(1, "old")
	f.run("applied", "applied", "applied")
	return a
}
