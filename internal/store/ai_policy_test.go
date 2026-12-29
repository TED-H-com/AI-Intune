package store

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const aiTestDraft = `{"schema":"ai-role/v1","role":"client","tools":["codex","claude"]}`

type aiFixture struct {
	t   *testing.T
	s   *Store
	now time.Time
	id  string
	pub ed25519.PublicKey
}

func newAIFixture(t *testing.T) *aiFixture {
	t.Helper()
	f := &aiFixture{t: t, s: newTestStore(t), now: time.Date(2026, 12, 10, 13, 14, 15, 0, time.UTC)}
	f.s.nowFn = func() time.Time { return f.now }
	f.id = mustEnroll(t, f.s, "ai-box", f.now)
	f.exec("UPDATE machine_registry SET channel='canary' WHERE machine_id=?", f.id)
	return f
}

func (f *aiFixture) sign() {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.pub = pub
	f.s.ConfigureAIPolicySigner(key)
}

func (f *aiFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.s.db.Exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *aiFixture) count(q string, want int) {
	f.t.Helper()
	var n int
	if err := f.s.db.QueryRow(q).Scan(&n); err != nil || n != want {
		f.t.Fatalf("count=%d want %d err=%v", n, want, err)
	}
}

func aiWriteTest(key string) AIWrite {
	return AIWrite{Actor: "admin", Key: key, Audit: AuditEntry{AuthSubject: "admin"}}
}

func aiRefusal(t *testing.T, err error, want string) {
	t.Helper()
	var e *OperatorRequestError
	if !errors.As(err, &e) || e.Code != want {
		t.Fatalf("expected %s, got %v", want, err)
	}
}

func (f *aiFixture) publish(draft string) AIRoleRequest {
	f.t.Helper()
	req := AIRoleRequest{Draft: json.RawMessage(draft)}
	p, err := f.s.PreviewAIRole(req)
	if err != nil {
		f.t.Fatal(err)
	}
	req.ExpectedRevision, req.PreviewDigest = &p.CurrentRevision, p.PreviewDigest
	r, err := f.s.PublishAIRole(req, aiWriteTest(newID()))
	if err != nil || r.Digest != p.Digest || r.Revision != p.Revision || r.Replayed || r.Unchanged {
		f.t.Fatalf("publish failed: %v", err)
	}
	return req
}

func (f *aiFixture) assign(scope, mode string, rev int64) AIAssignmentRequest {
	f.t.Helper()
	req := AIAssignmentRequest{ScopeType: "machine", ScopeID: scope, Mode: mode}
	if scope == "canary" || scope == "stable" {
		req.ScopeType = "channel"
	}
	if mode == "role" {
		req.Role, req.RoleRevision = "client", rev
	}
	p, err := f.s.PreviewAIAssignment(req)
	if err != nil {
		f.t.Fatal(err)
	}
	req.ExpectedAssignmentRevision, req.PreviewDigest = &p.CurrentRevision, p.PreviewDigest
	write := aiWriteTest(newID())
	result, err := f.s.AssignAIRole(req, write)
	if err != nil || result.Replayed || result.Assignment.AssignmentRevision != p.AssignmentRevision {
		f.t.Fatalf("assignment failed: %v", err)
	}
	replay, err := f.s.AssignAIRole(req, write)
	if err != nil || !replay.Replayed || replay.Assignment != result.Assignment {
		f.t.Fatalf("assignment replay: %v", err)
	}
	return req
}

