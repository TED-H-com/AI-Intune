package store

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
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
	f.now = f.now.Add(time.Hour*24 - time.Millisecond)
	if f.check(true, acceptedAI(first)) != nil {
		t.Fatal("early refresh")
	}
	f.now = f.now.Add(time.Millisecond)
	refreshed := f.issue("client", "managed", "channel", acceptedAI(first))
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
	for _, table := range []string{"ai_roles", "ai_role_assignments", "ai_policy_issues"} {
		if _, err := f.s.db.Exec("UPDATE " + table + " SET role=role"); err == nil {
			t.Fatalf("mutable %s", table)
		}
	}
	for _, dry := range []bool{true, false} {
		report, err := f.s.Prune(f.now.Add(91*24*time.Hour), DefaultRetention(), dry)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, c := range report.Counts {
			if c.Table == "ai_policy_issues" {
				found = c.Deleted == 6 && c.Kept == 1
			}
		}
		if !found {
			t.Fatal("wrong issue retention counts")
		}
	}
	f.count(fmt.Sprintf("SELECT count(*) FROM ai_policy_issues WHERE issue_revision=%d", f.now.UnixMilli()), 1)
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
	role := EffectiveAIRole{Role: "client"}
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
		{role, aiMachine{capable: true, latest: latest, report: rejected}, "rejected", "expired"},
		{none, aiMachine{latest: revocation, report: accepted}, "none", ""},
		{role, aiMachine{capable: true, latest: monitor, report: accepted}, "monitor_only", ""},
		{role, aiMachine{capable: true, latest: latest, report: accepted}, "delivered", ""},
		{none, aiMachine{latest: revocation}, "pending", ""},
		{role, aiMachine{capable: true, latest: latest, report: model.AIPolicyReport{State: "active", Digest: "older"}}, "pending", ""},
		{role, aiMachine{capable: true, latest: latest, report: model.AIPolicyReport{State: "rejected", RejectedDigest: "older"}}, "pending", ""},
	} {
		if got := tc.m.delivered(tc.e); got.State != tc.state || got.Error != tc.code {
			t.Errorf("got %v want %s", got, tc.state)
		}
	}
}
