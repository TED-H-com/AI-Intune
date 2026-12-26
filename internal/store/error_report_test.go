package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
)

func TestErrorReportIndexes(t *testing.T) {
	s := newTestStore(t)
	for _, name := range []string{"error_records_window", "error_records_fingerprint_latest", "error_limits_hour"} {
		var n int
		if err := s.errorsDB.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?", name).Scan(&n); err != nil || n != 1 {
			t.Errorf("missing %s: %v", name, err)
		}
	}
}

func seedErrorReport(t *testing.T, s *Store, at time.Time, records ...errlog.Record) {
	t.Helper()
	s.nowFn = func() time.Time { return at }
	if _, err := s.InsertErrors(t.Context(), records); err != nil {
		t.Fatal(err)
	}
}

func TestErrorReportReads(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC)
	f := ErrorReportFilter{From: now.Add(-24 * time.Hour), Through: now}
	r := errlog.Record{TS: now.AddDate(10, 0, 0), MachineID: "a", Fingerprint: "x", Component: "agent", Count: 100}
	seedErrorReport(t, s, f.From.Add(-time.Second), r)
	r.TS = now.Add(-72 * time.Hour)
	r.Count = 3
	r.Code = "first"
	seedErrorReport(t, s, f.From, r)
	r.MachineID = "b"
	r.Component = "connector"
	r.Code = "latest"
	r.Msg = "message\nsecond"
	r.Level = "warn"
	r.Count = 4
	other := r
	other.Fingerprint = "y"
	other.Count = 7
	seedErrorReport(t, s, now, r, other)
	r.TS = now
	r.Count = 100
	seedErrorReport(t, s, now.Add(time.Second), r)
	ctx := t.Context()
	top, more, err := s.ErrorSummary(ctx, f)
	if err != nil || more || len(top) != 2 || top[0].Fingerprint != "x" || top[0].Occurrences != 7 || top[0].Records != 2 || top[0].Devices != 2 || top[0].FirstReceipt != fmtTime(f.From) || top[0].LastReceipt != fmtTime(now) || top[0].Code != "latest" || top[0].Component != "connector" || top[0].Level != "warn" || top[0].Message != "message" {
		t.Fatalf("summary %+v %v %v", top, more, err)
	}
	devices, more, err := s.ErrorDevices(ctx, f)
	if err != nil || more || len(devices) != 2 || devices[0].MachineID != "b" || devices[0].Component != "connector" || devices[0].Occurrences != 11 || devices[0].Records != 2 || devices[0].LastReceipt != fmtTime(now) {
		t.Fatalf("devices %+v %v %v", devices, more, err)
	}
	n, err := s.DeviceErrorCount(ctx, "a", now)
	if err != nil || n != 1 {
		t.Fatalf("count %d %v", n, err)
	}
	for _, filter := range []ErrorReportFilter{{From: f.From, Through: now, Machine: "a"}, {From: f.From, Through: now, Component: "agent"}} {
		top, _, err = s.ErrorSummary(ctx, filter)
		if err != nil || len(top) != 1 || top[0].Code != "first" || top[0].Occurrences != 3 {
			t.Fatalf("filtered %+v %v", top, err)
		}
		devices, _, err = s.ErrorDevices(ctx, filter)
		if err != nil || len(devices) != 1 || devices[0].MachineID != "a" {
			t.Fatalf("filtered %+v %v", devices, err)
		}
		records, next, err := s.ErrorRecords(ctx, filter, "x", nil)
		if err != nil || next != nil || len(records) != 1 || records[0].Record.Code != "first" || records[0].ReceivedAt != fmtTime(f.From) {
			t.Fatalf("filtered %+v %v", records, err)
		}
	}
	unfiltered, _, err := s.ErrorRecords(ctx, f, "x", nil)
	if err != nil || len(unfiltered) != 2 || unfiltered[0].Record.Code != "latest" || unfiltered[1].Record.Code != "first" {
		t.Fatalf("record order %d %v", len(unfiltered), err)
	}
	if _, err = s.errorsDB.Exec("INSERT INTO error_ingest_limits VALUES ('a',?,1,8),('a',?,3,9),('a',?,4,10),('b',?,2,6)", fmtTime(f.From.Add(-time.Hour)), fmtTime(f.From), fmtTime(now), fmtTime(now)); err != nil {
		t.Fatal(err)
	}
	limits, err := s.ErrorLimits(ctx, f)
	if err != nil || len(limits) != 2 || limits[0] != (ErrorIngestLimit{MachineID: "a", Hour: fmtTime(now), Records: 7, Occurrences: 19}) {
		t.Fatalf("limits %+v %v", limits, err)
	}
	f.Machine = "b"
	limits, err = s.ErrorLimits(ctx, f)
	if err != nil || len(limits) != 1 || limits[0].MachineID != "b" {
		t.Fatalf("limits %+v %v", limits, err)
	}
}