func TestAIRolePublish(t *testing.T) {
	f := newAIFixture(t)
	s := f.s
	req := AIRoleRequest{Draft: json.RawMessage(aiTestDraft)}
	p, err := s.PreviewAIRole(req)
	if err != nil || p.Revision != 1 || p.CurrentRevision != 0 || len(p.Targets) != 3 || p.Targets[1].Deliver ||
		len(p.Diff.Tools.Added) != 2 || p.PreviewDigest != digestOf("ai-role:v1:client:0:"+p.Digest) {
		t.Fatalf("preview failed: %v", err)
	}
	req.PreviewDigest = p.PreviewDigest
	_, err = s.PublishAIRole(req, aiWriteTest("missing"))
	aiRefusal(t, err, "missing_expected_revision")
	req.ExpectedRevision = &p.CurrentRevision
	first, err := s.PublishAIRole(req, aiWriteTest("first"))
	if err != nil || first.Unchanged || first.Revision != 1 || first.Digest != p.Digest {
		t.Fatalf("publish: %v", err)
	}
	replay, err := s.PublishAIRole(req, aiWriteTest("first"))
	if err != nil || !replay.Replayed || replay.Digest != first.Digest {
		t.Fatalf("replay: %v", err)
	}
	_, err = s.PublishAIRole(req, aiWriteTest("conflict"))
	aiRefusal(t, err, "revision_conflict")
	req.ExpectedRevision = &first.Revision
	_, err = s.PublishAIRole(req, aiWriteTest("stale"))
	aiRefusal(t, err, "stale_preview")
	unchanged, err := s.PreviewAIRole(req)
	if err != nil || !unchanged.Unchanged || unchanged.Revision != 1 || unchanged.Digest != first.Digest {
		t.Fatal("unchanged preview")
	}
	req.PreviewDigest = unchanged.PreviewDigest
	result, err := s.PublishAIRole(req, aiWriteTest("same"))
	if err != nil || !result.Unchanged || result.Revision != 1 {
		t.Fatal("unchanged publish")
	}
	f.sign()
	f.assign("canary", "role", 1)
	req.Draft = json.RawMessage(`{"schema":"ai-role/v1","role":"client","tools":["claude"]}`)
	_, err = s.PublishAIRole(req, aiWriteTest("first"))
	aiRefusal(t, err, OperatorCodeIdempotencyConflict)
	next, err := s.PreviewAIRole(req)
	if err != nil || next.Revision != 2 || next.OlderAssignments != 1 || len(next.Diff.Tools.Removed) != 1 {
		t.Fatal("second preview")
	}
	req.PreviewDigest = digestOf("ai-role:v1:client:0:" + next.Digest)
	_, err = s.PublishAIRole(req, aiWriteTest("wrong-revision"))
	aiRefusal(t, err, "stale_preview")
	req.PreviewDigest = next.PreviewDigest
	if _, err := s.PublishAIRole(req, aiWriteTest("second")); err != nil {
		t.Fatal(err)
	}
	detail, err := s.AIRole("client", 1)
	if err != nil || len(detail.Revisions) != 2 || detail.Document.Revision != 1 || detail.Revisions[0].Digest != next.Digest {
		t.Fatal("revision selection")
	}
	bad := AIRoleRequest{Draft: json.RawMessage(`{"schema":"ai-role/v1","role":"client","tools":["invalid-private-value"]}`)}
	_, err = s.PublishAIRole(bad, aiWriteTest("bad"))
	aiRefusal(t, err, "role_invalid")
	if !strings.Contains(err.Error(), "tools[0]") || strings.Contains(err.Error(), "invalid-private-value") {
		t.Fatal("invalid error path")
	}
	f.count("SELECT count(*) FROM ai_roles", 2)
	f.count("SELECT count(*) FROM audit_log WHERE action='ai-role-publish' AND auth_subject='admin' AND detail LIKE 'revision=%digest=sha256:%'", 2)
	f.count("SELECT count(*) FROM audit_log WHERE detail LIKE '%invalid-private-value%'", 0)
}

func TestAIAssignmentAndEffectiveRole(t *testing.T) {
	f := newAIFixture(t)
	f.publish(aiTestDraft)
	req := AIAssignmentRequest{ScopeType: "channel", ScopeID: "canary", Mode: "role", Role: "client", RoleRevision: 1}
	_, err := f.s.PreviewAIAssignment(req)
	aiRefusal(t, err, "signing_key_unavailable")
	f.sign()
	for _, tc := range []struct{ scope, id, mode, code string }{
		{"channel", "test", "none", "scope_not_found"}, {"machine", "missing", "none", "scope_not_found"},
		{"channel", "canary", "inherit", "role_invalid"}, {"machine", f.id, "role", "role_not_found"},
	} {
		r := AIAssignmentRequest{ScopeType: tc.scope, ScopeID: tc.id, Mode: tc.mode}
		if r.Mode == "role" {
			r.Role, r.RoleRevision = "unknown", 2
		}
		_, err := f.s.AssignAIRole(r, aiWriteTest(newID()))
		aiRefusal(t, err, tc.code)
		if r.Mode == "inherit" && !strings.Contains(err.Error(), "mode") {
			t.Fatal("missing mode path")
		}
	}
	preview, err := f.s.PreviewAIAssignment(req)
	if err != nil || len(preview.Machines) != 1 || preview.Machines[0].Eligibility != "agent_update_required" ||
		preview.Machines[0].Before.Source != "none" || preview.Machines[0].After.Role != "client" {
		t.Fatal("channel preview")
	}
	_, err = f.s.AssignAIRole(req, aiWriteTest("missing"))
	aiRefusal(t, err, "missing_expected_revision")
	stale := req
	stale.ExpectedAssignmentRevision = &preview.CurrentRevision
	stale.PreviewDigest = digestOf("another assignment")
	_, err = f.s.AssignAIRole(stale, aiWriteTest("stale"))
	aiRefusal(t, err, "stale_preview")
	channel := f.assign("canary", "role", 1)
	_, err = f.s.AssignAIRole(channel, aiWriteTest("conflict"))
	aiRefusal(t, err, "revision_conflict")
	check := func(role, source string, rev int64) {
		t.Helper()
		report, err := f.s.AIPolicyReport(f.id)
		if err != nil || len(report.Machines) != 1 {
			t.Fatal("missing machine report")
		}
		got := report.Machines[0].Effective
		if got.Role != role || got.Source != source || got.AssignmentRevision != rev {
			t.Fatalf("effective mismatch at %s %d", source, rev)
		}
	}
	check("client", "channel", 1)
	f.assign(f.id, "role", 1)
	check("client", "machine", 1)
	f.assign(f.id, "none", 0)
	check("", "machine", 2)
	p, err := f.s.PreviewAIAssignment(req)
	if err != nil || len(p.Machines) != 0 {
		t.Fatal("machine none must exclude the channel")
	}
	f.assign(f.id, "inherit", 0)
	check("client", "channel", 1)
	f.assign("canary", "none", 0)
	check("", "channel", 2)
	f.exec("UPDATE machine_registry SET channel=NULL")
	check("", "none", 0)
	f.count("SELECT count(*) FROM ai_role_assignments WHERE superseded_at IS NOT NULL", 3)
	f.count("SELECT count(*) FROM audit_log WHERE action='ai-role-assign' AND detail LIKE 'mode=%assignment_revision=%'", 5)
	list, err := f.s.AIRoles()
	if err != nil || len(list.Assignments) != 2 || list.Signing.State != "configured" {
		t.Fatal("role list")
	}
	holdings, err := f.s.MachineDataHoldings(f.id)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range holdings {
		if h.Table == "ai_role_assignments" && h.Rows != 3 {
			t.Fatal("machine assignment holdings")
		}
	}
	f.exec("UPDATE machine_registry SET channel='canary'")
	if err := f.s.RetireMachine(f.id, f.now); err != nil {
		t.Fatal(err)
	}
	p, err = f.s.PreviewAIAssignment(req)
	if err != nil || len(p.Machines) != 0 {
		t.Fatal("retired in channel preview")
	}
	p, err = f.s.PreviewAIAssignment(AIAssignmentRequest{ScopeType: "machine", ScopeID: f.id, Mode: "none"})
	if err != nil || len(p.Machines) != 1 || p.Machines[0].Eligibility != "retired" {
		t.Fatal("retired machine preview")
	}
	for _, machine := range []string{"", f.id} {
		report, err := f.s.AIPolicyReport(machine)
		if err != nil || len(report.Machines) != 0 {
			t.Fatalf("retired machine in the delivery report for %q", machine)
		}
	}
}

