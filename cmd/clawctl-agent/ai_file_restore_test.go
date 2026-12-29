package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

type restoreTest struct {
	t       *testing.T
	exec    aiFileRestoreExecutor
	job     model.JobResponse
	key     ed25519.PrivateKey
	grant   aipolicy.RestoreGrant
	config  string
	slot    string
	result  string
	now     time.Time
	calls   atomic.Int32
	polls   int
	onSleep func()
}

func newRestoreTest(t *testing.T, goos string) *restoreTest {
	t.Helper()
	a, signer, now := newAIHelperTest(t, goos)
	pub := signer.key.Public().(ed25519.PublicKey)
	g := aipolicy.RestoreGrant{
		Schema: aipolicy.RestoreGrantSchema, KeyID: aipolicy.KeyID(pub), MachineID: signer.machine,
		JobID: "t1", RestoreID: "t2", FileID: aipolicy.FileClaudeSettings, Operation: "recreate",
		Precondition: "absent", TargetDigest: aipolicy.Digest(nil), IssueRevision: 1,
		RoleDigest: aipolicy.Digest([]byte("role")), IssuedAt: aipolicy.FormatTime(now),
		ExpiresAt: aipolicy.FormatTime(now.Add(3 * time.Minute)),
	}
	g.TupleDigest = g.Tuple().Digest()
	spec, err := aipolicy.MarshalRestoreJobSpec(aipolicy.RestoreJobSpec{
		Kind: aipolicy.RestoreJobKind, RestoreID: g.RestoreID, FileID: g.FileID, TupleDigest: g.TupleDigest,
	})
	if err != nil {
		t.Fatal(err)
	}
	layout, _ := aipolicy.HelperLayout(goos)
	inbox := a.dir
	if goos != "linux" {
		inbox = aiTestPath(a, layout.Inbox)
	}
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		t.Fatal(err)
	}
	f := &restoreTest{
		t: t, now: now, key: signer.key, grant: g,
		job: model.JobResponse{
			JobID: g.JobID, MachineID: "claim-machine", Spec: spec, ArtifactDigest: model.SpecDigest(spec),
			ResourceKind: model.AIFileRestoreJobKind, ResourceID: string(g.FileID), Revision: 1,
		},
		config: writeAIConfig(t, a, aipolicy.FormatPublicKey(pub)),
		slot:   filepath.Join(inbox, aipolicy.InboxGrantName),
		result: aiTestPath(a, append(layout.StatusDir, aipolicy.HelperRestoreName)),
	}
	f.exec = aiFileRestoreExecutor{
		agent: a, token: "restore-test-token", now: func() time.Time { return f.now },
		pollInterval: 5 * time.Second,
		sleep: func(ctx context.Context, d time.Duration) error {
			if d != 5*time.Second {
				t.Fatalf("sleep %s", d)
			}
			f.now = f.now.Add(d)
			f.polls++
			if f.onSleep != nil {
				f.onSleep()
			}
			return ctx.Err()
		},
	}
	return f
}

func (f *restoreTest) signed(g aipolicy.RestoreGrant) []byte {
	f.t.Helper()
	g.TupleDigest = g.Tuple().Digest()
	b, err := aipolicy.SignRestoreGrant(f.key, g)
	if err != nil {
		f.t.Fatal(err)
	}
	return append(b, '\n')
}

func (f *restoreTest) serve(reply func(http.ResponseWriter, int)) {
	f.t.Helper()
	server := httptest.NewTestServer(f.t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(f.calls.Add(1))
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/v1/ai-policy/restore-grants/t1" ||
			r.Header.Get("Authorization") != "Bearer restore-test-token" {
			f.t.Error("unexpected grant request or bearer")
		}
		reply(w, n)
	}))
	f.exec.client, f.exec.hubURL = server.Client(), server.URL+"/"
}

func (f *restoreTest) respond(raw []byte) {
	f.serve(func(w http.ResponseWriter, n int) { w.Write(raw) })
}

func (f *restoreTest) report(id, outcome string) {
	f.t.Helper()
	r := aipolicy.RestoreResult{Schema: aipolicy.RestoreResultSchema, JobID: id, Outcome: outcome}
	if outcome == "restored" || outcome == "not_needed" {
		r.VersionAfter = "ver:" + strings.Repeat("0", 32)
	}
	writeAITestFile(f.t, f.result, aiTestJSON(f.t, r))
}