func TestErrorReportCaps(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()
	f := ErrorReportFilter{From: now.Add(-time.Hour), Through: now}
	var records []errlog.Record
	for i := range 201 {
		id := fmt.Sprintf("sample-%03d", i)
		records = append(records, errlog.Record{TS: now, MachineID: id, Fingerprint: id, Component: "agent", Count: 1})
	}
	seedErrorReport(t, s, now, records...)
	// The extra row is for the more flag only. Its body must never be read.
	if _, err := s.errorsDB.Exec("UPDATE error_records SET body='invalid' WHERE machine_id='sample-200'"); err != nil {
		t.Fatal(err)
	}
	top, more, err := s.ErrorSummary(t.Context(), f)
	if err != nil || !more || len(top) != 200 || top[199].Fingerprint != "sample-199" {
		t.Fatalf("summary %d %v %v", len(top), more, err)
	}
	devices, more, err := s.ErrorDevices(t.Context(), f)
	if err != nil || !more || len(devices) != 200 || devices[199].MachineID != "sample-199" {
		t.Fatalf("devices %d %v %v", len(devices), more, err)
	}
}

func TestErrorReportKeyset(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	f := ErrorReportFilter{From: now.Add(-time.Hour), Through: now.Add(time.Minute)}
	var batch []errlog.Record
	for i := range 103 {
		batch = append(batch, errlog.Record{TS: now.Add(time.Duration(i)), MachineID: fmt.Sprintf("sample-%d", i/51), Fingerprint: "fp", Component: "agent", Count: i + 1})
	}
	seedErrorReport(t, s, now, batch[:74]...)
	seedErrorReport(t, s, now.Add(-time.Minute), batch[74:]...)
	var cursor *ErrorRecordKey
	seen := 0
	for page, want := range []int{50, 50, 3} {
		rows, next, err := s.ErrorRecords(t.Context(), f, "fp", cursor)
		if err != nil || len(rows) != want || (next == nil) != (page == 2) {
			t.Fatalf("page %d rows %d next %v err %v", page, len(rows), next, err)
		}
		for _, r := range rows {
			wantCount := 74 - seen
			if seen >= 74 {
				wantCount = 103 - (seen - 74)
			}
			if r.Record.Count != wantCount {
				t.Fatalf("row %d count %d, want %d", seen, r.Record.Count, wantCount)
			}
			seen++
		}
		cursor = next
		seedErrorReport(t, s, now.Add(time.Second), errlog.Record{TS: now.Add(time.Duration(page+1) * time.Minute), MachineID: "new", Fingerprint: "fp", Count: 1})
	}
}