func (f *aiFixture) check(capability bool, report *model.AIPolicyReport) *aipolicy.Verified {
	f.t.Helper()
	answer, err := f.s.RecordCheckinAnswer(f.id, model.Checkin{SentAt: f.now, AIPolicyV1: capability, AIPolicy: report}, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	d := answer.AIPolicy
	if d == nil {
		return nil
	}
	if d.PublicKey != aipolicy.FormatPublicKey(f.pub) {
		f.t.Fatal("public key mismatch")
	}
	v, err := aipolicy.OpenBundle(d.Bundle, f.pub)
	if err != nil || v.Digest != d.Digest {
		f.t.Fatal("invalid signed bundle")
	}
	if err := aipolicy.CheckBundle(&v, f.id, aipolicy.Watermark{}, f.now); err != nil {
		f.t.Fatal(err)
	}
	return &v
}

func (f *aiFixture) issue(role, exec, scope string, report *model.AIPolicyReport) *aipolicy.Verified {
	f.t.Helper()
	v := f.check(true, report)
	if v == nil {
		f.t.Fatal("expected delivery")
	}
	e := v.Envelope
	if e.IssueRevision != f.now.UnixMilli() || e.Execution != exec || e.Scope != scope || e.IssuedAt != aipolicy.FormatTime(f.now) ||
		e.ExpiresAt != aipolicy.FormatTime(f.now.Add(7*24*time.Hour)) || (role == "") != (v.Role == nil) ||
		(v.Role != nil && v.Role.Role != role) {
		f.t.Fatal("incorrect issue coordinates")
	}
	return v
}

func acceptedAI(v *aipolicy.Verified) *model.AIPolicyReport {
	return &model.AIPolicyReport{State: "active", Digest: v.Digest}
}

func TestAIIssuance(t *testing.T) {
	f := newAIFixture(t)
	f.publish(aiTestDraft)
	f.sign()
	if f.check(true, nil) != nil {
		t.Fatal("first none issued")
	}
	f.assign("canary", "role", 1)
	if f.check(false, nil) != nil {
		t.Fatal("issued without capability")
	}
	if err := f.s.RetireMachine(f.id, f.now); err != nil {
		t.Fatal(err)
	}
	if f.check(true, nil) != nil {
		t.Fatal("retired machine issued")
	}
	f.now = f.now.Add(time.Second)
	if err := f.s.UnretireMachine(f.id, f.now); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE machine_registry SET execution_policy='monitor_only'")
	if f.check(true, nil) != nil {
		t.Fatal("first monitor-only issue")
	}
	f.exec("UPDATE machine_registry SET execution_policy='managed'")
	signer := f.s.aiSigner
	f.s.ConfigureAIPolicySigner(nil)
	if f.check(true, nil) != nil {
		t.Fatal("issue without key")
	}
	f.s.aiSigner = signer
	f.count("SELECT count(*) FROM ai_policy_issues", 0)
	first := f.issue("client", "managed", "channel", nil)
	firstJob := restoreForIssue(f, first).approve()
	if err := f.s.FailJob(firstJob, false, f.now); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Hour*24 - time.Millisecond)
	if f.check(true, acceptedAI(first)) != nil {
		t.Fatal("early refresh")
	}
	f.now = f.now.Add(time.Millisecond)
	refreshed := f.issue("client", "managed", "channel", acceptedAI(first))
	latestJob := restoreForIssue(f, refreshed).approve()
	if err := f.s.FailJob(latestJob, false, f.now); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Millisecond)
	f.exec("UPDATE machine_registry SET execution_policy='monitor_only'")
	monitor := f.issue("client", "monitor_only", "channel", acceptedAI(refreshed))
	f.now = f.now.Add(time.Millisecond)
	f.exec("UPDATE machine_registry SET execution_policy='managed'")
	managed := f.issue("client", "managed", "channel", acceptedAI(monitor))
	f.publish(`{"schema":"ai-role/v1","role":"client"}`)
	f.assign("canary", "role", 2)
	f.now = f.now.Add(time.Millisecond)
	changed := f.issue("client", "managed", "channel", acceptedAI(managed))
	if changed.Envelope.RoleRevision != 2 {
		t.Fatal("role change missing")
	}
	f.assign(f.id, "none", 0)
	f.now = f.now.Add(time.Millisecond)
	revoked := f.issue("", "managed", "machine", acceptedAI(changed))
	if revoked.Envelope.ScopeID != f.id || revoked.Envelope.AssignmentRevision != 1 {
		t.Fatal("revocation lost assignment")
	}
	f.now = f.now.Add(24 * time.Hour)
	f.issue("", "managed", "machine", acceptedAI(revoked))
	f.count("SELECT count(*) FROM ai_policy_issues", 7)
	for _, table := range []string{"ai_roles", "ai_role_assignments", "ai_policy_issues", "ai_file_restores"} {
		if _, err := f.s.db.Exec("UPDATE " + table + " SET role=role"); err == nil {
			t.Fatalf("mutable %s", table)
		}
	}
	for _, dry := range []bool{true, false} {
		report, err := f.s.Prune(f.now.Add(91*24*time.Hour), DefaultRetention(), dry)
		if err != nil {
			t.Fatal(err)
		}
		found, restores := false, false
		for _, c := range report.Counts {
			if c.Table == "ai_file_restores" {
				restores = c.Deleted == 1 && c.Kept == 1
			}
			if c.Table == "ai_policy_issues" {
				found = c.Deleted == 6 && c.Kept == 1
			}
		}
		if !restores {
			t.Fatal("wrong restore retention counts")
		}
		if !found {
			t.Fatal("wrong issue retention counts")
		}
	}
	f.count(fmt.Sprintf("SELECT count(*) FROM ai_policy_issues WHERE issue_revision=%d", f.now.UnixMilli()), 1)
	f.count(fmt.Sprintf("SELECT count(*) FROM ai_file_restores WHERE job_id='%s'", latestJob), 1)
}