func (f *restoreTest) run(outcome string, remaining []byte) {
	f.t.Helper()
	got, err := f.exec.Run(f.t.Context(), f.job)
	want := model.JobVerificationRequest{
		RuleID: "ai_file_restore", Command: "ai-file-restore", ExitCode: 0,
		StdoutExcerpt: outcome, StderrExcerpt: "", Passed: outcome == "restored" || outcome == "not_needed",
		VerifiedAt: f.now.UTC(),
	}
	if err != nil || len(got) != 1 || got[0] != want {
		f.t.Fatalf("got %+v, %v, want %+v", got, err, want)
	}
	if bytes.Contains(aiTestJSON(f.t, got), []byte(filepath.Base(filepath.Dir(f.exec.agent.dir)))) {
		f.t.Fatal("local directory in verification")
	}
	if remaining == nil {
		if _, err := os.Lstat(f.slot); !os.IsNotExist(err) {
			f.t.Fatal("grant slot still present")
		}
	} else {
		requirePrivateBytes(f.t, f.slot, remaining)
	}
}

func TestAIFileRestoreConfig(t *testing.T) {
	for _, reason := range []string{"missing", "unusable", "inbox"} {
		t.Run(reason, func(t *testing.T) {
			f := newRestoreTest(t, "linux")
			switch reason {
			case "missing":
				if err := os.Remove(f.config); err != nil {
					t.Fatal(err)
				}
			case "unusable":
				writeAITestFile(t, f.config, []byte("{}"))
			case "inbox":
				if err := os.Remove(filepath.Dir(f.slot)); err != nil {
					t.Fatal(err)
				}
			}
			f.respond(nil)
			f.run("helper_not_installed", nil)
			if f.calls.Load() != 0 {
				t.Fatal("fetched without helper")
			}
		})
	}
}

func TestAIFileRestoreFetch(t *testing.T) {
	for _, tc := range []struct {
		name, outcome string
		status        int
		body          string
	}{
		{"redirect", "grant_unavailable", 302, ""},
		{"size", "grant_unavailable", 200, strings.Repeat("x", 8193)},
		{"changed", "assignment_changed", 409, `{"code":"assignment_changed","message":"detail"}`},
		{"expired", "grant_expired", 409, `{"code":"grant_expired"}`},
		{"missing", "grant_unavailable", 404, "{}"},
		{"other", "grant_unavailable", 409, `{"code":"restored"}`},
		{"duplicate", "grant_unavailable", 409, `{"code":"x","code":"grant_expired"}`},
		{"case", "grant_unavailable", 409, `{"CODE":"grant_expired"}`},
		{"invalid", "grant_invalid", 200, "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRestoreTest(t, "linux")
			f.serve(func(w http.ResponseWriter, n int) {
				if tc.status == 302 {
					w.Header().Set("Location", "/redirected")
				}
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			})
			f.run(tc.outcome, nil)
			if f.calls.Load() != 1 {
				t.Fatalf("requests %d", f.calls.Load())
			}
		})
	}
}

func TestAIFileRestoreBinding(t *testing.T) {
	for _, change := range []string{"machine", "job", "restore", "file", "tuple", "key"} {
		t.Run(change, func(t *testing.T) {
			f := newRestoreTest(t, "linux")
			g := f.grant
			switch change {
			case "machine":
				g.MachineID = f.job.MachineID
			case "job":
				g.JobID = "t3"
			case "restore":
				g.RestoreID = "t4"
			case "file":
				g.FileID = aipolicy.FileRole
			case "tuple":
				g.IssueRevision++
			case "key":
				f.key = newAIPolicySigner(t).key
				g.KeyID = aipolicy.KeyID(f.key.Public().(ed25519.PublicKey))
			}
			// Isolate the machine/file checks by pinning the changed tuple.
			if change == "machine" || change == "file" {
				spec, err := aipolicy.ParseRestoreJobSpec(f.job.Spec)
				if err != nil {
					t.Fatal(err)
				}
				spec.TupleDigest = g.Tuple().Digest()
				f.job.Spec = aiTestJSON(t, spec)
				f.job.ArtifactDigest = model.SpecDigest(f.job.Spec)
			}
			f.respond(f.signed(g))
			f.run("grant_invalid", nil)
			if f.polls != 0 {
				t.Fatal("invalid grant reached polling")
			}
		})
	}
}

