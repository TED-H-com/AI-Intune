package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func aiTargetPath(t *testing.T, a *aiPolicyAgent, id aipolicy.FileID) string {
	t.Helper()
	target, ok := aipolicy.TargetByID(id)
	if !ok {
		t.Fatal("unknown target")
	}
	parts, ok := target.Path(a.goos)
	if !ok {
		t.Fatal("unknown target OS")
	}
	return aiTestPath(a, parts)
}

func aiTestRoleFile(t *testing.T, d model.AIPolicyDelivery, now time.Time) []byte {
	t.Helper()
	pub, err := aipolicy.ParsePublicKey(d.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	v, err := aipolicy.OpenBundle(d.Bundle, pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := aipolicy.CheckBundle(&v, aiPolicyMachine, aipolicy.Watermark{}, now); err != nil {
		t.Fatal(err)
	}
	data, err := aipolicy.RoleFileBytes(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func requireAIFileCheck(t *testing.T, batch model.ObservationBatch, d model.AIPolicyDelivery, revision int64) *model.AIFileCheck {
	t.Helper()
	c := batch.AIFileCheck
	if c == nil || !c.Valid() || c.EnvelopeDigest != d.Digest || c.IssueRevision != revision {
		t.Fatal("expected a valid check for the held bundle")
	}
	return c
}

func TestAIFileCheckContent(t *testing.T) {
	_, signer, now := newAIPolicyTest(t)
	signer.mcp.Allow = &[]aipolicy.MCPEntry{{ID: "docs", URL: "https://example.org"}}
	d := signer.issue(t, now, 7)
	role := aiTestRoleFile(t, d, now)
	signer.revoked = true
	revoked := signer.issue(t, now, 8)
	claude := []byte(`{"allowedMcpServers":[{"serverUrl":"https://example.org"}],"deniedMcpServers":[],"other":1}`)
	codex := []byte("[mcp_servers.docs]\nidentity = { url = 'https://example.org' }")
	change := func(data []byte) []byte {
		return bytes.Replace(data, []byte("example.org"), []byte("example.net"), 1)
	}
	// Synthetic matches outside the owned keys, in reverse ruleset order.
	sample := "Bearer " + strings.Repeat("a", 20) + " -----BEGIN PRIVATE KEY----- -----BEGIN PRIVATE KEY-----"
	withSecrets := bytes.Replace(claude, []byte(`"other":1`), []byte(`"other":"`+sample+`"`), 1)
	for _, tc := range []struct {
		name    string
		revoked bool
		data    [3][]byte
		want    [3]string
	}{
		{"matches", false, [3][]byte{claude, codex, role}, [3]string{"matches", "matches", "matches"}},
		{"drift", false, [3][]byte{change(claude), change(codex), change(role)}, [3]string{"drifted", "drifted", "drifted"}},
		{"absent", false, [3][]byte{}, [3]string{"absent", "not_enforced", "absent"}},
		{"revoked", true, [3][]byte{}, [3]string{"matches", "unsupported", "matches"}},
		{"revoked_present", true, [3][]byte{claude, codex, role}, [3]string{"matches", "unsupported", "drifted"}},
		{"malformed", false, [3][]byte{[]byte("{"), []byte("!"), []byte("{")}, [3]string{"parse_failed", "parse_failed", "parse_failed"}},
		{"format", false, [3][]byte{[]byte(`{"env":1}`), []byte("[[x]]"), bytes.TrimSpace(role)}, [3]string{"parse_failed", "unsupported_syntax", "format_only"}},
		{"secret", false, [3][]byte{withSecrets, []byte("[other]"), role}, [3]string{"matches", "not_enforced", "matches"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _ := newAIHelperTest(t, runtime.GOOS)
			key := bytes.Repeat([]byte{9}, 32)
			a.rand = bytes.NewReader(key)
			held, revision := d, int64(7)
			if tc.revoked {
				held, revision = revoked, 8
			}
			a.Accept(now, aiPolicyMachine, held)
			for i, target := range aipolicy.Targets() {
				if data := tc.data[i]; data != nil {
					writeAITestFile(t, aiTargetPath(t, a, target.ID), data)
				}
			}
			check := requireAIFileCheck(t, aiTestBatch(t, a, now), held, revision)
			for i, got := range check.Files {
				want := model.AIFileCheckFile{
					FileID: model.AIFileIDs[i], Content: tc.want[i], PathState: "absent",
					Secret: model.AIFileSecret{Status: "not_checked"},
				}
				if data := tc.data[i]; data != nil {
					want.PathState, want.Secret.Status = "regular", "none"
					want.CheckToken = aipolicy.CheckToken(key, data)
				}
				if i == 0 && tc.name == "drift" {
					want.Drift = &model.AIFileDrift{Categories: []string{"mcp_added", "mcp_removed"}, Count: 2}
				}
				if i == 0 && tc.name == "secret" {
					want.Secret = model.AIFileSecret{Status: "found", Categories: []string{"private_key", "bearer"}, Count: 3}
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s: got %+v, want %+v", want.FileID, got, want)
				}
			}
		})
	}
}

func TestAIFileCheckSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix symlinks")
	}
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	d := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, d)
	for _, target := range aipolicy.Targets() {
		path := aiTargetPath(t, a, target.ID)
		writeAITestFile(t, path+".real", []byte("-----BEGIN PRIVATE KEY-----"))
		if err := os.Symlink(path+".real", path); err != nil {
			t.Fatal(err)
		}
	}
	check := requireAIFileCheck(t, aiTestBatch(t, a, now), d, 1)
	for _, f := range check.Files {
		if f.PathState != "symlink" || f.Content != "not_checked" || f.Secret.Status != "not_checked" || f.CheckToken != "" {
			t.Errorf("unexpected check of symlink %s", f.FileID)
		}
	}
}

func TestAIFileCheckRevocation(t *testing.T) {
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	old := signer.issue(t, now, 1)
	signer.revoked = true
	revoked := signer.issue(t, now, 2)
	writeAIConfig(t, a, revoked.PublicKey)
	a.Accept(now, aiPolicyMachine, revoked)
	status := aiTestStatus(now, 2, revoked.Digest)
	path := aiStatusPath(a)
	writeAITestFile(t, path, aiTestJSON(t, status))
	applied := aiTestBatch(t, a, now)
	if applied.AIPolicyApply == nil || applied.AIPolicyApply.Status == nil || applied.AIFileCheck != nil {
		t.Fatal("applied revocation should only relay status")
	}
	requireAIPolicyAbsent(t, a, "check.key")
	a.sent(applied, now)
	if aiTestBatch(t, a, now.Add(time.Minute)).AIFileCheck != nil {
		t.Fatal("applied revocation checked when status relay was omitted")
	}
	status.State = "partial"
	writeAITestFile(t, path, aiTestJSON(t, status))
	requireAIFileCheck(t, aiTestBatch(t, a, now.Add(2*time.Minute)), revoked, 2)
	writeAITestFile(t, path, aiTestJSON(t, aiTestStatus(now, 1, old.Digest)))
	requireAIFileCheck(t, aiTestBatch(t, a, now.Add(3*time.Minute)), revoked, 2)
	writeAITestFile(t, path, aiTestJSON(t, aiTestStatus(now, 2, revoked.Digest)))
	if aiTestBatch(t, a, now.Add(4*time.Minute)).AIFileCheck != nil {
		t.Fatal("cached check sent after revocation was applied")
	}
}

func TestAIFileCheckSchedule(t *testing.T) {
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	if aiTestBatch(t, a, now).AIFileCheck != nil {
		t.Fatal("file check without a bundle")
	}
	requireAIPolicyAbsent(t, a, "check.key")
	d := signer.issue(t, now, 1)
	writeAIConfig(t, a, d.PublicKey)
	writeAITestFile(t, aiStatusPath(a), aiTestJSON(t, aiTestStatus(now, 1, d.Digest)))
	a.Accept(now, aiPolicyMachine, d)
	path := aiTargetPath(t, a, aipolicy.FileClaudeSettings)
	writeAITestFile(t, path, []byte(`{"deniedMcpServers":[]}`))
	first := aiTestBatch(t, a, now)
	check := requireAIFileCheck(t, first, d, 1)
	if check.Files[0].Content != "matches" {
		t.Fatal("unexpected initial check")
	}
	writeAITestFile(t, path, []byte("{}"))
	early := aiTestBatch(t, a, now.Add(5*time.Minute-time.Nanosecond))
	if !reflect.DeepEqual(check, early.AIFileCheck) {
		t.Fatal("unposted check missing or refreshed before five minutes")
	}
	a.sent(early, now.Add(5*time.Minute-time.Nanosecond))
	now = now.Add(5 * time.Minute)
	changed := aiTestBatch(t, a, now)
	if changed.AIPolicyApply != nil || requireAIFileCheck(t, changed, d, 1).Files[0].Content != "drifted" {
		t.Fatal("file change missing at five minutes")
	}
	a.sent(changed, now)
	writeAITestFile(t, path, []byte("{"))
	now = now.Add(time.Minute)
	rerun := aiTestStatus(now, 1, d.Digest)
	writeAITestFile(t, aiStatusPath(a), aiTestJSON(t, rerun))
	if quiet := aiTestBatch(t, a, now); quiet.AIPolicyApply != nil || quiet.AIFileCheck != nil {
		t.Fatal("a helper run without a status change was relayed or refreshed the targets")
	}
	rerun.State = "partial"
	rerun.Files = []model.AIHelperFile{{FileID: string(aipolicy.FileClaudeSettings), Result: "drifted"}}
	writeAITestFile(t, aiStatusPath(a), aiTestJSON(t, rerun))
	refresh := aiTestBatch(t, a, now)
	if refresh.AIPolicyApply == nil || requireAIFileCheck(t, refresh, d, 1).Files[0].Content != "parse_failed" {
		t.Fatal("status change did not refresh the targets")
	}
	a.sent(refresh, now)
	next := signer.issue(t, now, 2)
	a.Accept(now, aiPolicyMachine, next)
	writeAITestFile(t, path, []byte(`{"deniedMcpServers":[]}`))
	got := requireAIFileCheck(t, aiTestBatch(t, a, now), next, 2)
	if got.Files[0].CheckToken != check.Files[0].CheckToken || got.Files[0].Content != "matches" {
		t.Fatal("bundle change did not restore the original result for equal bytes")
	}
	if err := os.Remove(filepath.Join(a.dir, "bundle.json")); err != nil {
		t.Fatal(err)
	}
	if aiTestBatch(t, a, now).AIFileCheck != nil {
		t.Fatal("cached check sent without the stored bundle")
	}
}

func TestAIFileCheckKey(t *testing.T) {
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	firstKey := bytes.Repeat([]byte{1}, 32)
	secondKey := bytes.Repeat([]byte{2}, 32)
	a.rand = bytes.NewReader(firstKey)
	path := filepath.Join(a.dir, "check.key")
	d := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, d)
	data := []byte("{}")
	writeAITestFile(t, aiTargetPath(t, a, aipolicy.FileClaudeSettings), data)
	requireToken := func(key []byte) {
		t.Helper()
		c := requireAIFileCheck(t, aiTestBatch(t, a, now), d, 1)
		if c.Files[0].CheckToken != aipolicy.CheckToken(key, data) {
			t.Fatal("check token does not match the persisted key")
		}
		requirePrivateBytes(t, path, key)
	}
	requireToken(firstKey)
	initial, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	requireToken(firstKey)
	a = &aiPolicyAgent{dir: a.dir, fs: a.fs, goos: a.goos, rand: bytes.NewReader(secondKey)}
	requireToken(firstKey)
	if after, err := os.Stat(path); err != nil || !os.SameFile(initial, after) {
		t.Fatal("valid check key replaced")
	}
	if err := writePrivateFile(path, firstKey[:31]); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	requireToken(secondKey)
}

