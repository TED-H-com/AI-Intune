package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func restoreAssignment(t *testing.T, f jobsFixture, mode, key string) {
	t.Helper()
	req := store.AIAssignmentRequest{ScopeType: "machine", ScopeID: f.machine.id, Mode: mode}
	if mode == "role" {
		req.Role = "client"
		req.RoleRevision = 1
	}
	p, err := f.store.PreviewAIAssignment(req)
	if err != nil {
		t.Fatal(err)
	}
	req.ExpectedAssignmentRevision, req.PreviewDigest = &p.CurrentRevision, p.PreviewDigest
	if _, err = f.store.AssignAIRole(req, store.AIWrite{Actor: "admin", Key: key}); err != nil {
		t.Fatal(err)
	}
}

func seedAIFileRestore(t *testing.T, f jobsFixture) ed25519.PublicKey {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.store.ConfigureAIPolicySigner(key)
	req := store.AIRoleRequest{Draft: json.RawMessage(`{"schema":"ai-role/v1","role":"client","tools":["claude"]}`)}
	p, err := f.store.PreviewAIRole(req)
	if err != nil {
		t.Fatal(err)
	}
	req.ExpectedRevision, req.PreviewDigest = &p.CurrentRevision, p.PreviewDigest
	if _, err = f.store.PublishAIRole(req, store.AIWrite{Actor: "admin", Key: "publish"}); err != nil {
		t.Fatal(err)
	}
	restoreAssignment(t, f, "role", "assign")
	now := f.store.Now().UTC().Truncate(time.Second)
	answer, err := f.store.RecordCheckinAnswer(f.machine.id, model.Checkin{SentAt: now, AIPolicyV1: true, AIFileRestoreV1: true}, now)
	if err != nil || answer.AIPolicy == nil {
		t.Fatal("missing delivery", err)
	}
	v, err := aipolicy.OpenBundle(answer.AIPolicy.Bundle, pub)
	if err != nil {
		t.Fatal(err)
	}
	a := &model.AIPolicyApply{Helper: model.AIHelperInstalled, Status: &model.AIHelperStatus{
		Schema: "ai-policy-status/v2", HelperVersion: "1.2.3", State: "partial", Enabled: true, IssueRevision: v.Envelope.IssueRevision,
		EnvelopeDigest: v.Digest, CheckedAt: aipolicy.FormatTime(now), Files: []model.AIHelperFile{
			{FileID: string(aipolicy.FileClaudeSettings), Result: "drifted", Authority: "created", Version: "ver:0123456789abcdef0123456789abcdef"},
		}}}
	c := &model.AIFileCheck{Schema: "ai-file-check/v1", RulesetVersion: "ai-file-rules/1", IssueRevision: v.Envelope.IssueRevision, EnvelopeDigest: v.Digest}
	for _, id := range model.AIFileIDs {
		c.Files = append(c.Files, model.AIFileCheckFile{FileID: id, PathState: "regular", CheckToken: "ct:0123456789abcdef01234567", Content: "matches", Secret: model.AIFileSecret{Status: "none"}})
	}
	c.Files[0].Secret = model.AIFileSecret{Status: "found", Categories: []string{"jwt"}, Count: 1}
	c.Files[0].Content = "drifted"
	c.Files[0].Drift = &model.AIFileDrift{Categories: []string{"key_missing", "value_invalid"}, Count: 2}
	if err = f.store.RecordObservation(f.machine.id, model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		Identity: model.Identity{Hostname: "restore", OS: "Ubuntu 24.04", Kernel: "linux", Arch: "amd64", UnixUser: "example-user"}, AIPolicyApply: a, AIFileCheck: c}, now); err != nil {
		t.Fatal(err)
	}
	return pub
}

const restoreAPI = "/v1/operator/ai-file-restores"
const restoreGrants = "/v1/ai-policy/restore-grants/"