func TestAIFileRestoreSlot(t *testing.T) {
	for _, platform := range []string{"linux", "darwin", "windows"} {
		t.Run(platform, func(t *testing.T) {
			f := newRestoreTest(t, platform)
			raw := f.signed(f.grant)
			f.respond(raw)
			writeAITestFile(t, f.slot, []byte("old"))
			old, err := os.Open(f.slot)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			f.onSleep = func() {
				requirePrivateBytes(t, f.slot, raw)
				data := make([]byte, 3)
				if _, err := old.ReadAt(data, 0); err != nil || string(data) != "old" {
					t.Fatal("slot updated in place")
				}
				if f.polls == 1 {
					f.report("t3", "write_failed")
				} else {
					f.report("t1", "restored")
				}
			}
			f.run("restored", nil)
			if f.polls != 2 {
				t.Fatal("did not ignore another job")
			}
		})
	}
}

func TestAIFileRestoreOutcomes(t *testing.T) {
	for _, outcome := range slices.Concat(aipolicy.RestoreTerminalOutcomes, []string{"grant_invalid"}) {
		t.Run(outcome, func(t *testing.T) {
			t.Parallel()
			f := newRestoreTest(t, "linux")
			f.respond(f.signed(f.grant))
			f.onSleep = func() { f.report("t1", outcome) }
			f.run(outcome, nil)
			if f.polls != 1 || f.calls.Load() != 1 {
				t.Fatalf("polls %d requests %d", f.polls, f.calls.Load())
			}
		})
	}
}

func TestAIFileRestoreRefresh(t *testing.T) {
	for _, reason := range []string{"near", "expired", "rate", "failure"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			f := newRestoreTest(t, "linux")
			first := f.signed(f.grant)
			delay := 5 * time.Second
			if reason == "near" {
				delay = 90 * time.Second
			}
			g := f.grant
			g.IssuedAt = aipolicy.FormatTime(f.now.Add(delay))
			g.ExpiresAt = aipolicy.FormatTime(f.now.Add(delay + 3*time.Minute))
			second := f.signed(g)
			f.serve(func(w http.ResponseWriter, n int) {
				switch {
				case n == 1:
					w.Write(first)
				case reason == "failure":
					w.WriteHeader(http.StatusConflict)
					w.Write([]byte(`{"code":"assignment_changed"}`))
				default:
					w.Write(second)
				}
			})
			start := f.now
			f.onSleep = func() {
				elapsed := f.now.Sub(start)
				if elapsed <= delay {
					requirePrivateBytes(t, f.slot, first)
					if reason != "near" {
						f.report("t1", "grant_expired")
					}
					return
				}
				requirePrivateBytes(t, f.slot, second)
				if reason == "rate" && elapsed <= delay+30*time.Second {
					if f.calls.Load() != 2 {
						t.Fatal("refreshed twice within 30 seconds")
					}
					return
				}
				f.report("t1", "not_needed")
			}
			want, calls := "not_needed", int32(2)
			if reason == "failure" {
				want = "assignment_changed"
			}
			if reason == "rate" {
				calls++
			}
			f.run(want, nil)
			if f.calls.Load() != calls {
				t.Fatalf("requests %d, want %d", f.calls.Load(), calls)
			}
		})
	}
}

func TestAIFileRestoreTimeout(t *testing.T) {
	f := newRestoreTest(t, "linux")
	f.respond(f.signed(f.grant))
	start := f.now
	f.report("t1", "helper_timeout")
	f.onSleep = func() {
		if f.polls == 2 {
			writeAITestFile(t, f.result, []byte(`{"schema":"ai-restore-result/v2","job_id":"t1","outcome":"restored","version_after":""}`))
		}
	}
	f.run("helper_timeout", nil)
	if f.now.Sub(start) != 10*time.Minute || f.polls != 120 {
		t.Fatalf("elapsed %v, polls %d", f.now.Sub(start), f.polls)
	}
}

