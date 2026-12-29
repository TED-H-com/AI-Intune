package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

type DiskSetupRecord struct {
	Job       model.DiskJob       `json:"job"`
	State     string              `json:"state"`
	CreatedAt time.Time           `json:"created_at"`
	Result    model.DiskJobResult `json:"result"`
	// Digest is the job as this read shows it. A cancel carries it back as
	// its preview_digest, so it stops only the job the operator saw, in the
	// state they saw.
	Digest string `json:"digest"`
}
type MachineDisks struct {
	Devices []model.BlockDevice `json:"devices"`
	Jobs    []DiskSetupRecord   `json:"jobs"`
}

// Disk setup refusals. Every one is audited and kept under the request's
// key, so a retry with the same key gets the same answer.
const (
	OperatorCodeDiskSetupInvalid    = "DISK_SETUP_INVALID"
	OperatorCodeDiskNotReady        = "DISK_NOT_READY"
	OperatorCodeDiskSetupActive     = "DISK_SETUP_ACTIVE"
	OperatorCodeDiskSetupNotFound   = "DISK_SETUP_NOT_FOUND"
	OperatorCodeDiskSetupNotPending = "DISK_SETUP_NOT_PENDING"

	diskSetupWriteVersion = "v1"
	diskSetupReplayDetail = "the disk setup was not changed again"
)

// DiskSetupRequest names one disk by its device path and how to set it up.
// The disk's identity (serial, WWN, size, model) always comes from the
// machine's latest report, never from the request.
type DiskSetupRequest struct {
	Device     string `json:"device"`
	MountPoint string `json:"mount_point"`
	FSType     string `json:"fstype"`
	Label      string `json:"label"`
	Owner      string `json:"owner"`
}

// DiskSetupPreview is the job the Hub would send and the digest that binds
// an approval to it.
type DiskSetupPreview struct {
	Job    model.DiskJob `json:"job"`
	Digest string        `json:"preview_digest"`
}

type DiskSetupApproval struct {
	DiskSetupRequest
	PreviewDigest  string
	IdempotencyKey string
	Audit          AuditEntry
}

type DiskSetupCancellation struct {
	JobID          string
	PreviewDigest  string
	IdempotencyKey string
	Audit          AuditEntry
}

type DiskSetupReceipt struct {
	JobID    string `json:"job_id"`
	Replayed bool   `json:"replayed,omitempty"`
}

func diskSetupJobDigest(machine string, j model.DiskJob) string {
	j.ID = ""
	body, _ := json.Marshal(struct {
		Version, Machine string
		Job              model.DiskJob
	}{diskSetupWriteVersion, machine, j})
	return digestOf(string(body))
}

func diskSetupRecordDigest(machine string, r DiskSetupRecord) string {
	body, _ := json.Marshal(struct {
		Version, Machine, State, CreatedAt string
		Job                                model.DiskJob
	}{diskSetupWriteVersion, machine, r.State, fmtTime(r.CreatedAt), r.Job})
	return digestOf(string(body))
}

// diskSetupRecord reads one stored job row as callers see it: a pending job
// past its expiry reads as expired.
func (s *Store) diskSetupRecord(machine, body, state, created, result, expires string) (DiskSetupRecord, error) {
	j := DiskSetupRecord{State: state, CreatedAt: parseTime(created)}
	if err := json.Unmarshal([]byte(body), &j.Job); err != nil {
		return j, err
	}
	if err := json.Unmarshal([]byte(result), &j.Result); err != nil {
		return j, err
	}
	if j.State == "pending" && !parseTime(expires).After(s.now()) {
		j.State = "expired"
	}
	j.Digest = diskSetupRecordDigest(machine, j)
	return j, nil
}

