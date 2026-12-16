package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"regexp"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/schedulecron"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
)

type Schedule struct {
	ExecutionMode string          `json:"execution_mode"`
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	ScriptID      string          `json:"script_id"`
	ScriptSHA256  string          `json:"script_sha256"`
	Args          json.RawMessage `json:"args"`
	Targets       []string        `json:"targets"`
	TZ            string          `json:"tz"`
	Cron          string          `json:"cron"`
	Enabled       bool            `json:"enabled"`
	CatchUp       bool            `json:"catch_up"`
	CreatedBy     string          `json:"created_by"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
	Revision      int64           `json:"revision"`
	LastRunAt     *time.Time      `json:"last_run_at"`
	LastJobIDs    []string        `json:"last_job_ids"`
	NextRunAt     time.Time       `json:"next_run_at"`
	PausedReason  string          `json:"paused_reason"`
}

// ScheduleListResponse is the shared wire envelope for schedule lists.
type ScheduleListResponse struct {
	Items []Schedule `json:"items"`
}
type ScheduleRunNowResponse struct {
	JobIDs   []string `json:"job_ids"`
	Replayed bool     `json:"replayed"`
}

// ScheduleRunNowRequest binds a manual run to the schedule revision the
// operator reviewed, so an edit made between reading the schedule and
// pressing Run now is refused instead of running a definition nobody saw.
type ScheduleRunNowRequest struct {
	ExpectedRevision *int64 `json:"expected_revision"`
}

const (
	scheduleRunNowRevisionRequired = "expected_revision is required: read the schedule and send its revision."
	scheduleRunNowRevisionStale    = "This schedule changed after it was reviewed. Read it again before running it."
)

type ScheduleRequest struct {
	ID               string          `json:"id,omitempty"`
	Name             string          `json:"name,omitempty"`
	ScriptID         string          `json:"script_id,omitempty"`
	ScriptSHA256     string          `json:"script_sha256,omitempty"`
	Args             json.RawMessage `json:"args,omitempty"`
	Targets          []string        `json:"targets,omitempty"`
	TZ               string          `json:"tz,omitempty"`
	Cron             string          `json:"cron,omitempty"`
	Enabled          bool            `json:"enabled"`
	CatchUp          bool            `json:"catch_up"`
	ExpectedRevision int64           `json:"expected_revision"`
	PreviewDigest    string          `json:"preview_digest,omitempty"`
	Reason           string          `json:"reason"`
}
type ScheduleResult struct {
	Schedule      Schedule `json:"schedule"`
	PreviewDigest string   `json:"preview_digest"`
	// UpcomingRuns are the next ScheduleUpcomingRuns slots, in UTC, computed at
	// the Hub evaluation time. Empty when the schedule is disabled.
	UpcomingRuns []time.Time `json:"upcoming_runs"`
	JobIDs       []string    `json:"job_ids,omitempty"`
	Replayed     bool        `json:"replayed"`
}

// ScheduleUpcomingRuns is how many future slots a schedule preview lists.
const ScheduleUpcomingRuns = 5

const scheduleColumns = `id,name,script_id,script_sha256,args,targets,cron,enabled,catch_up,created_by,created_at,updated_at,revision,last_run_at,last_job_ids,next_run_at,paused_reason,execution_mode,tz`

func scanSchedule(row jobReadScanner) (v Schedule, err error) {
	var args, targets, created, updated, jobs, next string
	var last sql.NullString
	err = row.Scan(&v.ID, &v.Name, &v.ScriptID, &v.ScriptSHA256, &args, &targets, &v.Cron, &v.Enabled, &v.CatchUp, &v.CreatedBy, &created, &updated, &v.Revision, &last, &jobs, &next, &v.PausedReason, &v.ExecutionMode, &v.TZ)
	if err != nil {
		return
	}
	v.Args = json.RawMessage(args)
	if err = json.Unmarshal([]byte(targets), &v.Targets); err != nil {
		return
	}
	if err = json.Unmarshal([]byte(jobs), &v.LastJobIDs); err != nil {
		return
	}
	v.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return
	}
	v.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	if err != nil {
		return
	}
	v.NextRunAt, err = time.Parse(time.RFC3339Nano, next)
	if last.Valid {
		var t time.Time
		t, err = time.Parse(time.RFC3339Nano, last.String)
		v.LastRunAt = &t
	}
	return
}
func (s *Store) ScheduleGet(id string) (Schedule, error) {
	return scanSchedule(s.rdb.QueryRow(`SELECT `+scheduleColumns+` FROM schedules WHERE id=?`, id))
}
func (s *Store) ScheduleList() ([]Schedule, error) {
	rows, e := s.rdb.Query(`SELECT ` + scheduleColumns + ` FROM schedules ORDER BY name LIMIT 1000`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Schedule{}
	for rows.Next() {
		v, e := scanSchedule(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

var scheduleName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ScheduleManage binds preview to the current revision and normalized request.
// The receipt, configuration and audit share the same writer transaction.
func (s *Store) ScheduleManage(req ScheduleRequest, operation string, apply bool, key string, a AuditEntry) (out ScheduleResult, err error) {
	action := "schedule-" + operation + "-preview"
	if apply {
		action = "schedule-" + operation + "-apply"
	}
	a.Action = AuditAction(action)
	a.Subject = req.ID
	a.Reason = req.Reason
	defer func() {
		if err != nil {
			a.OK = false
			a.Detail = "schedule request rejected"
			_ = s.RecordAudit(a)
		}
	}()
	if req.CatchUp {
		return out, scriptBad("catch_up must be false")
	}
	tx, err := s.beginWrite(context.Background(), "schedule_manage")
	if err != nil {
		return
	}
	defer tx.Rollback()
	requestDigest := "sha256:" + scriptcatalog.Digest(mustScriptJSON(req))
	a.RequestDigest = requestDigest
	a.IdempotencyKey = key
	a.At = s.now().UTC()
	if apply {
		if key == "" || len(key) > 200 {
			return out, scriptBad("idempotency key required")
		}
		var op, digest, response string
		e := tx.QueryRow(`SELECT operation,request_digest,COALESCE(response_json,'') FROM operator_idempotency WHERE idempotency_key=?`, key).Scan(&op, &digest, &response)
		if e == nil {
			if op != action || digest != requestDigest {
				return out, scriptBad("idempotency conflict")
			}
			if err = json.Unmarshal([]byte(response), &out); err != nil {
				return
			}
			if out.UpcomingRuns == nil {
				out.UpcomingRuns = []time.Time{} // receipt recorded before upcoming runs existed
			}
			if entry, ok := scriptcatalog.Lookup(out.Schedule.ScriptID); !ok {
				return out, scriptBad("unknown script")
			} else if e := scheduleScope(entry, a); e != nil {
				return out, e
			}
			out.Replayed = true
			a.OK = true
			a.Detail = OperatorIdempotencyReplayPrefix + "schedule receipt"
			if err = s.recordAuditTx(tx, a); err != nil {
				return
			}
			err = tx.Commit()
			return
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return out, e
		}
	}
	if req.ID == "" && req.ExpectedRevision != 0 {
		return out, operatorError("REVISION_CONFLICT", "new schedule requires revision zero")
	}
	if operation == "set-enabled" && (req.Name != "" || req.ScriptID != "" || req.ScriptSHA256 != "" || req.Args != nil || req.Targets != nil || req.Cron != "" || req.TZ != "") {
		return out, scriptBad("set-enabled only accepts id, enabled, expected_revision and reason")
	}
	var v Schedule
	if req.ID != "" {
		v, err = scanSchedule(tx.QueryRow(`SELECT `+scheduleColumns+` FROM schedules WHERE id=?`, req.ID))
		if err != nil {
			return
		}
		if old, ok := scriptcatalog.Lookup(v.ScriptID); ok {
			if e := scheduleScope(old, a); e != nil {
				return out, e
			}
		}
		if v.Revision != req.ExpectedRevision {
			return out, operatorError("REVISION_CONFLICT", "schedule revision changed")
		}
	}
	if operation == "upsert" {
		if !scheduleName.MatchString(req.Name) || req.CatchUp {
			return out, scriptBad("invalid schedule name or catch_up")
		}
		normalized, entry, e := normalizeScript(ScriptRunRequest{ScriptID: req.ScriptID, ScriptSHA256: req.ScriptSHA256, Args: req.Args, Targets: req.Targets, Reason: req.Reason})
		if e != nil {
			return out, e
		}
		if e = scheduleScope(entry, a); e != nil {
			return out, e
		}
		if _, e = schedulecron.Parse(req.Cron); e != nil {
			return out, scriptBad(e.Error())
		}
		var existing string
		nameErr := tx.QueryRow(`SELECT id FROM schedules WHERE name=? AND id<>?`, req.Name, req.ID).Scan(&existing)
		if nameErr == nil {
			return out, operatorError("REVISION_CONFLICT", "schedule name already exists")
		}
		if !errors.Is(nameErr, sql.ErrNoRows) {
			return out, nameErr
		}
		v.Name = req.Name
		v.ScriptID = req.ScriptID
		v.ScriptSHA256 = req.ScriptSHA256
		v.ExecutionMode = entry.Mode
		v.Args = normalized.Args
		for _, target := range normalized.Targets {
			if e := executionAllowedTx(tx, target); e != nil && !errors.Is(e, sql.ErrNoRows) {
				return out, e
			}
		}
		v.Targets = normalized.Targets
		v.TZ = req.TZ
		if v.TZ == "" {
			v.TZ = "UTC"
		}
		if _, e := time.LoadLocation(v.TZ); e != nil {
			return out, scriptBad("invalid timezone")
		}
		v.Cron = strings.Join(strings.Fields(req.Cron), " ")
		v.Enabled = req.Enabled
		v.PausedReason = ""
	} else if operation == "set-enabled" {
		if req.ID == "" {
			return out, scriptBad("schedule id required")
		}
		v.Enabled = req.Enabled
	} else {
		return out, scriptBad("unknown schedule operation")
	}
	entry, exists := scriptcatalog.Lookup(v.ScriptID)
	if !exists {
		return out, scriptBad("unknown script")
	}
	if e := scheduleScope(entry, a); e != nil {
		return out, e
	}
	if operation == "set-enabled" && req.Enabled && (v.PausedReason != "" || v.ExecutionMode == "" || v.ExecutionMode != entry.Mode) {
		return out, scriptBad("re-approve script through upsert")
	}
	if v.Enabled && scriptcatalog.IsDisk(v.ScriptID) {
		var args struct {
			Scope string `json:"scope"`
		}
		_ = json.Unmarshal(v.Args, &args)
		if args.Scope == "root" {
			return out, operatorError("PRECONDITION_FAILED", "root_helper_missing: root schedule requires a reviewed helper-ready target")
		}
	}
	if v.Enabled {
		normalized, _, e := normalizeScript(ScriptRunRequest{ScriptID: v.ScriptID, ScriptSHA256: v.ScriptSHA256, Args: v.Args, Targets: v.Targets, Reason: req.Reason})
		if e != nil {
			return out, e
		}
		if e = s.diskSafeGateTx(tx, normalized, entry, apply); e != nil {
			return out, e
		}
		if e = validateScriptTargetsTx(tx, normalized, entry); e != nil {
			return out, e
		}
	}
	var reasonErr error
	req.Reason, reasonErr = boundedtext.Reason(req.Reason)
	if reasonErr != nil {
		return out, scriptBad(reasonErr.Error())
	}

	canonical := req
	canonical.PreviewDigest = ""
	canonical.Args = v.Args
	canonical.Targets = v.Targets
	canonical.Cron = v.Cron
	canonical.TZ = v.TZ
	out.PreviewDigest = scriptModeBoundDigest(canonical, entry.Mode)
	if v.LastJobIDs == nil {
		v.LastJobIDs = []string{}
	}
	cron, cronErr := schedulecron.Parse(v.Cron)
	if cronErr != nil {
		return out, scriptBad(cronErr.Error())
	}
	v.NextRunAt = scheduleNext(cron, a.At, v.TZ)
	out.UpcomingRuns = scheduleUpcoming(cron, a.At, v.TZ, v.Enabled)
	out.Schedule = v
	if apply {
		if req.PreviewDigest != out.PreviewDigest {
			return out, scriptBad("preview digest mismatch")
		}
		v.UpdatedAt = a.At
		v.Revision++
		if v.ID == "" {
			var count int
			if err = tx.QueryRow(`SELECT COUNT(*) FROM schedules`).Scan(&count); err != nil {
				return
			}
			if count >= 1000 {
				return out, scriptBad("schedule limit reached")
			}
			v.ID = newID()
			v.CreatedBy = a.AuthSubject
			v.CreatedAt = a.At
			v.LastJobIDs = []string{}
		}
		_, err = tx.Exec(`INSERT INTO schedules (`+scheduleColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,script_id=excluded.script_id,script_sha256=excluded.script_sha256,args=excluded.args,targets=excluded.targets,cron=excluded.cron,enabled=excluded.enabled,updated_at=excluded.updated_at,revision=excluded.revision,next_run_at=excluded.next_run_at,paused_reason=excluded.paused_reason,execution_mode=excluded.execution_mode,tz=excluded.tz`, v.ID, v.Name, v.ScriptID, v.ScriptSHA256, string(v.Args), string(mustScriptJSON(v.Targets)), v.Cron, v.Enabled, false, v.CreatedBy, fmtTime(v.CreatedAt), fmtTime(v.UpdatedAt), v.Revision, nil, string(mustScriptJSON(v.LastJobIDs)), fmtTime(v.NextRunAt), v.PausedReason, v.ExecutionMode, v.TZ)
		if err != nil {
			return
		}
		out.Schedule = v
		_, err = tx.Exec(`INSERT INTO operator_idempotency (idempotency_key,operation,request_digest,outcome,response_json,created_at) VALUES (?,?,?,'ok',?,?)`, key, action, requestDigest, string(mustScriptJSON(out)), fmtTime(a.At))
		if err != nil {
			return
		}
	}
	a.OK = true
	a.Subject = v.Name
	a.Detail = "schedule configuration"
	if err = s.recordAuditTx(tx, a); err != nil {
		return
	}
	err = tx.Commit()
	return
}