func TestAIFileRestoreAPI(t *testing.T) {
	f := settingAPIFixture(t)
	seedAIFileRestore(t, f)
	doc := readOperatorOpenAPIDocument(t)
	validate := func(pattern string, rec *httptest.ResponseRecorder, status int, out any) {
		t.Helper()
		decodeSettingJSON(t, rec, status, out)
		op := openAPIDocumentOperation(t, doc, pattern)
		schema := openAPIDocumentSuccessSchema(t, op, strconv.Itoa(status))
		if problems := (openAPIValidator{root: doc}).validate("$", schema, decodeOpenAPIJSON(t, rec.Body.Bytes()), true); len(problems) > 0 {
			t.Fatal(problems)
		}
	}
	req := store.AIFileRestoreRequest{MachineID: f.machine.id, FileID: aipolicy.FileClaudeSettings}
	var plan store.AIFileRestorePlan
	validate("POST "+restoreAPI+"/preview", settingPost(t, f, restoreAPI+"/preview", "", req), 200, &plan)
	req.PreviewDigest = plan.PreviewDigest
	req.ConfirmMachineID = "wrong"
	assertAPIError(t, settingPost(t, f, restoreAPI, "wrong", req), 400, "confirmation_mismatch")
	req.ConfirmMachineID = f.machine.id
	assertAPIError(t, settingPost(t, f, restoreAPI, "", req), 400, store.OperatorCodeIdempotencyKeyRequired)
	var result, replay store.AIFileRestoreResult
	validate("POST "+restoreAPI, settingPost(t, f, restoreAPI, "approval", req), 201, &result)
	rec := settingPost(t, f, restoreAPI, "approval", req)
	validate("POST "+restoreAPI, rec, 200, &replay)
	if result.Replayed || !replay.Replayed || rec.Header().Get("Idempotency-Replayed") != "true" || result.JobID == "" || result.JobID != replay.JobID {
		t.Fatal("invalid replay")
	}
	assertAPIError(t, settingPost(t, f, restoreAPI+"/preview", "", req), 409, "restore_in_progress")
	var list store.AIFileRestoreList
	validate("GET "+restoreAPI, openAPIViewRequest(f.mux, restoreAPI+"?machine="+f.machine.id), 200, &list)
	if len(list.Restores) != 1 || list.Restores[0].JobID != result.JobID {
		t.Fatal("missing restore")
	}
	assertAPIError(t, openAPIViewRequest(f.mux, restoreAPI), 400, "BAD_REQUEST")
	(&hub{store: f.store}).reapJobs(f.store.Now().Add(30 * time.Minute))
	rows, err := f.store.AIFileRestores(f.machine.id, 1)
	if err != nil || len(rows) != 1 || rows[0].Outcome != "expired" {
		t.Fatal("reaper did not expire approval", err)
	}
}