func (s *Store) MachineDisks(machine string) (MachineDisks, error) {
	out := MachineDisks{Devices: []model.BlockDevice{}, Jobs: []DiskSetupRecord{}}
	if _, e := s.GetMachine(machine); e != nil {
		return out, e
	}
	var raw string
	e := s.rdb.QueryRow(`SELECT payload FROM observed_latest WHERE machine_id=? AND kind='block_devices' ORDER BY received_at DESC,measured_at DESC,observation_sequence DESC LIMIT 1`, machine).Scan(&raw)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return out, e
	}
	if e == nil {
		if e = json.Unmarshal([]byte(raw), &out.Devices); e != nil {
			return out, e
		}
	}
	rows, e := s.rdb.Query(`SELECT job,state,created_at,result,expires_at FROM disk_setup_jobs WHERE machine_id=? ORDER BY created_at DESC,id DESC`, machine)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var body, state, result, created, expires string
		if e = rows.Scan(&body, &state, &created, &result, &expires); e != nil {
			return out, e
		}
		j, e := s.diskSetupRecord(machine, body, state, created, result, expires)
		if e != nil {
			return out, e
		}
		out.Jobs = append(out.Jobs, j)
	}
	return out, rows.Err()
}

// diskSetupJob builds the job the Hub would send for req from the machine's
// latest disk report. Refusals are *OperatorRequestError; anything else is a
// fault.
func diskSetupJob(q operatorRowQuerier, machine string, req DiskSetupRequest) (model.DiskJob, error) {
	var osName string
	if e := q.QueryRow(`SELECT os FROM machine_registry WHERE machine_id=?`, machine).Scan(&osName); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return model.DiskJob{}, e
	}
	if !linuxOS(osName) {
		return model.DiskJob{}, operatorError(OperatorCodeDiskNotReady, "Disk setup requires a Linux machine.")
	}
	var raw string
	e := q.QueryRow(`SELECT payload FROM observed_latest WHERE machine_id=? AND kind='block_devices' ORDER BY received_at DESC,measured_at DESC,observation_sequence DESC LIMIT 1`, machine).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return model.DiskJob{}, operatorError(OperatorCodeDiskNotReady, "This machine has not reported its disks yet.")
	}
	if e != nil {
		return model.DiskJob{}, e
	}
	var disks []model.BlockDevice
	if json.Unmarshal([]byte(raw), &disks) != nil {
		return model.DiskJob{}, operatorError(OperatorCodeDiskNotReady, "This machine's disk report could not be read.")
	}
	j := model.DiskJob{Device: req.Device, MountPoint: req.MountPoint, FSType: req.FSType, Label: req.Label, Owner: req.Owner}
	found := false
	for _, d := range disks {
		if d.Path == req.Device && model.UnusedDisk(d) {
			j.Serial, j.WWN, j.SizeBytes, j.Model = d.Serial, d.WWN, d.SizeBytes, d.Model
			found = true
			break
		}
	}
	if !found {
		return model.DiskJob{}, operatorError(OperatorCodeDiskNotReady, "This disk is no longer ready to set up.")
	}
	check := j
	check.ID = "validation-only"
	if e := check.Validate(); e != nil {
		return model.DiskJob{}, operatorError(OperatorCodeDiskSetupInvalid, e.Error()+".")
	}
	return j, nil
}

