package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
)

const ErrorRetention = 30 * 24 * time.Hour

const errorTimeFormat = "2006-01-02T15:04:05.000000000Z"

const countMachineErrorsSQL = `SELECT COUNT(*) FROM error_records WHERE machine_id=? AND received_at>=?`

// Error telemetry owns a separate WAL file and writer, independent of fleet state.
func openErrors(path string) (*sql.DB, error) {
	u := &url.URL{Scheme: "file", Path: path + ".errors.sqlite"}
	q := u.Query()
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "synchronous(NORMAL)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS error_records (
 machine_id TEXT NOT NULL, fingerprint TEXT NOT NULL, ts TEXT NOT NULL,
 component TEXT NOT NULL, count INTEGER NOT NULL, received_at TEXT NOT NULL, body TEXT NOT NULL,
 PRIMARY KEY(machine_id,fingerprint,ts));
 CREATE INDEX IF NOT EXISTS error_records_time ON error_records(ts);
 CREATE INDEX IF NOT EXISTS error_records_retention ON error_records(received_at);
 CREATE INDEX IF NOT EXISTS error_records_machine_received ON error_records(machine_id, received_at);
 CREATE INDEX IF NOT EXISTS error_records_window ON error_records(received_at, fingerprint, machine_id, component, count);
 CREATE INDEX IF NOT EXISTS error_records_fingerprint_latest ON error_records(fingerprint, received_at DESC, ts DESC, machine_id DESC);
 CREATE TABLE IF NOT EXISTS error_ingest_limits (
 machine_id TEXT NOT NULL, hour TEXT NOT NULL, records INTEGER NOT NULL, occurrences INTEGER NOT NULL,
 PRIMARY KEY(machine_id, hour));
 CREATE INDEX IF NOT EXISTS error_limits_hour ON error_ingest_limits(hour, machine_id, records, occurrences);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type ErrorIngestResult struct {
	Inserted, Limited int64
	LimitOpened       []string
	LimitHour         string // UTC receipt hour for LimitOpened, even if the commit crosses the hour.
}