func TestErrorReportLatestMessageAndTies(t *testing.T) {
	s := newTestStore(t)
	now := s.Now().UTC().Truncate(time.Second)
	f := ErrorReportFilter{From: now.Add(-time.Hour), Through: now}
	r := errlog.Record{TS: now, MachineID: "sample-host-1", Fingerprint: "fp", Component: "agent", Count: 1, Msg: "earliest"}
	seedErrorReport(t, s, now, r)
	r.TS = now.Add(time.Nanosecond)
	r.Msg = "same device time"
	seedErrorReport(t, s, now, r)
	r.MachineID = "sample-host-2"
	r.Msg = "latest"
	seedErrorReport(t, s, now, r)
	summary, _, err := s.ErrorSummary(t.Context(), f)
	if err != nil || len(summary) != 1 || summary[0].Message != "latest" {
		t.Errorf("latest summary = %+v, err %v", summary, err)
	}
	rows, _, err := s.ErrorRecords(t.Context(), f, "fp", nil)
	if err != nil || len(rows) != 3 || rows[0].Record.Msg != "latest" {
		t.Fatalf("first record is not the latest, err %v", err)
	}
	rest, _, err := s.ErrorRecords(t.Context(), f, "fp", &rows[0].ErrorRecordKey)
	if err != nil || len(rest) != 2 || rest[0].Record.Msg != "same device time" || rest[1].Record.Msg != "earliest" {
		t.Fatalf("continuation did not preserve device and time ties, err %v", err)
	}
}

