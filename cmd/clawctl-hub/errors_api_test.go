package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func errorAPIFixture(t *testing.T) (enrolled, func(method, path, token string, body []byte) *httptest.ResponseRecorder) {
	return errorAPIFixtureWithIngest(t, "true")
}

func errorAPIFixtureWithIngest(t *testing.T, enabled string) (enrolled, func(method, path, token string, body []byte) *httptest.ResponseRecorder) {
	t.Setenv("ERROR_INGEST_ENABLED", enabled)
	file := filepath.Join(t.TempDir(), "read-token")
	if e := os.WriteFile(file, []byte("read-credential\n"), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("ERROR_READ_TOKEN_FILE", file)
	mux, st := emptyMetricsFixture(t)
	t.Cleanup(func() { st.Close() })
	m := enrollViaHTTP(t, mux, st, "error-machine")
	call := func(method, path, token string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	return m, call
}

func TestErrorAPI(t *testing.T) {
	m, call := errorAPIFixture(t)
	path := "/api/v1/machines/" + m.id + "/errors"
	record := errlog.Record{TS: time.Now().UTC(), MachineID: m.id, Component: "intune-agent", Code: "agent.failure", Level: "error", Msg: "failed ghp_testsecret", Fingerprint: "abc123", Count: 3, Context: map[string]any{"password": "hidden", "nested": []any{"Bearer secret-value"}}}
	raw, _ := json.Marshal([]errlog.Record{record})
	for _, tc := range []struct {
		path, token string
		want        int
	}{{path, "", 401}, {path, "read-credential", 401}, {"/api/v1/machines/other/errors", m.token, 403}} {
		if w := call("POST", tc.path, tc.token, raw); w.Code != tc.want {
			t.Fatalf("auth: %d %s", w.Code, w.Body)
		}
	}
	for i := 0; i < 2; i++ {
		w := call("POST", path, m.token, raw)
		if w.Code != 200 {
			t.Fatalf("ingest: %d %s", w.Code, w.Body)
		}
		want := `"inserted":1`
		if i == 1 {
			want = `"inserted":0`
		}
		if !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Body)
		}
	}
	// A body at the byte boundary is accepted, including JSON whitespace.
	padded := append(append([]byte{}, raw...), bytes.Repeat([]byte(" "), errlog.MaxBatchBytes-len(raw))...)
	if w := call("POST", path, m.token, padded); w.Code != 200 {
		t.Fatalf("byte boundary: %d %s", w.Code, w.Body)
	}
	for _, token := range []string{"", m.token, "wrong"} {
		if w := call("GET", "/api/v1/errors", token, nil); w.Code != 401 {
			t.Fatalf("read auth: %d", w.Code)
		}
	}
	w := call("GET", "/api/v1/errors", "read-credential", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "testsecret") || strings.Contains(w.Body.String(), "hidden") || !strings.Contains(w.Body.String(), "REDACTED") {
		t.Fatalf("read: %d %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("read Cache-Control = %q, want no-store", got)
	}
	w = call("GET", "/api/v1/errors/top", "read-credential", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"count":3`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("top: %d %s %v", w.Code, w.Body, w.Header())
	}
	for _, body := range [][]byte{bytes.Repeat([]byte(" "), errlog.MaxBatchBytes+1), []byte("[" + strings.Repeat(string(raw[1:len(raw)-1])+",", 200) + string(raw[1:len(raw)-1]) + "]")} {
		if w := call("POST", path, m.token, body); w.Code != 413 {
			t.Fatalf("limit: %d %s", w.Code, w.Body)
		}
	}
	record.MachineID = "other"
	raw, _ = json.Marshal([]errlog.Record{record})
	if w := call("POST", path, m.token, raw); w.Code != 403 {
		t.Fatalf("record auth: %d", w.Code)
	}
	// The last query is RFC3339 with an offset that puts it in year 10000 UTC.
	for _, query := range []string{"?limit=0", "?limit=1001", "?since=bad", "?since=9999-12-31T23:59:59-01:00"} {
		if w := call("GET", "/api/v1/errors"+query, "read-credential", nil); w.Code != 400 {
			t.Fatalf("query %s: %d", query, w.Code)
		}
	}
	for _, read := range []string{"/api/v1/errors", "/api/v1/errors/top"} {
		w := call("GET", read+"?since=9999-12-31T23:59:59.5Z", "read-credential", nil)
		if w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("%s at the end of year 9999: %d %s", read, w.Code, w.Body)
		}
	}
}

func TestErrorIngestLimitsAPI(t *testing.T) {
	m, call := errorAPIFixture(t)
	const path = "/api/v1/errors/limits"
	for _, token := range []string{"", m.token, "wrong"} {
		if w := call("GET", path, token, nil); w.Code != 401 {
			t.Fatalf("limits auth: %d", w.Code)
		}
	}
	if w := call("GET", path+"?since=bad", "read-credential", nil); w.Code != 400 || !strings.Contains(w.Body.String(), "INVALID_SINCE") {
		t.Fatalf("limits since: %d %s", w.Code, w.Body)
	}
	if w := call("GET", path, "read-credential", nil); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("empty limits: %d %s", w.Code, w.Body)
	}
	post := func(batch []errlog.Record, inserted, limited int) {
		t.Helper()
		raw, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		w := call("POST", "/api/v1/machines/"+m.id+"/errors", m.token, raw)
		var got map[string]int
		want := map[string]int{"inserted": inserted, "dropped": 0, "limited": limited}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !maps.Equal(got, want) {
			t.Fatalf("ingest: %d %s, want %v", w.Code, w.Body, want)
		}
	}
	logs := captureLog(t)
	records := make([]errlog.Record, errlog.MaxMachineRecordsPerHour+2)
	for i := range records {
		records[i] = errlog.Record{TS: time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC), Component: "agent", Code: "agent.failure", Level: "error", Fingerprint: "abc123", Msg: "upload failed", Count: 3}
	}
	post(records[:errlog.MaxBatchRecords], errlog.MaxBatchRecords, 0)
	post(records[errlog.MaxBatchRecords:], errlog.MaxMachineRecordsPerHour-errlog.MaxBatchRecords, 2)
	post(records[:1], 0, 0)

	w := call("GET", path, "read-credential", nil)
	var rows []struct {
		MachineID   string    `json:"machine_id"`
		Hour        time.Time `json:"hour"`
		Records     int       `json:"records"`
		Occurrences int       `json:"occurrences"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0].MachineID != m.id ||
		rows[0].Records != 2 || rows[0].Occurrences != 6 || rows[0].Hour.IsZero() || rows[0].Hour != rows[0].Hour.UTC().Truncate(time.Hour) {
		t.Fatalf("limits: %d %s", w.Code, w.Body)
	}
	hour := rows[0].Hour.Format(time.RFC3339)
	wantLog := `error ingest limit reached machine="` + m.id + `" hour=` + hour
	if strings.Count(logs.String(), "error ingest limit reached") != 1 || !strings.HasSuffix(strings.TrimSpace(logs.String()), wantLog) {
		t.Fatalf("limit log: %q", logs)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("limits Cache-Control = %q, want no-store", w.Header().Get("Cache-Control"))
	}
	for _, since := range []string{rows[0].Hour.Add(time.Second).Format(time.RFC3339), "9999-12-31T23:59:59.5Z"} {
		if w := call("GET", path+"?since="+since, "read-credential", nil); w.Code != 200 || strings.TrimSpace(w.Body.String()) != "[]" {
			t.Fatalf("limits since %s: %d %s", since, w.Code, w.Body)
		}
	}
}

// errorIngestFixture is a Hub with error ingest on and one enrolled machine.
// post sends a batch as that machine; read returns what the Hub stored.
func errorIngestFixture(t *testing.T) (machineID string, post func([]errlog.Record) *httptest.ResponseRecorder, read func() string) {
	t.Helper()
	m, call := errorAPIFixture(t)
	post = func(records []errlog.Record) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(records)
		if err != nil {
			t.Fatal(err)
		}
		return call("POST", "/api/v1/machines/"+m.id+"/errors", m.token, raw)
	}
	read = func() string {
		t.Helper()
		w := call("GET", "/api/v1/errors", "read-credential", nil)
		if w.Code != 200 {
			t.Fatalf("read: %d %s", w.Code, w.Body)
		}
		return strings.TrimSpace(w.Body.String())
	}
	return m.id, post, read
}

