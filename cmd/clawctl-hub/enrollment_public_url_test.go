package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestOperatorEnrollmentTokensOnlyForPublicURLsAgentsAccept(t *testing.T) {
	for _, tc := range []struct {
		base  string
		issue bool
	}{
		{"http://127.0.0.1:8787", true},
		{"http://[::1]:8787", true},
		{"https://hub.example.com", true},
		{"http://localhost:8787", false},
		{"http://127.0.0.2:8787", false},
		{"https://203.0.113.1", false},
	} {
		t.Run(tc.base, func(t *testing.T) {
			f := newJobsFixture(t, "cnode-operator")
			(&hub{store: f.store, artifactsDir: f.artifactsDir, publicURL: tc.base}).operatorRoutes(f.mux)
			preview := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/enrollment-tokens/preview", "",
				`{"display_name":"trial-host","ttl_seconds":3600}`)
			countTokens := func() (n int) {
				t.Helper()
				if err := f.store.DB().QueryRow(`SELECT COUNT(*) FROM enrollment_tokens`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			before := countTokens()
			if !tc.issue {
				assertEnrollmentUnavailable(t, preview, tc.base)
				create := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/enrollment-tokens", "trial-host-create",
					`{"display_name":"trial-host","ttl_seconds":3600,"preview_digest":"sha256:00","reason":"trial"}`)
				assertEnrollmentUnavailable(t, create, tc.base)
				if after := countTokens(); after != before {
					t.Fatalf("enrollment tokens %d -> %d after refusal", before, after)
				}
				return
			}
			if preview.Code != http.StatusOK {
				t.Fatalf("preview status=%d body=%s", preview.Code, preview.Body.String())
			}
			var impact store.OperatorEnrollTokenPreviewResult
			if err := json.Unmarshal(preview.Body.Bytes(), &impact); err != nil {
				t.Fatal(err)
			}
			create := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/enrollment-tokens", "trial-host-create",
				fmt.Sprintf(`{"display_name":"trial-host","ttl_seconds":3600,"preview_digest":%q,"reason":"trial"}`, impact.PreviewDigest))
			if create.Code != http.StatusCreated || countTokens() != before+1 {
				t.Fatalf("create status=%d body=%s", create.Code, create.Body.String())
			}
		})
	}
}

func assertEnrollmentUnavailable(t *testing.T, rec *httptest.ResponseRecorder, base string) {
	t.Helper()
	assertAPIError(t, rec, http.StatusConflict, "ENROLLMENT_UNAVAILABLE")
	if !strings.Contains(rec.Body.String(), "CLAWCTL_PUBLIC_URL="+base+".") {
		t.Fatalf("refusal does not name CLAWCTL_PUBLIC_URL=%s: %s", base, rec.Body.String())
	}
}