func TestAIIssueClockAndRestore(t *testing.T) {
	f := newAIFixture(t)
	f.sign()
	f.publish(aiTestDraft)
	f.assign(f.id, "role", 1)
	first := f.issue("client", "managed", "machine", nil)
	f.assign(f.id, "none", 0)
	if f.check(true, acceptedAI(first)) != nil {
		t.Fatal("issued twice at the same millisecond")
	}
	f.count("SELECT count(*) FROM ai_policy_issues", 1)
	f.now = f.now.Add(time.Millisecond)
	second := f.issue("", "managed", "machine", acceptedAI(first))
	f.assign(f.id, "role", 1)
	f.now = f.now.Add(-time.Second)
	if f.check(true, acceptedAI(second)) != nil {
		t.Fatal("issued while clock was behind")
	}
	f.count("SELECT count(*) FROM ai_policy_issues", 2)
	f.exec("DELETE FROM ai_policy_issues WHERE issue_revision=?", second.Envelope.IssueRevision)
	f.now = f.now.Add(2 * time.Second)
	restored := f.issue("client", "managed", "machine", acceptedAI(second))
	if restored.Envelope.IssueRevision <= second.Envelope.IssueRevision {
		t.Fatal("revision rolled back after restore")
	}
	f.now = f.now.Add(time.Millisecond)
	if got := f.check(true, acceptedAI(first)); got == nil || got.Digest != restored.Digest {
		t.Fatal("known older digest caused an extra issue")
	}
	f.count("SELECT count(*) FROM ai_policy_issues", 2)
}

func TestAIUnknownDigest(t *testing.T) {
	f := newAIFixture(t)
	f.sign()
	unknown := &model.AIPolicyReport{State: "active", Digest: digestOf("unknown")}
	revoked := f.issue("", "managed", "", unknown)
	f.now = f.now.Add(time.Second)
	rejected := &model.AIPolicyReport{State: "rejected", Digest: unknown.Digest, RejectedDigest: revoked.Digest, Error: "revision_rollback"}
	if f.check(true, rejected) != nil {
		t.Fatal("reissued after rejection")
	}
	f.count("SELECT count(*) FROM ai_policy_issues", 1)
	f.publish(aiTestDraft)
	f.assign(f.id, "role", 1)
	f.issue("client", "managed", "machine", nil)
	f.now = f.now.Add(time.Second)
	f.issue("client", "managed", "machine", unknown)
	f.count("SELECT count(*) FROM ai_policy_issues", 3)
}

