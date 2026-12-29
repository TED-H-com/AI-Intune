package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// usageBatchQuery reads the stored receipt of one batch.
const usageBatchQuery = `SELECT batch_digest, record_count, received_at FROM ai_usage_batches WHERE machine_id=? AND source=? AND batch_seq=?`

// RecordUsageBatch stores one usage batch from a machine. replayed is true
// when the same batch was already stored.
func (s *Store) RecordUsageBatch(machineID string, b model.UsageBatch, now time.Time) (receipt model.UsageBatchReceipt, replayed bool, err error) {
	if err := b.CheckShape(); err != nil {
		return receipt, false, err
	}
	digest := b.Digest()
	tx, err := s.beginWrite(context.Background(), "record_usage_batch")
	if err != nil {
		return receipt, false, err
	}
	defer tx.Rollback()

	// A stored receipt stays valid even after its windows are too old to upload.
	var storedDigest string
	stored := model.UsageBatchReceipt{BatchSeq: b.BatchSeq}
	err = tx.QueryRow(usageBatchQuery, machineID, b.Source, b.BatchSeq).Scan(&storedDigest, &stored.Records, &stored.ReceivedAt)
	if err == nil {
		if storedDigest != digest {
			return receipt, false, &model.UsageBatchError{
				Code:    model.ErrUsageDigestConflict,
				Message: fmt.Sprintf("Batch %d was already received with different records. Send these records with a new batch_seq.", b.BatchSeq),
			}
		}
		return stored, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return receipt, false, err
	}
	if err := b.CheckRecords(now); err != nil {
		return receipt, false, err
	}

	received := fmtTime(now)
	if _, err := tx.Exec(`INSERT INTO ai_usage_batches
 (machine_id, source, batch_seq, batch_digest, received_at, record_count)
 VALUES (?,?,?,?,?,?)`, machineID, b.Source, b.BatchSeq, digest, received, len(b.Records)); err != nil {
		return receipt, false, err
	}
	stmt, err := tx.Prepare(`INSERT INTO ai_usage_windows
 (machine_id, source, batch_seq, received_at, window_start, model, session_ref, input_uncached, cache_read, cache_write, output)
 VALUES (?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return receipt, false, err
	}
	defer stmt.Close()
	for _, r := range b.Records {
		if _, err := stmt.Exec(machineID, b.Source, b.BatchSeq, received, r.WindowStart, r.Model, r.SessionRef,
			r.InputUncached, r.CacheRead, r.CacheWrite, r.Output); err != nil {
			return receipt, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return receipt, false, err
	}
	return model.UsageBatchReceipt{BatchSeq: b.BatchSeq, Records: len(b.Records), ReceivedAt: received}, false, nil
}