func diskSetupActive(q operatorRowQuerier, machine string, j model.DiskJob, now time.Time) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM disk_setup_jobs WHERE machine_id=? AND (state='delivered' OR state='pending' AND expires_at>?)
	 AND (device=? OR serial<>'' AND serial=? OR wwn<>'' AND wwn=?)`, machine, fmtTime(now), j.Device, j.Serial, j.WWN).Scan(&n)
	return n > 0, err
}

// PreviewDiskSetup reads what an approval of req would send. It changes
// nothing; the digest it returns is what DiskSetupApprove checks.
func (s *Store) PreviewDiskSetup(machine string, req DiskSetupRequest) (DiskSetupPreview, error) {
	if e := executionAllowedTx(s.rdb, machine); e != nil {
		return DiskSetupPreview{}, e
	}
	j, e := diskSetupJob(s.rdb, machine, req)
	if e != nil {
		return DiskSetupPreview{}, e
	}
	active, e := diskSetupActive(s.rdb, machine, j, s.now().UTC())
	if e != nil {
		return DiskSetupPreview{}, e
	}
	if active {
		return DiskSetupPreview{}, operatorError(OperatorCodeDiskSetupActive, "This disk already has a setup job waiting or running.")
	}
	return DiskSetupPreview{Job: j, Digest: diskSetupJobDigest(machine, j)}, nil
}

// DiskSetupApprove approves the reviewed setup of one new disk. It needs an
// idempotency key and the preview digest: if the disk the machine reports,
// or the requested setup, differs from what was reviewed, nothing is
// approved. Every outcome, replays and refusals included, writes one audit
// row in the same transaction.
func (s *Store) DiskSetupApprove(machine string, req DiskSetupApproval) (DiskSetupReceipt, error) {
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 200 {
		return DiskSetupReceipt{}, operatorError(OperatorCodeIdempotencyKeyRequired,
			"Idempotency-Key is required and must be at most 200 bytes.")
	}
	body, err := json.Marshal(struct {
		Version, Machine string
		Request          DiskSetupRequest
		PreviewDigest    string
	}{diskSetupWriteVersion, machine, req.DiskSetupRequest, req.PreviewDigest})
	if err != nil {
		return DiskSetupReceipt{}, fmt.Errorf("store: encode disk setup request: %w", err)
	}
	requestDigest := digestOf(string(body))
	operation := "disk_setup:" + diskSetupWriteVersion + ":approve:" + machine
	audit := req.Audit
	audit.Action, audit.Subject, audit.MachineID = AuditDiskSetupApprove, req.Device, machine
	audit.IdempotencyKey, audit.RequestDigest = req.IdempotencyKey, requestDigest

	tx, err := s.beginWrite(context.Background(), "disk_setup_approve")
	if err != nil {
		return DiskSetupReceipt{}, err
	}
	defer tx.Rollback()
	receipt, done, err := s.diskSetupReplay(tx, req.IdempotencyKey, operation, requestDigest, &audit)
	if done {
		return receipt, err
	}
	reject := func(code, detail string) (DiskSetupReceipt, error) {
		return DiskSetupReceipt{}, s.policyReject(tx, req.IdempotencyKey, operation, requestDigest, &audit, code, detail)
	}
	refused := func(err error) (DiskSetupReceipt, error) {
		var rejection *OperatorRequestError
		if errors.As(err, &rejection) {
			return reject(rejection.Code, rejection.Detail)
		}
		return DiskSetupReceipt{}, err
	}
	if err := executionAllowedTx(tx, machine); err != nil {
		return refused(err)
	}
	j, err := diskSetupJob(tx, machine, req.DiskSetupRequest)
	if err != nil {
		return refused(err)
	}
	if req.PreviewDigest == "" {
		return reject(OperatorCodePreconditionRequired, "preview_digest is required: review the disk setup first and send its preview_digest.")
	}
	if diskSetupJobDigest(machine, j) != req.PreviewDigest {
		return reject(OperatorCodePreconditionFailed, "The disk or its setup changed after review. Nothing was approved; review the disk again.")
	}
	now := s.now().UTC()
	if _, err = tx.Exec(`UPDATE disk_setup_jobs SET state='expired' WHERE state='pending' AND expires_at<=?`, fmtTime(now)); err != nil {
		return DiskSetupReceipt{}, err
	}
	active, err := diskSetupActive(tx, machine, j, now)
	if err != nil {
		return DiskSetupReceipt{}, err
	}
	if active {
		return reject(OperatorCodeDiskSetupActive, "This disk already has a setup job waiting or running.")
	}
	j.ID = newID()
	stored, _ := json.Marshal(j)
	if _, err = tx.Exec(`INSERT INTO disk_setup_jobs(id,machine_id,device,serial,wwn,job,state,created_at,expires_at) VALUES(?,?,?,?,?,?,'pending',?,?)`, j.ID, machine, j.Device, j.Serial, j.WWN, string(stored), fmtTime(now), fmtTime(now.Add(24*time.Hour))); err != nil {
		return DiskSetupReceipt{}, fmt.Errorf("store: insert disk setup job: %w", err)
	}
	audit.Subject = j.ID
	receipt = DiskSetupReceipt{JobID: j.ID}
	if err := s.policyCommit(tx, req.IdempotencyKey, operation, requestDigest, &audit, receipt); err != nil {
		return DiskSetupReceipt{}, err
	}
	return receipt, nil
}

// DiskSetupCancel stops one pending disk setup. The preview digest is the
// job as the operator saw it (DiskSetupRecord.Digest), so a job that was
// delivered or expired in the meantime is refused, never cancelled.
func (s *Store) DiskSetupCancel(machine string, req DiskSetupCancellation) (DiskSetupReceipt, error) {
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 200 {
		return DiskSetupReceipt{}, operatorError(OperatorCodeIdempotencyKeyRequired,
			"Idempotency-Key is required and must be at most 200 bytes.")
	}
	body, err := json.Marshal(struct{ Version, Machine, JobID, PreviewDigest string }{diskSetupWriteVersion, machine, req.JobID, req.PreviewDigest})
	if err != nil {
		return DiskSetupReceipt{}, fmt.Errorf("store: encode disk setup cancel: %w", err)
	}
	requestDigest := digestOf(string(body))
	operation := "disk_setup:" + diskSetupWriteVersion + ":cancel:" + machine + ":" + req.JobID
	audit := req.Audit
	audit.Action, audit.Subject, audit.MachineID = AuditDiskSetupCancel, req.JobID, machine
	audit.IdempotencyKey, audit.RequestDigest = req.IdempotencyKey, requestDigest

	tx, err := s.beginWrite(context.Background(), "disk_setup_cancel")
	if err != nil {
		return DiskSetupReceipt{}, err
	}
	defer tx.Rollback()
	receipt, done, err := s.diskSetupReplay(tx, req.IdempotencyKey, operation, requestDigest, &audit)
	if done {
		return receipt, err
	}
	reject := func(code, detail string) (DiskSetupReceipt, error) {
		return DiskSetupReceipt{}, s.policyReject(tx, req.IdempotencyKey, operation, requestDigest, &audit, code, detail)
	}
	var stored, state, created, result, expires string
	err = tx.QueryRow(`SELECT job,state,created_at,result,expires_at FROM disk_setup_jobs WHERE id=? AND machine_id=?`, req.JobID, machine).Scan(&stored, &state, &created, &result, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return reject(OperatorCodeDiskSetupNotFound, "This disk setup job is not on this machine.")
	}
	if err != nil {
		return DiskSetupReceipt{}, err
	}
	current, err := s.diskSetupRecord(machine, stored, state, created, result, expires)
	if err != nil {
		return DiskSetupReceipt{}, err
	}
	if req.PreviewDigest == "" {
		return reject(OperatorCodePreconditionRequired, "preview_digest is required: read the machine's disks and send the job's digest.")
	}
	if current.Digest != req.PreviewDigest {
		return reject(OperatorCodePreconditionFailed, "This disk setup changed after it was read; it is now "+current.State+". Nothing was cancelled.")
	}
	if current.State != "pending" {
		return reject(OperatorCodeDiskSetupNotPending, "Only a pending disk setup can be cancelled; this one is "+current.State+".")
	}
	r, err := tx.Exec(`UPDATE disk_setup_jobs SET state='expired' WHERE id=? AND machine_id=? AND state='pending' AND expires_at>?`, req.JobID, machine, fmtTime(s.now().UTC()))
	if err != nil {
		return DiskSetupReceipt{}, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return reject(OperatorCodeDiskSetupNotPending, "Only a pending disk setup can be cancelled.")
	}
	receipt = DiskSetupReceipt{JobID: req.JobID}
	if err := s.policyCommit(tx, req.IdempotencyKey, operation, requestDigest, &audit, receipt); err != nil {
		return DiskSetupReceipt{}, err
	}
	return receipt, nil
}

// diskSetupReplay answers a key that was used before. done is true when the
// caller must return (receipt, err) as they are.
func (s *Store) diskSetupReplay(tx dbTx, key, operation, requestDigest string, audit *AuditEntry) (DiskSetupReceipt, bool, error) {
	replayed, rejection, err := s.policyIdempotency(tx, key, operation, requestDigest, audit,
		func(raw string) (any, error) {
			var receipt DiskSetupReceipt
			if err := json.Unmarshal([]byte(raw), &receipt); err != nil {
				return nil, err
			}
			if receipt.JobID == "" || receipt.Replayed {
				return nil, errors.New("cached disk setup receipt is invalid")
			}
			return receipt, nil
		}, diskSetupReplayDetail)
	switch {
	case err != nil:
		return DiskSetupReceipt{}, true, err
	case rejection != nil:
		return DiskSetupReceipt{}, true, rejection
	case replayed != nil:
		receipt := replayed.(DiskSetupReceipt)
		receipt.Replayed = true
		return receipt, true, nil
	}
	return DiskSetupReceipt{}, false, nil
}

// ApproveDiskSetup approves j for callers inside the Hub that already hold
// the disk's identity: the approval is bound to that identity exactly as a
// reviewed one is, under a fresh key.
func (s *Store) ApproveDiskSetup(machine string, j model.DiskJob, a AuditEntry) (string, error) {
	receipt, err := s.DiskSetupApprove(machine, DiskSetupApproval{
		DiskSetupRequest: DiskSetupRequest{Device: j.Device, MountPoint: j.MountPoint, FSType: j.FSType, Label: j.Label, Owner: j.Owner},
		PreviewDigest:    diskSetupJobDigest(machine, j), IdempotencyKey: "store-" + newID(), Audit: a})
	return receipt.JobID, err
}

// CancelDiskSetup cancels job id as it stands now, under a fresh key.
func (s *Store) CancelDiskSetup(machine, id string, a AuditEntry) error {
	digest := ""
	if disks, err := s.MachineDisks(machine); err == nil {
		for _, j := range disks.Jobs {
			if j.Job.ID == id {
				digest = j.Digest
			}
		}
	}
	if digest == "" {
		digest = "sha256:unknown"
	}
	_, err := s.DiskSetupCancel(machine, DiskSetupCancellation{JobID: id, PreviewDigest: digest, IdempotencyKey: "store-" + newID(), Audit: a})
	return err
}
func (s *Store) DeliverDiskJobs(machine string) ([]model.DiskJob, error) {
	if err := s.MachineExecutionAllowed(machine); err != nil {
		return nil, err
	}
	out := []model.DiskJob{}
	tx, e := s.beginWrite(context.Background(), "disk_setup_delivery")
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if _, e = tx.Exec(`UPDATE disk_setup_jobs SET state='expired' WHERE machine_id=? AND state='pending' AND expires_at<=?`, machine, fmtTime(s.now().UTC())); e != nil {
		return nil, e
	}
	rows, e := tx.Query(`SELECT job FROM disk_setup_jobs WHERE machine_id=? AND state IN ('pending','delivered') ORDER BY created_at,id LIMIT 128`, machine)
	if e != nil {
		return nil, e
	}
	for rows.Next() {
		var raw string
		if e = rows.Scan(&raw); e != nil {
			rows.Close()
			return nil, e
		}
		var j model.DiskJob
		if e = json.Unmarshal([]byte(raw), &j); e != nil {
			rows.Close()
			return nil, e
		}
		out = append(out, j)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return nil, e
	}
	for _, j := range out {
		if _, e = tx.Exec(`UPDATE disk_setup_jobs SET state='delivered' WHERE id=? AND state='pending'`, j.ID); e != nil {
			return nil, e
		}
	}
	return out, tx.Commit()
}

// Results are bound to both the authenticated machine and delivered job. The
// terminal transition and its audit row share the observation transaction.
type preparedDiskSetupResult struct {
	result model.DiskJobResult
	body   string
}

func prepareDiskSetupResults(results []model.DiskJobResult) ([]preparedDiskSetupResult, error) {
	if len(results) > 128 {
		return nil, fmt.Errorf("Too many disk setup results")
	}
	prepared := make([]preparedDiskSetupResult, 0, len(results))
	for _, r := range results {
		if !r.Valid() {
			return nil, fmt.Errorf("Invalid disk setup result")
		}
		body, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		prepared = append(prepared, preparedDiskSetupResult{r, string(body)})
	}
	return prepared, nil
}

func (s *Store) recordPreparedDiskSetupResults(tx dbTx, machine string, results []preparedDiskSetupResult, now time.Time) error {
	for _, prepared := range results {
		r, body := prepared.result, prepared.body
		changed, e := tx.Exec(`UPDATE disk_setup_jobs SET state=?,result=? WHERE id=? AND machine_id=? AND state='delivered'`, r.State, string(body), r.ID, machine)
		if e != nil {
			return e
		}
		n, _ := changed.RowsAffected()
		if n == 0 {
			continue
		}
		if e = s.recordAudit(tx, AuditEntry{At: now, Action: AuditDiskSetupResult, MachineID: machine, Subject: r.ID, OK: true}); e != nil {
			return e
		}
	}
	return nil
}