func TestAIMachineDeletion(t *testing.T) {
	f := newAIFixture(t)
	f.sign()
	f.publish(aiTestDraft)
	f.assign("canary", "role", 1)
	f.id = "disposable"
	f.exec("INSERT INTO machine_registry(machine_id,display_name,created_at,execution_policy) VALUES(?,?,?,'monitor_only')", f.id, f.id, fmtTime(f.now))
	f.exec("INSERT INTO ai_policy_machine_state(machine_id,capability) VALUES(?,1)", f.id)
	req := AIAssignmentRequest{ScopeType: "machine", ScopeID: f.id, Mode: "none"}
	p, err := f.s.PreviewAIAssignment(req)
	if err != nil || len(p.Machines) != 1 || p.Machines[0].Eligibility != "monitor_only" || p.PreviewDigest != digestOf("ai-role-assign:v1:machine:disposable:0:none:::") {
		t.Fatal("monitor-only preview")
	}
	f.assign(f.id, "none", 0)
	f.assign(f.id, "role", 1)
	tx, err := f.s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := f.s.aiSigner.issue(tx, f.id, p.Machines[0].After, "monitor_only", f.now); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.exec("DELETE FROM machine_registry WHERE machine_id=?", f.id)
	f.count("SELECT count(*) FROM ai_policy_issues", 0)
	f.count("SELECT count(*) FROM ai_policy_machine_state WHERE machine_id='disposable'", 0)
	f.count("SELECT count(*) FROM ai_role_assignments WHERE scope_type='machine'", 0)
	f.count("SELECT count(*) FROM ai_role_assignments WHERE scope_type='channel'", 1)
	f.count("SELECT count(*) FROM ai_roles", 1)
}

func TestAIDelivered(t *testing.T) {
	role := EffectiveAIRole{Role: "client", Digest: "role"}
	other := EffectiveAIRole{Role: "client", Digest: "other"}
	none := EffectiveAIRole{}
	latest := AIPolicyIssue{Revision: 1, Digest: "latest", RoleDigest: "role", Execution: "managed"}
	revocation, monitor := latest, latest
	revocation.RoleDigest = ""
	monitor.Execution = "monitor_only"
	accepted := model.AIPolicyReport{State: "active", Digest: "latest"}
	rejected := model.AIPolicyReport{State: "rejected", RejectedDigest: "latest", Error: "expired"}
	for _, tc := range []struct {
		e           EffectiveAIRole
		m           aiMachine
		state, code string
	}{
		{role, aiMachine{latest: latest, report: accepted}, "agent_update_required", ""},
		{none, aiMachine{}, "none", ""},
		{role, aiMachine{capable: true, execution: "monitor_only"}, "monitor_only", ""},
		{role, aiMachine{capable: true, execution: "managed"}, "pending", ""},
		{other, aiMachine{execution: "managed", latest: latest, report: accepted}, "agent_update_required", ""},
		{other, aiMachine{capable: true, execution: "managed", latest: latest, report: accepted}, "pending", ""},
		{role, aiMachine{capable: true, execution: "monitor_only", latest: latest, report: accepted}, "pending", ""},
		{none, aiMachine{capable: true, execution: "managed", latest: latest, report: accepted}, "pending", ""},
		{role, aiMachine{capable: true, execution: "managed", latest: revocation, report: accepted}, "pending", ""},
		{other, aiMachine{capable: true, execution: "managed", latest: latest, report: rejected}, "pending", ""},
		{role, aiMachine{capable: true, execution: "managed", latest: latest, report: rejected}, "rejected", "expired"},
		{none, aiMachine{execution: "managed", latest: revocation, report: accepted}, "delivered", ""},
		{role, aiMachine{capable: true, execution: "monitor_only", latest: monitor, report: accepted}, "monitor_only", ""},
		{role, aiMachine{capable: true, execution: "managed", latest: latest, report: accepted}, "delivered", ""},
		{none, aiMachine{execution: "managed", latest: revocation}, "pending", ""},
		{role, aiMachine{capable: true, execution: "managed", latest: latest, report: model.AIPolicyReport{State: "active", Digest: "older"}}, "pending", ""},
		{role, aiMachine{capable: true, execution: "managed", latest: latest, report: model.AIPolicyReport{State: "rejected", RejectedDigest: "older"}}, "pending", ""},
	} {
		if got := tc.m.receipts(tc.e).Delivered; got.State != tc.state || got.Error != tc.code {
			t.Errorf("unexpected delivery receipt, want %s", tc.state)
		}
	}
}

func TestAIOutdatedNeedsAnIssue(t *testing.T) {
	role := EffectiveAIRole{Role: "client", Digest: "role"}
	if (aiMachine{execution: "managed"}).outdated(role) {
		t.Fatal("a missing issue is not outdated")
	}
	latest := AIPolicyIssue{Revision: 1, Digest: "latest", RoleDigest: "role", Execution: "managed"}
	if (aiMachine{execution: "managed", latest: latest}).outdated(role) {
		t.Fatal("an issue for the current role is not outdated")
	}
}

