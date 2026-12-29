package store

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const restoreVersion = "ver:0123456789abcdef0123456789abcdef"

type restoreFixture struct {
	*aiFixture
	req   AIFileRestoreRequest
	apply *model.AIPolicyApply
	v     *aipolicy.Verified
}

func newRestoreFixture(t *testing.T) *restoreFixture {
	t.Helper()
	f, v := newAIFindingsFixture(t)
	return restoreForIssue(f, v)
}

func restoreForIssue(f *aiFixture, v *aipolicy.Verified) *restoreFixture {
	f.t.Helper()
	a := aiTestApply(v.Envelope.IssueRevision, v.Digest)
	a.Status.Files[1] = model.AIHelperFile{FileID: string(aipolicy.FileClaudeSettings), Result: "drifted", Authority: "created", Version: restoreVersion}
	check := aiSecretCheck(v)
	check.Files[0].Content = "drifted"
	check.Files[0].Drift = &model.AIFileDrift{Categories: []string{"key_missing"}, Count: 1}
	f.observe(a, check)
	if err := f.s.RecordCheckin(f.id, model.Checkin{SentAt: f.now, AIPolicyV1: true, AIFileRestoreV1: true}, f.now); err != nil {
		f.t.Fatal(err)
	}
	return &restoreFixture{f, AIFileRestoreRequest{MachineID: f.id, FileID: aipolicy.FileClaudeSettings}, a, v}
}

func (f *restoreFixture) preview() AIFileRestorePlan {
	f.t.Helper()
	p, err := f.s.PreviewAIFileRestore(f.req)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *restoreFixture) approve() string {
	f.t.Helper()
	req := f.req
	req.ConfirmMachineID, req.PreviewDigest = f.id, f.preview().PreviewDigest
	r, err := f.s.ApplyAIFileRestore(req, aiWriteTest(newID()))
	if err != nil {
		f.t.Fatal(err)
	}
	return r.JobID
}

func (f *restoreFixture) start(job string, lease time.Duration) string {
	f.t.Helper()
	token, err := f.s.ClaimJob(job, f.id, f.now, lease)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err = f.s.AdvanceJobByAgent(job, f.id, token, deploy.Start, f.now); err != nil {
		f.t.Fatal(err)
	}
	return token
}

func (f *restoreFixture) wantRow(job, outcome string, state deploy.JobState) {
	f.t.Helper()
	rows, err := f.s.AIFileRestores(f.id, 1)
	if err != nil || len(rows) != 1 || rows[0].JobID != job || rows[0].Outcome != outcome || rows[0].JobState != state ||
		(rows[0].FinishedAt == "") != (outcome == "") {
		f.t.Fatalf("expected %s %s, got %+v %v", outcome, state, rows, err)
	}
}

