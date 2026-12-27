package operator

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestErrorReportAvailability(t *testing.T) {
	s := New(newOperatorChangeStore(t))
	ctx := t.Context()
	q := ErrorReportRequest{}
	if _, err := s.ErrorSummary(ctx, q); !errors.Is(err, ErrErrorRecordsOff) {
		t.Fatal("summary off", err)
	}
	if _, err := s.ErrorDevices(ctx, q); !errors.Is(err, ErrErrorRecordsOff) {
		t.Fatal("devices off", err)
	}
	if _, err := s.ErrorLimits(ctx, q); !errors.Is(err, ErrErrorRecordsOff) {
		t.Fatal("limits off", err)
	}
	if _, err := s.ErrorRecords(ctx, q); !errors.Is(err, ErrErrorRecordsOff) {
		t.Fatal("records off", err)
	}
	if _, err := s.DeviceErrorCount(ctx, "sample"); !errors.Is(err, ErrErrorRecordsOff) {
		t.Fatal("count off", err)
	}
	for _, enabled := range []bool{false, true} {
		s.SetErrorIngestEnabled(enabled)
		index, err := s.ReportIndex(store.DefaultRetention(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range index.Entries {
			if row.Kind == ReportErrors {
				found = true
				if row.Export != ReportExportPagedOnly || row.Horizon.Days != 30 || row.Range.DefaultDays != 1 || row.Path != "/reports/errors" {
					t.Fatalf("entry %+v", row)
				}
			}
		}
		if found != enabled {
			t.Fatalf("availability %v", enabled)
		}
	}
}

func TestErrorReportEvidence(t *testing.T) {
	st := newOperatorChangeStore(t)
	s := New(st)
	s.SetErrorIngestEnabled(true)
	now := st.Now()
	hostile := "a\x1b\u202eb" + strings.Repeat("字", 5000)
	addOperatorChangeMachine(t, st, "sample-1", "sample\n\u202ehost", now.Add(-time.Hour))
	if err := st.RetireMachine("sample-1", now); err != nil {
		t.Fatal(err)
	}
	fp := "/%?#測試" + strings.Repeat("\x1b", 100)
	var deep any = "unreachable"
	for range 200 {
		deep = []any{deep}
	}
	r := errlog.Record{MachineID: "sample-1", TS: now, Component: hostile, Code: hostile, Level: hostile, Version: hostile, Fingerprint: fp, Count: 2, Msg: "line\x1b\u202e\nsecond\t" + hostile, Context: map[string]any{"a\u202e": []any{"v\x1b", true, 2.0}, "b": deep, "c": hostile}}
	other := r
	other.MachineID = "sample-2"
	other.TS = now.Add(-time.Second)
	other.Component = "agent"
	other.Count = 1
	if _, err := st.InsertErrors(t.Context(), []errlog.Record{r, other}); err != nil {
		t.Fatal(err)
	}
	top, err := s.ErrorSummary(t.Context(), ErrorReportRequest{})
	if err != nil || len(top.Rows) != 1 {
		t.Fatal("summary", err)
	}
	row := top.Rows[0]
	if row.Message.Text != "line��" || !row.Fingerprint.Truncated || !row.Component.Truncated || !row.Code.Truncated || !row.Level.Truncated || strings.ContainsAny(row.Fingerprint.Text, "\x1b\u202e") {
		t.Fatal("unsafe or unbounded preview")
	}
	link, err := url.Parse(row.RecordsURL)
	if err != nil || link.Query().Get("fingerprint") != fp {
		t.Fatal("fingerprint changed")
	}
	q, err := ParseErrorReportQuery(link.RawQuery, true)
	if err != nil {
		t.Fatal(err)
	}
	records, err := s.ErrorRecords(t.Context(), q)
	if err != nil || len(records.Rows) != 2 {
		t.Fatal("records", err)
	}
	first, last := records.Rows[0], records.Rows[1]
	if first.Device.State != "retired" || first.Device.Name.Text != "sample��host" || last.Device.State != "unknown" || last.Device.Name.Text != "sample-2" {
		t.Fatal("device identity")
	}
	if !strings.HasPrefix(first.Message.Text, "line��\nsecond\t") || !first.Message.Truncated || !first.Version.Truncated || len(first.Message.Text) > ErrorMessageBytes {
		t.Fatal("message or version")
	}
	if !first.ContextTruncated || !json.Valid(first.Context) || len(first.Context) > ErrorContextBytes || strings.Contains(string(first.Context), "unreachable") || !strings.Contains(string(first.Context), `"a�":["v�",true,2]`) {
		t.Fatal("unsafe context")
	}
	for _, v := range []EvidenceText{first.Message, first.Version, first.Level, first.Component, first.Code, first.Device.Name} {
		if len(v.Text) > v.MaxBytes || strings.ContainsAny(v.Text, "\x1b\u202e") {
			t.Fatal("invalid projected text")
		}
	}
}

func TestErrorReportContextBudgets(t *testing.T) {
	for _, value := range []string{"x", strings.Repeat("<", 500)} {
		var a []any
		for range 500 {
			a = append(a, value)
		}
		raw, cut := projectErrorContext(map[string]any{"items": a})
		var out struct{ Items []string }
		if json.Unmarshal(raw, &out) != nil || !cut || len(raw) > ErrorContextBytes || len(out.Items) == 0 || len(out.Items) >= ErrorContextEntries {
			t.Fatal("context budget", len(raw), len(out.Items), cut)
		}
	}
}

func TestErrorReportQueries(t *testing.T) {
	for _, bad := range []string{"since=24h&since=30d", "other=x", "machine=%zz", "cursor=bad", "cursor=", "fingerprint=fp"} {
		if _, err := ParseErrorReportQuery(bad, false); !errors.Is(err, ErrInvalidErrorReport) {
			t.Errorf("summary %q: got %v, want invalid filters", bad, err)
		}
	}
	for query, want := range map[string]error{
		"since=3d":                         ErrErrorReportPeriod,
		"":                                 ErrErrorReportFingerprint,
		"fingerprint=":                     ErrErrorReportFingerprint,
		"fingerprint=%20":                  ErrErrorReportFingerprint,
		"fingerprint=x&cursor=":            ErrErrorReportCursor,
		"fingerprint=x&cursor=bad":         ErrErrorReportCursor,
		"fingerprint=x&cursor=&cursor=bad": ErrInvalidErrorReport,
		"fingerprint=x&cursor=&other=x":    ErrInvalidErrorReport,
		"fingerprint=x&cursor=%zz":         ErrInvalidErrorReport,
		"fingerprint=x&cursor=" + strings.Repeat("x", ErrorCursorBytes+1):  ErrInvalidErrorReport,
		"fingerprint=" + strings.Repeat("x", errlog.MaxFingerprintBytes+1): ErrErrorReportFingerprintLength,
	} {
		if _, err := ParseErrorReportQuery(query, true); !errors.Is(err, want) {
			t.Errorf("records %.64q: got %v, want %v", query, err, want)
		}
	}
	fp := " " + strings.Repeat("x", errlog.MaxFingerprintBytes-1)
	if q, err := ParseErrorReportQuery("fingerprint="+url.QueryEscape(fp), true); err != nil || q.Fingerprint != fp {
		t.Errorf("exact fingerprint at the byte limit changed or was refused: %v", err)
	}
}

func TestErrorReportWindows(t *testing.T) {
	s := New(newOperatorChangeStore(t))
	s.SetErrorIngestEnabled(true)
	for since, hours := range map[string]int{"": 24, "24h": 24, "7d": 168, "30d": 720} {
		f, key, err := s.errorFilter(ErrorReportRequest{Since: since}, false)
		if err != nil || key != nil || f.Through.Sub(f.From) != time.Duration(hours)*time.Hour {
			t.Errorf("since %q window %v key %v error %v", since, f.Through.Sub(f.From), key, err)
		}
	}
}

func TestErrorReportContextKeyOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields map[string]any
		cut    bool
	}{
		{"reordered", map[string]any{"\x1b": 1, "key": 2}, false},
		{"collision", map[string]any{"\x1b": 1, "key": 2, "\u202e": 3}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, cut := projectErrorContext(map[string]any{"nested": tc.fields})
			if cut != tc.cut || !ValidErrorContext(raw) || !strings.Contains(string(raw), `"�":1`) || !strings.Contains(string(raw), `"key":2`) {
				t.Fatalf("client rejected scrubbed keys, truncated=%v", cut)
			}
		})
	}
}

