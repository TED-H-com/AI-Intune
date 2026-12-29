package store

import (
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func usageTestBatch(now time.Time, seq int64) model.UsageBatch {
	start := fmtTime(now.Truncate(time.Minute).Add(-3 * time.Minute))
	return model.UsageBatch{
		Schema: model.UsageBatchSchema, Source: model.UsageSourceClaudeCode, BatchSeq: seq,
		Records: []model.UsageWindow{
			{WindowStart: start, Model: "claude-opus-5-5", SessionRef: "hmac:0123456789abcdef0123456789abcdef",
				InputUncached: 100, CacheRead: 40, CacheWrite: 10, Output: 25},
			{WindowStart: start, Model: "other", Output: 7},
		},
	}
}

func TestAIUsageStored(t *testing.T) {
	f := newAIFixture(t)
	b := usageTestBatch(f.now, 1767000000123)
	got, replayed, err := f.s.RecordUsageBatch(f.id, b, f.now)
	want := model.UsageBatchReceipt{BatchSeq: b.BatchSeq, Records: len(b.Records), ReceivedAt: fmtTime(f.now)}
	if err != nil || replayed || got != want {
		t.Fatalf("receipt = %+v, replayed = %t, err = %v", got, replayed, err)
	}
	f.count("SELECT count(*) FROM ai_usage_batches", 1)
	var digest, received string
	var records int
	err = f.s.rdb.QueryRow(usageBatchQuery, f.id, b.Source, b.BatchSeq).Scan(&digest, &records, &received)
	if err != nil || digest != b.Digest() || records != want.Records || received != want.ReceivedAt {
		t.Fatalf("batch row = %s, %d, %s, err = %v", digest, records, received, err)
	}
	f.count("SELECT count(*) FROM ai_usage_windows", len(b.Records))
	for _, r := range b.Records {
		n := countRows(t, f.s, `SELECT count(*) FROM ai_usage_windows
 WHERE machine_id=? AND source=? AND batch_seq=? AND received_at=? AND window_start=? AND model=? AND session_ref=?
 AND input_uncached=? AND cache_read=? AND cache_write=? AND output=?`,
			f.id, b.Source, b.BatchSeq, want.ReceivedAt, r.WindowStart, r.Model, r.SessionRef,
			r.InputUncached, r.CacheRead, r.CacheWrite, r.Output)
		if n != 1 {
			t.Errorf("got %d rows for %+v", n, r)
		}
	}
	holdings, err := f.s.MachineDataHoldings(f.id)
	if err != nil {
		t.Fatal(err)
	}
	for table, rows := range map[string]int64{"ai_usage_batches": 1, "ai_usage_windows": 2} {
		h := holdingFor(t, holdings, table)
		if h.Rows != rows || h.Dated != rows || h.Oldest == nil || h.Newest == nil || !h.Oldest.Equal(f.now) || !h.Newest.Equal(f.now) {
			t.Errorf("holdings = %+v", h)
		}
	}
}

func TestAIUsageReplay(t *testing.T) {
	f := newAIFixture(t)
	b := usageTestBatch(f.now, 42)
	first, replayed, err := f.s.RecordUsageBatch(f.id, b, f.now)
	if err != nil || replayed {
		t.Fatal("first upload", replayed, err)
	}
	for _, days := range []int{1, 9} {
		got, replayed, err := f.s.RecordUsageBatch(f.id, b, f.now.AddDate(0, 0, days))
		if err != nil || !replayed || got != first {
			t.Fatalf("day %d: receipt = %+v, replayed = %t, err = %v", days, got, replayed, err)
		}
	}
	b.Records[0].CacheWrite++
	_, replayed, err = f.s.RecordUsageBatch(f.id, b, f.now.AddDate(0, 0, 9))
	var refusal *model.UsageBatchError
	if replayed || !errors.As(err, &refusal) || refusal.Code != model.ErrUsageDigestConflict ||
		refusal.Message != "Batch 42 was already received with different records. Send these records with a new batch_seq." {
		t.Fatalf("conflict: replayed = %t, err = %v", replayed, err)
	}
	f.count("SELECT count(*) FROM ai_usage_batches", 1)
	f.count("SELECT count(*) FROM ai_usage_windows", len(b.Records))
}

func TestAIUsageAcrossBatches(t *testing.T) {
	f := newAIFixture(t)
	for _, seq := range []int64{1, 2} {
		b := usageTestBatch(f.now, seq)
		if _, replayed, err := f.s.RecordUsageBatch(f.id, b, f.now); err != nil || replayed {
			t.Fatal(seq, replayed, err)
		}
	}
	f.count("SELECT count(*) FROM ai_usage_batches", 2)
	f.count("SELECT count(*) FROM ai_usage_windows WHERE model='claude-opus-5-5'", 2)
}

func TestAIUsageConcurrent(t *testing.T) {
	f := newAIFixture(t)
	b := usageTestBatch(f.now, 1)
	synctest.Test(t, func(t *testing.T) {
		// Queue both calls before either can write. A lookup outside the
		// transaction would let both see an empty table.
		if err := f.s.gate.acquire(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		type result struct {
			receipt  model.UsageBatchReceipt
			replayed bool
			err      error
		}
		done := make(chan result, 2)
		for range 2 {
			go func() {
				receipt, replayed, err := f.s.RecordUsageBatch(f.id, b, f.now)
				done <- result{receipt, replayed, err}
			}()
		}
		synctest.Wait()
		f.s.gate.release()
		a, b := <-done, <-done
		if a.err != nil || b.err != nil || a.replayed == b.replayed || a.receipt != b.receipt {
			t.Fatalf("concurrent results: %+v, %+v", a, b)
		}
	})
	f.count("SELECT count(*) FROM ai_usage_batches", 1)
	f.count("SELECT count(*) FROM ai_usage_windows", len(b.Records))
}

func TestAIUsageRollback(t *testing.T) {
	f := newAIFixture(t)
	b := usageTestBatch(f.now, 1)
	f.exec(`CREATE TRIGGER refuse_window BEFORE INSERT ON ai_usage_windows
 WHEN NEW.model='other' BEGIN SELECT RAISE(ABORT, 'refused second window'); END`)
	if _, _, err := f.s.RecordUsageBatch(f.id, b, f.now); err == nil || !strings.Contains(err.Error(), "refused second window") {
		t.Fatal("expected second window to fail", err)
	}
	f.count("SELECT count(*) FROM ai_usage_batches", 0)
	f.count("SELECT count(*) FROM ai_usage_windows", 0)
}

func TestAIUsagePlan(t *testing.T) {
	f := newAIFixture(t)
	plan := explainChangeReadPlan(t, f.s, usageBatchQuery, f.id, model.UsageSourceClaudeCode, 1)
	if !strings.Contains(plan, "SEARCH ai_usage_batches USING INDEX sqlite_autoindex_ai_usage_batches_1") {
		t.Fatalf("expected primary key lookup, got %s", plan)
	}
}

func TestAIUsageRetention(t *testing.T) {
	f := newAIFixture(t)
	other := mustEnroll(t, f.s, "usage-second", f.now)
	upload := func(id string, seq int64, days int) {
		t.Helper()
		at := f.now.AddDate(0, 0, days)
		if _, replayed, err := f.s.RecordUsageBatch(id, usageTestBatch(at, seq), at); err != nil || replayed {
			t.Fatal(id, seq, replayed, err)
		}
	}
	upload(f.id, 1, 0)
	upload(f.id, 2, 1)
	upload(f.id, 3, 1)
	upload(other, 1, 9)
	upload(other, 2, 10)
	upload(other, 3, 11)
	f.now = f.now.AddDate(0, 0, 100)
	preview, err := f.s.PreviewOperatorPrune(f.now, DefaultRetention())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ApplyOperatorPrune(retentionApplyRequest(preview)); err != nil {
		t.Fatal(err)
	}
	// First machine: both tied newest batches survive. Second: one at
	// the cutoff (its windows predate the cutoff) and one newer survive.
	for table, perBatch := range map[string]int{"ai_usage_windows": 2, "ai_usage_batches": 1} {
		if class, ok := RetentionClassOf(table); !ok || class != RetentionUsage {
			t.Errorf("retention class for %s = %q", table, class)
		}
		for _, id := range []string{f.id, other} {
			for _, seq := range []int{1, 2, 3} {
				want := perBatch
				if seq == 1 {
					want = 0
				}
				got := countRows(t, f.s, "SELECT count(*) FROM "+table+" WHERE machine_id=? AND batch_seq=?", id, seq)
				if got != want {
					t.Errorf("%s machine %s batch %d has %d rows, want %d", table, id, seq, got, want)
				}
			}
		}
	}
}
