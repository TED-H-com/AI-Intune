package errlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func readRecords(t *testing.T, path string) []Record {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 {
		return nil
	}
	lines, ok := strings.CutSuffix(string(b), "\n")
	if !ok {
		t.Fatal("unterminated record")
	}
	var records []Record
	for _, line := range strings.Split(lines, "\n") {
		var r Record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		records = append(records, r)
	}
	return records
}

func newTestWriter(t *testing.T) *Writer {
	t.Helper()
	w, err := NewWriter(filepath.Join(t.TempDir(), "errors.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.Close() })
	return w
}

func mustWrite(t *testing.T, w *Writer, r Record) {
	t.Helper()
	if err := w.Write(r); err != nil {
		t.Fatal(err)
	}
}

func TestWriterFirstRecordReachesFileAtOnce(t *testing.T) {
	w := newTestWriter(t)
	w.window = time.Hour
	mustWrite(t, w, Record{Code: "test.failed"})
	got := readRecords(t, w.path)
	if len(got) != 1 || got[0].Count != 1 || got[0].Code != "test.failed" || got[0].TS.IsZero() {
		t.Fatalf("before Close: %+v", got)
	}
}

func TestWriterRecordSurvivesAbandonedWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	synctest.Test(t, func(t *testing.T) {
		w, err := NewWriter(path)
		if err != nil {
			t.Fatal(err)
		}
		// Process exit releases the file and discards timers without calling Writer.Close.
		defer w.file.Close()
		mustWrite(t, w, Record{Code: "first"})
		mustWrite(t, w, Record{Code: "second"})
	})

	w, err := NewWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, w, Record{Code: "third"})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got := readRecords(t, path)
	if len(got) != 3 || got[0].Code != "first" || got[1].Code != "second" || got[2].Code != "third" {
		t.Fatalf("after restart: %+v", got)
	}
	for _, r := range got {
		if r.Count != 1 {
			t.Fatalf("repeated record: %+v", r)
		}
	}
}

func TestWriterCountsRepeatsIntoOneRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTestWriter(t)
		w.window = 200 * time.Millisecond
		r := Record{Code: "test.failed"}
		mustWrite(t, w, r)
		time.Sleep(w.window / 4)
		firstRepeat := time.Now()
		mustWrite(t, w, r)
		time.Sleep(w.window / 4)
		mustWrite(t, w, r)
		if got := readRecords(t, w.path); len(got) != 1 || got[0].Count != 1 {
			t.Fatalf("inside window: %+v", got)
		}
		time.Sleep(w.window / 2)
		synctest.Wait()
		got := readRecords(t, w.path)
		if len(got) != 2 || got[1].Count != 2 || !got[1].TS.Equal(firstRepeat) {
			t.Fatalf("at window end: %+v, want two repeats at %v", got, firstRepeat)
		}
		time.Sleep(w.window)
		synctest.Wait()
		mustWrite(t, w, r)
		if got := readRecords(t, w.path); len(got) != 3 || got[2].Count != 1 {
			t.Fatalf("after quiet window: %+v", got)
		}
	})
}

func TestWriterSteadyStreamOneRecordPerWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTestWriter(t)
		w.window = 200 * time.Millisecond
		r := Record{Code: "test.failed"}
		mustWrite(t, w, r)
		time.Sleep(w.window - time.Millisecond)
		mustWrite(t, w, r)
		time.Sleep(2 * time.Millisecond)
		mustWrite(t, w, r)
		if got := readRecords(t, w.path); len(got) != 2 || got[1].Count != 1 {
			t.Fatalf("just after first window: %+v", got)
		}
		mustWrite(t, w, r)
		time.Sleep(w.window - time.Millisecond)
		synctest.Wait()
		if got := readRecords(t, w.path); len(got) != 3 || got[2].Count != 2 {
			t.Fatalf("after second window: %+v", got)
		}
	})
}

func TestWriterCloseWritesPending(t *testing.T) {
	w := newTestWriter(t)
	w.window = time.Hour
	for _, count := range []int{2, 3, 4} {
		mustWrite(t, w, Record{Code: "test.failed", Count: count})
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := readRecords(t, w.path); len(got) != 2 || got[0].Count != 2 || got[1].Count != 7 {
		t.Fatalf("after Close: %+v", got)
	}
}

func TestWriterRepeatInTheSameClockTickGetsALaterTimestamp(t *testing.T) {
	w := newTestWriter(t)
	w.window = time.Hour
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	mustWrite(t, w, Record{Code: "test.failed", TS: at})
	mustWrite(t, w, Record{Code: "test.failed", TS: at, Count: 3})
	mustWrite(t, w, Record{Code: "test.failed", TS: at.Add(-time.Second)})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	got := readRecords(t, w.path)
	if len(got) != 2 || !got[0].TS.Equal(at) || got[0].Count != 1 || !got[1].TS.Equal(at.Add(time.Nanosecond)) || got[1].Count != 4 {
		t.Fatalf("records = %+v, want the repeats one nanosecond after the first record", got)
	}
}

func TestWriterForgetsTimestampsOfClosedWindows(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTestWriter(t)
		w.window = 200 * time.Millisecond
		r := Record{Code: "test.failed"}
		mustWrite(t, w, r)
		mustWrite(t, w, r)
		time.Sleep(w.window + time.Millisecond)
		synctest.Wait()
		w.mu.Lock()
		repeats, open := w.written[Fingerprint("", "test.failed", "")]
		w.mu.Unlock()
		if got := readRecords(t, w.path); len(got) != 2 || !open || !repeats.Equal(got[1].TS) {
			t.Fatalf("after the first window: records %+v, open %v at %v", got, open, repeats)
		}
		time.Sleep(w.window + time.Millisecond)
		synctest.Wait()
		w.mu.Lock()
		defer w.mu.Unlock()
		if len(w.written) != 0 || len(w.timers) != 0 {
			t.Fatalf("a window without repeats left %d timestamps and %d timers", len(w.written), len(w.timers))
		}
	})
}

