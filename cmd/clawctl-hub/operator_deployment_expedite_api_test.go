package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Skipping the Stable wait has its own preview and apply routes. Its
// preview adds the expedite block and digests differently from a plain
// create; its apply refuses what the gate refuses and audits every refusal,
// transport ones included, as deployment-expedite, never as a create.
func TestOperatorDeploymentExpediteRoutesAreTheirOwnAuditedAction(t *testing.T) {
	f, record, _, _ := operatorDeploymentCreateFixture(t, 1)
	if err := f.store.SetMachineChannel(f.machine.id, "stable"); err != nil {
		t.Fatal(err)
	}
	plan := func(channel string) string {
		return fmt.Sprintf(`{"channel":%q,"version":%q,"artifact_sha256":%q,"batch_size":1,"execution_timeout_seconds":600,"irreversible":false}`,
			channel, record.Version, record.SHA256)
	}

	assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/expedite-preview", "", plan("canary")),
		http.StatusBadRequest, "BAD_DEPLOYMENT_REQUEST")
	assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/expedite-preview?x=1", "", plan("stable")),
		http.StatusBadRequest, "BAD_REQUEST")

	plainRec := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/preview", "", plan("stable"))
	var plain operator.DeploymentCreatePreviewResult
	if err := json.Unmarshal(plainRec.Body.Bytes(), &plain); err != nil || plainRec.Code != http.StatusOK || plain.Expedite != nil {
		t.Fatalf("plain stable preview=%d %s err=%v", plainRec.Code, plainRec.Body.String(), err)
	}
	previewRec := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/expedite-preview", "", plan("stable"))
	if previewRec.Code != http.StatusOK || previewRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expedite preview=%d headers=%v body=%s", previewRec.Code, previewRec.Header(), previewRec.Body.String())
	}
	var preview operator.DeploymentCreatePreviewResult
	if err := json.Unmarshal(previewRec.Body.Bytes(), &preview); err != nil || preview.CreateAllowed ||
		!slices.Contains(preview.Blockers, "stable_promotion_locked") || preview.Expedite == nil ||
		preview.Expedite.CanaryDeploymentID != nil || preview.Expedite.SkippedUntil != nil || preview.Expedite.WaitAlreadyOver ||
		preview.Expedite.SoakBusinessDays != 1 || preview.PreviewDigest == "" || preview.PreviewDigest == plain.PreviewDigest {
		t.Fatalf("expedite preview=%+v err=%v", preview, err)
	}

	apply := func(channel, digest string) string {
		return fmt.Sprintf(`{"channel":%q,"version":%q,"artifact_sha256":%q,"batch_size":1,"execution_timeout_seconds":600,"irreversible":false,
 "preview_digest":%q,"confirm_channel":%q,"confirm_version":%q,"reason":"vendor security fix"}`,
			channel, record.Version, record.SHA256, digest, channel, record.Version)
	}
	// Nothing about this version finished on Canary, so even skipping the
	// wait leaves the gate locked.
	blocked := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/expedites", "expedite-blocked",
		apply("stable", preview.PreviewDigest))
	assertAPIError(t, blocked, http.StatusConflict, store.OperatorCodeDeploymentPromotionBlocked)
	assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/expedites", "expedite-canary",
		apply("canary", preview.PreviewDigest)), http.StatusBadRequest, "BAD_DEPLOYMENT_REQUEST")
	query := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/expedites?x=1", "expedite-query",
		apply("stable", preview.PreviewDigest))
	assertAPIError(t, query, http.StatusBadRequest, "BAD_REQUEST")
	missing := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/expedites", "expedite-missing",
		`{"channel":"stable","reason":"vendor security fix"}`)
	assertAPIError(t, missing, http.StatusBadRequest, "BAD_REQUEST")

	var deployments int
	if err := f.store.DB().QueryRow(`SELECT COUNT(*) FROM deployments`).Scan(&deployments); err != nil || deployments != 0 {
		t.Fatalf("deployments=%d err=%v", deployments, err)
	}
	entries, err := f.store.Audit("", 10)
	if err != nil || len(entries) != 4 {
		t.Fatalf("audit=%+v err=%v", entries, err)
	}
	transport := 0
	for _, entry := range entries {
		if entry.Action != store.AuditDeploymentExpedite || entry.OK || entry.Subject != "deployment expedite" {
			t.Fatalf("expedite refusal audit=%+v", entry)
		}
		if entry.IsOperatorTransportRejection() {
			transport++
		}
	}
	if transport != 2 {
		t.Fatalf("transport rejections=%d entries=%+v", transport, entries)
	}
}