func TestAIFileRestoreAuthority(t *testing.T) {
	f := settingAPIFixture(t)
	admin, err := f.store.CreateFirstAdmin("admin", "a sufficiently long password")
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := f.store.CreateServiceToken(store.ServiceToken{Name: "restore-reader", Scope: "view", ExpiresAt: f.store.Now().Add(time.Hour), Allowlist: []string{"GET " + restoreAPI}}, admin.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	b := newOperatorBoundary(f.mux, &boundaryAuthorizer{}, f.store, operatorRoutePolicies, testOperatorAuthority)
	for _, path := range []string{restoreAPI, restoreAPI + "/preview", restoreAPI + "?machine=" + f.machine.id} {
		method, want := "POST", 401
		if strings.Contains(path, "?") {
			method, want = "GET", 200
		}
		r := newBoundaryRequest(method, path, strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	path := restoreGrants + "missing"
	assertAPIError(t, requestJobAPI(t, f.mux, "GET", path, secret, nil), 401, model.ErrUnauthorized)
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, verifiedOperatorRequest(httptest.NewRequest("GET", path, nil), operatorauth.Admin))
	assertAPIError(t, rec, 401, model.ErrUnauthorized)
}

func TestRestoreGrant(t *testing.T) {
	clock := jobsTestNow
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	mux := http.NewServeMux()
	(&hub{store: st}).machineAndPublicRoutes(mux)
	enrollment, err := st.CreateEnrollToken("restore-machine", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	id, bearer, err := st.RedeemEnrollToken(enrollment, model.EnrollRequest{SchemaVersion: model.SchemaVersion, EnrollToken: enrollment, Hostname: "restore-machine", OS: "linux", Arch: "amd64", UnixUser: "example-user"}, clock)
	if err != nil {
		t.Fatal(err)
	}
	f := jobsFixture{store: st, mux: mux, machine: enrolled{id: id, token: bearer}}
	pub := seedAIFileRestore(t, f)
	req := store.AIFileRestoreRequest{MachineID: f.machine.id, FileID: aipolicy.FileClaudeSettings}
	plan, err := f.store.PreviewAIFileRestore(req)
	if err != nil {
		t.Fatal(err)
	}
	req.PreviewDigest, req.ConfirmMachineID = plan.PreviewDigest, req.MachineID
	r, err := f.store.ApplyAIFileRestore(req, store.AIWrite{Actor: "admin", Key: "approve"})
	if err != nil {
		t.Fatal(err)
	}
	now := f.store.Now().UTC().Truncate(time.Second)
	path := restoreGrants + r.JobID
	get := func() *httptest.ResponseRecorder {
		t.Helper()
		rec := requestJobAPI(t, f.mux, "GET", path, f.machine.token, nil)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("grant may be cached")
		}
		return rec
	}
	assertAPIError(t, get(), 404, "grant_unavailable")
	assertAPIError(t, requestJobAPI(t, f.mux, "GET", restoreGrants+"missing", f.machine.token, nil), 404, "grant_unavailable")
	token, err := f.store.ClaimJob(r.JobID, f.machine.id, now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	assertAPIError(t, get(), 404, "grant_unavailable")
	if _, err = f.store.AdvanceJobByAgent(r.JobID, f.machine.id, token, deploy.Start, now); err != nil {
		t.Fatal(err)
	}
	otherEnrollment, err := st.CreateEnrollToken("other", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, other, err := st.RedeemEnrollToken(otherEnrollment, model.EnrollRequest{SchemaVersion: model.SchemaVersion, EnrollToken: otherEnrollment, Hostname: "other", OS: "linux", Arch: "amd64", UnixUser: "example-user"}, clock)
	if err != nil {
		t.Fatal(err)
	}
	assertAPIError(t, requestJobAPI(t, f.mux, "GET", path, other, nil), 404, "grant_unavailable")
	rec := get()
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("grant HTTP %d", rec.Code)
	}
	g, err := aipolicy.OpenRestoreGrant(rec.Body.Bytes(), pub)
	if err != nil || g.RestoreID != r.RestoreID || g.JobID != r.JobID || g.TupleDigest != plan.TupleDigest || g.MachineID != f.machine.id ||
		g.IssueRevision != plan.IssueRevision || g.TargetDigest != plan.TargetDigest || g.Precondition != plan.Precondition || g.Operation != plan.Operation || g.FileID != plan.FileID {
		t.Fatal("unexpected grant", err)
	}
	rows, err := f.store.AIFileRestores(f.machine.id, 1)
	if err != nil || len(rows) != 1 || g.RoleDigest != rows[0].RoleDigest || g.TupleDigest != rows[0].TupleDigest {
		t.Fatal("grant differs from approval")
	}
	deadline, err := time.Parse(time.RFC3339, rows[0].Deadline)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{deadline, deadline.Add(time.Second)} {
		clock = at
		assertAPIError(t, get(), 409, "grant_expired")
	}
	clock = now
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.store.DB().Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE jobs SET lease_expires_at=?", aipolicy.FormatTime(now))
	assertAPIError(t, get(), 404, "grant_unavailable")
	exec("UPDATE jobs SET lease_expires_at=?", aipolicy.FormatTime(now.Add(time.Hour)))
	restoreAssignment(t, f, "none", "unassign")
	assertAPIError(t, get(), 409, "assignment_changed")
	restoreAssignment(t, f, "role", "reassign")
	exec("UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?", f.machine.id)
	assertAPIError(t, get(), 409, "assignment_changed")
	exec("UPDATE machine_registry SET execution_policy='managed' WHERE machine_id=?", f.machine.id)
	if get().Code != 200 {
		t.Fatal("restored assignment refused")
	}
	later := now.Add(25 * time.Hour)
	if err = f.store.RecordCheckin(f.machine.id, model.Checkin{SentAt: later, AIPolicyV1: true, AIFileRestoreV1: true}, later); err != nil {
		t.Fatal(err)
	}
	assertAPIError(t, get(), 409, "assignment_changed")
	exec("UPDATE ai_file_restores SET outcome='expired',finished_at=?", aipolicy.FormatTime(now))
	assertAPIError(t, get(), 404, "grant_unavailable")

	// Approve just before the new issue expires, with a lease and approval
	// deadline that both extend past issue expiry.
	report, err := st.AIPolicyReport(id)
	if err != nil {
		t.Fatal(err)
	}
	latest := report.Machines[0].Latest
	expires, err := time.Parse(time.RFC3339, latest.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	clock = expires.Add(-time.Minute)
	status := &model.AIHelperStatus{
		Schema: "ai-policy-status/v2", HelperVersion: "1.2.3", State: "partial", Enabled: true,
		IssueRevision: latest.Revision, EnvelopeDigest: latest.Digest, CheckedAt: aipolicy.FormatTime(clock),
		Files: []model.AIHelperFile{{FileID: string(req.FileID), Result: "drifted", Authority: "created", Version: plan.Precondition}},
	}
	if err := st.RecordObservation(id, model.ObservationBatch{MeasuredAt: clock, AIPolicyApply: &model.AIPolicyApply{
		Helper: model.AIHelperInstalled, Status: status}}, clock); err != nil {
		t.Fatal(err)
	}
	plan, err = st.PreviewAIFileRestore(req)
	if err != nil {
		t.Fatal(err)
	}
	req.PreviewDigest = plan.PreviewDigest
	r, err = st.ApplyAIFileRestore(req, store.AIWrite{Actor: "admin", Key: "last-minute"})
	if err != nil {
		t.Fatal(err)
	}
	path = restoreGrants + r.JobID
	token, err = st.ClaimJob(r.JobID, id, clock, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdvanceJobByAgent(r.JobID, id, token, deploy.Start, clock); err != nil {
		t.Fatal(err)
	}
	clock = expires
	assertAPIError(t, get(), 409, "grant_expired")
}

func TestAIFileRestoreCLI(t *testing.T) {
	f, deps := complianceCLIFixture(t)
	seedAIFileRestore(t, f)
	run := func(want int, args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		err := runAIWithDeps(t.Context(), args, &out, &stderr, deps)
		if code := aiExitCode(err); code != want || want == 2 && stderr.String() != "Set --confirm to the machine ID to apply.\n" {
			t.Fatalf("exit %d: %v %s", code, err, stderr.String())
		}
		return out.String()
	}
	args := []string{"ai-policy", "restore", "--machine", f.machine.id, "--file", string(aipolicy.FileClaudeSettings)}
	discover := deps.discoverHubURL
	deps.discoverHubURL = func() (string, error) {
		t.Fatal("contacted Hub for wrong confirmation")
		return "", nil
	}
	if got := run(2, append(args, "--confirm", "wrong")...); got != "" {
		t.Fatal("preview on wrong confirmation")
	}
	deps.discoverHubURL = discover
	out := run(2, args...)
	for _, want := range []string{"Machine ", "File Claude Code managed settings /etc/claude-code/managed-settings.json", "Operation Restore",
		"Effect Rewrites the role's keys in this file and keeps every other key.", "Changed key_missing, value_invalid", "Next step: Rotate the credential in this file."} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %s in %s", want, out)
		}
	}
	var plan store.AIFileRestorePlan
	if json.Unmarshal([]byte(run(2, append(args, "--json")...)), &plan) != nil || plan.FileID != aipolicy.FileClaudeSettings {
		t.Fatal("invalid JSON preview")
	}
	out = run(0, append(args, "--confirm", f.machine.id)...)
	rows, err := f.store.AIFileRestores(f.machine.id, 20)
	if err != nil || len(rows) != 1 || !strings.HasSuffix(out, "Job "+rows[0].JobID+"\n") {
		t.Fatal("missing CLI job", err)
	}
	history := []string{"ai-policy", "restores", "--machine", f.machine.id}
	out = run(0, history...)
	if !strings.HasPrefix(strings.Join(strings.Fields(out), " "), "FILE OPERATION OUTCOME CREATED JOB claude-code/managed-settings Restore Running ") || !strings.Contains(out, rows[0].JobID) {
		t.Fatal(out)
	}
	if err = f.store.FailJob(rows[0].JobID, false, f.store.Now()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run(0, history...), "Job failed") {
		t.Fatal("missing outcome")
	}
	var list store.AIFileRestoreList
	if json.Unmarshal([]byte(run(0, append(history, "--json")...)), &list) != nil || len(list.Restores) != 1 || list.Restores[0].Outcome != "job_failed" {
		t.Fatal("invalid restore history")
	}
}