func TestErrorReportKeysetPreservesDeviceClock(t *testing.T) {
	st := newOperatorChangeStore(t)
	s := New(st)
	s.SetErrorIngestEnabled(true)
	// The device's timestamp is valid RFC3339. Its UTC index key crosses
	// into the next year, which no longer fits in four digits.
	deviceTime, err := time.Parse(time.RFC3339, "9999-12-31T23:59:59-01:00")
	if err != nil {
		t.Fatal(err)
	}
	rec := errlog.Record{MachineID: "sample-host-1", Fingerprint: "sample", Component: "agent", Count: 1}
	var batch []errlog.Record
	for i := range store.ErrorPageSize - 1 {
		rec.TS = time.Date(2000, 1, 1, 0, 0, i, 0, time.UTC)
		batch = append(batch, rec)
	}
	rec.TS = deviceTime
	batch = append(batch, rec)
	rec.TS = time.Date(100, 1, 1, 0, 0, 0, 0, time.UTC)
	batch = append(batch, rec)
	if _, err := st.InsertErrors(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	q := ErrorReportRequest{Fingerprint: rec.Fingerprint}
	first, err := s.ErrorRecords(t.Context(), q)
	if err != nil || first.NextCursor == "" || len(first.Rows) != store.ErrorPageSize || !first.Rows[store.ErrorPageSize-1].TS.Equal(deviceTime) {
		t.Fatal("first page", err)
	}
	q.Cursor = first.NextCursor
	last, err := s.ErrorRecords(t.Context(), q)
	if err != nil || last.NextCursor != "" || len(last.Rows) != 1 || !last.Rows[0].TS.Equal(rec.TS) {
		t.Fatal("last page", err)
	}
}