func TestErrorReportIndependentReader(t *testing.T) {
	s := newTestStore(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := s.withErrorRead(t.Context(), func(ctx context.Context, tx *sql.Tx) error {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > ErrorReadTimeout {
			return errors.New("reader lacks local deadline")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ready, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.withErrorRead(ctx, func(ctx context.Context, tx *sql.Tx) error {
			var n int
			if _, ok := ctx.Deadline(); !ok {
				return errors.New("reader lacks deadline")
			}
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM error_records").Scan(&n); err != nil {
				return err
			}
			close(ready)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err := s.InsertErrors(ctx, []errlog.Record{{MachineID: "a", TS: s.now(), Fingerprint: "fp", Count: 1}})
	close(release)
	if readErr := <-done; err != nil || readErr != nil {
		t.Fatalf("insert %v reader %v", err, readErr)
	}
	if len(s.errorReadSlots) != 0 {
		t.Fatal("reader slot leaked")
	}
	if _, err := s.errorsReader.Exec("DELETE FROM error_records"); err == nil {
		t.Fatal("reader accepted a write")
	}
	for range cap(s.errorReadSlots) {
		s.errorReadSlots <- struct{}{}
	}
	if err := s.errorsReader.Close(); err != nil {
		t.Fatal(err)
	}
	wait, stop := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer stop()
	if _, err := s.DeviceErrorCount(wait, "a", s.now()); !errors.Is(err, ErrErrorReadBusy) || !errors.Is(wait.Err(), context.DeadlineExceeded) {
		t.Fatalf("busy %v", err)
	}
}

func TestErrorReportPlans(t *testing.T) {
	s := newTestStore(t)
	f := ErrorReportFilter{From: s.now().Add(-time.Hour), Through: s.now()}
	for _, tc := range []struct {
		name                            string
		q                               errorQuery
		index, wrong, condition, access string
	}{
		{"summary", errorSummaryQuery(f), "error_records_window", "error_records_time", "received_at", "COVERING INDEX error_records_window (received_at>? AND received_at<?)"},
		{"devices", errorDevicesQuery(f), "error_records_window", "error_records_time", "received_at", "COVERING INDEX error_records_window (received_at>? AND received_at<?)"},
		{"limits", errorLimitsQuery(f), "error_limits_hour", "sqlite_autoindex_error_ingest_limits_1", "hour", "COVERING INDEX error_limits_hour (hour>? AND hour<?)"},
		{"records", errorRecordsQuery(f, "fp", nil, false), "error_records_fingerprint_latest", "error_records_time", "received_at", "INDEX error_records_fingerprint_latest (fingerprint=? AND received_at>? AND received_at<?)"},
		{"continuation", errorRecordsQuery(f, "fp", &ErrorRecordKey{ReceivedAt: fmtTime(f.Through), MachineID: "a", TS: s.now().Format(errorTimeFormat)}, false), "error_records_fingerprint_latest", "error_records_time", "received_at", "INDEX error_records_fingerprint_latest (fingerprint=? AND received_at>? AND received_at<?)"},
		{"representative", errorRecordsQuery(f, "fp", nil, true), "error_records_fingerprint_latest", "error_records_time", "received_at", "INDEX error_records_fingerprint_latest (fingerprint=? AND received_at>? AND received_at<?)"},
		{"count", errorCountQuery("a", s.now()), "error_records_machine_received", "error_records_time", "received_at", "COVERING INDEX error_records_machine_received (machine_id=? AND received_at>? AND received_at<?)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := func(query string) string {
				rows, err := s.errorsReader.Query("EXPLAIN QUERY PLAN "+query, tc.q.args...)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				var details []string
				for rows.Next() {
					var a, b, c int
					var detail string
					if err := rows.Scan(&a, &b, &c, &detail); err != nil {
						t.Fatal(err)
					}
					details = append(details, detail)
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				return strings.Join(details, "\n")
			}
			sql := tc.q.sql
			noFilter := strings.Replace(sql, tc.condition+" BETWEEN ? AND ?", "(? IS NOT NULL AND ? IS NOT NULL)", 1)
			wrongIndex := strings.Replace(sql, tc.index, tc.wrong, 1)
			actual := plan(sql)
			if !strings.Contains(actual, tc.access) || strings.Contains(plan(noFilter), tc.access) || strings.Contains(plan(wrongIndex), tc.access) {
				t.Errorf("plan failed to distinguish mutations for %s: %s", sql, actual)
			}
			if tc.index == "error_records_fingerprint_latest" {
				if strings.Contains(actual, "USE TEMP B-TREE") {
					t.Errorf("unexpected sort: %s", actual)
				}
				if !strings.Contains(plan(wrongIndex), "USE TEMP B-TREE FOR ORDER BY") {
					t.Error("wrong index did not force a sort")
				}
			}
		})
	}
}

func TestErrorReportPrefix(t *testing.T) {
	s := newTestStore(t)
	now := s.Now()
	seedErrorReport(t, s, now, errlog.Record{TS: now, MachineID: "sample", Fingerprint: strings.Repeat("x", 200<<10), Count: 1})
	rows, _, err := s.ErrorSummary(t.Context(), ErrorReportFilter{From: now.Add(-time.Hour), Through: now})
	if err != nil || len(rows) != 1 || len(rows[0].Fingerprint) > 128 {
		t.Fatal("summary did not bound SQL fingerprint", err)
	}
}

func TestErrorReportOverlap(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 1, 3, 12, 30, 0, 0, time.UTC)
	for _, age := range []time.Duration{25 * time.Hour, 23*time.Hour + 45*time.Minute} {
		at := now.Add(-age)
		batch := make([]errlog.Record, errlog.MaxMachineRecordsPerHour+1)
		for i := range batch {
			batch[i] = errlog.Record{TS: at.Add(time.Duration(i)), MachineID: "sample", Fingerprint: "sample", Count: 2}
		}
		seedErrorReport(t, s, at, batch...)
	}
	s.nowFn = func() time.Time { return now }
	rows, err := s.ErrorLimits(t.Context(), ErrorReportFilter{From: s.Now().Add(-24 * time.Hour), Through: s.Now()})
	if err != nil || len(rows) != 1 || rows[0].Records != 1 || rows[0].Hour != "2026-01-02T12:00:00Z" {
		t.Fatalf("overlap %v %v", rows, err)
	}
}

func TestErrorReportWait(t *testing.T) {
	s := newTestStore(t)
	synctest.Test(t, func(t *testing.T) {
		s.errorReadSlots = make(chan struct{}, 2)
		for range 2 {
			s.errorReadSlots <- struct{}{}
		}
		done := make(chan error, 1)
		go func() { _, err := s.DeviceErrorCount(t.Context(), "sample", time.Now()); done <- err }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("third read finished before release: %v", err)
		default:
		}
		<-s.errorReadSlots
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}
