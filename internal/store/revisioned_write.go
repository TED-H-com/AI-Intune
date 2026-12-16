package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// OperatorCodeRevisionConflict says the row changed after the caller read it.
const OperatorCodeRevisionConflict = "REVISION_CONFLICT"

// RevisionedWriteResult is the receipt kept for one key. Revision is the
// row's revision after the change.
type RevisionedWriteResult struct {
	Subject  string `json:"subject"`
	Revision int64  `json:"revision"`
	Replayed bool   `json:"replayed"`
}

// revisionedWrite is one change to a row that carries a revision, made under
// the shared safe-write pattern: the Idempotency-Key replays the first
// answer, ExpectedRevision must match the row the caller read, and the audit
// row is written inside the same transaction as the change.
type revisionedWrite struct {
	// Name is the audit action; the ledger operation is built from it and
	// the subject.
	Name             AuditAction
	Subject          string
	IdempotencyKey   string
	ExpectedRevision int64
	// Material is what the request digest covers besides the name, subject
	// and expected revision.
	Material any
	Audit    AuditEntry
	// Current reads the row's revision and may add what it read to the
	// audit row. sql.ErrNoRows means the row is gone.
	Current func(tx dbTx, audit *AuditEntry) (int64, error)
	// Check refuses the change with a code and a detail, or returns empty
	// strings when it may go ahead. It may be nil.
	Check func(tx dbTx, current int64) (code, detail string, err error)
	// Apply makes the change and moves the revision on by one.
	Apply func(tx dbTx, current int64) error
	// NotFound is the refusal for a row that is gone.
	NotFoundCode, NotFoundDetail string
	// ConflictDetail is the refusal for a row that changed after it was read.
	ConflictDetail string
	// Detail is kept on the audit row of a change that went ahead, for an
	// audit action that covers several kinds of change. It may be empty.
	Detail string
}

func (s *Store) revisionedWrite(ctx context.Context, w revisionedWrite) (RevisionedWriteResult, error) {
	if strings.TrimSpace(w.IdempotencyKey) == "" || len(w.IdempotencyKey) > 200 {
		return RevisionedWriteResult{}, operatorError(OperatorCodeIdempotencyKeyRequired,
			"Idempotency-Key is required and must be at most 200 bytes.")
	}
	body, err := json.Marshal(struct {
		Name             AuditAction
		Subject          string
		ExpectedRevision int64
		Material         any
	}{w.Name, w.Subject, w.ExpectedRevision, w.Material})
	if err != nil {
		return RevisionedWriteResult{}, fmt.Errorf("store: encode %s request: %w", w.Name, err)
	}
	requestDigest := digestOf(string(body))
	operation := string(w.Name) + ":v1:" + w.Subject
	audit := w.Audit
	audit.Action, audit.Subject = w.Name, w.Subject
	audit.IdempotencyKey, audit.RequestDigest = w.IdempotencyKey, requestDigest

	tx, err := s.beginWrite(ctx, string(w.Name))
	if err != nil {
		return RevisionedWriteResult{}, err
	}
	defer tx.Rollback()
	replayed, rejection, err := s.policyIdempotency(tx, w.IdempotencyKey, operation, requestDigest, &audit,
		func(raw string) (any, error) {
			var result RevisionedWriteResult
			if err := json.Unmarshal([]byte(raw), &result); err != nil {
				return nil, err
			}
			if result.Subject != w.Subject || result.Revision < 1 || result.Replayed {
				return nil, errors.New("cached receipt is invalid")
			}
			return result, nil
		}, "the change was not made again")
	if err != nil {
		return RevisionedWriteResult{}, err
	}
	if rejection != nil {
		return RevisionedWriteResult{}, rejection
	}
	if replayed != nil {
		result := replayed.(RevisionedWriteResult)
		result.Replayed = true
		return result, nil
	}
	reject := func(code, detail string) (RevisionedWriteResult, error) {
		return RevisionedWriteResult{}, s.policyReject(tx, w.IdempotencyKey, operation, requestDigest, &audit, code, detail)
	}
	if w.ExpectedRevision < 1 {
		return reject(OperatorCodePreconditionRequired, "expected_revision is required: read the setting and send its revision.")
	}
	current, err := w.Current(tx, &audit)
	if errors.Is(err, sql.ErrNoRows) {
		return reject(w.NotFoundCode, w.NotFoundDetail)
	}
	if err != nil {
		return RevisionedWriteResult{}, fmt.Errorf("store: read %s revision: %w", w.Name, err)
	}
	if current != w.ExpectedRevision {
		return reject(OperatorCodeRevisionConflict, w.ConflictDetail)
	}
	if w.Check != nil {
		code, detail, err := w.Check(tx, current)
		if err != nil {
			return RevisionedWriteResult{}, err
		}
		if code != "" {
			return reject(code, detail)
		}
	}
	if err := w.Apply(tx, current); err != nil {
		return RevisionedWriteResult{}, fmt.Errorf("store: %s: %w", w.Name, err)
	}
	result := RevisionedWriteResult{Subject: w.Subject, Revision: current + 1}
	if err := s.policyCommitDetail(tx, w.IdempotencyKey, operation, requestDigest, &audit, result, w.Detail); err != nil {
		return RevisionedWriteResult{}, err
	}
	return result, nil
}

// changedOneRow fails unless the statement changed exactly one row, so an
// Apply that raced a concurrent change rolls back.
func changedOneRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("changed %d rows, want 1", n)
	}
	return nil
}
