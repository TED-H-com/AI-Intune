package main

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/artifact/standardfixture"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

var defaultProfileFixtureVersions = map[string]string{
	"claude-code": "2.0.10", "codex": "0.155.1", "grok": "1.0.40", "antigravity": "1.2.14", "bat-server": "3.2.10",
}

func TestOperatorDefaultProfilesPreviewAndApplyOverJSON(t *testing.T) {
	f := newJobsFixture(t, "default-profile-api")
	(&hub{store: f.store, artifactsDir: f.artifactsDir}).operatorRoutes(f.mux)
	if err := os.MkdirAll(f.artifactsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, version := range defaultProfileFixtureVersions {
		standardfixture.Write(t, f.artifactsDir, name, version)
	}

	strict := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/machine-profiles/default-preview", "", `{"profile":"x"}`)
	assertAPIError(t, strict, http.StatusBadRequest, "BAD_REQUEST")
	previewed := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/machine-profiles/default-preview", "", `{}`)
	var preview operator.DefaultProfilePreviewResult
	if previewed.Code != http.StatusOK || previewed.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(previewed.Body.Bytes(), &preview) != nil || len(preview.Profiles) != 3 || len(preview.Packages) != 5 {
		t.Fatalf("preview status=%d body=%s", previewed.Code, previewed.Body.String())
	}

	body := func(confirm, digest string) string {
		raw, _ := json.Marshal(map[string]string{
			"confirm_profile_set": confirm, "preview_digest": digest, "reason": "pin the default AI CLIs",
		})
		return string(raw)
	}
	missingField := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/machine-profiles/defaults",
		"default-profile-api-missing", `{"confirm_profile_set":"default-ai-clis","reason":"x"}`)
	assertAPIError(t, missingField, http.StatusBadRequest, "BAD_REQUEST")
	noKey := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/machine-profiles/defaults", "",
		body(operator.DefaultProfileSetID, preview.PreviewDigest))
	assertAPIError(t, noKey, http.StatusBadRequest, store.OperatorCodeIdempotencyKeyRequired)
	stale := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/machine-profiles/defaults",
		"default-profile-api-stale", body(operator.DefaultProfileSetID, "sha256:"+fixedHex('0')))
	assertAPIError(t, stale, http.StatusPreconditionFailed, store.OperatorCodeMachineProfilePreviewStale)
	if profiles, err := f.store.MachineProfiles(); err != nil || len(profiles) != 0 {
		t.Fatalf("rejected requests published profiles=%d err=%v", len(profiles), err)
	}

	applied := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/machine-profiles/defaults",
		"default-profile-api", body(operator.DefaultProfileSetID, preview.PreviewDigest))
	var result operator.DefaultProfileApplyResult
	if applied.Code != http.StatusCreated || applied.Header().Get("Idempotency-Replayed") != "" ||
		json.Unmarshal(applied.Body.Bytes(), &result) != nil || len(result.Profiles) != 3 || len(result.Packages) != 5 {
		t.Fatalf("apply status=%d headers=%v body=%s", applied.Code, applied.Header(), applied.Body.String())
	}
	replay := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/machine-profiles/defaults",
		"default-profile-api", body(operator.DefaultProfileSetID, preview.PreviewDigest))
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay status=%d headers=%v body=%s", replay.Code, replay.Header(), replay.Body.String())
	}
	rerun := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/machine-profiles/defaults",
		"default-profile-api-rerun", body(operator.DefaultProfileSetID, preview.PreviewDigest))
	if rerun.Code != http.StatusOK || rerun.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("rerun status=%d headers=%v body=%s", rerun.Code, rerun.Header(), rerun.Body.String())
	}

	listed := operatorRequest(t, f.mux, http.MethodGet,
		"/v1/operator/machine-profiles?profile_id=default-ai-clis-windows&limit=1", "", "")
	var profiles operator.MachineProfileListResult
	if listed.Code != http.StatusOK || json.Unmarshal(listed.Body.Bytes(), &profiles) != nil || len(profiles.Items) != 1 {
		t.Fatalf("list status=%d body=%s", listed.Code, listed.Body.String())
	}
	var refs []string
	for _, ref := range profiles.Items[0].Profile.Packages {
		refs = append(refs, ref.PackageID+"@"+ref.Version)
	}
	if want := []string{"antigravity@1.2.14", "claude-code@2.0.10", "codex@0.155.1", "grok@1.0.40"}; !slices.Equal(refs, want) {
		t.Fatalf("windows profile=%v, want %v", refs, want)
	}
	var transportAudit int
	if err := f.store.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action=? AND subject=? AND outcome='failed'`,
		store.AuditMachineProfile, operator.DefaultProfileSetID).Scan(&transportAudit); err != nil || transportAudit != 3 {
		t.Fatalf("failed default profile audit rows=%d err=%v", transportAudit, err)
	}
}

func fixedHex(c byte) string {
	raw := make([]byte, 64)
	for i := range raw {
		raw[i] = c
	}
	return string(raw)
}
