package store

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

const aiRestoreUpdateDetail = "Update the agent on this machine first."

type AIFileRestoreRequest struct {
	MachineID        string          `json:"machine_id"`
	FileID           aipolicy.FileID `json:"file_id"`
	PreviewDigest    string          `json:"preview_digest,omitempty"`
	ConfirmMachineID string          `json:"confirm_machine_id,omitempty"`
}

type AIFileRestorePlan struct {
	MachineID     string          `json:"machine_id"`
	DisplayName   string          `json:"display_name"`
	FileID        aipolicy.FileID `json:"file_id"`
	Operation     string          `json:"operation"`
	Precondition  string          `json:"precondition"`
	TargetDigest  string          `json:"target_digest"`
	IssueRevision int64           `json:"issue_revision"`
	Role          string          `json:"role"`
	RoleRevision  int64           `json:"role_revision"`
	Drift         []string        `json:"drift"`
	SecretFound   bool            `json:"secret_found"`
	TupleDigest   string          `json:"tuple_digest"`
	PreviewDigest string          `json:"preview_digest"`
}

type AIFileRestoreResult struct {
	RestoreID string `json:"restore_id"`
	JobID     string `json:"job_id"`
	Replayed  bool   `json:"replayed"`
	Audited   bool   `json:"-"`
}

type AIFileRestore struct {
	RestoreID     string          `json:"restore_id"`
	MachineID     string          `json:"machine_id"`
	FileID        aipolicy.FileID `json:"file_id"`
	Operation     string          `json:"operation"`
	Precondition  string          `json:"precondition"`
	TargetDigest  string          `json:"target_digest"`
	IssueRevision int64           `json:"issue_revision"`
	Role          string          `json:"role"`
	RoleRevision  int64           `json:"role_revision"`
	RoleDigest    string          `json:"role_digest"`
	TupleDigest   string          `json:"tuple_digest"`
	Actor         string          `json:"actor"`
	CreatedAt     string          `json:"created_at"`
	Deadline      string          `json:"deadline"`
	JobID         string          `json:"job_id"`
	JobState      deploy.JobState `json:"job_state"`
	Outcome       string          `json:"outcome,omitempty"`
	FinishedAt    string          `json:"finished_at,omitempty"`
}

type AIFileRestoreList struct {
	Restores []AIFileRestore `json:"restores"`
}

func restoreOperation(f model.AIHelperFile) string {
	switch {
	case f.Version == "":
		return ""
	case f.Version == aipolicy.VersionAbsent:
		if f.Result == "drifted" {
			return aipolicy.RestoreOperationRecreate
		}
	case f.Result == "takeover_required":
		return aipolicy.RestoreOperationTakeover
	case f.Result == "drifted" && (f.Authority == "created" || f.Authority == "taken_over"):
		return aipolicy.RestoreOperationRestore
	}
	return ""
}

func (s *Store) PreviewAIFileRestore(req AIFileRestoreRequest) (AIFileRestorePlan, error) {
	tx, err := s.rdb.Begin()
	if err != nil {
		return AIFileRestorePlan{}, err
	}
	defer tx.Rollback()
	p, _, err := s.aiFileRestorePlan(tx, req, s.now())
	return p, err
}

