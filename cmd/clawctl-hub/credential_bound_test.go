package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestObservationUploadBoundsCredentialEvidence(t *testing.T) {
	f := newJobsFixture(t, "example-machine")
	upload := func(want int, name string, cs ...model.Credential) {
		t.Helper()
		raw, err := json.Marshal(model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: time.Now().UTC(), Credentials: cs})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/observations:batch", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+f.machine.token)
		f.mux.ServeHTTP(rec, req)
		if rec.Code != want || (want == http.StatusBadRequest && !strings.Contains(rec.Body.String(), "invalid credential evidence")) {
			t.Fatalf("%s = %d %s, want %d", name, rec.Code, rec.Body.String(), want)
		}
	}
	cred := func(provider string) model.Credential {
		return model.Credential{Provider: provider, Status: model.CredConfigured}
	}
	oversized := cred("claude")
	oversized.Note = strings.Repeat("x", model.MaxCredentialBytes)
	upload(http.StatusBadRequest, "oversized credential", oversized)
	upload(http.StatusBadRequest, "provider named twice", cred("claude"), cred("claude"))
	upload(http.StatusNoContent, "one credential", cred("claude"))
	more := make([]model.Credential, model.MaxCredentialsPerBatch-1)
	for i := range more {
		more[i] = cred(fmt.Sprintf("provider-%d", i))
	}
	upload(http.StatusNoContent, "the device's last free provider slots", more...)
	upload(http.StatusBadRequest, "one provider more than a device keeps", cred("another"))
	upload(http.StatusNoContent, "a provider the device already has", cred("claude"))
}
