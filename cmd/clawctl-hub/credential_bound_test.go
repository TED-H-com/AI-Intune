package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestObservationUploadRefusesOversizedCredential(t *testing.T) {
	f := newJobsFixture(t, "example-machine")
	b := model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: time.Now().UTC(),
		Credentials: []model.Credential{{Provider: "claude", Status: model.CredConfigured,
			Note: strings.Repeat("x", model.MaxCredentialBytes)}}}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/observations:batch", bytes.NewReader(raw))
	req.Header.Set("Authorization", "Bearer "+f.machine.token)
	f.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid credential evidence") {
		t.Fatalf("oversized credential = %d %s", rec.Code, rec.Body.String())
	}
	b.Credentials[0].Note = "permission_denied"
	raw, err = json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	post(t, f.mux, "/v1/observations:batch", f.machine.token, raw, http.StatusNoContent)
}