// The same record the Agent's uploader test sends, read back from the Hub: the
// two ends agree on what a sanitized record is.
func TestErrorIngestStoresTheSanitizedRecord(t *testing.T) {
	machineID, post, read := errorIngestFixture(t)
	w := post([]errlog.Record{{
		TS: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Component: "bat-session", Code: "session.failed", Level: "error", Count: 2,
		Msg: "upload failed token=abc123secret for /home/example-user/x", Fingerprint: "0123456789abcdef",
		Context: map[string]any{
			"password": "opaque",
			"attempt":  3,
			"url":      "https://hub.example/v1?token=zzz999",
			"nested":   []any{map[string]any{"msg": "Bearer hidden-value", "api_key": "k"}, "plain"},
		},
	}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"inserted":1`) {
		t.Fatalf("ingest: %d %s", w.Code, w.Body)
	}
	want := `[{"ts":"2026-12-01T00:00:00Z","machine_id":"` + machineID + `","component":"bat-session","version":"","level":"error","code":"session.failed",` +
		`"msg":"upload failed [REDACTED] for /home/example-user/x","fingerprint":"0123456789abcdef","count":2,` +
		`"context":{"[REDACTED]":"[REDACTED]","attempt":3,"nested":[{"[REDACTED]":"[REDACTED]","msg":"[REDACTED]"},"plain"],"url":"https://hub.example/v1?[REDACTED]"}}]`
	if got := read(); got != want {
		t.Fatalf("stored record\n got %s\nwant %s", got, want)
	}
}

// A record that lacks a required field refuses the whole batch. A record that
// still reads as a secret after redaction is dropped and counted, and the rest
// of the batch is stored.
func TestErrorIngestRefusesAnInvalidRecordAndDropsAnUnsafeOne(t *testing.T) {
	_, post, read := errorIngestFixture(t)
	valid := func(change func(*errlog.Record)) errlog.Record {
		record := errlog.Record{TS: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Component: "bat-session", Code: "session.failed", Level: "error", Count: 1, Msg: "failed", Fingerprint: "0123456789abcdef"}
		change(&record)
		return record
	}
	for _, tc := range []struct {
		name    string
		change  func(*errlog.Record)
		problem string
	}{
		{"no timestamp", func(r *errlog.Record) { r.TS = time.Time{} }, "ts is required"},
		{"no component", func(r *errlog.Record) { r.Component = "" }, "component is required"},
		{"no code", func(r *errlog.Record) { r.Code = "" }, "code is required"},
		{"no fingerprint", func(r *errlog.Record) { r.Fingerprint = "" }, "fingerprint is required"},
		{"blank fingerprint", func(r *errlog.Record) { r.Fingerprint = " \t\u3000" }, "fingerprint is required"},
		{"long fingerprint", func(r *errlog.Record) { r.Fingerprint = strings.Repeat("x", errlog.MaxFingerprintBytes+1) }, "fingerprint must be 1 to 128 bytes"},
		{"an informational level", func(r *errlog.Record) { r.Level = "info" }, "level must be warn or error"},
		{"a count of zero", func(r *errlog.Record) { r.Count = 0 }, "count must be 1 to 1000000"},
		{"a count past the limit", func(r *errlog.Record) { r.Count = errlog.MaxCount + 1 }, "count must be 1 to 1000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := valid(tc.change)
			bad.Msg = "private message"
			bad.Context = map[string]any{"private key": "private value"}
			w := post([]errlog.Record{valid(func(*errlog.Record) {}), bad})
			// Match the entire response so no submitted field can leak in an extra key.
			want := model.APIError{Code: "INVALID_RECORD", Message: "Record 2: " + tc.problem + "."}
			body, err := json.Marshal(want)
			if err != nil || w.Code != http.StatusBadRequest || !bytes.Equal(bytes.TrimSpace(w.Body.Bytes()), body) {
				t.Errorf("got HTTP %d, want 400 with only %s", w.Code, body)
			}
		})
	}
	if got := read(); got != "[]" {
		t.Fatalf("a refused batch left records behind: %s", got)
	}

	// Redaction works one string at a time. The first record reads as a URL
	// with credentials once its keys are written in order; the second only in
	// the order the Hub stores fields, where code is followed by msg.
	w := post([]errlog.Record{
		valid(func(r *errlog.Record) { r.Msg, r.Version = "see https://example.invalid", "a@b" }),
		valid(func(r *errlog.Record) { r.Component, r.Code, r.Msg = "bat session", "x://y", "a@b" }),
		valid(func(r *errlog.Record) { r.Msg = "kept" }),
	})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"inserted":1`) || !strings.Contains(w.Body.String(), `"dropped":2`) {
		t.Fatalf("ingest: %d %s, want 1 inserted and 2 dropped", w.Code, w.Body)
	}
	if got := read(); !strings.Contains(got, `"msg":"kept"`) || strings.Contains(got, "example.invalid") || strings.Contains(got, "x://y") {
		t.Fatalf("stored records: %s", got)
	}
}

func TestErrorFlagOff(t *testing.T) {
	t.Setenv("ERROR_INGEST_ENABLED", "")
	mux, st := emptyMetricsFixture(t)
	defer st.Close()
	for _, route := range []struct{ method, path string }{{"POST", "/api/v1/machines/x/errors"}, {"GET", "/api/v1/errors"}, {"GET", "/api/v1/errors/top"}, {"GET", "/api/v1/errors/limits"}} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(route.method, route.path, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("flag: %d", w.Code)
		}
	}
}

