package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const aiPolicyMachine = "test-machine"

type aiPolicySigner struct {
	key       ed25519.PrivateKey
	machine   string
	execution string
	revoked   bool
	metrics   bool
	mcp       aipolicy.MCP
}

func newAIPolicySigner(t *testing.T) aiPolicySigner {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return aiPolicySigner{key: key, machine: aiPolicyMachine, execution: aipolicy.ExecutionManaged}
}

func newAIPolicyTest(t *testing.T) (*aiPolicyAgent, aiPolicySigner, time.Time) {
	t.Helper()
	a := &aiPolicyAgent{dir: filepath.Join(t.TempDir(), "ai-policy")}
	return a, newAIPolicySigner(t), time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
}

func (s aiPolicySigner) issue(t *testing.T, at time.Time, revision int64) model.AIPolicyDelivery {
	t.Helper()
	pub := s.key.Public().(ed25519.PublicKey)
	e := aipolicy.Envelope{
		Schema: aipolicy.EnvelopeSchema, KeyID: aipolicy.KeyID(pub), MachineID: s.machine,
		IssueRevision: revision, Execution: s.execution,
		IssuedAt: aipolicy.FormatTime(at), ExpiresAt: aipolicy.FormatTime(at.Add(time.Hour)),
	}
	var role []byte
	if !s.revoked {
		r := aipolicy.Role{Schema: aipolicy.RoleSchema, Role: "tester", Revision: 1}
		r.Requirements.MCP = s.mcp
		r.Requirements.Usage.ClaudeCodeMetrics = s.metrics
		var err error
		role, err = aipolicy.Canonical(r)
		if err != nil {
			t.Fatal("canonical role failed")
		}
		e.Role, e.RoleRevision, e.RoleDigest = &r.Role, r.Revision, aipolicy.Digest(role)
		e.Scope, e.ScopeID, e.AssignmentRevision = "machine", s.machine, 1
	}
	_, signed, digest, err := aipolicy.IssueEnvelope(s.key, e)
	if err != nil {
		t.Fatal(aipolicy.CodeOf(err))
	}
	raw, err := aipolicy.MarshalBundle(signed, role)
	if err != nil {
		t.Fatal(aipolicy.CodeOf(err))
	}
	return model.AIPolicyDelivery{PublicKey: aipolicy.FormatPublicKey(pub), Digest: digest, Bundle: raw}
}

func requireAIPolicyReport(t *testing.T, a *aiPolicyAgent, now time.Time, want model.AIPolicyReport) *model.AIPolicyReport {
	t.Helper()
	got := a.Report(now, aiPolicyMachine)
	if got == nil || !got.Valid() {
		t.Fatal("invalid AI policy report")
	}
	if *got != want {
		t.Fatalf("report %s (%s), want %s (%s), digest matches %t, rejected digest matches %t",
			got.State, got.Error, want.State, want.Error, got.Digest == want.Digest, got.RejectedDigest == want.RejectedDigest)
	}
	return got
}

func requireAIRejection(t *testing.T, a *aiPolicyAgent, now time.Time, stored, rejected string, code aipolicy.Code) {
	t.Helper()
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{
		State: "rejected", Digest: stored, RejectedDigest: rejected, Error: string(code),
	})
}

func requirePrivateBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := readPrivateRegularFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("unexpected contents in %s", filepath.Base(path))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s must be mode 0600", filepath.Base(path))
		}
	}
}

func requireAIPolicyState(t *testing.T, a *aiPolicyAgent, want aiPolicyState) {
	t.Helper()
	want.Schema = "ai-policy-agent-state/v1"
	if a.readState() != want {
		t.Fatal("unexpected AI policy state on disk")
	}
}

func requireAIPolicyAbsent(t *testing.T, a *aiPolicyAgent, name string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(a.dir, name)); !os.IsNotExist(err) {
		t.Fatalf("%s should be absent", name)
	}
}

func TestWritePrivateFileDurable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "file")
	for _, body := range [][]byte{[]byte("first"), bytes.Repeat([]byte("replacement"), 8192)} {
		if err := writePrivateFile(path, body); err != nil {
			t.Fatal(err)
		}
		requirePrivateBytes(t, path, body)
	}
}