func TestAIRevocationRefresh(t *testing.T) {
	f := newAIFixture(t)
	f.sign()
	f.publish(aiTestDraft)
	f.assign(f.id, "role", 1)
	role := f.issue("client", "managed", "machine", nil)
	f.assign(f.id, "none", 0)
	f.now = f.now.Add(time.Second)
	revoked := f.issue("", "managed", "machine", acceptedAI(role))
	for _, tc := range []string{"missing", "older revision", "older digest", "partial", "applied", "not installed"} {
		apply := aiTestApply(revoked.Envelope.IssueRevision, revoked.Digest)
		switch tc {
		case "missing":
			apply = nil
		case "older revision":
			apply.Status.IssueRevision--
		case "older digest":
			apply.Status.EnvelopeDigest = role.Digest
		case "partial":
			apply.Status.State = "partial"
		case "not installed":
			apply = &model.AIPolicyApply{Helper: model.AIHelperNotInstalled}
		}
		f.observe(apply, nil)
		f.now = f.now.Add(24 * time.Hour)
		if tc == "applied" || tc == "not installed" {
			if f.check(true, acceptedAI(revoked)) != nil {
				t.Fatalf("refreshed completed revocation with helper %s", tc)
			}
		} else {
			next := f.check(true, acceptedAI(revoked))
			if next == nil || next.Envelope.IssueRevision != f.now.UnixMilli() || next.Role != nil {
				t.Fatalf("missing daily revocation refresh with helper %s", tc)
			}
			revoked = next
		}
	}

	// The previous check-in accepted this revocation, but this one does not.
	f.now = f.now.Add(time.Second)
	revoked = f.issue("", "managed", "machine", nil)
	if f.check(true, acceptedAI(revoked)) != nil {
		t.Fatal("resent accepted revocation")
	}
	f.assign(f.id, "role", 1)
	f.now = f.now.Add(time.Second)
	role = f.issue("client", "managed", "machine", acceptedAI(revoked))
	f.now = f.now.Add(24 * time.Hour)
	role = f.issue("client", "managed", "machine", acceptedAI(role))
	f.observe(aiTestApply(role.Envelope.IssueRevision, role.Digest), nil)
	f.now = f.now.Add(24 * time.Hour)
	f.issue("client", "managed", "machine", acceptedAI(role))
}