func TestWriterCollapseConcurrentAndRedact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	w, err := NewWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.Write(Record{Component: "intune-agent", Code: "agent.job.failed", Msg: "failed token=supersecret", Context: map[string]any{"password": "bare-secret", "nested": []any{"Bearer abcdef"}}}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	records := readRecords(t, path)
	if len(records) != 2 || records[0].Count != 1 || records[1].Count != 29 {
		t.Fatalf("records: %+v", records)
	}
	b, _ := os.ReadFile(path)
	for _, secret := range []string{"supersecret", "bare-secret", "abcdef"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("secret persisted: %s", secret)
		}
	}
	if records[0].Fingerprint != Fingerprint(records[0].Component, records[0].Code, records[0].Msg) {
		t.Fatal("wrong fingerprint")
	}
	if err := w.Write(Record{}); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("write after close: %v", err)
	}
}

func TestWriterWindowFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTestWriter(t)
		r := Record{Component: "test", Code: "test.failed", Msg: "failed"}
		mustWrite(t, w, r)
		time.Sleep(w.window)
		synctest.Wait()
		mustWrite(t, w, r)
		if got := readRecords(t, w.path); len(got) != 2 || got[0].Count != 1 || got[1].Count != 1 {
			t.Fatalf("after idle window: %+v", got)
		}
	})
}

func TestWriterRotation(t *testing.T) {
	w := newTestWriter(t)
	w.max = 1
	for i := 0; i < 7; i++ {
		mustWrite(t, w, Record{Code: fmt.Sprintf("test.failure%d", i), Msg: "failure"})
	}
	for i := 0; i < 5; i++ {
		name := w.path
		if i > 0 {
			name = fmt.Sprintf("%s.%d", w.path, i)
		}
		records := readRecords(t, name)
		if len(records) != 1 || records[0].Code != fmt.Sprintf("test.failure%d", 6-i) {
			t.Fatalf("%s: %+v", name, records)
		}
	}
	if _, err := os.Stat(w.path + ".5"); !os.IsNotExist(err) {
		t.Fatalf("extra file: %v", err)
	}
}

func TestWriterIOFailure(t *testing.T) {
	w, err := NewWriter(filepath.Join(t.TempDir(), "errors.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Write(Record{Msg: "failed"}); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("first write: %v", err)
	}
	if err := w.Close(); err == nil {
		t.Fatal("missing IO error")
	}
}

func TestWriterCloseReportsBackgroundError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newTestWriter(t)
		r := Record{Code: "test.failed"}
		mustWrite(t, w, r)
		mustWrite(t, w, r)
		if err := w.file.Close(); err != nil {
			t.Fatal(err)
		}
		w.mu.Lock()
		w.file = nil // Only the timer's write can return os.ErrClosed.
		w.mu.Unlock()
		time.Sleep(w.window)
		synctest.Wait()
		if !errors.Is(w.err, os.ErrClosed) {
			t.Fatalf("background write: %v", w.err)
		}
		if err := w.Close(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("Close: %v", err)
		}
	})
}

func TestWriterRestartAfterPartialRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	if err := os.WriteFile(path, []byte(`{"ts":"unfinished`), 0600); err != nil {
		t.Fatal(err)
	}
	w, err := NewWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for i := 0; i < 2; i++ {
		if err := w.Write(Record{Component: "intune-agent", Level: "error", Code: "agent.job.failed", Msg: "failed"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 || lines[0] != `{"ts":"unfinished` {
		t.Fatalf("new record was joined to incomplete input: %q", data)
	}
	for _, line := range lines[1:] {
		var record Record
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record.Count != 1 || record.Code != "agent.job.failed" {
			t.Fatalf("restarted writer record: %+v", record)
		}
	}
}

// A context key can itself be a secret: an email address, or a credential
// pasted in as the key. The file carries neither that key nor the value it
// labelled.
func TestWriterRedactsContextKeysAndLeavesTheCallersRecordAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "errors.jsonl")
	w, err := NewWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	context := map[string]any{
		"person@example.com": "owner of the failed job",
		"password":           "bare-secret",
		"attempt":            float64(3),
	}
	if err := w.Write(Record{Component: "intune-agent", Level: "error", Code: "agent.job.failed", Msg: "failed", Context: context}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"person@example.com", "bare-secret"} {
		if strings.Contains(string(data), secret) {
			t.Errorf("the file holds %q: %s", secret, data)
		}
	}
	records := readRecords(t, path)
	if len(records) != 1 {
		t.Fatalf("records: %+v", records)
	}
	want := map[string]any{"[REDACTED]": "[REDACTED]", "password": "[REDACTED]", "attempt": float64(3)}
	if !reflect.DeepEqual(records[0].Context, want) {
		t.Errorf("context in the file = %v, want %v", records[0].Context, want)
	}
	// Write takes a copy: the caller's map still holds what the caller put there.
	if context["password"] != "bare-secret" || len(context) != 3 {
		t.Errorf("Write changed the caller's context: %v", context)
	}
}
