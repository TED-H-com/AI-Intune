package main

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

const errorTestFP = "component/%?#測試"
const cursorAPIMessage = "This cursor is not valid for these filters. Remove cursor to start from the first page."
const cursorCLIMessage = "This cursor is not valid for these filters. Run the command again without --cursor."

func errorReportFixture(t *testing.T, enabled bool) jobsFixture {
	t.Helper()
	f := newJobsFixture(t, "sample-host-1")
	s := operator.New(f.store)
	s.SetErrorIngestEnabled(enabled)
	h := &hub{store: f.store, operatorService: s, retention: store.DefaultRetention()}
	h.operatorRoutes(f.mux)
	var records []errlog.Record
	now := time.Now().UTC().Truncate(time.Hour)
	for i := range errlog.MaxMachineRecordsPerHour + 1 {
		records = append(records, errlog.Record{
			TS: now.Add(time.Duration(i)), MachineID: f.machine.id, Component: "agent", Fingerprint: errorTestFP,
			Msg: "first\nsecond\u202e\x1b", Code: "sample.failure", Version: "v1", Level: "error", Count: 3,
			Context: map[string]any{"a\x1b": "b\u202e"},
		})
	}
	if result, err := f.store.InsertErrors(t.Context(), records); err != nil || result.Limited != 1 {
		t.Fatalf("seed %v %v", result, err)
	}
	return f
}

func TestErrorReportAPI(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		f := errorReportFixture(t, enabled)
		for _, path := range []string{"summary", "devices", "limits", "records?fingerprint=" + url.QueryEscape(errorTestFP)} {
			rec := reportGet(t, f, "/v1/operator/error-records/"+path)
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("%s status %d missing no-store", path, rec.Code)
			}
			if !enabled {
				var msg model.APIError
				if rec.Code != 404 || json.Unmarshal(rec.Body.Bytes(), &msg) != nil || msg.Code != "error_records_off" ||
					msg.Message != "Error records are off on this Hub. Set ERROR_INGEST_ENABLED=1 in the Hub's environment and restart the Hub. Devices send records they kept while error records were off at their next check-in." {
					t.Errorf("%s off %d %q", path, rec.Code, msg.Code)
				}
				continue
			}
			var result struct {
				Rows []json.RawMessage `json:"rows"`
			}
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || len(result.Rows) == 0 {
				t.Errorf("%s status %d rows %d", path, rec.Code, len(result.Rows))
				continue
			}
			if strings.ContainsAny(rec.Body.String(), "\x1b\u202e") || strings.Contains(rec.Body.String(), `\u001b`) {
				t.Error("unsafe response")
			}
			if strings.HasPrefix(path, "records") {
				var page operator.ErrorRecords
				if json.Unmarshal(rec.Body.Bytes(), &page) != nil || page.Fingerprint.Text != errorTestFP || page.NextCursor == "" || len(page.Rows) != 50 {
					t.Fatal("records page")
				}
				if changed := reportGet(t, f, "/v1/operator/error-records/"+path+"&since=7d&cursor="+page.NextCursor); changed.Code != 400 {
					t.Error("cursor accepted a different window")
				}
				rec = reportGet(t, f, "/v1/operator/error-records/"+path+"&cursor="+page.NextCursor)
				var next operator.ErrorRecords
				if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &next) != nil || len(next.Rows) != 50 || !next.Rows[0].TS.Before(page.Rows[49].TS) {
					t.Error("bad continuation")
				}
			}
		}
	}
}

