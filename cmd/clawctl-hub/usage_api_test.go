package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	usageAPIPath   = "/v1/usage/batches"
	usageAPIRecord = `{"window_start":"2026-12-29T07:00:00Z","model":"claude-opus-5-5","session_ref":"","input_uncached":100,"cache_read":40,"cache_write":10,"output":25}`
	usageAPIBody   = `{"schema":"usage-batch/v1","source":"claude-code-otel","batch_seq":42,"records":[` + usageAPIRecord + `]}`
)

func usageAPIFixture(t *testing.T, monitorOnly bool) (*http.ServeMux, string) {
	t.Helper()
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	id, ticket, err := st.CreateEnrollTokenFor("usage-device", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if monitorOnly {
		req := store.ExecutionPolicyRequest{
			MachineID: id, Mode: model.ExecutionMonitorOnly, Reason: "protect appliance", ExpectedRevision: 1,
			Audit: store.AuditEntry{AuthSubject: "local-user:admin", AuthMethod: operatorauth.AuthMethodLocalAPI,
				AuthCapability: "admin", AuthDecision: string(operatorauth.Authorized)},
		}
		preview, err := st.ManageExecutionPolicy(req, false)
		if err != nil {
			t.Fatal(err)
		}
		req.PreviewDigest, req.IdempotencyKey = preview.PreviewDigest, "usage-monitor"
		if _, err := st.ManageExecutionPolicy(req, true); err != nil {
			t.Fatal(err)
		}
	}
	_, token, err := st.RedeemEnrollToken(ticket, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: ticket, Hostname: "usage-device",
		OS: "linux", Arch: "amd64", UnixUser: "example-user", ExecutionPolicyV1: true, MonitorOnlySupported: true,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	(&hub{store: st}).machineAndPublicRoutes(mux)
	return mux, token
}

func postUsage(mux *http.ServeMux, token string, body io.Reader) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, usageAPIPath, body)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestUsageBatchReceipt(t *testing.T) {
	mux, token := usageAPIFixture(t, false)
	want := model.UsageBatchReceipt{BatchSeq: 42, Records: 1, ReceivedAt: "2026-12-29T12:00:00Z"}
	padded := usageAPIBody + strings.Repeat(" ", (256<<10)-len(usageAPIBody))
	for _, tc := range []struct {
		body   string
		status int
		replay string
	}{
		{usageAPIBody, 201, ""},
		{usageAPIBody, 200, "true"},
		{strings.ReplaceAll(usageAPIBody, ",", ",\n  "), 200, "true"},
		{padded, 200, "true"},
	} {
		w := postUsage(mux, token, strings.NewReader(tc.body))
		var got model.UsageBatchReceipt
		if w.Code != tc.status || w.Header().Get("Idempotency-Replayed") != tc.replay ||
			json.Unmarshal(w.Body.Bytes(), &got) != nil || got != want {
			t.Fatalf("status = %d, replay = %q, body = %s", w.Code, w.Header().Get("Idempotency-Replayed"), w.Body)
		}
	}
	conflict := strings.Replace(usageAPIBody, `"output":25`, `"output":26`, 1)
	w := postUsage(mux, token, strings.NewReader(conflict))
	assertAPIError(t, w, 409, "DIGEST_CONFLICT")
	if w.Header().Get("Idempotency-Replayed") != "" {
		t.Error("conflict marked as replay")
	}
}

func TestUsageBatchMachineAuth(t *testing.T) {
	mux, _ := usageAPIFixture(t, false)
	pattern := "POST " + usageAPIPath
	if nonOperatorRoutePolicies[pattern].Class != nonOperatorAgent {
		t.Fatal("missing machine route policy")
	}
	if _, found := operatorRoutePolicies[pattern]; found {
		t.Fatal("usage route exposed on operator plane")
	}
	assertAPIError(t, postUsage(mux, "", strings.NewReader(usageAPIBody)), 401, model.ErrUnauthorized)
}

func TestUsageBatchRefusals(t *testing.T) {
	mux, token := usageAPIFixture(t, false)
	replace := func(old, value string) string { return strings.Replace(usageAPIBody, old, value, 1) }
	const size = "Send at most 500 records and 256 KiB in one batch."
	const strict = "Send one usage-batch/v1 JSON object."
	const schema = "Send schema usage-batch/v1 with source claude-code-otel."
	for _, tc := range []struct {
		name, body    string
		status        int
		code, message string
	}{
		{"byte limit", usageAPIBody + strings.Repeat(" ", (256<<10)+1-len(usageAPIBody)), 413, "BATCH_TOO_LARGE", size},
		{"record limit", replace(usageAPIRecord, strings.Repeat(usageAPIRecord+",", 500)+usageAPIRecord), 413, "BATCH_TOO_LARGE", size},
		{"unknown", replace(`"model":`, `"unknown":0,"model":`), 400, "BAD_REQUEST", strict},
		{"duplicate", replace(`"output":25`, `"output":1,"output":25`), 400, "BAD_REQUEST", strict},
		{"trailing", usageAPIBody + " {}", 400, "BAD_REQUEST", strict},
		{"null", "null", 400, "BAD_REQUEST", strict},
		{"sequence", replace(`"batch_seq":42`, `"batch_seq":0`), 400, "BAD_REQUEST", "Set batch_seq to a positive integer."},
		{"schema", replace("usage-batch/v1", "unknown"), 400, "SCHEMA_UNSUPPORTED", schema},
		{"source", replace("claude-code-otel", "unknown"), 400, "SCHEMA_UNSUPPORTED", schema},
		{"empty", replace(usageAPIRecord, ""), 400, "WINDOW_INVALID", "Send at least one record."},
		{"model", replace("claude-opus-5-5", "untrusted-model"), 400, "WINDOW_INVALID", "records[0]: model must be a Claude model identifier or other."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := postUsage(mux, token, strings.NewReader(tc.body))
			assertAPIError(t, w, tc.status, tc.code)
			var got model.APIError
			if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Message != tc.message || strings.Contains(w.Body.String(), "untrusted-model") {
				t.Errorf("unexpected error: %s", w.Body)
			}
		})
	}
	w := postUsage(mux, token, iotest.ErrReader(errors.New("read failed")))
	assertAPIError(t, w, 400, "BAD_REQUEST")
	var got model.APIError
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Message != jsonReadMessage {
		t.Errorf("unexpected read error: %s", w.Body)
	}
}

func TestUsageBatchMonitorOnly(t *testing.T) {
	mux, token := usageAPIFixture(t, true)
	assertAPIError(t, requestJobAPI(t, mux, "GET", "/v1/jobs/next", token, nil), 403, "MACHINE_EXECUTION_BLOCKED")
	w := postUsage(mux, token, strings.NewReader(usageAPIBody))
	if w.Code != 201 {
		t.Fatalf("monitor-only upload = %d, %s", w.Code, w.Body)
	}
}