func TestUsagePolicy(t *testing.T) {
	a, signer, now := newAIPolicyTest(t)
	a.usageChanged = make(chan struct{}, 1)
	check := func(on, wake bool) {
		t.Helper()
		select {
		case <-a.usageChanged:
			if !wake {
				t.Fatal("unexpected usage wakeup")
			}
		default:
			if wake {
				t.Fatal("missing usage wakeup")
			}
		}
		if a.usage.Load() != on {
			t.Fatalf("want metrics enabled = %t", on)
		}
	}
	signer.metrics = true
	role := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, role)
	check(true, true)
	a.Accept(now, aiPolicyMachine, role)
	check(true, false)
	a = &aiPolicyAgent{dir: a.dir, usageChanged: make(chan struct{}, 1)}
	a.Report(now, aiPolicyMachine)
	check(true, true)
	now = now.Add(time.Hour)
	a.Report(now, aiPolicyMachine)
	check(true, false)
	signer.revoked = true
	a.Accept(now, aiPolicyMachine, signer.issue(t, now, 2))
	check(false, true)

	signer.revoked = false
	signer.execution = aipolicy.ExecutionMonitorOnly
	future := now.Add(time.Hour)
	a.Accept(now, aiPolicyMachine, signer.issue(t, future, 3))
	check(false, false)
	a.Report(future, aiPolicyMachine)
	check(true, true)
	signer.metrics = false
	a.Accept(future, aiPolicyMachine, signer.issue(t, future, 4))
	check(false, true)
}

func TestAIPolicyReports(t *testing.T) {
	a, signer, now := newAIPolicyTest(t)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "none"})
	d := signer.issue(t, now, 1)
	// Re-encoding the bundle would lose the original whitespace.
	d.Bundle = append(d.Bundle, '\n')
	a.Accept(now, aiPolicyMachine, d)
	requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), d.Bundle)
	expected := aiPolicyState{Schema: "ai-policy-agent-state/v1", PublicKey: d.PublicKey}
	raw, err := json.Marshal(expected)
	if err != nil {
		t.Fatal("cannot encode state")
	}
	requirePrivateBytes(t, filepath.Join(a.dir, "state.json"), raw)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(a.dir)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatal("AI policy directory must be mode 0700")
		}
	}
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: d.Digest})
	signer.revoked = true
	revoke := signer.issue(t, now, 2)
	a.Accept(now, aiPolicyMachine, revoke)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "revoked", Digest: revoke.Digest})
	signer.revoked = false
	signer.execution = aipolicy.ExecutionMonitorOnly
	monitor := signer.issue(t, now, 3)
	a.Accept(now, aiPolicyMachine, monitor)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "monitor_only", Digest: monitor.Digest})
	now = now.Add(time.Hour)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "expired", Digest: monitor.Digest})
}

func TestAIPolicyRejections(t *testing.T) {
	_, signer, now := newAIPolicyTest(t)
	previous := signer.issue(t, now, 5)
	next := signer.issue(t, now, 6)
	oversize := next
	oversize.Bundle = append(bytes.Clone(next.Bundle), bytes.Repeat([]byte(" "), aipolicy.MaxBundleBytes+1-len(next.Bundle))...)
	malformed := next
	malformed.Bundle = json.RawMessage(`{`)
	mismatch := next
	mismatch.Digest = aipolicy.Digest(nil)
	badKey := next
	badKey.PublicKey = "invalid"
	otherKey := newAIPolicySigner(t).issue(t, now, 6)
	otherKey.PublicKey = next.PublicKey
	otherMachine := signer
	otherMachine.machine = "other-machine"
	var b aipolicy.Bundle
	if json.Unmarshal(next.Bundle, &b) != nil {
		t.Fatal("cannot decode test bundle")
	}
	badRole := next
	badRole.Bundle, _ = aipolicy.MarshalBundle(b.Envelope, nil)
	b.Envelope.Signature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	badSignature := next
	badSignature.Bundle, _ = json.Marshal(b)

	for _, tc := range []struct {
		name string
		d    model.AIPolicyDelivery
		code aipolicy.Code
	}{
		{"oversize", oversize, aipolicy.CodeBundleInvalid},
		{"malformed", malformed, aipolicy.CodeBundleInvalid},
		{"response_digest", mismatch, aipolicy.CodeBundleInvalid},
		{"response_key", badKey, aipolicy.CodeKeyMismatch},
		{"payload_key_id", otherKey, aipolicy.CodeKeyMismatch},
		{"signature", badSignature, aipolicy.CodeSignatureInvalid},
		{"machine", otherMachine.issue(t, now, 6), aipolicy.CodeMachineMismatch},
		{"lower_revision", signer.issue(t, now, 4), aipolicy.CodeRevisionRollback},
		{"equal_revision", signer.issue(t, now.Add(-time.Second), 5), aipolicy.CodeRevisionRollback},
		{"future", signer.issue(t, now.Add(11*time.Minute), 6), aipolicy.CodeNotYetValid},
		{"expired", signer.issue(t, now.Add(-time.Hour), 6), aipolicy.CodeExpired},
		{"role", badRole, aipolicy.CodeRoleInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &aiPolicyAgent{dir: t.TempDir()}
			a.Accept(now, aiPolicyMachine, previous)
			a.Accept(now, aiPolicyMachine, tc.d)
			requireAIRejection(t, a, now, previous.Digest, tc.d.Digest, tc.code)
			requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), previous.Bundle)
			if tc.code == aipolicy.CodeNotYetValid || tc.code == aipolicy.CodeExpired {
				requirePrivateBytes(t, filepath.Join(a.dir, "pending.json"), tc.d.Bundle)
			} else {
				requireAIPolicyAbsent(t, a, "pending.json")
			}
			success := signer.issue(t, now, 7)
			a.Accept(now, aiPolicyMachine, success)
			requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: success.Digest})
			requireAIPolicyState(t, a, aiPolicyState{PublicKey: success.PublicKey})
			requireAIPolicyAbsent(t, a, "pending.json")
		})
	}
}