func TestErrorReportAuthorization(t *testing.T) {
	f := errorReportFixture(t, true)
	for _, path := range []string{"summary", "devices", "limits", "records?fingerprint=x"} {
		for _, auth := range []string{"", "Bearer " + f.machine.token} {
			b := newOperatorBoundary(f.mux, &boundaryAuthorizer{}, f.store, operatorRoutePolicies, testOperatorAuthority)
			r := newBoundaryRequest(http.MethodGet, "/v1/operator/error-records/"+path, nil)
			if auth != "" {
				r.Header.Set("Authorization", auth)
			}
			w := httptest.NewRecorder()
			b.ServeHTTP(w, r)
			if w.Code != 401 && w.Code != 403 {
				t.Errorf("unauthorized %s got %d", path, w.Code)
			}
		}
	}
	longFP := strings.Repeat("é", errlog.MaxFingerprintBytes/2) + "x"
	for path, want := range map[string]string{
		"records":                 "Set fingerprint to list records.",
		"records?fingerprint=%20": "Set fingerprint to list records.",
		"records?fingerprint=" + url.QueryEscape(longFP): "Set fingerprint to at most 128 bytes.",
		"records?fingerprint=x&cursor=invalid":           cursorAPIMessage,
		"devices?since=90d":                              "Set since to 24h, 7d or 30d.",
		"limits?component=agent":                         "Invalid error report filters.",
		"summary?machine=a&machine=b":                    "Invalid error report filters.",
	} {
		var msg model.APIError
		rec := reportGet(t, f, "/v1/operator/error-records/"+path)
		if rec.Code != 400 || rec.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(rec.Body.Bytes(), &msg) != nil || msg.Code != "BAD_REQUEST" || msg.Message != want {
			t.Errorf("invalid %s got %d %q", path, rec.Code, msg.Message)
		}
	}
}

func TestErrorReportCursorRefusals(t *testing.T) {
	issued := time.Now().UTC().Truncate(time.Second)
	now := issued
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := jobsFixture{store: st, mux: http.NewServeMux()}
	service := operator.New(st)
	service.SetErrorIngestEnabled(true)
	h := &hub{store: st, operatorService: service}
	h.machineAndPublicRoutes(f.mux)
	h.operatorRoutes(f.mux)
	ui, err := web.New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	ui.SetOperatorService(service)
	ui.Routes(f.mux)
	m := enrollViaHTTP(t, f.mux, st, "sample-agent")
	var batch []errlog.Record
	for i := range store.ErrorPageSize + 1 {
		batch = append(batch, errlog.Record{TS: now.Add(time.Duration(i)), Component: "agent", Code: "sample.failure", Level: "error", Fingerprint: errorTestFP, Count: 1})
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	post(t, f.mux, "/api/v1/machines/"+m.id+"/errors", m.token, raw, http.StatusOK)
	const records = "/v1/operator/error-records/records?"
	query := "fingerprint=" + url.QueryEscape(errorTestFP)
	first := reportGet(t, f, records+query)
	var page operator.ErrorRecords
	if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &page) != nil || page.NextCursor == "" {
		t.Fatal("missing continuation after upload")
	}
	now = issued.Add(30 * 24 * time.Hour)
	if next := reportGet(t, f, records+query+"&cursor="+page.NextCursor); next.Code != http.StatusOK {
		t.Fatalf("cursor refused at exactly 30 days: %d", next.Code)
	}
	base, deps := reportCLIServer(t, f)
	for _, tc := range []struct {
		name, since, cursor string
		age                 time.Duration
	}{
		{"empty", "24h", "", 0},
		{"undecodable", "24h", "!", 0},
		{"invalid JSON", "24h", "bad", 0},
		{"mismatched", "7d", page.NextCursor, 0},
		{"expired", "24h", page.NextCursor, 30*24*time.Hour + time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now = issued.Add(tc.age)
			filters := query + "&since=" + tc.since
			raw := filters + "&cursor=" + url.QueryEscape(tc.cursor)
			rec := reportGet(t, f, records+raw)
			var msg model.APIError
			if rec.Code != 400 || json.Unmarshal(rec.Body.Bytes(), &msg) != nil || msg.Code != "BAD_REQUEST" || msg.Message != cursorAPIMessage {
				t.Errorf("API got %d %q, want cursor instruction", rec.Code, msg.Message)
			}
			var out strings.Builder
			args := []string{"show", "--hub-url", base, "--fingerprint", errorTestFP, "--since", tc.since, "--cursor", tc.cursor}
			if err := runErrorReportCommandWithDeps(t.Context(), args, &out, &out, deps); err == nil || err.Error() != cursorCLIMessage || out.Len() != 0 {
				t.Errorf("CLI got %v and %d output bytes, want cursor instruction", err, out.Len())
			}
			for lang, want := range map[string]string{
				"en":    "This page link is not valid for these filters. Start from the first page.",
				"zh-TW": "這個分頁連結不適用於目前的篩選條件。請從第一頁開始。",
			} {
				req := grantedOperatorRequest(httptest.NewRequest("GET", "/reports/errors/records?"+raw, nil), false, false)
				req.Header.Set("Accept-Language", lang)
				w := httptest.NewRecorder()
				f.mux.ServeHTTP(w, req)
				_, rest, _ := strings.Cut(html.UnescapeString(w.Body.String()), `<div class="panel">`)
				panel, _, ok := strings.Cut(rest, "</div>")
				if w.Code != 400 || !ok || !strings.Contains(panel, want) || !strings.Contains(panel, `href="/reports/errors/records?`+filters+`"`) {
					t.Errorf("%s got %d, want cursor instruction and first page", lang, w.Code)
				}
			}
		})
	}
}