// ResumeSchedules discards missed slots on startup without altering future slots.
func (s *Store) ResumeSchedules(now time.Time) error {
	tx, e := s.beginWrite(context.Background(), "schedule_resume")
	if e != nil {
		return e
	}
	defer tx.Rollback()
	rows, e := tx.Query(`SELECT `+scheduleColumns+` FROM schedules WHERE enabled=1 AND next_run_at<=?`, fmtTime(now))
	if e != nil {
		return e
	}
	var all []Schedule
	for rows.Next() {
		v, e := scanSchedule(rows)
		if e != nil {
			rows.Close()
			return e
		}
		all = append(all, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	for _, v := range all {
		if e = s.recordScheduleSkipTx(tx, v, now, "skipped_restart"); e != nil {
			return e
		}
	}

	return tx.Commit()
}
func (s *Store) TickSchedules(now time.Time) error {
	if e := s.ExpireScheduleJobs(now); e != nil {
		return e
	}
	all, e := s.ScheduleList()
	if e != nil {
		return e
	}
	for _, v := range all {
		if v.Enabled && !v.NextRunAt.After(now) {
			if _, e = s.runSchedule(v.ID, now, false, AuditEntry{}, nil, nil); e != nil {
				return e
			}
		}
	}
	return nil
}
func (s *Store) ScheduleRunNow(id, key string, req ScheduleRunNowRequest, a AuditEntry) (out ScheduleRunNowResponse, err error) {
	a.IdempotencyKey = key
	out.JobIDs = []string{}
	out.JobIDs, err = s.runSchedule(id, s.now().UTC(), true, a, &out, &req)
	if out.JobIDs == nil {
		out.JobIDs = []string{}
	}
	if err != nil {
		a.Action = AuditScheduleRunNow
		a.Subject = id
		a.OK = false
		a.Detail = "schedule run rejected"
		_ = s.RecordAudit(a)
	}
	return
}

// runSchedule enqueues a schedule's jobs. A manual run carries either a
// ScheduleRunNowRequest, whose expected revision must match, or a preview
// digest binding (the disk cleanup path); a cron tick carries neither.
func (s *Store) runSchedule(id string, now time.Time, manual bool, a AuditEntry, receipt *ScheduleRunNowResponse, runNow *ScheduleRunNowRequest, binding ...string) (jobs []string, err error) {
	tx, err := s.beginWrite(context.Background(), "schedule_run")
	if err != nil {
		return
	}
	defer tx.Rollback()
	v, err := scanSchedule(tx.QueryRow(`SELECT `+scheduleColumns+` FROM schedules WHERE id=?`, id))
	if err != nil {
		return
	}
	entry, ok := scriptcatalog.Lookup(v.ScriptID)
	if manual {
		if !ok {
			return nil, scriptBad("unknown script")
		}
		if err = scheduleScope(entry, a); err != nil {
			return
		}

	}
	if !manual && (!v.Enabled || v.NextRunAt.After(now)) {
		return nil, nil
	}

	if len(binding) > 0 && binding[0] != "sha256:"+scriptcatalog.Digest(mustScriptJSON(v)) {
		return nil, operatorError("REVISION_CONFLICT", "schedule preview changed")
	}
	requestDigest := "sha256:" + scriptcatalog.Digest(mustScriptJSON(struct{ ID, Principal string }{id, a.AuthSubject}))
	if runNow != nil && runNow.ExpectedRevision != nil {
		requestDigest = "sha256:" + scriptcatalog.Digest(mustScriptJSON(struct {
			ID, Principal    string
			ExpectedRevision int64
		}{id, a.AuthSubject, *runNow.ExpectedRevision}))
	}
	if manual {
		if a.IdempotencyKey == "" || len(a.IdempotencyKey) > 200 {
			return nil, scriptBad("idempotency key required")
		}
		var op, digest, raw string
		e := tx.QueryRow(`SELECT operation,request_digest,COALESCE(response_json,'') FROM operator_idempotency WHERE idempotency_key=?`, a.IdempotencyKey).Scan(&op, &digest, &raw)
		if e == nil {
			if op != "schedule-run-now" || digest != requestDigest {
				return nil, scriptBad("idempotency conflict")
			}
			if e = json.Unmarshal([]byte(raw), receipt); e != nil {
				return nil, e
			}
			receipt.Replayed = true
			a.At = now
			a.Action = AuditScheduleRunNow
			a.Subject = v.Name
			a.RequestDigest = requestDigest
			a.OK = true
			a.Detail = OperatorIdempotencyReplayPrefix + "manual schedule receipt"
			if e = s.recordAuditTx(tx, a); e != nil {
				return nil, e
			}
			return receipt.JobIDs, tx.Commit()
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if runNow != nil {
			if runNow.ExpectedRevision == nil {
				return nil, operatorError(OperatorCodePreconditionRequired, scheduleRunNowRevisionRequired)
			}
			if *runNow.ExpectedRevision != v.Revision {
				return nil, operatorError(OperatorCodePreconditionFailed, scheduleRunNowRevisionStale)
			}
		}
		if v.PausedReason != "" {
			return nil, scriptBad("schedule paused")
		}
	}
	commit := func() error {
		if manual {
			receipt.JobIDs = jobs
			if receipt.JobIDs == nil {
				receipt.JobIDs = []string{}
			}
			_, e := tx.Exec(`INSERT INTO operator_idempotency(idempotency_key,operation,request_digest,outcome,response_json,created_at) VALUES (?,'schedule-run-now',?,'ok',?,?)`, a.IdempotencyKey, requestDigest, string(mustScriptJSON(receipt)), fmtTime(now))
			if e != nil {
				return e
			}
		}
		return tx.Commit()
	}
	originalPrincipal := a.AuthSubject
	a.At = now
	a.Action = AuditScheduleRun
	a.Subject = v.Name
	a.AuthSubject = "scheduler:" + v.Name
	a.OK = true
	if manual {
		operatorAudit := a
		operatorAudit.AuthSubject = originalPrincipal
		operatorAudit.Action = AuditScheduleRunNow
		operatorAudit.Detail = "manual schedule trigger"
		operatorAudit.RequestDigest = requestDigest
		if err = s.recordAuditTx(tx, operatorAudit); err != nil {
			return
		}
	}
	pauseReason := ""
	if !ok || entry.SHA256 != v.ScriptSHA256 || scriptcatalog.Digest(entry.Bytes) != v.ScriptSHA256 {
		pauseReason = "script_changed"
	} else if v.ExecutionMode == "" || v.ExecutionMode != entry.Mode {
		pauseReason = "mode_changed"
	}
	if pauseReason != "" {
		_, err = tx.Exec(`UPDATE schedules SET enabled=0,paused_reason=?,revision=revision+1,updated_at=? WHERE id=?`, pauseReason, fmtTime(now), id)
		if err != nil {
			return
		}
		a.Detail = pauseReason
		if err = s.recordAuditTx(tx, a); err != nil {
			return
		}
		err = commit()
		return
	}

	slot := v.NextRunAt
	if manual {
		slot = time.Time{}
	}
	if !manual && now.Sub(slot) >= time.Minute {
		if err = s.recordScheduleSkipTx(tx, v, now, "skipped_late"); err != nil {
			return
		}
		err = tx.Commit()
		return
	}
	if !manual {
		result, e := tx.Exec(`INSERT OR IGNORE INTO schedule_slots(schedule_id,slot,outcome) VALUES (?,?,'pending')`, id, fmtTime(slot))
		if e != nil {
			return nil, e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return nil, e
		}
		if n == 0 {
			c, e := schedulecron.Parse(v.Cron)
			if e != nil {
				return nil, e
			}
			if _, e = tx.Exec(`UPDATE schedules SET next_run_at=? WHERE id=?`, fmtTime(scheduleNext(c, now, v.TZ)), id); e != nil {
				return nil, e
			}
			return nil, tx.Commit()
		}
	}
	slotKey := fmtTime(slot)
	if manual {
		slotKey = "manual:" + a.IdempotencyKey
	}
	// Overlap only counts unfinished jobs that can still finish: the machine
	// must still be a target of this schedule and must not be retired. A job
	// left on a machine that was dropped from the schedule or retired is never
	// claimed again, and counting it would skip every later slot forever.
	// Unclaimed jobs past their claim deadline are already rejected by
	// ExpireScheduleJobs, so they never reach this count.
	var active int
	err = tx.QueryRow(`SELECT COUNT(*) FROM schedule_jobs sj JOIN jobs j ON j.job_id=sj.job_id JOIN machine_registry m ON m.machine_id=j.machine_id WHERE sj.schedule_id=? AND j.state NOT IN (?,?,?,?,?) AND m.retired_at IS NULL AND j.machine_id IN (SELECT value FROM json_each(?))`, id, deploy.Succeeded, deploy.Failed, deploy.Rejected, deploy.LeaseExpired, deploy.ManualIntervention, string(mustScriptJSON(v.Targets))).Scan(&active)
	if err != nil {
		return
	}
	outcome := "enqueued"
	req := ScriptRunRequest{ScriptID: v.ScriptID, ScriptSHA256: v.ScriptSHA256, Args: v.Args, Targets: v.Targets, TimeoutSeconds: entry.DefaultTimeout, Reason: "scheduled catalog run"}
	if entry.ID == "disk-deep-report-v1" {
		for _, target := range v.Targets {
			available, e := deepAvailableTx(tx, target, now)
			if e != nil {
				return nil, e
			}
			if !available {
				if manual {
					return nil, operatorError("PRECONDITION_FAILED", "deep report coalesced within six hours")
				}
				active++
			}
		}
	}
	if active > 0 {
		outcome = "skipped_overlap"
	} else if err = s.diskSafeGateTx(tx, req, entry); err != nil {
		if manual {
			return nil, err
		}
		outcome = "skipped_unavailable"
		a.Detail = err.Error()
		err = nil
	} else if err = validateScriptTargetsTx(tx, req, entry); err != nil {
		outcome = "skipped_unavailable"
		err = nil
	} else {
		policy, e := diskSafePolicyTx(tx, req, entry)
		if e != nil {
			return nil, e
		}
		raw := mustScriptJSON(scriptcatalog.Spec{Policy: policy, ExecutionMode: v.ExecutionMode, Kind: scriptcatalog.Kind, ScriptID: v.ScriptID, ScriptSHA256: v.ScriptSHA256, Args: v.Args})
		for _, target := range req.Targets {
			if entry.ID == "disk-quarantine-expire-v1" {
				var args struct {
					ID     string `json:"policy_id"`
					Digest string `json:"policy_digest"`
				}
				_ = json.Unmarshal(v.Args, &args)
				selection, _, selectionErr := expirySelectionTx(tx, target, args.ID, args.Digest, now)
				if selectionErr != nil {
					return nil, selectionErr
				}
				if len(selection) == 0 {
					continue
				}
			}
			desired, rev, e := createDesiredStateTx(tx, "machine", target, scriptcatalog.Kind, v.ScriptID, string(raw), "operator:"+a.AuthSubject, now)
			if e != nil {
				return nil, e
			}
			job, e := createManagedJobTx(tx, target, desired, rev, NewJob{ArtifactDigest: "sha256:" + scriptcatalog.Digest(raw), ExecutionTimeout: entry.DefaultTimeout, Irreversible: entry.ID == "disk-quarantine-expire-v1"}, now)
			if e != nil {
				return nil, e
			}
			if entry.ID == "disk-quarantine-expire-v1" {
				if e = recordExpiryJobTx(tx, job, target, v.Args, now); e != nil {
					return nil, e
				}
			}
			jobs = append(jobs, job)
			if _, e = tx.Exec(`INSERT INTO schedule_jobs VALUES (?,?,?,?)`, job, id, v.Name, slotKey); e != nil {
				return nil, e
			}
			row := a
			row.MachineID = target
			single := req
			single.Targets = []string{target}
			row.Detail = scriptDetail(single, []string{job})
			if e = s.recordAuditTx(tx, row); e != nil {
				return nil, e
			}
		}
	}
	if outcome == "enqueued" && len(jobs) == 0 {
		outcome = "skipped_unavailable"
		a.Detail = "no approved expiry items are due"
	}
	if outcome != "enqueued" {
		if a.Detail == "" {
			a.Detail = outcome
		}
		if err = s.recordAuditTx(tx, a); err != nil {
			return
		}
	}
	if !manual {
		_, err = tx.Exec(`UPDATE schedule_slots SET outcome=? WHERE schedule_id=? AND slot=?`, outcome, id, fmtTime(slot))
	}
	if err != nil {
		return
	}
	c, _ := schedulecron.Parse(v.Cron)
	next := v.NextRunAt
	if !manual {
		next = scheduleNext(c, now, v.TZ)
	}
	if outcome == "enqueued" {
		_, err = tx.Exec(`UPDATE schedules SET last_run_at=?,last_job_ids=?,next_run_at=? WHERE id=?`, fmtTime(now), string(mustScriptJSON(jobs)), fmtTime(next), id)
	} else {
		_, err = tx.Exec(`UPDATE schedules SET next_run_at=? WHERE id=?`, fmtTime(next), id)
	}
	if err != nil {
		return
	}
	err = commit()
	return
}

func scheduleScope(e scriptcatalog.Entry, a AuditEntry) error {
	if e.ID == "disk-quarantine-expire-v1" {
		return humanDiskAdmin(a)
	}
	if e.ID != "disk-deep-report-v1" && e.Mode == "read" && (a.AuthCapability == "admin" || strings.HasSuffix(a.AuthCapability, "-admin")) {
		a.AuthCapability = "operate"
	}
	if a.AuthMethod == operatorauth.AuthMethodServiceToken && a.AuthCapability == operatorauth.ServiceScopeOperatorAdmin && (e.Mode == "read" || e.Mode == "write") {
		return nil
	}
	return scriptScope(e, a)
}

// One receipt represents the first missed slot; the bounded audit names the
// discarded range, avoiding unbounded work after a long outage.
func (s *Store) recordScheduleSkipTx(tx dbTx, v Schedule, now time.Time, outcome string) error {
	c, e := schedulecron.Parse(v.Cron)
	if e != nil {
		return e
	}
	next := scheduleNext(c, now, v.TZ)
	result, e := tx.Exec(`INSERT OR IGNORE INTO schedule_slots(schedule_id,slot,outcome) VALUES (?,?,?)`, v.ID, fmtTime(v.NextRunAt), outcome)
	if e != nil {
		return e
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n > 0 {
		detail := outcome + ": " + fmtTime(v.NextRunAt) + " through " + fmtTime(now) + "; next " + fmtTime(next)
		if e = s.recordAuditTx(tx, AuditEntry{At: now, Action: AuditScheduleRun, Subject: v.Name, AuthSubject: "scheduler:" + v.Name, OK: true, Detail: detail}); e != nil {
			return e
		}
	}
	_, e = tx.Exec(`UPDATE schedules SET next_run_at=? WHERE id=?`, fmtTime(next), v.ID)
	return e
}

// OperatorCodeScheduleJobNotFound reports a cancel for a job that is not a
// scheduled job.
const OperatorCodeScheduleJobNotFound = "SCHEDULE_JOB_NOT_FOUND"

// ScheduleClaimDeadlineReason is the audit reason of an expired scheduled job.
const ScheduleClaimDeadlineReason = "claim_deadline_expired"

// ExpireScheduleJobs rejects scheduled jobs that no agent claimed before their
// claim deadline (see scheduleStaleNotStartedCutoff). By then the machine has
// missed the next slot too, so the job could only hold later slots hostage.
// Claimed or leased jobs are never touched: the agent may be executing them.
// Only schedule_jobs rows are swept; profile-assignment jobs are not.
func (s *Store) ExpireScheduleJobs(now time.Time) error {
	rows, err := s.rdb.Query(`SELECT j.job_id,j.machine_id,j.created_at,sc.name,sc.cron,sc.tz FROM jobs j JOIN schedule_jobs sj ON sj.job_id=j.job_id JOIN schedules sc ON sc.id=sj.schedule_id WHERE j.state=? AND j.lease_token IS NULL`, deploy.NotStarted)
	if err != nil {
		return err
	}
	var due [][3]string
	for rows.Next() {
		var job, machine, created, name, cron, tz string
		if err = rows.Scan(&job, &machine, &created, &name, &cron, &tz); err != nil {
			rows.Close()
			return err
		}
		if cutoff := scheduleStaleNotStartedCutoff(Schedule{Cron: cron, TZ: tz}, now); !cutoff.IsZero() && !parseTime(created).After(cutoff) {
			due = append(due, [3]string{job, machine, name})
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil || len(due) == 0 {
		return err
	}
	tx, err := s.beginWrite(context.Background(), "schedule_job_expire")
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, d := range due {
		res, e := tx.Exec(`UPDATE jobs SET state=?,terminal_at=? WHERE job_id=? AND state=? AND lease_token IS NULL`, deploy.Rejected, fmtTime(now), d[0], deploy.NotStarted)
		if e != nil {
			return e
		}
		if n, e := res.RowsAffected(); e != nil || n != 1 {
			continue
		}
		if e = s.recordAuditTx(tx, AuditEntry{At: now, Action: AuditScheduleJobCancel, Subject: d[2], AuthSubject: "scheduler:" + d[2], MachineID: d[1], Reason: ScheduleClaimDeadlineReason, OK: true, Detail: "expired unclaimed scheduled job " + d[0] + "; reason=" + ScheduleClaimDeadlineReason}); e != nil {
			return e
		}
	}
	return tx.Commit()
}

// scheduleStaleGrace absorbs scheduler tick jitter: a slot runs up to a minute
// after it is due, so a job made by the previous slot can be slightly older
// than one interval when the next slot is evaluated. The grace keeps that job
// counting as overlap for exactly one more slot.
const scheduleStaleGrace = 2 * time.Minute

// scheduleStaleNotStartedCutoff returns the creation time at or before which a
// never-claimed job of v is past its claim deadline: more than one cron
// interval (measured from the upcoming slot) plus scheduleStaleGrace before
// now. The job still blocks the slot right after its own, as overlap always
// did, and expires before the slot after that.
func scheduleStaleNotStartedCutoff(v Schedule, now time.Time) time.Time {
	c, err := schedulecron.Parse(v.Cron)
	if err != nil {
		return time.Time{}
	}
	first := scheduleNext(c, now, v.TZ)
	interval := scheduleNext(c, first, v.TZ).Sub(first)
	if interval <= 0 {
		return time.Time{}
	}
	return now.Add(-interval - scheduleStaleGrace)
}

// scheduleUpcoming lists the next ScheduleUpcomingRuns slots after the given
// time. A disabled schedule has none.
func scheduleUpcoming(c *schedulecron.Cron, after time.Time, tz string, enabled bool) []time.Time {
	runs := make([]time.Time, 0, ScheduleUpcomingRuns)
	for next := after; enabled && len(runs) < ScheduleUpcomingRuns; {
		if next = scheduleNext(c, next, tz); next.IsZero() {
			break
		}
		runs = append(runs, next)
	}
	return runs
}

func scheduleNext(c *schedulecron.Cron, after time.Time, tz string) time.Time {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	return c.NextIn(after, loc)
}

// ScheduleJobIDs returns a bounded history tied to the immutable schedule ID.
func (s *Store) ScheduleJobIDs(id string) ([]string, error) {
	rows, err := s.rdb.Query(`SELECT sj.job_id FROM schedule_jobs sj JOIN jobs j ON j.job_id=sj.job_id WHERE sj.schedule_id=? ORDER BY j.created_at DESC, sj.job_id LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ScheduleJobCancelRequest names an unclaimed scheduled job to cancel.
type ScheduleJobCancelRequest struct {
	Reason string `json:"reason"`
}

// ScheduleJobCancelResponse is the durable receipt of a cancellation.
type ScheduleJobCancelResponse struct {
	JobID      string `json:"job_id"`
	ScheduleID string `json:"schedule_id"`
	MachineID  string `json:"machine_id"`
	State      string `json:"state"`
	Replayed   bool   `json:"replayed"`
}

// ScheduleJobCancel ends a scheduled job that no machine has claimed. Only a
// not_started job with no lease is eligible: once an agent holds a lease the
// job may be executing, and the Hub must not invent a terminal state for it.
// The job becomes rejected, which also stops it counting as overlap.
func (s *Store) ScheduleJobCancel(jobID, key string, req ScheduleJobCancelRequest, a AuditEntry) (out ScheduleJobCancelResponse, err error) {
	a.Action = AuditScheduleJobCancel
	a.Subject = jobID
	a.Reason = req.Reason
	a.IdempotencyKey = key
	defer func() {
		if err != nil {
			a.OK = false
			a.Detail = "schedule job cancel rejected"
			var rejection *OperatorRequestError
			if errors.As(err, &rejection) && rejection.Code == OperatorCodeIdempotencyConflict {
				a.Detail = idempotencyConflictAudit
			}
			_ = s.RecordAudit(a)
		}
	}()
	if key == "" || len(key) > 200 {
		return out, scriptBad("idempotency key required")
	}
	reason, reasonErr := boundedtext.Reason(req.Reason)
	if reasonErr != nil {
		return out, scriptBad(reasonErr.Error())
	}
	tx, err := s.beginWrite(context.Background(), "schedule_job_cancel")
	if err != nil {
		return
	}
	defer tx.Rollback()
	now := s.now().UTC()
	a.At = now
	requestDigest := "sha256:" + scriptcatalog.Digest(mustScriptJSON(struct{ JobID, Reason, Principal string }{jobID, reason, a.AuthSubject}))
	a.RequestDigest = requestDigest
	var op, digest, raw string
	e := tx.QueryRow(`SELECT operation,request_digest,COALESCE(response_json,'') FROM operator_idempotency WHERE idempotency_key=?`, key).Scan(&op, &digest, &raw)
	if e == nil {
		if op != string(AuditScheduleJobCancel) || digest != requestDigest {
			return out, operatorError(OperatorCodeIdempotencyConflict, idempotencyConflictDetail)
		}
		if err = json.Unmarshal([]byte(raw), &out); err != nil {
			return
		}
		out.Replayed = true
		a.OK = true
		a.Detail = OperatorIdempotencyReplayPrefix + "schedule job cancel receipt"
		if err = s.recordAuditTx(tx, a); err != nil {
			return
		}
		err = tx.Commit()
		return
	}
	if !errors.Is(e, sql.ErrNoRows) {
		return out, e
	}
	var scheduleID, scheduleName, machineID, state string
	var lease sql.NullString
	e = tx.QueryRow(`SELECT sj.schedule_id,sj.schedule_name,j.machine_id,j.state,j.lease_token FROM schedule_jobs sj JOIN jobs j ON j.job_id=sj.job_id WHERE sj.job_id=?`, jobID).Scan(&scheduleID, &scheduleName, &machineID, &state, &lease)
	if errors.Is(e, sql.ErrNoRows) {
		return out, operatorError(OperatorCodeScheduleJobNotFound, "scheduled job not found")
	}
	if e != nil {
		return out, e
	}
	if state != string(deploy.NotStarted) || (lease.Valid && lease.String != "") {
		return out, operatorError(OperatorCodePreconditionFailed, "only an unclaimed not_started scheduled job can be cancelled; state is "+state)
	}
	res, e := tx.Exec(`UPDATE jobs SET state=?,terminal_at=?,lease_token=NULL,lease_expires_at=NULL WHERE job_id=? AND state=? AND lease_token IS NULL`, deploy.Rejected, fmtTime(now), jobID, deploy.NotStarted)
	if e != nil {
		return out, e
	}
	if n, e := res.RowsAffected(); e != nil {
		return out, e
	} else if n != 1 {
		return out, operatorError(OperatorCodeRevisionConflict, "scheduled job changed during cancel")
	}
	out = ScheduleJobCancelResponse{JobID: jobID, ScheduleID: scheduleID, MachineID: machineID, State: string(deploy.Rejected)}
	if _, err = tx.Exec(`INSERT INTO operator_idempotency (idempotency_key,operation,request_digest,outcome,response_json,created_at) VALUES (?,?,?,'ok',?,?)`, key, string(AuditScheduleJobCancel), requestDigest, string(mustScriptJSON(out)), fmtTime(now)); err != nil {
		return
	}
	a.OK = true
	a.Subject = scheduleName
	a.MachineID = machineID
	a.Detail = "cancelled unclaimed scheduled job " + jobID + "; reason=" + reason
	if err = s.recordAuditTx(tx, a); err != nil {
		return
	}
	err = tx.Commit()
	return
}