func TestAIFileRestoreCleanup(t *testing.T) {
	f := newRestoreTest(t, "linux")
	raw := f.signed(f.grant)
	f.respond(raw)
	next := f.grant
	next.JobID = "t5"
	other := f.signed(next)
	f.onSleep = func() {
		requirePrivateBytes(t, f.slot, raw)
		if err := writePrivateFile(f.slot, other); err != nil {
			t.Fatal(err)
		}
		f.report("t1", "precondition_changed")
	}
	f.run("precondition_changed", other)
}

func TestAIFileRestoreCancel(t *testing.T) {
	f := newRestoreTest(t, "linux")
	f.respond(f.signed(f.grant))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.onSleep = cancel
	got, err := f.exec.Run(ctx, f.job)
	if !errors.Is(err, context.Canceled) || len(got) != 0 {
		t.Fatalf("got %+v, %v", got, err)
	}
	requireAIPolicyAbsent(t, f.exec.agent, aipolicy.InboxGrantName)
}

func TestAIFileRestoreErrors(t *testing.T) {
	f := newRestoreTest(t, "linux")
	f.respond(f.signed(f.grant))
	if err := os.Mkdir(f.slot+".new", 0o700); err != nil {
		t.Fatal(err)
	}
	f.run("grant_unavailable", nil)
	exec := kindExecutor{}.withKind(model.AIFileRestoreJobKind, f.exec)
	// A duplicate key can itself contain local error text.
	path := filepath.Dir(f.slot)
	key, _ := json.Marshal(path)
	f.job.Spec = []byte(`{"kind":"ai-file-restore",` + string(key) + `:1,` + string(key) + `:2}`)
	for _, e := range []executor{exec, f.exec} {
		got, err := e.Run(t.Context(), f.job)
		var rejected *rejectError
		if len(got) != 0 || !errors.As(err, &rejected) || rejected.Detail != "grant_invalid" || strings.Contains(err.Error(), path) {
			t.Fatalf("unexpected rejection: %+v, %v", got, err)
		}
	}
}

func TestAIFileRestoreRegistration(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	r, err := newJobsRunner(jobsOptions{JournalPath: filepath.Join(t.TempDir(), "journal")})
	if err != nil {
		t.Fatal(err)
	}
	e, ok := r.executor.(kindExecutor).executors[model.AIFileRestoreJobKind].(aiFileRestoreExecutor)
	if !ok || e.pollInterval != 5*time.Second || e.now == nil || e.sleep == nil || e.client == nil || e.agent == nil {
		t.Fatal("restore executor registration")
	}
	var checkin model.Checkin
	advertiseJobCapabilities(&checkin)
	if !checkin.AIFileRestoreV1 || model.AIFileRestoreCapability != "ai_file_restore_v1" ||
		!bytes.Contains(aiTestJSON(t, checkin), []byte(`"ai_file_restore_v1":true`)) {
		t.Fatal("missing check-in capability")
	}
}

func TestAIFileRestoreWatermark(t *testing.T) {
	f := newRestoreTest(t, "linux")
	journal := filepath.Join(t.TempDir(), "private-watermarks")
	hub := &scriptedHub{t: t, steps: []hubStep{watermarkRejection(f.job.JobID)}}
	server := newHubServer(t, hub)
	r, err := newJobsRunner(jobsOptions{HubURL: server.URL, Token: "agent-token", JournalPath: journal})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(journal, 0o700); err != nil {
		t.Fatal(err)
	}
	r.process(t.Context(), f.job, model.JobLeaseResponse{LeaseToken: "lease"})
	records := hub.assertDone(t)
	if len(records) != 1 || bytes.Contains(records[0].Body, []byte(filepath.Base(journal))) {
		t.Fatal("private watermark path in rejection")
	}
}

func TestAIFileRestoreDigest(t *testing.T) {
	f := newRestoreTest(t, "linux")
	f.job.Spec = []byte(`{"kind":"ai-file-restore","artifact":{}}`)
	runScript(t, []hubStep{
		nextStep(f.job), claimStep(f.job.JobID), rejectStep(f.job.JobID, deploy.PreconditionFailed, 1, "grant_invalid"), noJobStep(),
	}, filepath.Join(t.TempDir(), "journal"), f.exec)
}