func TestErrorReportViewServiceCredential(t *testing.T) {
	f := errorReportFixture(t, true)
	actor, err := f.store.CreateFirstAdmin("sample-admin", "a sufficiently long password")
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{"/v1/operator/error-records/summary", "/v1/operator/error-records/devices", "/v1/operator/error-records/limits", "/v1/operator/error-records/records"}
	var allowlist []string
	for _, path := range paths {
		allowlist = append(allowlist, "GET "+path)
	}
	_, credential, err := f.store.CreateServiceToken(store.ServiceToken{Name: "sample-reader", Scope: "view", ExpiresAt: time.Now().Add(time.Hour), Allowlist: allowlist}, actor.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	b := newOperatorBoundary(f.mux, &boundaryAuthorizer{}, f.store, operatorRoutePolicies, testOperatorAuthority)
	for _, path := range paths {
		if strings.HasSuffix(path, "/records") {
			path += "?fingerprint=" + url.QueryEscape(errorTestFP)
		}
		req := newBoundaryRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+credential)
		rec := httptest.NewRecorder()
		b.ServeHTTP(rec, req)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s status %d", path, rec.Code)
		}
	}
}

func TestErrorReportAPIBounds(t *testing.T) {
	f := errorReportFixture(t, true)
	unsafe := "a\x1b\u202eb" + strings.Repeat("測", 4000)
	var nested any = "too deep"
	for range 100 {
		nested = map[string]any{"child": nested}
	}
	r := errlog.Record{
		MachineID: "sample-host-2", TS: time.Now().UTC(), Count: 1, Fingerprint: "sample-large",
		Component: unsafe, Version: unsafe, Msg: "message\n" + unsafe, Code: unsafe, Level: unsafe,
		Context: map[string]any{"key\x1b": unsafe, "nested": nested},
	}
	if _, err := f.store.InsertErrors(t.Context(), []errlog.Record{r}); err != nil {
		t.Fatal(err)
	}
	rec := reportGet(t, f, "/v1/operator/error-records/records?fingerprint=sample-large")
	var page operator.ErrorRecords
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &page) != nil || len(page.Rows) != 1 {
		t.Fatal("missing record", rec.Code)
	}
	row := page.Rows[0]
	if row.Device.State != operator.ErrorDeviceUnknown || row.Device.Name.Text != r.MachineID ||
		!row.ContextTruncated || !operator.ValidErrorContext(row.Context) || strings.Contains(string(row.Context), "too deep") {
		t.Fatal("invalid device or context")
	}
	for _, v := range []operator.EvidenceText{row.Component, row.Version, row.Level, row.Code, row.Message} {
		if !v.Truncated || len(v.Text) > v.MaxBytes || strings.ContainsAny(v.Text, "\x1b\u202e") {
			t.Error("unsafe record text")
		}
	}
}