func TestAIPolicyMalformedDigestLeavesFilesAlone(t *testing.T) {
	a, signer, now := newAIPolicyTest(t)
	current := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, current)
	future := signer.issue(t, now.Add(11*time.Minute), 2)
	a.Accept(now, aiPolicyMachine, future)
	statePath := filepath.Join(a.dir, "state.json")
	before, err := readPrivateRegularFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	d := newAIPolicySigner(t).issue(t, now, 3)
	for _, digest := range []string{"", "sha256:abc", "sha256:" + strings.Repeat("A", 64), d.Digest + "0"} {
		d.Digest = digest
		a.Accept(now, aiPolicyMachine, d)
		requirePrivateBytes(t, statePath, before)
		requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), current.Bundle)
		requirePrivateBytes(t, filepath.Join(a.dir, "pending.json"), future.Bundle)
		requireAIRejection(t, a, now, current.Digest, future.Digest, aipolicy.CodeNotYetValid)
	}
}

func TestAIPolicyPendingClockRecovery(t *testing.T) {
	for _, tc := range []struct {
		name       string
		issueDelta time.Duration
		clockDelta time.Duration
		code       aipolicy.Code
	}{
		{"future", 11 * time.Minute, time.Minute, aipolicy.CodeNotYetValid},
		{"expired", -time.Hour, -time.Second, aipolicy.CodeExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, signer, now := newAIPolicyTest(t)
			d := signer.issue(t, now.Add(tc.issueDelta), 1)
			d.Bundle = append(d.Bundle, '\n')
			a.Accept(now, aiPolicyMachine, d)
			requirePrivateBytes(t, filepath.Join(a.dir, "pending.json"), d.Bundle)
			requireAIPolicyState(t, a, aiPolicyState{
				PendingPublicKey: d.PublicKey, Error: string(tc.code), RejectedDigest: d.Digest,
			})
			requireAIRejection(t, a, now, "", d.Digest, tc.code)
			requireAIPolicyAbsent(t, a, "bundle.json")
			// Only the files survive an agent restart.
			a = &aiPolicyAgent{dir: a.dir}
			now = now.Add(tc.clockDelta)
			requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: d.Digest})
			requireAIPolicyState(t, a, aiPolicyState{PublicKey: d.PublicKey})
			requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), d.Bundle)
			requireAIPolicyAbsent(t, a, "pending.json")
		})
	}
}

func TestAIPolicyPendingRollback(t *testing.T) {
	a, signer, now := newAIPolicyTest(t)
	a.Accept(now, aiPolicyMachine, signer.issue(t, now, 1))
	future := signer.issue(t, now.Add(11*time.Minute), 2)
	a.Accept(now, aiPolicyMachine, future)
	// A newer bundle reached disk before its state write.
	newer := signer.issue(t, now, 3)
	if err := writePrivateFile(filepath.Join(a.dir, "bundle.json"), newer.Bundle); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Minute)
	requireAIRejection(t, a, now, newer.Digest, future.Digest, aipolicy.CodeNotYetValid)
	requireAIPolicyAbsent(t, a, "pending.json")
	requireAIPolicyState(t, a, aiPolicyState{
		PublicKey: newer.PublicKey, Error: "not_yet_valid", RejectedDigest: future.Digest,
	})
	requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), newer.Bundle)
}

func TestAIPolicyKeyChange(t *testing.T) {
	a, signer, now := newAIPolicyTest(t)
	first := signer.issue(t, now, 10)
	a.Accept(now, aiPolicyMachine, first)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: first.Digest})
	second := newAIPolicySigner(t).issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, second)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: second.Digest})
	requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), second.Bundle)
	requireAIPolicyState(t, a, aiPolicyState{PublicKey: second.PublicKey})
}