func (s *Store) aiFileRestorePlan(q rowQueryer, req AIFileRestoreRequest, now time.Time) (AIFileRestorePlan, string, error) {
	var p AIFileRestorePlan
	var m aiMachine
	err := m.scan(q.QueryRow(aiMachineQuery+"m.machine_id=? AND m.retired_at IS NULL", req.MachineID))
	if errors.Is(err, sql.ErrNoRows) {
		return p, "", operatorError(OperatorCodeMachineNotFound, "Machine not found.")
	}
	if err != nil {
		return p, "", err
	}
	if target, ok := aipolicy.TargetByID(req.FileID); !ok || !target.Writable() {
		return p, "", operatorError("target_not_writable", "The policy helper does not write this file.")
	}
	if err := executionAllowedTx(q, m.id); err != nil {
		return p, "", err
	}

	var jobs, supported sql.NullInt64
	err = q.QueryRow(`SELECT c.jobs_enabled, cap.supported FROM machine_checkins c
 LEFT JOIN machine_job_capabilities cap
 ON cap.machine_id=c.machine_id AND cap.sent_at=c.sent_at AND cap.capability=?
 WHERE c.machine_id=? ORDER BY c.received_at DESC, c.rowid DESC LIMIT 1`,
		model.AIFileRestoreCapability, m.id).Scan(&jobs, &supported)
	if errors.Is(err, sql.ErrNoRows) || (jobs.Valid && jobs.Int64 != 1) {
		return p, "", operatorError("jobs_disabled", "Jobs are turned off on this machine. Turn them on in the agent settings.")
	}
	if err != nil {
		return p, "", err
	}
	if !supported.Valid || supported.Int64 != 1 {
		return p, "", operatorError("agent_update_required", aiRestoreUpdateDetail)
	}
	e := m.effectiveRole()
	if e.Role == "" {
		return p, "", operatorError("no_role", "This machine has no AI role. Assign one first.")
	}
	changed := operatorError("assignment_changed", "The machine has not applied its current role. Try again after its next check-in.")
	l, a := m.latest, m.apply
	if l.Revision == 0 || m.outdated(e) || s.aiSigner == nil ||
		(a != nil && a.Status != nil && a.Status.EnvelopeDigest != l.Digest) {
		return p, "", changed
	}
	bundle, err := aiIssueBundle(q, m.id, l)
	if err != nil {
		return p, "", changed
	}
	v, err := aipolicy.OpenBundle(bundle, s.aiSigner.key.Public().(ed25519.PublicKey))
	if err != nil || aipolicy.CheckBundle(&v, m.id, aipolicy.Watermark{}, now) != nil ||
		aipolicy.Expired(v, now) || v.Digest != l.Digest || v.Envelope.IssueRevision != l.Revision ||
		v.Envelope.RoleDigest != e.Digest || v.Envelope.Execution != m.execution {
		return p, "", changed
	}
	if a == nil || a.Helper != model.AIHelperInstalled || a.Status == nil {
		return p, "", operatorError("helper_not_installed", "The policy helper is not installed on this machine. Install it first.")
	}
	if a.Status.State == "disabled" {
		return p, "", operatorError("disabled", "The policy helper is turned off on this machine. Turn it on with clawctl-policy-helper enable.")
	}
	var file model.AIHelperFile
	for _, f := range a.Status.Files {
		if f.FileID == string(req.FileID) {
			file = f
			break
		}
	}
	op := restoreOperation(file)
	if op == "" {
		return p, "", operatorError("nothing_to_restore", "This file has nothing to restore.")
	}
	var open bool
	if err := q.QueryRow(`SELECT EXISTS(SELECT 1 FROM ai_file_restores
 WHERE machine_id=? AND outcome IS NULL AND deadline>?)`, m.id, fmtTime(now)).Scan(&open); err != nil {
		return p, "", err
	}
	if open {
		return p, "", operatorError("restore_in_progress", "A restore is already running on this machine. Wait for it to finish.")
	}
	target, err := aipolicy.TargetDigest(v, req.FileID)
	if err != nil {
		return p, "", changed
	}
	tuple := aipolicy.RestoreTuple{MachineID: m.id, FileID: req.FileID, Operation: op, Precondition: file.Version,
		TargetDigest: target, IssueRevision: l.Revision, RoleDigest: e.Digest}
	p = AIFileRestorePlan{MachineID: m.id, DisplayName: m.name, FileID: req.FileID, Operation: op, Precondition: file.Version,
		TargetDigest: target, IssueRevision: l.Revision, Role: e.Role, RoleRevision: e.Revision, Drift: []string{}, TupleDigest: tuple.Digest()}
	p.PreviewDigest = digestOf("ai-file-restore:v1:" + p.TupleDigest)
	for _, r := range m.receipts(e).Files {
		if r.FileID == file.FileID {
			p.Drift = append(p.Drift, r.Drift...)
			p.SecretFound = r.Secret == "found"
		}
	}
	return p, e.Digest, nil
}

