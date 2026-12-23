package store

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
)

func errorRecords(machine string, n int) []errlog.Record {
	records := make([]errlog.Record, n)
	for i := range records {
		records[i] = errlog.Record{
			MachineID: machine, Component: "agent", Fingerprint: "fp", Count: i + 1,
			TS: time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC),
		}
	}
	return records
}

func insertTestErrors(t *testing.T, s *Store, records []errlog.Record) ErrorIngestResult {
	t.Helper()
	result, err := s.InsertErrors(t.Context(), records)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func checkErrorLimits(t *testing.T, s *Store, since time.Time, want ...ErrorIngestLimit) {
	t.Helper()
	got, err := s.ErrorIngestLimits(t.Context(), since)
	if err != nil || got == nil || !slices.Equal(got, want) {
		t.Errorf("limits since %s: got %+v, %v, want %+v", since, got, err, want)
	}
}

func TestErrorIngestLimit(t *testing.T) {
	const limit = errlog.MaxMachineRecordsPerHour
	at := time.Date(2026, 2, 1, 10, 30, 0, 0, time.UTC)
	hour := at.Truncate(time.Hour)
	a := errorRecords("A", limit+5)
	fixture := func(t *testing.T) *Store {
		s := newTestStore(t)
		s.nowFn = func() time.Time { return at }
		return s
	}

	t.Run("per machine across batches", func(t *testing.T) {
		s := fixture(t)
		var inserted, limited, occurrences int64
		for _, batch := range [][]errlog.Record{a[:150], a[150 : limit+2], a[limit+2:]} {
			got := insertTestErrors(t, s, batch)
			inserted += got.Inserted
			limited += got.Limited
		}
		for _, r := range a[limit:] {
			occurrences += int64(r.Count)
		}
		if inserted != limit || limited != 5 {
			t.Errorf("inserted=%d limited=%d, want %d and 5", inserted, limited, limit)
		}
		if got := insertTestErrors(t, s, errorRecords("B", 1)); got.Inserted != 1 || got.Limited != 0 {
			t.Fatalf("machine B: %+v", got)
		}
		checkErrorLimits(t, s, hour, ErrorIngestLimit{"A", fmtTime(hour), 5, occurrences})
	})

	t.Run("stored batch replay at capacity", func(t *testing.T) {
		s := fixture(t)
		insertTestErrors(t, s, a[:limit+1])
		want := ErrorIngestLimit{"A", fmtTime(hour), 1, int64(a[limit].Count)}
		checkErrorLimits(t, s, hour, want)
		if got := insertTestErrors(t, s, a[:100]); got.Inserted != 0 || got.Limited != 0 || len(got.LimitOpened) != 0 {
			t.Fatalf("replay: %+v", got)
		}
		checkErrorLimits(t, s, hour, want)
	})

	t.Run("input order across the limit", func(t *testing.T) {
		s := fixture(t)
		insertTestErrors(t, s, a[:limit-2])
		batch := []errlog.Record{a[0], a[limit+2], a[limit], a[limit-1], a[limit], a[limit+1]}
		got := insertTestErrors(t, s, batch)
		if got.Inserted != 2 || got.Limited != 2 {
			t.Errorf("crossing: %+v, want 2 inserted and 2 limited", got)
		}
		rows, err := s.ListErrors(t.Context(), ErrorFilter{Machine: "A", Since: a[limit-2].TS})
		if err != nil || len(rows) != 2 || !rows[0].TS.Equal(batch[1].TS) || !rows[1].TS.Equal(batch[2].TS) {
			t.Fatalf("records stored across the limit: %+v, %v", rows, err)
		}
	})

	t.Run("rolling hour and UTC buckets", func(t *testing.T) {
		s := fixture(t)
		insertTestErrors(t, s, a[:limit+1])
		next := at.Add(time.Hour)
		s.nowFn = func() time.Time { return next }
		if got := insertTestErrors(t, s, a[limit+1:limit+2]); got.Inserted != 0 || got.Limited != 1 || !slices.Equal(got.LimitOpened, []string{"A"}) {
			t.Errorf("at 60 minutes: %+v", got)
		}
		next = at.Add(61 * time.Minute)
		if got := insertTestErrors(t, s, a[limit:limit+2]); got.Inserted != 2 || got.Limited != 0 {
			t.Errorf("at 61 minutes: %+v", got)
		}
		newHour := ErrorIngestLimit{"A", fmtTime(hour.Add(time.Hour)), 1, int64(a[limit+1].Count)}
		checkErrorLimits(t, s, hour, newHour, ErrorIngestLimit{"A", fmtTime(hour), 1, int64(a[limit].Count)})
		checkErrorLimits(t, s, hour.Add(time.Nanosecond), newHour)
		checkErrorLimits(t, s, next)
	})

	t.Run("receipt times count in whole seconds", func(t *testing.T) {
		s := newTestStore(t)
		start := time.Date(2026, 2, 1, 10, 0, 0, 100_000_000, time.UTC)
		clock := start
		s.nowFn = func() time.Time { return clock }
		insertTestErrors(t, s, a[:limit])
		clock = start.Add(time.Hour + 800*time.Millisecond)
		if got := insertTestErrors(t, s, a[limit:limit+1]); got.Inserted != 0 || got.Limited != 1 {
			t.Errorf("in the second that completes the hour: %+v", got)
		}
		clock = start.Add(time.Hour + 900*time.Millisecond)
		if got := insertTestErrors(t, s, a[limit:limit+1]); got.Inserted != 1 || got.Limited != 0 {
			t.Errorf("one second later: %+v", got)
		}
	})

	t.Run("no hour follows the last second of year 9999", func(t *testing.T) {
		s := fixture(t)
		insertTestErrors(t, s, a[:limit+1])
		checkErrorLimits(t, s, time.Date(9999, 12, 31, 23, 59, 59, 500_000_000, time.UTC))
		checkErrorLimits(t, s, time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC))
	})

	t.Run("limit opens once per machine and hour", func(t *testing.T) {
		s := fixture(t)
		b := errorRecords("B", limit+1)
		insertTestErrors(t, s, a[:limit])
		insertTestErrors(t, s, b[:limit])
		first := insertTestErrors(t, s, a[limit:limit+1])
		second := insertTestErrors(t, s, []errlog.Record{b[limit], a[limit+1]})
		third := insertTestErrors(t, s, a[limit+2:limit+3])
		if !slices.Equal(first.LimitOpened, []string{"A"}) || !slices.Equal(second.LimitOpened, []string{"B"}) || len(third.LimitOpened) != 0 {
			t.Fatalf("opened: %v, %v, %v", first.LimitOpened, second.LimitOpened, third.LimitOpened)
		}
		checkErrorLimits(t, s, hour, ErrorIngestLimit{"A", fmtTime(hour), 3, 3 * (limit + 2)}, ErrorIngestLimit{"B", fmtTime(hour), 1, limit + 1})
	})
}

