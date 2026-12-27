package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

func TestAgentJSONErrors(t *testing.T) {
	f := newJobsFixture(t, "Dune")
	for _, tc := range []struct{ path, body, want string }{
		{"/v1/enrollments", `{"schema_version":"x"}`, "Set schema_version to a whole number."},
		{"/v1/enrollments", `{"monitor_only_supported":1}`, "Set monitor_only_supported to true or false."},
		{"/v1/enrollments", `{"schema_version":`, "Send the request body as one valid JSON object."},
		{"/v1/enrollments", `[]`, "Send the request body as one valid JSON object."},
		{"/v1/enrollments", `null`, "Send the request body as one valid JSON object."},
		{"/v1/observations:batch", ` null `, "Send the request body as one valid JSON object."},
		{"/v1/observations:batch", `{"resources":1}`, "Set resources to an object."},
		{"/v1/observations:batch", `{"resources":{"load_1m":"x"}}`, "Set resources.load_1m to a number."},
		{"/v1/jobs/sample/events", `{"seq":"x"}`, "Set seq to a whole number."},
	} {
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+f.machine.token)
		rec := httptest.NewRecorder()
		f.mux.ServeHTTP(rec, req)
		assertAPIError(t, rec, 400, "BAD_REQUEST")
		var refusal model.APIError
		if json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Message != tc.want {
			t.Errorf("%s: got %q, want %q", tc.path, refusal.Message, tc.want)
		}
		for _, leak := range []string{"json:", "int64", "unmarshal"} {
			if strings.Contains(rec.Body.String(), leak) {
				t.Errorf("%s: response contains %q", tc.path, leak)
			}
		}
	}
}

func TestAPIRequestReadErrors(t *testing.T) {
	f := findingsHub(t)
	for _, path := range []string{"/v1/operator/findings/decision-preview", "/v1/enrollments", "/v1/jobs/sample/events"} {
		req := httptest.NewRequest("POST", path, nil)
		req.Header.Set("Content-Type", "application/json")
		req.Body = io.NopCloser(iotest.ErrReader(errors.New("read failed")))
		if strings.HasPrefix(path, "/v1/operator/") {
			req = verifiedOperatorRequest(req, operatorauth.Admin)
		} else {
			req.Header.Set("Authorization", "Bearer "+f.machine.token)
		}
		rec := httptest.NewRecorder()
		f.mux.ServeHTTP(rec, req)
		assertAPIError(t, rec, 400, "BAD_REQUEST")
		var refusal model.APIError
		if json.Unmarshal(rec.Body.Bytes(), &refusal) != nil || refusal.Message != "The request body could not be read. Send the request again." {
			t.Errorf("%s: unexpected refusal %q", path, refusal.Message)
		}
	}
}