func TestAIReceipts(t *testing.T) {
	const observed = "2026-12-10T13:15:00Z"
	digest := digestOf("latest")
	stale := digestOf("older")
	status := func(state, envelope string) *model.AIPolicyApply {
		a := aiTestApply(2, envelope)
		a.Status.State = state
		switch state {
		case "rejected":
			a.Status.Error = "key_mismatch"
			a.Status.Files = nil
		case "disabled", "no_bundle":
			a.Status.Files = nil
		}
		return a
	}
	unavailable := func(state string) *model.AIPolicyApply {
		return &model.AIPolicyApply{Helper: model.AIHelperInstalled, StatusState: state}
	}
	rejected := func(m *aiMachine) {
		m.report.State, m.report.RejectedDigest, m.report.Error = "rejected", digest, "expired"
	}
	revoke := func(m *aiMachine) { m.latest.RoleDigest = "" }
	receipt := func(value string) AIReceipt {
		state, code, _ := strings.Cut(value, ":")
		return AIReceipt{State: state, Error: code}
	}
	other := &EffectiveAIRole{Role: "client", Digest: "other"}
	for _, tc := range []struct {
		name                                string
		change                              func(*aiMachine)
		delivered, applied, checked, helper string
		inEffect                            bool
		effective                           *EffectiveAIRole // overrides the role the issue carries
		bare                                bool             // every file row carries only its id
	}{
		{"codex mismatch", nil, "delivered", "applied", "matches", "applied", true, nil, false},
		{"role changed", nil, "pending", "pending", "pending", "applied", false, other, true},
		{"execution changed", func(m *aiMachine) { m.execution = "monitor_only" },
			"pending", "pending", "pending", "applied", false, nil, true},
		{"role removed", nil, "pending", "pending", "pending", "applied", false, &EffectiveAIRole{}, true},
		{"role after revocation", revoke, "pending", "pending", "pending", "applied", false,
			&EffectiveAIRole{Role: "client", Digest: "role"}, true},
		{"outdated rejection", rejected, "pending", "pending", "pending", "applied", false, other, true},
		{"agent update outdated", func(m *aiMachine) { m.capable = false },
			"agent_update_required", "pending", "pending", "applied", false, other, true},
		{"agent update", func(m *aiMachine) { m.capable = false },
			"agent_update_required", "applied", "matches", "applied", false, nil, false},
		{"no issue", func(m *aiMachine) { m.latest = AIPolicyIssue{} },
			"pending", "pending", "pending", "applied", false, nil, true},
		{"monitor before issue", func(m *aiMachine) {
			m.latest, m.execution = AIPolicyIssue{}, "monitor_only"
		}, "monitor_only", "pending", "pending", "applied", false, nil, true},
		{"rejection before acceptance", rejected, "rejected:expired", "applied", "matches", "applied", false, nil, false},
		{"not accepted", func(m *aiMachine) { m.report.Digest = stale },
			"pending", "applied", "matches", "applied", false, nil, false},
		{"monitor issue", func(m *aiMachine) { m.latest.Execution, m.execution = "monitor_only", "monitor_only" },
			"monitor_only", "monitor_only", "matches", "applied", false, nil, false},
		{"unreported", func(m *aiMachine) { m.apply = nil },
			"delivered", "pending", "pending", "unreported", false, nil, false},
		{"not installed", func(m *aiMachine) { m.apply = &model.AIPolicyApply{Helper: model.AIHelperNotInstalled} },
			"delivered", "helper_not_installed", "matches", "not_installed", false, nil, false},
		{"config before applied", func(m *aiMachine) { m.apply.Helper = model.AIHelperConfigUnusable },
			"delivered", "rejected:config_invalid", "matches", "config_unusable", false, nil, false},
		{"config before absent", func(m *aiMachine) {
			m.apply = &model.AIPolicyApply{Helper: model.AIHelperConfigUnusable, StatusState: "absent"}
		}, "delivered", "rejected:config_invalid", "matches", "config_unusable", false, nil, false},
		{"absent status", func(m *aiMachine) { m.apply = unavailable("absent") },
			"delivered", "pending", "pending", "status_unavailable", false, nil, false},
		{"unreadable status", func(m *aiMachine) { m.apply = unavailable("invalid") },
			"delivered", "problem:status_unreadable", "matches", "status_unavailable", false, nil, false},
		{"stale disabled", func(m *aiMachine) { m.apply = status("disabled", stale) },
			"delivered", "disabled", "matches", "disabled", false, nil, false},
		{"stale rejected", func(m *aiMachine) { m.apply = status("rejected", stale) },
			"delivered", "rejected:key_mismatch", "matches", "rejected", false, nil, false},
		{"stale expired", func(m *aiMachine) { m.apply = status("expired", stale) },
			"delivered", "expired", "matches", "expired", false, nil, false},
		{"stale applied", func(m *aiMachine) { m.apply = status("applied", stale) },
			"delivered", "pending", "pending", "applied", false, nil, false},
		{"stale partial", func(m *aiMachine) { m.apply = status("partial", stale) },
			"delivered", "pending", "pending", "partial", false, nil, false},
		{"partial", func(m *aiMachine) { m.apply = status("partial", digest) },
			"delivered", "problem:partial", "matches", "partial", false, nil, false},
		{"monitor status", func(m *aiMachine) { m.apply = status("monitor_only", digest) },
			"delivered", "pending", "pending", "monitor_only", false, nil, false},
		{"no bundle", func(m *aiMachine) { m.apply = status("no_bundle", digest) },
			"delivered", "pending", "pending", "no_bundle", false, nil, false},
		{"missing check", func(m *aiMachine) { m.check = nil },
			"delivered", "applied", "pending", "applied", false, nil, false},
		{"stale check", func(m *aiMachine) { m.check.EnvelopeDigest = stale },
			"delivered", "applied", "pending", "applied", false, nil, false},
		{"role mismatch", func(m *aiMachine) { m.check.Files[2].Content = "format_only" },
			"delivered", "applied", "problem", "applied", false, nil, false},
		{"revocation done", revoke, "none", "none", "none", "applied", false, nil, false},
		{"revocation without helper", func(m *aiMachine) {
			revoke(m)
			m.apply = &model.AIPolicyApply{Helper: model.AIHelperNotInstalled}
		}, "none", "none", "none", "not_installed", false, nil, false},
		{"revocation partial", func(m *aiMachine) {
			revoke(m)
			m.apply = status("partial", digest)
		}, "delivered", "problem:partial", "none", "partial", false, nil, false},
		{"revocation older revision", func(m *aiMachine) {
			revoke(m)
			m.apply.Status.IssueRevision--
		}, "delivered", "applied", "none", "applied", false, nil, false},
		{"revocation not accepted", func(m *aiMachine) {
			revoke(m)
			m.report.Digest = stale
		}, "pending", "applied", "none", "applied", false, nil, false},
		{"revocation monitoring", func(m *aiMachine) {
			revoke(m)
			m.latest.Execution, m.execution, m.apply = "monitor_only", "monitor_only", nil
		}, "delivered", "monitor_only", "none", "unreported", false, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := aiMachine{capable: true, execution: "managed", applyAt: observed,
				latest: AIPolicyIssue{Revision: 2, Digest: digest, RoleDigest: "role", Execution: "managed"},
				report: model.AIPolicyReport{State: "active", Digest: digest},
				apply:  status("applied", digest), check: aiTestFileCheck(2, digest)}
			if tc.change != nil {
				tc.change(&m)
			}
			e := EffectiveAIRole{Role: "client", Digest: "role"}
			if m.latest.Revision > 0 && m.latest.RoleDigest == "" {
				e = EffectiveAIRole{}
			}
			if tc.effective != nil {
				e = *tc.effective
			}
			got := m.receipts(e)
			if got.Delivered != receipt(tc.delivered) || got.Applied != receipt(tc.applied) ||
				got.Checked != receipt(tc.checked) || got.InEffect != tc.inEffect {
				t.Fatal("unexpected receipts or in-effect state")
			}
			helper := AIHelperReport{State: tc.helper}
			if tc.helper != "unreported" {
				helper.ObservedAt = observed
			}
			if m.apply != nil && m.apply.Helper == model.AIHelperInstalled && m.apply.Status != nil {
				helper.Version = "1.2.3"
			}
			if tc.helper == "rejected" {
				helper.Error = "key_mismatch"
			}
			if got.Helper != helper {
				t.Fatal("unexpected helper report")
			}
			if tc.delivered == "none" {
				if len(got.Files) != 0 {
					t.Fatal("files on completed revocation")
				}
				return
			}
			if len(got.Files) != len(model.AIFileIDs) {
				t.Fatal("missing file rows")
			}
			for i, file := range got.Files {
				if file.FileID != model.AIFileIDs[i] {
					t.Fatal("incorrect file order")
				}
				if tc.bare && !reflect.DeepEqual(file, AIFileReport{FileID: model.AIFileIDs[i]}) {
					t.Fatal("file details without a current issue")
				}
				if m.apply == nil || m.apply.Status == nil || m.apply.Status.EnvelopeDigest != m.latest.Digest {
					if file.Result != "" || file.Authority != "" {
						t.Fatal("file result without current status")
					}
				}
				if m.check == nil || m.check.EnvelopeDigest != m.latest.Digest || m.latest.RoleDigest == "" {
					if file.PathState != "" || file.Content != "" || file.Drift != nil || file.Secret != "" || file.SecretCategories != nil {
						t.Fatal("file details without current role check")
					}
				}
			}
		})
	}
}