func TestErrorIngestSingleReceiptHour(t *testing.T) {
	s := newTestStore(t)
	at := time.Date(2026, 2, 1, 10, 59, 59, 0, time.UTC)
	calls := 0
	s.nowFn = func() time.Time {
		calls++
		return at.Add(time.Duration(calls-1) * time.Second)
	}
	const limit = errlog.MaxMachineRecordsPerHour
	a, b := errorRecords("A", limit+1), errorRecords("B", limit+1)
	batch := append(a[:limit:limit], b[:limit]...)
	batch = append(batch, b[limit], a[limit])
	got := insertTestErrors(t, s, batch)
	if calls != 1 || got.Inserted != 2*limit || got.Limited != 2 ||
		!slices.Equal(got.LimitOpened, []string{"B", "A"}) || got.LimitHour != "2026-02-01T10:00:00Z" {
		t.Fatalf("clock calls=%d, ingest=%+v", calls, got)
	}
	checkErrorLimits(t, s, time.Time{}, ErrorIngestLimit{"A", got.LimitHour, 1, limit + 1}, ErrorIngestLimit{"B", got.LimitHour, 1, limit + 1})
}

func TestErrorIngestLimitFailureRollsBackBatch(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.errorsDB.Exec(`CREATE TRIGGER refuse_limit BEFORE INSERT ON error_ingest_limits
 BEGIN SELECT RAISE(ABORT, 'limit write failed'); END`); err != nil {
		t.Fatal(err)
	}
	got, err := s.InsertErrors(t.Context(), errorRecords("A", errlog.MaxMachineRecordsPerHour+1))
	if err == nil || got.Inserted != 0 || got.Limited != 0 || len(got.LimitOpened) != 0 {
		t.Fatalf("failed ingest: %+v, %v", got, err)
	}
	if rows, err := s.ListErrors(t.Context(), ErrorFilter{}); err != nil || len(rows) != 0 {
		t.Fatalf("retained %d records after rollback: %v", len(rows), err)
	}
	checkErrorLimits(t, s, time.Time{})
}

func TestErrorIngestLimitPruning(t *testing.T) {
	s := newTestStore(t)
	cutoff := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	now := cutoff.Add(30 * 24 * time.Hour)
	const n = errlog.MaxMachineRecordsPerHour + 1
	var limits []ErrorIngestLimit
	for i, machine := range []string{"A", "B", "C"} {
		at := cutoff.Add(time.Duration(1-i) * time.Hour)
		s.nowFn = func() time.Time { return at }
		insertTestErrors(t, s, errorRecords(machine, n))
		limits = append(limits, ErrorIngestLimit{machine, fmtTime(at), 1, n})
	}
	for _, dry := range []bool{true, false} {
		c, err := s.pruneErrors(now, dry)
		if err != nil || c.Table != "error_records" || c.Deleted != n-1 {
			t.Fatalf("prune dry=%t: %+v, %v", dry, c, err)
		}
		if dry {
			checkErrorLimits(t, s, time.Time{}, limits...)
		} else {
			checkErrorLimits(t, s, time.Time{}, limits[:2]...)
		}
	}
}

func TestErrorIngestCountIndex(t *testing.T) {
	s := newTestStore(t)
	var id, parent, unused int
	var detail string
	err := s.errorsDB.QueryRow(`EXPLAIN QUERY PLAN `+countMachineErrorsSQL, "A", fmtTime(s.now().Add(-time.Hour))).Scan(&id, &parent, &unused, &detail)
	if err != nil || !strings.Contains(detail, "error_records_machine_received") {
		t.Fatalf("count plan: %s, %v", detail, err)
	}
	t.Log(detail)
}
