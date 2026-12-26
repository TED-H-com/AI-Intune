package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
)

const (
	maxConcurrentErrorReads = 2
	ErrorReadTimeout        = 5 * time.Second
	ErrorGroupLimit         = 200
	ErrorPageSize           = 50
)

var ErrErrorReadBusy = errors.New("store: error reader is busy")

// Hold one WAL snapshot across aggregation and the representative lookups.
func (s *Store) withErrorRead(ctx context.Context, read func(context.Context, *sql.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, ErrorReadTimeout)
	defer cancel()
	select {
	case s.errorReadSlots <- struct{}{}:
		defer func() { <-s.errorReadSlots }()
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ErrErrorReadBusy
		}
		return ctx.Err()
	}
	tx, err := s.errorsReader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return read(ctx, tx)
}

type ErrorReportFilter struct {
	From, Through      time.Time
	Machine, Component string
}

type errorQuery struct {
	sql  string
	args []any
}

func (q *errorQuery) window(f ErrorReportFilter, column string) {
	q.sql += " WHERE " + column + " BETWEEN ? AND ?"
	q.args = append(q.args, fmtTime(f.From), fmtTime(f.Through))
	if f.Machine != "" {
		q.sql += " AND machine_id=?"
		q.args = append(q.args, f.Machine)
	}
	if f.Component != "" && column != "hour" {
		q.sql += " AND component=?"
		q.args = append(q.args, f.Component)
	}
}

type ErrorSummaryRow struct {
	FingerprintBytes                       int
	Fingerprint, FirstReceipt, LastReceipt string
	Occurrences, Records, Devices          int64
	Component, Code, Level, Message        string
}

func errorSummaryQuery(f ErrorReportFilter) errorQuery {
	q := errorQuery{sql: `SELECT substr(CAST(fingerprint AS BLOB),1,?),length(CAST(fingerprint AS BLOB)),SUM(count),COUNT(*),COUNT(DISTINCT machine_id),MIN(received_at),MAX(received_at)
FROM error_records INDEXED BY error_records_window`, args: []any{errlog.MaxFingerprintBytes}}
	q.window(f, "received_at")
	q.sql += " GROUP BY fingerprint ORDER BY SUM(count) DESC,fingerprint LIMIT ?"
	q.args = append(q.args, ErrorGroupLimit+1)
	return q
}