func TestAIPolicyReport(t *testing.T) {
	f := newAIFixture(t)
	f.sign()
	f.publish(aiTestDraft)
	f.assign(f.id, "role", 1)
	issue := f.issue("client", "managed", "machine", nil)
	f.now = f.now.Add(time.Second)
	if err := f.s.RecordCheckin(f.id, model.Checkin{SentAt: f.now, AIPolicyV1: true, AIPolicy: acceptedAI(issue)}, f.now); err != nil {
		t.Fatal(err)
	}
	report := func(id string) AIMachineReport {
		t.Helper()
		r, err := f.s.AIPolicyReport(id)
		if err != nil || len(r.Machines) != 1 || r.Machines[0].MachineID != f.id {
			t.Fatalf("missing machine: %v", err)
		}
		return r.Machines[0]
	}
	apply := aiTestApply(issue.Envelope.IssueRevision, issue.Digest)
	check := aiTestFileCheck(issue.Envelope.IssueRevision, issue.Digest)
	f.observe(apply, check)
	m := report(f.id)
	if m.Delivered.State != "delivered" || m.Applied.State != "applied" || m.Checked.State != "matches" || !m.InEffect ||
		m.Helper.State != "applied" || m.Helper.Version != "1.2.3" || m.Helper.ObservedAt != fmtTime(f.now) {
		t.Fatal("matching owned files should put the role in effect")
	}
	if m.Latest == nil || m.Latest.Digest != issue.Digest || len(m.Files) != 3 ||
		m.Files[0].Result != "applied" || m.Files[0].Authority != "created" || m.Files[0].Drift != nil ||
		m.Files[1].Result != "" || m.Files[1].Authority != "" || m.Files[1].Content != "not_enforced" ||
		m.Files[2].Result != "adopted" || m.Files[2].Authority != "taken_over" {
		t.Fatal("missing issue or incorrect per-file results")
	}
	fleet := report("")
	if fleet.Files != nil || fleet.Latest != nil || fleet.Helper != m.Helper || fleet.Delivered != m.Delivered ||
		fleet.Applied != m.Applied || fleet.Checked != m.Checked || !fleet.InEffect {
		t.Fatal("fleet report must include the same summary without issue or files")
	}

	f.now = f.now.Add(time.Minute)
	check.Files[0].Content = "drifted"
	check.Files[0].Drift = &model.AIFileDrift{Categories: []string{"mcp_added", "key_missing"}, Count: 3}
	check.Files[0].Secret = model.AIFileSecret{Status: "found", Categories: []string{"bearer"}, Count: 1}
	f.observe(nil, check)
	drifted := report(f.id)
	if drifted.Checked.State != "problem" || drifted.InEffect || drifted.Helper != m.Helper || len(drifted.Files) != 3 {
		t.Fatal("drift should change Checked and In effect")
	}
	file := drifted.Files[0]
	if file.PathState != "regular" || file.Content != "drifted" || strings.Join(file.Drift, ",") != "mcp_added,key_missing" ||
		file.Secret != "found" || strings.Join(file.SecretCategories, ",") != "bearer" || file.Result != "applied" {
		t.Fatal("missing file details after drift")
	}

	// Until the next check-in replaces the issue, it describes the previous role.
	f.observe(nil, aiTestFileCheck(issue.Envelope.IssueRevision, issue.Digest))
	if !report(f.id).InEffect {
		t.Fatal("matching files should restore In effect")
	}
	f.assign(f.id, "none", 0)
	removed := report(f.id)
	if removed.Delivered.State != "pending" || removed.Applied.State != "pending" || removed.Checked.State != "pending" ||
		removed.InEffect || len(removed.Files) != len(model.AIFileIDs) {
		t.Fatal("a role change must hold the receipts until the next issue")
	}
	for i, file := range removed.Files {
		if !reflect.DeepEqual(file, AIFileReport{FileID: model.AIFileIDs[i]}) {
			t.Fatal("file details for a replaced issue")
		}
	}
}