func TestAIPolicyPreviousMachine(t *testing.T) {
	a, signer, now := newAIPolicyTest(t)
	previous := signer
	previous.machine = "previous-machine"
	a.Accept(now, previous.machine, previous.issue(t, now, 10))
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "none"})
	requireAIPolicyAbsent(t, a, "bundle.json")
	requireAIPolicyState(t, a, aiPolicyState{})
	// Accept must also check the machine without an intervening report.
	a.Accept(now, previous.machine, previous.issue(t, now, 10))
	current := signer.issue(t, now, 1)
	a.Accept(now, aiPolicyMachine, current)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: current.Digest})
}

func TestAIPolicyStoredWatermarkSurvivesClockChanges(t *testing.T) {
	a, signer, now := newAIPolicyTest(t)
	current := signer.issue(t, now, 2)
	a.Accept(now, aiPolicyMachine, current)
	early := now.Add(-11 * time.Minute)
	requireAIPolicyReport(t, a, early, model.AIPolicyReport{State: "active", Digest: current.Digest})
	a.Accept(early, aiPolicyMachine, current)
	requireAIRejection(t, a, early, current.Digest, current.Digest, aipolicy.CodeNotYetValid)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: current.Digest})
	late := now.Add(time.Hour)
	older := signer.issue(t, late, 1)
	a.Accept(late, aiPolicyMachine, older)
	requireAIRejection(t, a, late, current.Digest, older.Digest, aipolicy.CodeRevisionRollback)
}

func TestAIPolicyCorruptFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		file string
		edit func([]byte) []byte
	}{
		{"bundle", "bundle.json", func([]byte) []byte { return []byte(`{`) }},
		{"large_bundle", "bundle.json", func(b []byte) []byte {
			return append(b, bytes.Repeat([]byte(" "), aipolicy.MaxBundleBytes+1-len(b))...)
		}},
		{"state", "state.json", func([]byte) []byte { return []byte(`{`) }},
		{"unknown_field", "state.json", func(b []byte) []byte {
			return append(b[:len(b)-1], `,"unknown":1}`...)
		}},
		{"renamed_field", "state.json", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"error":`), []byte(`"errors":`), 1)
		}},
		{"duplicate_field", "state.json", func(b []byte) []byte {
			return append(b[:len(b)-1], `,"error":""}`...)
		}},
		{"trailing_document", "state.json", func(b []byte) []byte { return append(b, `{}`...) }},
		{"schema", "state.json", func(b []byte) []byte {
			return bytes.Replace(b, []byte("state/v1"), []byte("state/v2"), 1)
		}},
		{"bad_rejection", "state.json", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"error":""`), []byte(`"error":"invalid"`), 1)
		}},
		{"large_state", "state.json", func(b []byte) []byte {
			return append(b, bytes.Repeat([]byte(" "), 4097-len(b))...)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, signer, now := newAIPolicyTest(t)
			a.Accept(now, aiPolicyMachine, signer.issue(t, now, 10))
			path := filepath.Join(a.dir, tc.file)
			raw, err := readPrivateRegularFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := writePrivateFile(path, tc.edit(raw)); err != nil {
				t.Fatal(err)
			}
			requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "none"})
			requireAIPolicyAbsent(t, a, "bundle.json")
			next := signer.issue(t, now, 1)
			a.Accept(now, aiPolicyMachine, next)
			requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: next.Digest})
		})
	}
}

func TestAIPolicyCrashBetweenBundleAndState(t *testing.T) {
	a, signer, now := newAIPolicyTest(t)
	a.Accept(now, aiPolicyMachine, signer.issue(t, now, 10))
	second := newAIPolicySigner(t).issue(t, now, 1)
	if err := writePrivateFile(filepath.Join(a.dir, "bundle.json"), second.Bundle); err != nil {
		t.Fatal(err)
	}
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "none"})
	requireAIPolicyAbsent(t, a, "bundle.json")
	requireAIPolicyState(t, a, aiPolicyState{})
	a.Accept(now, aiPolicyMachine, second)
	requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: second.Digest})
}

func TestAIPolicyBundleBeforeState(t *testing.T) {
	// A non-empty directory cannot be replaced by the temporary file, even
	// for privileged test users. Fail each rename independently.
	for _, blocked := range []string{"bundle.json", "state.json"} {
		t.Run(blocked, func(t *testing.T) {
			a, signer, now := newAIPolicyTest(t)
			if err := os.MkdirAll(filepath.Join(a.dir, blocked, "block"), 0o700); err != nil {
				t.Fatal(err)
			}
			d := signer.issue(t, now, 1)
			a.Accept(now, aiPolicyMachine, d)
			if blocked == "bundle.json" {
				requireAIPolicyAbsent(t, a, "state.json")
			} else {
				requirePrivateBytes(t, filepath.Join(a.dir, "bundle.json"), d.Bundle)
			}
			requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "none"})
		})
	}
}