func TestErrorReportOpenAPI(t *testing.T) {
	f := errorReportFixture(t, true)
	doc := readOperatorOpenAPIDocument(t)
	validator := openAPIValidator{root: doc}
	for _, section := range []string{"summary", "devices", "limits", "records"} {
		path := "/v1/operator/error-records/" + section
		op := openAPIDocumentOperation(t, doc, "GET "+path)
		schema := openAPIDocumentSuccessSchema(t, op, "200")
		if section == "records" {
			path += "?fingerprint=" + url.QueryEscape(errorTestFP)
		}
		rec := reportGet(t, f, path)
		if problems := validator.validate("$", schema, decodeOpenAPIJSON(t, rec.Body.Bytes()), true); len(problems) != 0 {
			t.Errorf("%s response %s", section, strings.Join(problems, "\n"))
		}
	}
}

func TestErrorReportLegacy(t *testing.T) {
	f := errorReportFixture(t, true)
	for _, c := range []string{"a", "b", "c"} {
		r := errlog.Record{MachineID: "sample-legacy", TS: time.Now(), Component: "agent", Msg: "hidden preview", Fingerprint: strings.Repeat("!", (200<<10)-1) + c, Count: 7}
		if _, err := f.store.InsertErrors(t.Context(), []errlog.Record{r}); err != nil {
			t.Fatal(err)
		}
	}
	rec := reportGet(t, f, "/v1/operator/error-records/summary?machine=sample-legacy")
	t.Logf("three legacy rows: %d bytes", rec.Body.Len())
	var data struct{ Rows []map[string]any }
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &data) != nil || len(data.Rows) != 3 || rec.Body.Len() >= 64<<10 {
		t.Errorf("summary status %d rows %d bytes %d", rec.Code, len(data.Rows), rec.Body.Len())
	}
	for _, row := range data.Rows {
		if row["fingerprint_too_long"] != true || row["occurrences"] != float64(7) {
			t.Error("missing marker or counts")
		}
		for _, key := range []string{"records_url", "component", "message", "level", "code"} {
			if _, ok := row[key]; ok {
				t.Error("unexpected", key)
			}
		}
	}
	base, deps := reportCLIServer(t, f)
	var out strings.Builder
	if err := runErrorReportCommandWithDeps(t.Context(), []string{"top", "--machine", "sample-legacy", "--hub-url", base}, &out, &out, deps); err != nil || strings.Count(out.String(), strings.Repeat("!", 128)) != 3 || strings.Contains(out.String(), "hidden preview") || strings.Contains(out.String(), "--fingerprint") {
		t.Error("legacy CLI", err)
	}
}

func TestErrorReportOversizeQuery(t *testing.T) {
	f := errorReportFixture(t, true)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	rec := reportGet(t, f, "/v1/operator/error-records/records?fingerprint="+strings.Repeat("a", 129))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "BAD_REQUEST") {
		t.Errorf("closed reader status %d", rec.Code)
	}
}

func TestErrorReportUnavailable(t *testing.T) {
	f := errorReportFixture(t, true)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	rec := reportGet(t, f, "/v1/operator/error-records/summary")
	var response model.APIError
	if rec.Code != 503 || json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.Code != "error_records_unavailable" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unavailable response", rec.Code)
	}
	base, deps := reportCLIServer(t, f)
	var out strings.Builder
	err := runErrorReportCommandWithDeps(t.Context(), []string{"top", "--hub-url", base}, &out, &out, deps)
	if err == nil || err.Error() != "Error records request failed (HTTP 503)." || out.Len() != 0 {
		t.Fatal("CLI unavailable", err)
	}
}

func TestErrorReportBusyAPIAndCLI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		writeOperatorErrorReport(w, nil, store.ErrErrorReadBusy)
	}))
	defer server.Close()
	rec := httptest.NewRecorder()
	writeOperatorErrorReport(rec, nil, store.ErrErrorReadBusy)
	var response model.APIError
	if rec.Code != 503 || json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.Code != "error_records_unavailable" {
		t.Fatal("busy API", rec.Code)
	}
	base, deps := machineHTTPTestDeps(t, server)
	var out strings.Builder
	err := runErrorReportCommandWithDeps(t.Context(), []string{"top", "--hub-url", base}, &out, &out, deps)
	if err == nil || err.Error() != "Error records request failed (HTTP 503)." || out.Len() != 0 {
		t.Fatal("busy CLI", err)
	}
}
