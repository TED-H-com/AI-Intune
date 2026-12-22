package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
)

func TestErrorAPI(t *testing.T) {
	t.Setenv("ERROR_INGEST_ENABLED", "true")
	file := filepath.Join(t.TempDir(), "read-token")
	if e := os.WriteFile(file, []byte("read-credential\n"), 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("ERROR_READ_TOKEN_FILE", file)
	mux, st := emptyMetricsFixture(t)
	defer st.Close()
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
	w = call("GET", "/api/v1/errors/top", "read-credential", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"count":3`) {
		t.Fatalf("top: %d %s", w.Code, w.Body)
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
	for _, query := range []string{"?limit=0", "?limit=1001", "?since=bad"} {
		if w := call("GET", "/api/v1/errors"+query, "read-credential", nil); w.Code != 400 {
			t.Fatalf("query: %d", w.Code)
		}
	}
}

// errorIngestFixture is a Hub with error ingest on and one enrolled machine.
// post sends a batch as that machine; read returns what the Hub stored.
func errorIngestFixture(t *testing.T) (machineID string, post func([]errlog.Record) *httptest.ResponseRecorder, read func() string) {
	t.Helper()
	t.Setenv("ERROR_INGEST_ENABLED", "true")
	file := filepath.Join(t.TempDir(), "read-token")
	if err := os.WriteFile(file, []byte("read-credential\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ERROR_READ_TOKEN_FILE", file)
	mux, st := emptyMetricsFixture(t)
	t.Cleanup(func() { st.Close() })
	m := enrollViaHTTP(t, mux, st, "error-machine")
	call := func(method, path, token string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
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
	for name, change := range map[string]func(*errlog.Record){
		"no timestamp":           func(r *errlog.Record) { r.TS = time.Time{} },
		"no component":           func(r *errlog.Record) { r.Component = "" },
		"no code":                func(r *errlog.Record) { r.Code = "" },
		"no fingerprint":         func(r *errlog.Record) { r.Fingerprint = "" },
		"an informational level": func(r *errlog.Record) { r.Level = "info" },
		"a count of zero":        func(r *errlog.Record) { r.Count = 0 },
		"a count past the limit": func(r *errlog.Record) { r.Count = errlog.MaxCount + 1 },
	} {
		w := post([]errlog.Record{valid(func(*errlog.Record) {}), valid(change)})
		if w.Code != 400 || !strings.Contains(w.Body.String(), "INVALID_RECORD") {
			t.Errorf("%s: %d %s, want 400 INVALID_RECORD", name, w.Code, w.Body)
		}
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
	for _, route := range []struct{ method, path string }{{"POST", "/api/v1/machines/x/errors"}, {"GET", "/api/v1/errors"}, {"GET", "/api/v1/errors/top"}} {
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
	for _, path := range []string{"/api/v1/errors", "/api/v1/errors/top"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Authorization", "Bearer anything")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatalf("missing token file: %d", w.Code)
		}
	}
}