func TestErrorReadTokenMissing(t *testing.T) {
	t.Setenv("ERROR_INGEST_ENABLED", "true")
	t.Setenv("ERROR_READ_TOKEN_FILE", filepath.Join(t.TempDir(), "missing"))
	mux, st := emptyMetricsFixture(t)
	defer st.Close()
	for _, path := range []string{"/api/v1/errors", "/api/v1/errors/top", "/api/v1/errors/limits"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer anything")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatalf("missing token file: %d", w.Code)
		}
	}
}

func TestErrorFingerprintIngest(t *testing.T) {
	_, post, read := errorIngestFixture(t)
	w := post([]errlog.Record{{TS: time.Now(), Component: "agent", Code: "sample", Level: "error", Count: 1, Fingerprint: strings.Repeat("a", 129)}})
	if w.Code != 400 || !strings.Contains(w.Body.String(), "INVALID_RECORD") {
		t.Errorf("invalid fingerprint status %d", w.Code)
	}
	if read() != "[]" {
		t.Fatal("stored invalid record")
	}
}

func TestErrorReadQueries(t *testing.T) {
	for _, route := range []struct {
		path, keys, valid, empty string
	}{
		{"/api/v1/errors", "since, component, machine, limit", "since=2026-01-01T00:00:00Z&component=agent&machine=sample-host-1&limit=2", "since=&component=&machine=&limit="},
		{"/api/v1/errors/top", "since", "since=2026-01-01T00:00:00Z", "since="},
		{"/api/v1/errors/limits", "since", "since=2026-01-01T00:00:00Z", "since="},
	} {
		t.Run(route.path, func(t *testing.T) {
			_, call := errorAPIFixture(t)
			if w := call("GET", route.path+"?wrong=1", "", nil); w.Code != http.StatusUnauthorized {
				t.Fatalf("unauthorized query returned %d", w.Code)
			}
			for _, query := range []string{route.valid, route.empty} {
				if w := call("GET", route.path+"?"+query, "read-credential", nil); w.Code != http.StatusOK {
					t.Errorf("%s returned %d", query, w.Code)
				}
			}
			check := func(query, code string) {
				t.Helper()
				w := call("GET", route.path+"?"+query, "read-credential", nil)
				var problem model.APIError
				if w.Code != http.StatusBadRequest || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != code ||
					code == "INVALID_QUERY" && problem.Message != "Use only these parameters, each at most once ("+route.keys+")." {
					t.Errorf("%s returned %d %q, want 400 %s for %s", query, w.Code, problem.Code, code, route.keys)
				}
			}
			check("wrong=1", "INVALID_QUERY")
			check("since=%zz", "INVALID_QUERY")
			check("since=bad", "INVALID_SINCE")
			for _, key := range strings.Split(route.keys, ", ") {
				check(key+"=&"+key+"=", "INVALID_QUERY")
			}
			if route.path == "/api/v1/errors" {
				check("limit=-1", "INVALID_LIMIT")
			} else {
				for _, query := range []string{"limit=-1", "component=", "machine="} {
					check(query, "INVALID_QUERY")
				}
			}
		})
	}
}