func (s *Store) ApplyAIFileRestore(req AIFileRestoreRequest, write AIWrite) (AIFileRestoreResult, error) {
	out, replayed, err := applyAIWrite(s, write, AuditAIFileRestore, req, func(tx dbTx, audit *AuditEntry) (AIFileRestoreResult, string, error) {
		var result AIFileRestoreResult
		now := s.now()
		p, roleDigest, err := s.aiFileRestorePlan(tx, req, now)
		if err != nil {
			return result, "", err
		}
		audit.MachineID, audit.Subject = p.MachineID, string(p.FileID)
		if req.ConfirmMachineID != p.MachineID {
			return result, "", operatorError("confirmation_mismatch", "Type the machine ID to confirm.")
		}
		if req.PreviewDigest != p.PreviewDigest {
			return result, "", operatorError("stale_preview", "Preview the restore again.")
		}
		result.RestoreID = newID()
		spec, err := aipolicy.MarshalRestoreJobSpec(aipolicy.RestoreJobSpec{Kind: aipolicy.RestoreJobKind,
			RestoreID: result.RestoreID, FileID: p.FileID, TupleDigest: p.TupleDigest})
		if err != nil {
			return result, "", err
		}
		desired, rev, err := createDesiredStateTx(tx, "machine", p.MachineID, aipolicy.RestoreJobKind, string(p.FileID), string(spec), write.Actor, now)
		if err != nil {
			return result, "", err
		}
		result.JobID, err = createManagedJobTx(tx, p.MachineID, desired, rev, NewJob{ArtifactDigest: model.SpecDigest(spec), ExecutionTimeout: 900}, now)
		if err != nil {
			return result, "", err
		}
		_, err = tx.Exec(`INSERT INTO ai_file_restores(restore_id,machine_id,file_id,operation,precondition,
 target_digest,issue_revision,role,role_revision,role_digest,tuple_digest,actor,created_at,deadline,job_id)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, result.RestoreID, p.MachineID, p.FileID, p.Operation, p.Precondition,
			p.TargetDigest, p.IssueRevision, p.Role, p.RoleRevision, roleDigest, p.TupleDigest, write.Actor,
			fmtTime(now), fmtTime(now.Add(30*time.Minute)), result.JobID)
		detail := fmt.Sprintf("file_id=%s operation=%s tuple_digest=%s job_id=%s actor=%s", p.FileID, p.Operation, p.TupleDigest, result.JobID, write.Actor)
		return result, detail, err
	})
	out.Replayed, out.Audited = replayed, err == nil
	return out, err
}

func (s *Store) AIFileRestores(machine string, limit int) ([]AIFileRestore, error) {
	if limit <= 0 || limit > 20 {
		limit = 20
	}
	return s.aiFileRestores(machine, limit, false)
}

// LatestAIFileRestores keeps the per-file links independent of the history page limit.
func (s *Store) LatestAIFileRestores(machine string) ([]AIFileRestore, error) {
	return s.aiFileRestores(machine, len(model.AIFileIDs), true)
}

func (s *Store) aiFileRestores(machine string, limit int, latest bool) ([]AIFileRestore, error) {
	rows, err := s.rdb.Query(`SELECT r.restore_id,r.machine_id,r.file_id,r.operation,r.precondition,r.target_digest,
 r.issue_revision,r.role,r.role_revision,r.role_digest,r.tuple_digest,r.actor,r.created_at,r.deadline,
 r.job_id,j.state,ifnull(r.outcome,''),ifnull(r.finished_at,'')
 FROM ai_file_restores r JOIN jobs j ON j.job_id=r.job_id WHERE r.machine_id=?
 AND (NOT ? OR r.rowid=(SELECT rowid FROM ai_file_restores
 WHERE machine_id=r.machine_id AND file_id=r.file_id ORDER BY created_at DESC,rowid DESC LIMIT 1))
 ORDER BY r.created_at DESC,r.rowid DESC LIMIT ?`, machine, latest, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AIFileRestore{}
	for rows.Next() {
		var r AIFileRestore
		if err := rows.Scan(&r.RestoreID, &r.MachineID, &r.FileID, &r.Operation, &r.Precondition, &r.TargetDigest,
			&r.IssueRevision, &r.Role, &r.RoleRevision, &r.RoleDigest, &r.TupleDigest, &r.Actor, &r.CreatedAt, &r.Deadline,
			&r.JobID, &r.JobState, &r.Outcome, &r.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ExpireAIFileRestores(now time.Time) error {
	_, err := s.execWrite(context.Background(), "expire_ai_file_restores", `UPDATE ai_file_restores
 SET outcome='expired', finished_at=? WHERE outcome IS NULL AND deadline<=?
 AND EXISTS(SELECT 1 FROM jobs j WHERE j.job_id=ai_file_restores.job_id AND j.state='not_started')`,
		fmtTime(now), fmtTime(now))
	return err
}

func (s *Store) AIFileRestoreGrant(machine, jobID string, now time.Time) ([]byte, error) {
	tx, err := s.rdb.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	g := aipolicy.RestoreGrant{Schema: aipolicy.RestoreGrantSchema, MachineID: machine, JobID: jobID}
	var lease, deadline string
	err = tx.QueryRow(`SELECT r.restore_id,r.file_id,r.operation,r.precondition,r.target_digest,r.issue_revision,
 r.role_digest,r.tuple_digest,j.lease_expires_at,r.deadline
 FROM ai_file_restores r JOIN jobs j ON j.job_id=r.job_id AND j.machine_id=r.machine_id
 WHERE j.machine_id=? AND j.job_id=? AND j.state='running' AND j.lease_expires_at>? AND r.outcome IS NULL`,
		machine, jobID, fmtTime(now)).Scan(&g.RestoreID, &g.FileID, &g.Operation, &g.Precondition, &g.TargetDigest,
		&g.IssueRevision, &g.RoleDigest, &g.TupleDigest, &lease, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, operatorError("grant_unavailable", "Approval unavailable from the Hub")
	}
	if err != nil {
		return nil, err
	}
	expired := operatorError("grant_expired", "Approval expired")
	if !now.Before(parseTime(deadline)) {
		return nil, expired
	}
	var m aiMachine
	if err := m.scan(tx.QueryRow(aiMachineQuery+"m.machine_id=?", machine)); err != nil {
		return nil, err
	}
	if m.execution != aipolicy.ExecutionManaged || m.effectiveRole().Digest != g.RoleDigest ||
		m.latest.Revision != g.IssueRevision || s.aiSigner == nil {
		return nil, operatorError("assignment_changed", "Assignment changed after approval")
	}
	g.KeyID = s.aiSigner.signing.KeyID
	g.IssuedAt = aipolicy.FormatTime(now)
	expires := now.Add(aipolicy.RestoreGrantLifetime)
	for _, bound := range []string{lease, deadline, m.latest.ExpiresAt} {
		if t := parseTime(bound); t.Before(expires) {
			expires = t
		}
	}
	g.ExpiresAt = aipolicy.FormatTime(expires)
	if g.ExpiresAt <= g.IssuedAt {
		return nil, expired
	}
	return aipolicy.SignRestoreGrant(s.aiSigner.key, g)
}

func (s *Store) aiFileRestoreEvidenceReady(jobID string) (bool, error) {
	var ready bool
	err := s.rdb.QueryRow(`SELECT EXISTS(SELECT 1 FROM verification_results v JOIN jobs j ON j.job_id=v.job_id
 WHERE j.job_id=? AND v.machine_id=j.machine_id AND v.producer_id=j.machine_id
 AND v.producer_kind=? AND v.evidence_role=? AND v.authority=?
 AND v.rule_id=? AND v.command=? AND v.exit_code=0 AND v.passed=1
 AND v.stderr_excerpt='' AND v.stdout_excerpt IN ('restored','not_needed'))`,
		jobID, JobVerificationProducerExecutorAgent, JobVerificationRoleExecutor, JobVerificationAuthorityMachineLease,
		aipolicy.RestoreRuleID, aipolicy.RestoreCommand).Scan(&ready)
	return ready, err
}
