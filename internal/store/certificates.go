package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/certificates"
)

// Certificate monitor writes follow the shared safe-write pattern. An
// Idempotency-Key binds one request body, a change to an existing monitor
// must name the revision it read, and every outcome (applied, refused,
// replayed, or a key reused for another body) writes its audit row in the
// same transaction as the change. Refusals are kept in the ledger, so a retry
// of the same key gets the same answer.
const (
	OperatorCodeCertificateInvalid  = "CERTIFICATE_INVALID"
	OperatorCodeCertificateNotFound = "CERTIFICATE_NOT_FOUND"
	OperatorCodeCertificateLimit    = "CERTIFICATE_LIMIT"

	certificateMonitorLimit    = 200
	certificateWriteVersion    = "v1"
	certificateReplayDetail    = "the certificate monitor was not changed again"
	certificateNewMonitorLabel = "new certificate monitor"
)

// CertificateWriteRequest is one change to a certificate monitor. Operation
// is create, update, delete or probe. Delete and probe read only ID and
// Revision; create ignores both.
type CertificateWriteRequest struct {
	Operation      string
	ID             string
	Revision       int64
	Config         certificates.Config
	IdempotencyKey string
	Audit          AuditEntry
}

// CertificateWriteResult is the receipt kept for the key. Revision is the
// monitor's revision after the write; after a delete it is the revision that
// was removed.
type CertificateWriteResult struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Deleted  bool   `json:"deleted"`
	Replayed bool   `json:"replayed"`
}