func readErrorRows[T any](ctx context.Context, tx *sql.Tx, q errorQuery, scan func(*sql.Rows, *T) error) ([]T, error) {
	rows, err := tx.QueryContext(ctx, q.sql, q.args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var row T
		if err := scan(rows, &row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) ErrorSummary(ctx context.Context, f ErrorReportFilter) (out []ErrorSummaryRow, more bool, err error) {
	err = s.withErrorRead(ctx, func(ctx context.Context, tx *sql.Tx) error {
		rows, err := readErrorRows(ctx, tx, errorSummaryQuery(f), func(rows *sql.Rows, r *ErrorSummaryRow) error {
			return rows.Scan(&r.Fingerprint, &r.FingerprintBytes, &r.Occurrences, &r.Records, &r.Devices, &r.FirstReceipt, &r.LastReceipt)
		})
		if err != nil {
			return err
		}
		more = len(rows) > ErrorGroupLimit
		out = rows[:min(len(rows), ErrorGroupLimit)]
		for i := range out {
			r := &out[i]
			if r.FingerprintBytes > errlog.MaxFingerprintBytes {
				continue
			}
			q := errorRecordsQuery(f, r.Fingerprint, nil, true)
			var body []byte
			if err := tx.QueryRowContext(ctx, q.sql, q.args...).Scan(&body); err != nil {
				return err
			}
			// Avoid decoding nested context for a single-line preview.
			var sample struct{ Component, Code, Level, Msg string }
			if err := json.Unmarshal(body, &sample); err != nil {
				return err
			}
			r.Component, r.Code, r.Level = sample.Component, sample.Code, sample.Level
			r.Message = sample.Msg
			if cut := strings.IndexAny(r.Message, "\n\r\u0085\u2028\u2029"); cut >= 0 {
				r.Message = r.Message[:cut]
			}
		}
		return nil
	})
	return
}

type ErrorDeviceRow struct {
	MachineID, Component, LastReceipt string
	Records, Occurrences              int64
}

func errorDevicesQuery(f ErrorReportFilter) errorQuery {
	q := errorQuery{sql: `SELECT machine_id,component,COUNT(*),SUM(count),MAX(received_at)
FROM error_records INDEXED BY error_records_window`}
	q.window(f, "received_at")
	q.sql += " GROUP BY machine_id,component ORDER BY SUM(count) DESC,machine_id,component LIMIT ?"
	q.args = append(q.args, ErrorGroupLimit+1)
	return q
}

func (s *Store) ErrorDevices(ctx context.Context, f ErrorReportFilter) (out []ErrorDeviceRow, more bool, err error) {
	err = s.withErrorRead(ctx, func(ctx context.Context, tx *sql.Tx) error {
		rows, err := readErrorRows(ctx, tx, errorDevicesQuery(f), func(rows *sql.Rows, r *ErrorDeviceRow) error {
			return rows.Scan(&r.MachineID, &r.Component, &r.Records, &r.Occurrences, &r.LastReceipt)
		})
		more = len(rows) > ErrorGroupLimit
		out = rows[:min(len(rows), ErrorGroupLimit)]
		return err
	})
	return
}

func errorLimitsQuery(f ErrorReportFilter) errorQuery {
	q := errorQuery{sql: `SELECT machine_id,MAX(hour),SUM(records),SUM(occurrences)
FROM error_ingest_limits INDEXED BY error_limits_hour`}
	f.From = f.From.UTC().Truncate(time.Hour)
	q.window(f, "hour")
	q.sql += " GROUP BY machine_id ORDER BY SUM(records) DESC,machine_id"
	return q
}

func (s *Store) ErrorLimits(ctx context.Context, f ErrorReportFilter) (out []ErrorIngestLimit, err error) {
	err = s.withErrorRead(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var e error
		out, e = readErrorRows(ctx, tx, errorLimitsQuery(f), func(rows *sql.Rows, r *ErrorIngestLimit) error {
			return rows.Scan(&r.MachineID, &r.Hour, &r.Records, &r.Occurrences)
		})
		return e
	})
	return
}

type ErrorRecordKey struct {
	ReceivedAt string `json:"received_at"`
	MachineID  string `json:"machine_id"`
	TS         string `json:"ts"`
}

type ErrorRecordRow struct {
	ErrorRecordKey
	Record errlog.Record
}

func errorRecordsQuery(f ErrorReportFilter, fp string, after *ErrorRecordKey, sample bool) errorQuery {
	columns, limit := "body,received_at,machine_id,ts", ErrorPageSize+1
	if sample {
		columns, limit = "body", 1
	}
	q := errorQuery{sql: "SELECT " + columns + " FROM error_records INDEXED BY error_records_fingerprint_latest"}
	if after != nil {
		// Seek directly to the last receipt, including ties within its second.
		if receipt, err := time.Parse(time.RFC3339, after.ReceivedAt); err == nil && receipt.Before(f.Through) {
			f.Through = receipt
		}
	}
	q.window(f, "received_at")
	q.sql += " AND fingerprint=?"
	q.args = append(q.args, fp)
	if after != nil {
		q.sql += " AND (received_at,ts,machine_id)<(?,?,?)"
		q.args = append(q.args, after.ReceivedAt, after.TS, after.MachineID)
	}
	q.sql += " ORDER BY received_at DESC,ts DESC,machine_id DESC LIMIT ?"
	q.args = append(q.args, limit)
	return q
}

func (s *Store) ErrorRecords(ctx context.Context, f ErrorReportFilter, fp string, after *ErrorRecordKey) (out []ErrorRecordRow, next *ErrorRecordKey, err error) {
	err = s.withErrorRead(ctx, func(ctx context.Context, tx *sql.Tx) error {
		rows, err := readErrorRows(ctx, tx, errorRecordsQuery(f, fp, after, false), func(rows *sql.Rows, r *ErrorRecordRow) error {
			var body []byte
			if err := rows.Scan(&body, &r.ReceivedAt, &r.MachineID, &r.TS); err != nil {
				return err
			}
			return json.Unmarshal(body, &r.Record)
		})
		if err != nil {
			return err
		}
		out = rows
		if len(rows) > ErrorPageSize {
			out = rows[:ErrorPageSize]
			next = &out[ErrorPageSize-1].ErrorRecordKey
		}
		return nil
	})
	return
}

func errorCountQuery(machine string, now time.Time) errorQuery {
	q := errorQuery{sql: "SELECT COUNT(*) FROM error_records INDEXED BY error_records_machine_received"}
	q.window(ErrorReportFilter{Machine: machine, From: now.Add(-24 * time.Hour), Through: now}, "received_at")
	return q
}

func (s *Store) DeviceErrorCount(ctx context.Context, machine string, now time.Time) (count int64, err error) {
	err = s.withErrorRead(ctx, func(ctx context.Context, tx *sql.Tx) error {
		q := errorCountQuery(machine, now)
		return tx.QueryRowContext(ctx, q.sql, q.args...).Scan(&count)
	})
	return
}

// ErrorDeviceNames resolves just the requested identities, including retired registrations.
func (s *Store) ErrorDeviceNames(ctx context.Context, ids []string) (map[string]ErrorDeviceName, error) {
	names := make(map[string]ErrorDeviceName)
	for len(ids) > 0 {
		n := min(len(ids), 500)
		args := make([]any, n)
		for i, id := range ids[:n] {
			args[i] = id
		}
		ids = ids[n:]
		rows, err := s.rdb.QueryContext(ctx, "SELECT machine_id,display_name,retired_at IS NOT NULL FROM machine_registry WHERE machine_id IN ("+strings.Repeat("?,", n-1)+"?)", args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var name ErrorDeviceName
			if err := rows.Scan(&id, &name.Name, &name.Retired); err != nil {
				rows.Close()
				return nil, err
			}
			names[id] = name
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return names, nil
}

type ErrorDeviceName struct {
	Name    string
	Retired bool
}