func TestAIPolicyLogTransitions(t *testing.T) {
	var lines bytes.Buffer
	defer log.SetOutput(log.Writer())
	defer log.SetFlags(log.Flags())
	defer log.SetPrefix(log.Prefix())
	log.SetOutput(&lines)
	log.SetFlags(0)
	log.SetPrefix("")
	a, signer, now := newAIPolicyTest(t)
	for i := range 2 {
		d := signer.issue(t, now, int64(i+1))
		a.Accept(now, aiPolicyMachine, d)
		requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: d.Digest})
	}
	current := signer.issue(t, now, 2)
	bad := signer.issue(t, now, 3)
	bad.Bundle = nil
	a.Accept(now, aiPolicyMachine, bad)
	requireAIRejection(t, a, now, current.Digest, bad.Digest, aipolicy.CodeBundleInvalid)
	bad.PublicKey = ""
	a.Accept(now, aiPolicyMachine, bad)
	for range 2 {
		requireAIRejection(t, a, now, current.Digest, bad.Digest, aipolicy.CodeKeyMismatch)
	}
	const want = "AI policy: active\nAI policy: rejected (bundle_invalid)\nAI policy: rejected (key_mismatch)\n"
	if lines.String() != want {
		t.Fatal("expected one state and code line per transition")
	}
}

type aiPolicyTransport func(*http.Request) (*http.Response, error)

func (f aiPolicyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAIPolicyCheckinCompatibility(t *testing.T) {
	a, signer, now := newAIPolicyTest(t)
	d := signer.issue(t, now, 1)
	response, err := json.Marshal(struct {
		Policy   model.AIPolicyDelivery `json:"ai_policy"`
		Future   bool                   `json:"future_field"`
		Interval int                    `json:"checkin_interval_seconds"`
	}{d, true, 120})
	if err != nil {
		t.Fatal("cannot encode response")
	}
	// Keep unrelated timer probes local and independent of the host.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	hb := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, AgentSeq: 1}
	advertiseJobCapabilities(&hb)
	hb.AIPolicy = requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "none"})
	old := httpClient
	t.Cleanup(func() { httpClient = old })
	httpClient = &http.Client{Transport: aiPolicyTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		// cmd/clawctl-hub/api.go: readAgentBody and decode use a 4 MiB
		// limit, trim whitespace, reject null and call json.Unmarshal.
		raw, err := io.ReadAll(http.MaxBytesReader(nil, req.Body, 4<<20))
		if err != nil {
			t.Fatal(err)
		}
		raw = bytes.Trim(raw, " \t\r\n")
		var c model.Checkin
		if bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &c) != nil {
			t.Fatal("check-in did not decode")
		}
		if !c.AIPolicyV1 || c.AIPolicy == nil || !c.AIPolicy.Valid() || *c.AIPolicy != *hb.AIPolicy {
			t.Fatal("missing or invalid AI policy in check-in")
		}
		var legacy struct {
			Seq int64 `json:"agent_seq"`
		}
		if json.Unmarshal(raw, &legacy) != nil || legacy.Seq != hb.AgentSeq {
			t.Fatal("legacy Hub did not decode check-in")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(response))}, nil
	})}
	const endpoint = "http://hub.test/v1/checkins"
	var resp model.CheckinResponse
	if err := postJSON(t.Context(), endpoint, "", hb, &resp); err != nil {
		t.Fatal("check-in response did not decode")
	}
	if resp.CheckinIntervalSeconds != 120 || resp.AIPolicy == nil || resp.AIPolicy.PublicKey != d.PublicKey ||
		resp.AIPolicy.Digest != d.Digest || !bytes.Equal(resp.AIPolicy.Bundle, d.Bundle) {
		t.Fatal("unexpected policy delivery")
	}
	a.Accept(now, aiPolicyMachine, *resp.AIPolicy)
	hb.AIPolicy = requireAIPolicyReport(t, a, now, model.AIPolicyReport{State: "active", Digest: d.Digest})
	var legacy struct {
		Interval int `json:"checkin_interval_seconds"`
	}
	if err := postJSON(t.Context(), endpoint, "", hb, &legacy); err != nil || legacy.Interval != 120 {
		t.Fatal("legacy agent did not decode response")
	}
}