func TestAIFileRestorePreview(t *testing.T) {
	f := newRestoreFixture(t)
	p := f.preview()
	if p.Operation != "restore" || p.Precondition != restoreVersion || !p.SecretFound || !slices.Equal(p.Drift, []string{"key_missing"}) ||
		p.TargetDigest != aipolicy.ClaudeTarget(f.v.Role).Digest() || p.PreviewDigest != digestOf("ai-file-restore:v1:"+p.TupleDigest) ||
		p.PreviewDigest != f.preview().PreviewDigest {
		t.Fatalf("plan %+v", p)
	}
	tuple := aipolicy.RestoreTuple{MachineID: f.id, FileID: f.req.FileID, Operation: "restore", Precondition: restoreVersion,
		TargetDigest: p.TargetDigest, IssueRevision: f.v.Envelope.IssueRevision, RoleDigest: f.v.Envelope.RoleDigest}
	if p.TupleDigest != tuple.Digest() {
		t.Fatal("preview does not pin the reported file and issued target")
	}
	file := &f.apply.Status.Files[1]
	for _, tc := range []struct{ result, authority, version, op string }{
		{"drifted", "taken_over", "ver:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "restore"},
		{"takeover_required", "none", restoreVersion, "takeover"},
		{"drifted", "created", "absent", "recreate"},
	} {
		file.Result, file.Authority, file.Version = tc.result, tc.authority, tc.version
		f.observe(f.apply, nil)
		if got := f.preview(); got.Operation != tc.op || got.Precondition != tc.version || got.PreviewDigest == p.PreviewDigest {
			t.Fatalf("%+v", got)
		}
	}
	file.Result, file.Authority, file.Version = "drifted", "created", restoreVersion
	f.now = f.now.Add(25 * time.Hour)
	v := f.issue("client", "managed", "machine", nil)
	if err := f.s.RecordCheckin(f.id, model.Checkin{SentAt: f.now, AIPolicyV1: true, AIFileRestoreV1: true}, f.now); err != nil {
		t.Fatal(err)
	}
	f.apply.Status.IssueRevision, f.apply.Status.EnvelopeDigest = v.Envelope.IssueRevision, v.Digest
	f.observe(f.apply, nil)
	second := f.preview()
	if second.IssueRevision == p.IssueRevision || second.TargetDigest != p.TargetDigest || second.TupleDigest == p.TupleDigest || second.PreviewDigest == p.PreviewDigest {
		t.Fatal("issue revision not pinned")
	}
	f.publish(`{"schema":"ai-role/v1","role":"client","tools":["claude"],"duties":["Review"]}`)
	f.assign(f.id, "role", 2)
	f.now = f.now.Add(time.Minute)
	v = f.issue("client", "managed", "machine", nil)
	if err := f.s.RecordCheckin(f.id, model.Checkin{SentAt: f.now, AIPolicyV1: true, AIFileRestoreV1: true}, f.now); err != nil {
		t.Fatal(err)
	}
	f.apply.Status.IssueRevision, f.apply.Status.EnvelopeDigest = v.Envelope.IssueRevision, v.Digest
	f.apply.Status.Files[0] = model.AIHelperFile{FileID: string(aipolicy.FileRole), Result: "drifted", Authority: "created", Version: restoreVersion}
	f.observe(f.apply, nil)
	f.req.FileID = aipolicy.FileRole
	body, err := aipolicy.RoleFileBytes(*v)
	third := f.preview()
	if err != nil || third.TargetDigest != aipolicy.Digest(body) || third.TargetDigest == second.TargetDigest || third.PreviewDigest == second.PreviewDigest {
		t.Fatal("target not pinned")
	}
}

func TestAIFileRestoreRefusals(t *testing.T) {
	f := newAIFixture(t)
	req := AIFileRestoreRequest{MachineID: "missing", FileID: aipolicy.FileCodexRequirements}
	refuse := func(want string) {
		t.Helper()
		_, err := f.s.PreviewAIFileRestore(req)
		aiRefusal(t, err, want)
	}
	refuse("MACHINE_NOT_FOUND")
	req.MachineID = f.id
	f.exec("UPDATE machine_registry SET execution_policy='monitor_only'")
	refuse("target_not_writable")
	req.FileID = aipolicy.FileClaudeSettings
	refuse("MACHINE_MONITOR_ONLY")
	f.exec("UPDATE machine_registry SET execution_policy='managed'")
	refuse("jobs_disabled")
	off := false
	c := model.Checkin{SentAt: f.now, JobsEnabled: &off}
	check := func() {
		t.Helper()
		if err := f.s.RecordCheckin(f.id, c, f.now); err != nil {
			t.Fatal(err)
		}
	}
	check()
	refuse("jobs_disabled")
	c.JobsEnabled = nil
	check()
	refuse("agent_update_required")
	c.AIFileRestoreV1 = true
	check()
	refuse("no_role")
	f.sign()
	f.publish(aiTestDraft)
	f.assign(f.id, "role", 1)
	refuse("assignment_changed")
	c.AIPolicyV1 = true
	check()
	refuse("helper_not_installed")
	for _, a := range []*model.AIPolicyApply{{Helper: model.AIHelperInstalled, StatusState: "absent"}, {Helper: model.AIHelperNotInstalled}, {Helper: model.AIHelperConfigUnusable, StatusState: "invalid"}} {
		f.observe(a, nil)
		refuse("helper_not_installed")
	}
	report, err := f.s.AIPolicyReport(f.id)
	if err != nil {
		t.Fatal(err)
	}
	l := report.Machines[0].Latest
	a := aiTestApply(l.Revision, digestOf("wrong"))
	a.Status.Files = nil
	a.Status.State = "disabled"
	f.observe(a, nil)
	refuse("assignment_changed")
	a.Status.EnvelopeDigest = l.Digest
	a.Helper = model.AIHelperConfigUnusable
	f.observe(a, nil)
	refuse("helper_not_installed")
	a.Helper = model.AIHelperInstalled
	f.observe(a, nil)
	refuse("disabled")
	a.Status.State = "partial"
	a.Status.Files = []model.AIHelperFile{{FileID: string(req.FileID), Result: "drifted", Authority: "none", Version: restoreVersion}}
	f.observe(a, nil)
	refuse("nothing_to_restore")
	a.Status.Files[0].Authority = "created"
	f.observe(a, nil)
	r := &restoreFixture{aiFixture: f, req: req}
	r.approve()
	refuse("restore_in_progress")
	a.Status.Files[0].Result = "applied"
	f.observe(a, nil)
	refuse("nothing_to_restore")
	f.assign(f.id, "none", 0)
	refuse("no_role")
	f.assign(f.id, "role", 1)
	f.now = f.now.Add(8 * 24 * time.Hour)
	refuse("assignment_changed")
	f.now = f.now.Add(-8 * 24 * time.Hour)
	f.sign()
	refuse("assignment_changed")
	if err := f.s.RetireMachine(f.id, f.now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	refuse("MACHINE_NOT_FOUND")
}

func TestAIFileRestoreCapability(t *testing.T) {
	f := newRestoreFixture(t)
	query := "SELECT count(*) FROM machine_job_capabilities WHERE supported=1 AND capability='ai_file_restore_v1'"
	f.count(query, 1)
	c := model.Checkin{SentAt: f.now}
	if err := f.s.RecordCheckin(f.id, c, f.now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	f.count(query, 0)
	c.AIFileRestoreV1 = true
	if err := f.s.RecordCheckin(f.id, c, f.now); err != nil {
		t.Fatal(err)
	}
	c.SentAt = f.now.Add(-time.Second)
	c.AIFileRestoreV1 = false
	if err := f.s.RecordCheckin(f.id, c, f.now); err != nil {
		t.Fatal(err)
	}
	_, err := f.s.PreviewAIFileRestore(f.req)
	aiRefusal(t, err, "agent_update_required")
	if !windowsJobAllowed(`{"kind":"ai-file-restore"}`) {
		t.Fatal("Windows dispatch refused")
	}
}

func TestAIFileRestoreApply(t *testing.T) {
	f := newRestoreFixture(t)
	req, p := f.req, f.preview()
	req.PreviewDigest, req.ConfirmMachineID = p.PreviewDigest, "wrong"
	_, err := f.s.ApplyAIFileRestore(req, aiWriteTest("wrong"))
	aiRefusal(t, err, "confirmation_mismatch")
	req.ConfirmMachineID = f.id
	f.apply.Status.Files[1].Version = "ver:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	f.observe(f.apply, nil)
	_, err = f.s.ApplyAIFileRestore(req, aiWriteTest("stale"))
	aiRefusal(t, err, "stale_preview")
	f.count("SELECT count(*) FROM jobs", 0)
	p = f.preview()
	req.PreviewDigest = p.PreviewDigest
	r, err := f.s.ApplyAIFileRestore(req, aiWriteTest("approved"))
	if err != nil || r.Replayed || !aipolicy.ValidRestoreID(r.RestoreID) || !aipolicy.ValidRestoreID(r.JobID) {
		t.Fatal(r, err)
	}
	replay, err := f.s.ApplyAIFileRestore(req, aiWriteTest("approved"))
	if err != nil || !replay.Replayed || r.JobID != replay.JobID || r.RestoreID != replay.RestoreID {
		t.Fatal(replay, err)
	}
	_, err = f.s.ApplyAIFileRestore(req, aiWriteTest("again"))
	aiRefusal(t, err, "restore_in_progress")
	spec, err := aipolicy.MarshalRestoreJobSpec(aipolicy.RestoreJobSpec{Kind: aipolicy.RestoreJobKind, RestoreID: r.RestoreID, FileID: req.FileID, TupleDigest: p.TupleDigest})
	if err != nil {
		t.Fatal(err)
	}
	j, err := f.s.Job(r.JobID)
	if err != nil || j.ExecutionTimeout != 900 || j.ArtifactDigest != model.SpecDigest(spec) {
		t.Fatal("job", err)
	}
	d, err := f.s.DesiredState(j.DesiredID)
	if err != nil || d.Spec != string(spec) || d.ResourceKind != aipolicy.RestoreJobKind || d.ResourceID != string(req.FileID) {
		t.Fatal("desired", err)
	}
	f.count(fmt.Sprintf(`SELECT count(*) FROM audit_log WHERE action='ai-file-restore' AND machine_id='%s' AND auth_subject='admin'
 AND detail='file_id=%s operation=restore tuple_digest=%s job_id=%s actor=admin'`, f.id, req.FileID, p.TupleDigest, r.JobID), 1)
	f.wantRow(r.JobID, "", deploy.NotStarted)
}

func TestAIFileRestoreHistory(t *testing.T) {
	f := newRestoreFixture(t)
	f.apply.Status.Files[0] = model.AIHelperFile{FileID: string(aipolicy.FileRole), Result: "drifted", Authority: "created", Version: restoreVersion}
	f.observe(f.apply, nil)
	var jobs []string
	for i := range 22 {
		if i > 0 {
			f.req.FileID = aipolicy.FileRole
		}
		job := f.approve()
		if err := f.s.FailJob(job, false, f.now); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, job)
	}
	rows, err := f.s.AIFileRestores(f.id, 100)
	if err != nil || len(rows) != 20 {
		t.Fatal("history limit", len(rows), err)
	}
	for i, row := range rows {
		if row.JobID != jobs[len(jobs)-i-1] {
			t.Fatal("same-second approval order", i)
		}
	}
	latest, err := f.s.LatestAIFileRestores(f.id)
	if err != nil || len(latest) != 2 || latest[0].JobID != jobs[21] || latest[1].JobID != jobs[0] {
		t.Fatal("missing latest file approvals", err)
	}
}

func TestAIFileRestoreTrigger(t *testing.T) {
	match := regexp.MustCompile(`(?s)CREATE TRIGGER IF NOT EXISTS ai_file_restore_outcome .*?stdout_excerpt IN \((.*?)\)`).FindStringSubmatch(schemaSQL)
	if len(match) != 2 {
		t.Fatal("missing closed outcome set")
	}
	var outcomes []string
	for _, item := range strings.Split(match[1], ",") {
		outcomes = append(outcomes, strings.Trim(strings.TrimSpace(item), "'"))
	}
	slices.Sort(outcomes)
	if !slices.Equal(outcomes, aipolicy.RestoreOutcomes()) {
		t.Fatal(outcomes)
	}
	f := newRestoreFixture(t)
	id := f.approve()
	for _, col := range strings.Fields("restore_id machine_id file_id operation precondition target_digest issue_revision role role_revision role_digest tuple_digest actor created_at deadline job_id") {
		if _, err := f.s.db.Exec("UPDATE ai_file_restores SET " + col + "='changed'"); err == nil || !strings.Contains(err.Error(), "immutable AI file restore") {
			t.Fatalf("mutable %s: %v", col, err)
		}
	}
	f.exec(`INSERT INTO verification_results(verification_id,job_id,machine_id,rule_id,command,stdout_excerpt,passed,verified_at,evidence_role,producer_id)
 VALUES('other',?,?,'ai_file_restore','ai-file-restore','restored',1,?,'independent',?)`, id, f.id, fmtTime(f.now), f.id)
	if err := f.s.FailJob(id, false, f.now); err != nil {
		t.Fatal(err)
	}
	f.wantRow(id, "job_failed", deploy.Failed)
	if _, err := f.s.db.Exec("UPDATE ai_file_restores SET outcome='restored'"); err == nil {
		t.Fatal("second outcome accepted")
	}
}

func TestAIFileRestoreOutcomes(t *testing.T) {
	f := newRestoreFixture(t)
	for _, outcome := range []string{"restored", "not_needed", "precondition_changed", "bogus"} {
		job := f.approve()
		token := f.start(job, time.Minute)
		pass := aipolicy.RestorePassed(outcome)
		if err := f.s.RecordVerification(job, f.id, token, aipolicy.RestoreRuleID, aipolicy.RestoreCommand, 0, outcome, "", pass, f.now); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.AdvanceJobByAgent(job, f.id, token, deploy.FinishWork, f.now); err != nil {
			t.Fatal(err)
		}
		state, err := f.s.MarkSucceededIfVerified(job, f.now)
		if pass {
			if err != nil || state != deploy.Succeeded {
				t.Fatal(state, err)
			}
			f.wantRow(job, outcome, deploy.Succeeded)
		} else {
			if !errors.Is(err, ErrVerificationFailed) {
				t.Fatal(err)
			}
			if err := f.s.FailJob(job, false, f.now); err != nil {
				t.Fatal(err)
			}
			if outcome == "bogus" {
				outcome = "invalid_report"
			}
			f.wantRow(job, outcome, deploy.Failed)
		}
	}
	job := f.approve()
	if err := f.s.FailJob(job, false, f.now); err != nil {
		t.Fatal(err)
	}
	f.wantRow(job, "job_failed", deploy.Failed)
	job = f.approve()
	token := f.start(job, time.Minute)
	if _, err := f.s.AdvanceJobByAgent(job, f.id, token, deploy.Reject, f.now); err != nil {
		t.Fatal(err)
	}
	f.wantRow(job, "job_rejected", deploy.Rejected)
	job = f.approve()
	f.start(job, time.Minute)
	if _, err := f.s.AdvanceJobByHub(job, deploy.LeaseLost, f.now.Add(2*time.Minute), deploy.Running); err != nil {
		t.Fatal(err)
	}
	f.wantRow(job, "lease_expired", deploy.LeaseExpired)
	job = f.approve()
	f.now = f.now.Add(time.Hour)
	var rev int64
	p, err := f.s.PreviewOperatorMachineLifecycle(OperatorMachineLifecyclePreviewRequest{MachineID: f.id, DesiredState: MachineLifecycleRetired, ExpectedRevision: &rev})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.s.ApplyOperatorMachineLifecycle(operatorLifecycleRequest(f.id, p, "retire")); err != nil {
		t.Fatal(err)
	}
	f.wantRow(job, "job_rejected", deploy.Rejected)
}

func TestAIFileRestoreEvidence(t *testing.T) {
	f := newRestoreFixture(t)
	job := f.approve()
	token := f.start(job, time.Minute)
	check := func(field string, want bool) {
		t.Helper()
		wired, required, ready, err := f.s.measuredEvidenceDecision(job)
		if err != nil || !wired || !required || ready != want {
			t.Fatalf("%s: wired=%t required=%t ready=%t err=%v", field, wired, required, ready, err)
		}
	}
	check("missing", false)
	if err := f.s.RecordVerification(job, f.id, token, aipolicy.RestoreRuleID, aipolicy.RestoreCommand, 0, "restored", "", true, f.now); err != nil {
		t.Fatal(err)
	}
	check("restored", true)
	for _, field := range []string{"rule_id", "command", "producer_kind", "producer_id", "authority", "evidence_role", "exit_code", "passed", "stdout_excerpt", "stderr_excerpt", "machine_id"} {
		var old any
		if err := f.s.db.QueryRow("SELECT " + field + " FROM verification_results").Scan(&old); err != nil {
			t.Fatal(err)
		}
		var wrong any = "bad"
		switch field {
		case "exit_code":
			wrong = 1
		case "passed":
			wrong = 0
		case "machine_id":
			wrong = mustEnroll(t, f.s, "other", f.now)
		}
		f.exec("UPDATE verification_results SET "+field+"=?", wrong)
		check(field, false)
		f.exec("UPDATE verification_results SET "+field+"=?", old)
	}
	f.exec("UPDATE verification_results SET stdout_excerpt='not_needed'")
	check("not_needed", true)
}

func TestAIFileRestoreDeadline(t *testing.T) {
	f := newRestoreFixture(t)
	job := f.approve()
	expire := func(after time.Duration) {
		t.Helper()
		if err := f.s.ExpireAIFileRestores(f.now.Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	expire(30*time.Minute - time.Second)
	f.wantRow(job, "", deploy.NotStarted)
	expire(30 * time.Minute)
	f.wantRow(job, "expired", deploy.NotStarted)
	if err := f.s.FailJob(job, false, f.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.wantRow(job, "expired", deploy.Failed)
	job = f.approve()
	token, err := f.s.ClaimJob(job, f.id, f.now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	expire(31 * time.Minute)
	f.wantRow(job, "", deploy.Claimed)
	if _, err = f.s.AdvanceJobByAgent(job, f.id, token, deploy.Start, f.now); err != nil {
		t.Fatal(err)
	}
	expire(31 * time.Minute)
	f.wantRow(job, "", deploy.Running)
	f.now = f.now.Add(30 * time.Minute)
	f.approve()
}

func TestAIFileRestoreGrantBounds(t *testing.T) {
	f := newRestoreFixture(t)
	issued := f.now
	for _, tc := range []struct{ after, lease, delay, life time.Duration }{
		{0, time.Hour, 0, 3 * time.Minute},
		{time.Minute, time.Minute, 0, time.Minute},
		{2 * time.Minute, time.Hour, 29 * time.Minute, time.Minute},
		{7*24*time.Hour - time.Minute, time.Hour, 0, time.Minute},
	} {
		f.now = issued.Add(tc.after)
		job := f.approve()
		f.start(job, tc.lease)
		now := f.now.Add(tc.delay)
		raw, err := f.s.AIFileRestoreGrant(f.id, job, now)
		if err != nil {
			t.Fatal(err)
		}
		g, err := aipolicy.OpenRestoreGrant(raw, f.pub)
		if err != nil || g.IssuedAt != aipolicy.FormatTime(now) || g.ExpiresAt != aipolicy.FormatTime(now.Add(tc.life)) || g.JobID != job {
			t.Fatalf("%+v: %s %v", tc, g.ExpiresAt, err)
		}
		if tc.after > 24*time.Hour {
			_, err = f.s.AIFileRestoreGrant(f.id, job, now.Add(time.Minute))
			aiRefusal(t, err, "grant_expired")
		}
		f.exec("UPDATE ai_file_restores SET outcome='expired',finished_at=? WHERE outcome IS NULL", fmtTime(now))
		_, err = f.s.AIFileRestoreGrant(f.id, job, now)
		aiRefusal(t, err, "grant_unavailable")
	}

	// Past the deadline the answer is grant_expired, even when the assignment changed too.
	f.now = issued
	job := f.approve()
	f.start(job, time.Hour)
	f.exec("UPDATE machine_registry SET execution_policy='monitor_only'")
	_, err := f.s.AIFileRestoreGrant(f.id, job, f.now.Add(30*time.Minute-time.Second))
	aiRefusal(t, err, "assignment_changed")
	_, err = f.s.AIFileRestoreGrant(f.id, job, f.now.Add(30*time.Minute))
	aiRefusal(t, err, "grant_expired")
}