func (s *Store) InsertErrors(ctx context.Context, records []errlog.Record) (ErrorIngestResult, error) {
	tx, err := s.errorsDB.BeginTx(ctx, nil)
	if err != nil {
		return ErrorIngestResult{}, err
	}
	defer tx.Rollback()
	now := s.now()
	received := fmtTime(now)
	since := fmtTime(now.Add(-time.Hour))
	insert, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO error_records VALUES (?,?,?,?,?,?,?)`)
	if err != nil {
		return ErrorIngestResult{}, err
	}
	defer insert.Close()
	exists, err := tx.PrepareContext(ctx, `SELECT EXISTS(SELECT 1 FROM error_records WHERE machine_id=? AND fingerprint=? AND ts=?)`)
	if err != nil {
		return ErrorIngestResult{}, err
	}
	defer exists.Close()

	type machineCounts struct {
		stored, limited, occurrences int64
	}
	machines := make(map[string]*machineCounts)
	var limitedMachines []string
	var result ErrorIngestResult
	for _, r := range records {
		counts := machines[r.MachineID]
		if counts == nil {
			counts = &machineCounts{}
			if err := tx.QueryRowContext(ctx, countMachineErrorsSQL, r.MachineID, since).Scan(&counts.stored); err != nil {
				return ErrorIngestResult{}, err
			}
			machines[r.MachineID] = counts
		}
		ts := r.TS.UTC().Format(errorTimeFormat)
		if counts.stored >= errlog.MaxMachineRecordsPerHour {
			var repeat bool
			if err := exists.QueryRowContext(ctx, r.MachineID, r.Fingerprint, ts).Scan(&repeat); err != nil {
				return ErrorIngestResult{}, err
			}
			if !repeat {
				if counts.limited == 0 {
					limitedMachines = append(limitedMachines, r.MachineID)
				}
				result.Limited++
				counts.limited++
				counts.occurrences += int64(r.Count)
			}
			continue
		}
		body, err := json.Marshal(r)
		if err != nil {
			return ErrorIngestResult{}, err
		}
		res, err := insert.ExecContext(ctx, r.MachineID, r.Fingerprint, ts, r.Component, r.Count, received, string(body))
		if err != nil {
			return ErrorIngestResult{}, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return ErrorIngestResult{}, err
		}
		result.Inserted += n
		counts.stored += n
	}

	hour := fmtTime(now.Truncate(time.Hour))
	for _, machine := range limitedMachines {
		counts := machines[machine]
		var total int64
		err := tx.QueryRowContext(ctx, `INSERT INTO error_ingest_limits(machine_id,hour,records,occurrences) VALUES (?,?,?,?)
 ON CONFLICT(machine_id,hour) DO UPDATE SET records=records+excluded.records, occurrences=occurrences+excluded.occurrences
 RETURNING records`, machine, hour, counts.limited, counts.occurrences).Scan(&total)
		if err != nil {
			return ErrorIngestResult{}, err
		}
		// Each batch contributes at least one record to every row it touches.
		if total == counts.limited {
			result.LimitOpened = append(result.LimitOpened, machine)
			result.LimitHour = hour
		}
	}
	if err := tx.Commit(); err != nil {
		return ErrorIngestResult{}, err
	}
	return result, nil
}

type ErrorIngestLimit struct {
	MachineID   string `json:"machine_id"`
	Hour        string `json:"hour"`
	Records     int64  `json:"records"`
	Occurrences int64  `json:"occurrences"`
}

func (s *Store) ErrorIngestLimits(ctx context.Context, since time.Time) ([]ErrorIngestLimit, error) {
	// fmtTime drops fractions. A bound just past an hour must exclude that hour.
	if since.Nanosecond() != 0 {
		since = since.Add(time.Second)
	}
	// No hour is at or after a bound past year 9999, whose text would sort
	// before every stored hour.
	if since.UTC().Year() > 9999 {
		return []ErrorIngestLimit{}, nil
	}
	rows, err := s.errorsDB.QueryContext(ctx, `SELECT machine_id,hour,records,occurrences FROM error_ingest_limits WHERE hour>=? ORDER BY hour DESC,machine_id`, fmtTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ErrorIngestLimit{}
	for rows.Next() {
		var limit ErrorIngestLimit
		if err = rows.Scan(&limit.MachineID, &limit.Hour, &limit.Records, &limit.Occurrences); err != nil {
			return nil, err
		}
		out = append(out, limit)
	}
	return out, rows.Err()
}

type ErrorFilter struct {
	Since              time.Time
	Component, Machine string
	Limit              int
}

func (s *Store) ListErrors(ctx context.Context, f ErrorFilter) ([]errlog.Record, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	rows, err := s.errorsDB.QueryContext(ctx, `SELECT body FROM error_records WHERE ts>=? AND (?='' OR component=?) AND (?='' OR machine_id=?) ORDER BY ts DESC,machine_id,fingerprint LIMIT ?`, f.Since.UTC().Format(errorTimeFormat), f.Component, f.Component, f.Machine, f.Machine, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []errlog.Record{}
	for rows.Next() {
		var body string
		var r errlog.Record
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(body), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type ErrorAggregate struct {
	Fingerprint string   `json:"fingerprint"`
	FirstSeen   string   `json:"first_seen"`
	LastSeen    string   `json:"last_seen"`
	Count       int64    `json:"count"`
	Machines    []string `json:"machines"`
}

func (s *Store) TopErrors(ctx context.Context, since time.Time) ([]ErrorAggregate, error) {
	rows, err := s.errorsDB.QueryContext(ctx, `SELECT fingerprint,MIN(ts),MAX(ts),SUM(count),json_group_array(DISTINCT machine_id) FROM error_records WHERE ts>=? GROUP BY fingerprint ORDER BY SUM(count) DESC,fingerprint LIMIT 200`, since.UTC().Format(errorTimeFormat))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ErrorAggregate{}
	for rows.Next() {
		var a ErrorAggregate
		var machines string
		if err = rows.Scan(&a.Fingerprint, &a.FirstSeen, &a.LastSeen, &a.Count, &machines); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(machines), &a.Machines); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) pruneErrors(now time.Time, dry bool) (PruneCount, error) {
	c := PruneCount{Table: "error_records", Older: now.Add(-ErrorRetention)}
	if dry {
		err := s.errorsDB.QueryRow(`SELECT COUNT(*) FROM error_records WHERE received_at < ?`, fmtTime(c.Older)).Scan(&c.Deleted)
		return c, err
	}
	tx, err := s.errorsDB.Begin()
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM error_records WHERE received_at < ?`, fmtTime(c.Older))
	if err != nil {
		return c, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return c, err
	}
	if _, err := tx.Exec(`DELETE FROM error_ingest_limits WHERE hour < ?`, fmtTime(c.Older)); err != nil {
		return c, err
	}
	if err := tx.Commit(); err != nil {
		return c, err
	}
	c.Deleted = n
	return c, nil
}