// CertificateWrite applies one certificate monitor change.
func (s *Store) CertificateWrite(req CertificateWriteRequest) (CertificateWriteResult, error) {
	audit := req.Audit
	switch req.Operation {
	case "create":
		audit.Action = AuditCertificateCreate
		req.ID, req.Revision = "", 0
	case "update":
		audit.Action = AuditCertificateUpdate
	case "delete", "probe":
		audit.Action = AuditCertificateDelete
		if req.Operation == "probe" {
			audit.Action = AuditCertificateProbe
		}
		req.Config = certificates.Config{}
	default:
		return CertificateWriteResult{}, operatorError(OperatorCodeCertificateInvalid, "The certificate operation must be create, update, delete or probe.")
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" || len(req.IdempotencyKey) > 200 {
		return CertificateWriteResult{}, operatorError(OperatorCodeIdempotencyKeyRequired,
			"Idempotency-Key is required and must be at most 200 bytes.")
	}
	body, err := json.Marshal(struct {
		Version, Operation, ID string
		Revision               int64
		Config                 certificates.Config
	}{certificateWriteVersion, req.Operation, req.ID, req.Revision, req.Config})
	if err != nil {
		return CertificateWriteResult{}, fmt.Errorf("store: encode certificate request: %w", err)
	}
	requestDigest := digestOf(string(body))
	operation := "certificate:" + certificateWriteVersion + ":" + req.Operation + ":" + req.ID
	audit.Subject = req.ID
	if audit.Subject == "" {
		audit.Subject = certificateNewMonitorLabel
	}
	audit.IdempotencyKey, audit.RequestDigest = req.IdempotencyKey, requestDigest

	tx, err := s.beginWrite(context.Background(), "certificate_"+req.Operation)
	if err != nil {
		return CertificateWriteResult{}, err
	}
	defer tx.Rollback()
	replayed, rejection, err := s.policyIdempotency(tx, req.IdempotencyKey, operation, requestDigest, &audit,
		func(raw string) (any, error) {
			var result CertificateWriteResult
			if err := json.Unmarshal([]byte(raw), &result); err != nil {
				return nil, err
			}
			if result.ID == "" || req.Operation != "create" && result.ID != req.ID ||
				result.Deleted != (req.Operation == "delete") || result.Revision < 1 || result.Replayed {
				return nil, errors.New("cached certificate receipt is invalid")
			}
			return result, nil
		}, certificateReplayDetail)
	if err != nil {
		return CertificateWriteResult{}, err
	}
	if rejection != nil {
		return CertificateWriteResult{}, rejection
	}
	if replayed != nil {
		result := replayed.(CertificateWriteResult)
		result.Replayed = true
		return result, nil
	}
	reject := func(code, detail string) (CertificateWriteResult, error) {
		return CertificateWriteResult{}, s.policyReject(tx, req.IdempotencyKey, operation, requestDigest, &audit, code, detail)
	}
	if req.Operation == "create" || req.Operation == "update" {
		if err := req.Config.Validate(); err != nil {
			return reject(OperatorCodeCertificateInvalid, "The monitor was not saved: "+err.Error()+".")
		}
	}
	config, err := json.Marshal(req.Config)
	if err != nil {
		return CertificateWriteResult{}, fmt.Errorf("store: encode certificate config: %w", err)
	}
	var result CertificateWriteResult
	if req.Operation == "create" {
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM certificate_monitors`).Scan(&count); err != nil {
			return CertificateWriteResult{}, fmt.Errorf("store: count certificate monitors: %w", err)
		}
		if count >= certificateMonitorLimit {
			return reject(OperatorCodeCertificateLimit, fmt.Sprintf("This Hub already has %d certificate monitors. Remove one before adding another.", certificateMonitorLimit))
		}
		result = CertificateWriteResult{ID: newID(), Revision: 1}
		if _, err := tx.Exec(`INSERT INTO certificate_monitors(id,revision,config) VALUES (?,1,?)`, result.ID, string(config)); err != nil {
			return CertificateWriteResult{}, fmt.Errorf("store: create certificate monitor: %w", err)
		}
		audit.Subject = result.ID
	} else {
		if req.Revision < 1 {
			return reject(OperatorCodePreconditionRequired, "revision is required: read the monitor and send its revision.")
		}
		var current int64
		err := tx.QueryRow(`SELECT revision FROM certificate_monitors WHERE id=?`, req.ID).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return reject(OperatorCodeCertificateNotFound, "Certificate monitor not found.")
		}
		if err != nil {
			return CertificateWriteResult{}, fmt.Errorf("store: read certificate monitor: %w", err)
		}
		if current != req.Revision {
			return reject("REVISION_CONFLICT", "This monitor changed after it was read. Read it again and send its current revision.")
		}
		result = CertificateWriteResult{ID: req.ID, Revision: current + 1}
		var change sql.Result
		switch req.Operation {
		case "update":
			change, err = tx.Exec(`UPDATE certificate_monitors SET config=?,revision=revision+1,result='{}' WHERE id=? AND revision=?`, string(config), req.ID, current)
		case "delete":
			result.Revision, result.Deleted = current, true
			change, err = tx.Exec(`DELETE FROM certificate_monitors WHERE id=? AND revision=?`, req.ID, current)
		case "probe":
			change, err = tx.Exec(`UPDATE certificate_monitors SET result=json_set(result,'$.attempted_at','0001-01-01T00:00:00Z'),revision=revision+1 WHERE id=? AND revision=?`, req.ID, current)
		}
		if err != nil {
			return CertificateWriteResult{}, fmt.Errorf("store: %s certificate monitor: %w", req.Operation, err)
		}
		if n, err := change.RowsAffected(); err != nil || n != 1 {
			return CertificateWriteResult{}, fmt.Errorf("store: %s certificate monitor changed %d rows: %v", req.Operation, n, err)
		}
	}
	if err := s.policyCommit(tx, req.IdempotencyKey, operation, requestDigest, &audit, result); err != nil {
		return CertificateWriteResult{}, err
	}
	return result, nil
}

func (s *Store) Certificates() ([]certificates.Monitor, error) {
	rows, err := s.rdb.Query(`SELECT id,revision,config,result FROM certificate_monitors ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []certificates.Monitor{}
	for rows.Next() {
		var m certificates.Monitor
		var c, r string
		if err = rows.Scan(&m.ID, &m.Revision, &c, &r); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(c), &m.Config); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(r), &m.Result); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SaveCertificate, DeleteCertificate and RequestCertificateProbe are the
// unattended forms of CertificateWrite for tests and fixtures: each change
// gets a fresh key and goes through the same checks, ledger and audit.
func (s *Store) SaveCertificate(id string, revision int64, c certificates.Config) (string, error) {
	operation := "update"
	if id == "" {
		operation = "create"
	}
	out, err := s.CertificateWrite(CertificateWriteRequest{Operation: operation, ID: id, Revision: revision, Config: c, IdempotencyKey: "store-" + newID()})
	return out.ID, err
}
func (s *Store) DeleteCertificate(id string, revision int64) error {
	_, err := s.CertificateWrite(CertificateWriteRequest{Operation: "delete", ID: id, Revision: revision, IdempotencyKey: "store-" + newID()})
	return err
}
func (s *Store) RecordCertificateProbe(m certificates.Monitor, r certificates.Result) error {
	if r.ObservedAt.IsZero() {
		old := m.Result
		old.AttemptedAt = r.AttemptedAt
		old.ProbeError = r.ProbeError
		r = old
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.execWrite(context.Background(), "certificate_probe_result", `UPDATE certificate_monitors SET result=? WHERE id=? AND revision=?`, string(raw), m.ID, m.Revision)
	return err
}
func (s *Store) RequestCertificateProbe(id string, revision int64) error {
	_, err := s.CertificateWrite(CertificateWriteRequest{Operation: "probe", ID: id, Revision: revision, IdempotencyKey: "store-" + newID()})
	return err
}