func TestErrorIngestOffResponses(t *testing.T) {
	m, call := errorAPIFixtureWithIngest(t, "false")
	bare := func(method, path, credential string) {
		t.Helper()
		w := call(method, path, credential, nil)
		if w.Code != http.StatusNotFound || w.Body.String() != "404 page not found\n" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("%s %s expected bare 404, got %d", method, path, w.Code)
		}
	}
	for _, credential := range []string{"", m.token, "read-credential"} {
		bare("POST", "/api/v1/machines/"+m.id+"/errors", credential)
	}
	for _, path := range []string{"/api/v1/errors", "/api/v1/errors/top", "/api/v1/errors/limits"} {
		bare("GET", path, "")
		bare("GET", path, m.token)
		w := call("GET", path+"?wrong=1", "read-credential", nil)
		var problem model.APIError
		if w.Code != http.StatusNotFound || json.Unmarshal(w.Body.Bytes(), &problem) != nil ||
			problem.Code != "ERROR_INGEST_DISABLED" || problem.Message != "Error records are off on this Hub." ||
			w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s expected ingest-off JSON, got %d %q", path, w.Code, problem.Code)
		}
	}
}

func TestCheckinErrorIngest(t *testing.T) {
	for _, enabled := range []string{"false", "true"} {
		t.Run(enabled, func(t *testing.T) {
			m, call := errorAPIFixtureWithIngest(t, enabled)
			body, err := json.Marshal(model.Checkin{
				SchemaVersion: model.SchemaVersion, SentAt: time.Now().UTC(), AgentVersion: "test",
				BootID: "test-boot", AgentSeq: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			w := call(http.MethodPost, "/v1/checkins", m.token, body)
			var response map[string]json.RawMessage
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil {
				t.Fatalf("check-in status %d", w.Code)
			}
			value, present := response["error_ingest"]
			if present != (enabled == "true") || present && string(value) != "true" {
				t.Errorf("error_ingest present = %t, value = %s", present, value)
			}
		})
	}
}