func TestAIFileCheckKeyFailure(t *testing.T) {
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	d := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, d)
	path := filepath.Join(a.dir, "check.key")
	a.rand = bytes.NewReader(make([]byte, 31))
	if aiTestBatch(t, a, now).AIFileCheck != nil {
		t.Fatal("check sent after a short random read")
	}
	requireAIPolicyAbsent(t, a, "check.key")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	a.rand = bytes.NewReader(make([]byte, 64))
	if aiTestBatch(t, a, now).AIFileCheck != nil {
		t.Fatal("check sent without a durable check key")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	requireAIFileCheck(t, aiTestBatch(t, a, now), d, 1)
}

func TestAIPolicyObservation(t *testing.T) {
	a, signer, now := newAIHelperTest(t, runtime.GOOS)
	d := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, d)
	requireBatch := func(at time.Time, apply, check bool) model.ObservationBatch {
		t.Helper()
		batch := aiTestBatch(t, a, at)
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(aiTestJSON(t, batch), &fields); err != nil {
			t.Fatal(err)
		}
		_, hasApply := fields["ai_policy_apply"]
		_, hasCheck := fields["ai_file_check"]
		if hasApply != apply || hasCheck != check {
			t.Fatalf("got relay %t, check %t, want %t, %t", hasApply, hasCheck, apply, check)
		}
		return batch
	}
	batch := requireBatch(now, true, true)
	a.sent(batch, now)
	requireBatch(now.Add(time.Minute), false, false)
	writeAIConfig(t, a, d.PublicKey)
	changed := now.Add(2 * time.Minute)
	a.sent(requireBatch(changed, true, false), changed)
	requireBatch(now.Add(6*time.Hour-time.Nanosecond), false, false)
	due := now.Add(6 * time.Hour)
	requireBatch(due, false, true)
	a.sent(requireBatch(due.Add(time.Minute), false, true), due.Add(time.Minute))
	requireBatch(changed.Add(6*time.Hour), true, false)
}
