package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func decodeRingPausePreview(t *testing.T, body []byte) operator.UpdateRingPausePreviewResult {
	t.Helper()
	var got operator.UpdateRingPausePreviewResult
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode ring pause preview: %v; body=%s", err, body)
	}
	return got
}

// A ring pause is previewed, applied once with its digest and revision, and
// replayed by its key. While the ring is paused a create is refused with
// RING_PAUSED and a deployment stopped at its boundary cannot continue; a
// resume clears the ring and leaves that deployment paused.
func TestOperatorUpdateRingPauseStopsCreateAndContinueUntilResume(t *testing.T) {
	f, record, _, _ := operatorDeploymentCreateFixture(t, 2)
	created := createOperatorDeploymentViaAPI(t, f, record, mustCreatePreview(t, f, record), "ring-pause-create")
	base := "/v1/operator/update-rings/canary"
	const reason = "holding canary for the 2.4 fix"

	missing := operatorRequest(t, f.mux, http.MethodPost, base+"/pause-preview", "", `{"reason":"  "}`)
	assertAPIError(t, missing, http.StatusBadRequest, store.OperatorCodeReasonRequired)
	for path, body := range map[string]string{
		base + "/pause-preview?x=1": `{"reason":"why"}`,
		base + "/pause-preview":     `{"reason":"why","extra":true}`,
		base + "/resume-preview":    `{"reason":"why"}`,
	} {
		assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, path, "", body), http.StatusBadRequest, "BAD_REQUEST")
	}
	if rec := operatorRequestWithContentType(t, f.mux, http.MethodPost, base+"/pause-preview", "", "text/plain", `{"reason":"why"}`); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain pause preview = %d %s", rec.Code, rec.Body.String())
	}
	assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/update-rings/beta/pause-preview", "", `{"reason":"why"}`),
		http.StatusNotFound, "UPDATE_RING_NOT_FOUND")

	previewRec := operatorRequest(t, f.mux, http.MethodPost, base+"/pause-preview", "", fmt.Sprintf(`{"reason":%q}`, reason))
	if previewRec.Code != http.StatusOK || previewRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("pause preview=%d headers=%v body=%s", previewRec.Code, previewRec.Header(), previewRec.Body.String())
	}
	preview := decodeRingPausePreview(t, previewRec.Body.Bytes())
	if preview.Ring != "canary" || preview.Action != "pause" || preview.Paused || !preview.Allowed || preview.Revision != 1 ||
		preview.Reason != reason || len(preview.Deployments) != 1 || preview.Deployments[0].DeploymentID != created.DeploymentID ||
		preview.PreviewDigest == "" {
		t.Fatalf("pause preview=%+v", preview)
	}

	stale := operatorRequest(t, f.mux, http.MethodPost, base+"/pause", "ring-pause-stale",
		fmt.Sprintf(`{"reason":%q,"expected_revision":1,"preview_digest":%q}`, reason, strings.Repeat("0", 64)))
	assertAPIError(t, stale, http.StatusPreconditionFailed, store.OperatorCodeUpdateRingPreviewStale)
	noRevision := operatorRequest(t, f.mux, http.MethodPost, base+"/pause", "ring-pause-no-revision",
		fmt.Sprintf(`{"reason":%q,"preview_digest":%q}`, reason, preview.PreviewDigest))
	assertAPIError(t, noRevision, http.StatusPreconditionRequired, "PRECONDITION_REQUIRED")
	pauseBody := fmt.Sprintf(`{"reason":%q,"expected_revision":1,"preview_digest":%q}`, reason, preview.PreviewDigest)
	fresh := operatorRequest(t, f.mux, http.MethodPost, base+"/pause", "ring-pause-api", pauseBody)
	if fresh.Code != http.StatusOK || fresh.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("pause=%d headers=%v body=%s", fresh.Code, fresh.Header(), fresh.Body.String())
	}
	var paused operator.UpdateRingPauseResult
	if err := json.Unmarshal(fresh.Body.Bytes(), &paused); err != nil || !paused.Paused || paused.Replayed ||
		paused.Revision != 2 || paused.Reason != reason || paused.PausedAt == nil || paused.PausedBy != "ted@example.com" {
		t.Fatalf("paused=%+v err=%v", paused, err)
	}
	replay := operatorRequest(t, f.mux, http.MethodPost, base+"/pause", "ring-pause-api", pauseBody)
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("pause replay=%d headers=%v body=%s", replay.Code, replay.Header(), replay.Body.String())
	}
	again := operatorRequest(t, f.mux, http.MethodPost, base+"/pause-preview", "", `{"reason":"twice"}`)
	if got := decodeRingPausePreview(t, again.Body.Bytes()); again.Code != http.StatusOK || got.Allowed ||
		len(got.Blockers) != 1 || got.Blockers[0] != "ring_already_paused" || got.PauseReason != reason {
		t.Fatalf("second pause preview=%d %+v", again.Code, got)
	}

	createPreviewRec := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/preview", "",
		fmt.Sprintf(`{"channel":"canary","version":%q,"artifact_sha256":%q,"batch_size":1,"execution_timeout_seconds":600,"irreversible":false}`,
			record.Version, record.SHA256))
	var createPreview operator.DeploymentCreatePreviewResult
	if err := json.Unmarshal(createPreviewRec.Body.Bytes(), &createPreview); err != nil || createPreview.CreateAllowed ||
		len(createPreview.Blockers) == 0 || createPreview.Blockers[0] != "ring_paused" ||
		createPreview.RingPause == nil || createPreview.RingPause.Reason != reason {
		t.Fatalf("create preview in a paused ring=%+v err=%v", createPreview, err)
	}
	refused := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments", "ring-paused-create", fmt.Sprintf(`{
 "channel":"canary","version":%q,"artifact_sha256":%q,
 "batch_size":1,"execution_timeout_seconds":600,"irreversible":false,
 "preview_digest":%q,"confirm_channel":"canary","confirm_version":%q,"reason":"second rollout"
}`, record.Version, record.SHA256, createPreview.PreviewDigest, record.Version))
	assertAPIError(t, refused, http.StatusConflict, store.OperatorCodeRingPaused)

	// The first batch finishes; the next one is refused at the boundary and
	// the deployment stops with the ring's reason.
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := f.store.DB().Exec(`UPDATE jobs SET state=?,terminal_at=? WHERE job_id=?`,
		deploy.Succeeded, now.Format(time.RFC3339Nano), created.Jobs[0].JobID); err != nil {
		t.Fatal(err)
	}
	_, openErr := f.store.OpenDeploymentBatch(created.DeploymentID, 2, now)
	kind, deterministic := store.DeploymentBoundaryPauseKind(openErr)
	if !deterministic || kind != store.DeploymentPauseRing {
		t.Fatalf("open batch in a paused ring err=%v kind=%q", openErr, kind)
	}
	if changed, err := f.store.PauseDeploymentAtBoundary(created.DeploymentID, 1, kind, openErr.Error(), now); err != nil || !changed {
		t.Fatalf("ring boundary pause changed=%v err=%v", changed, err)
	}
	deployment := "/v1/operator/deployments/" + created.DeploymentID
	detail := operatorRequest(t, f.mux, http.MethodGet, deployment, "", "")
	var summary operator.DeploymentDetailResult
	if err := json.Unmarshal(detail.Body.Bytes(), &summary); err != nil || summary.Item.BoundaryPause == nil ||
		summary.Item.BoundaryPause.Kind != store.DeploymentPauseRing || summary.Item.BoundaryPause.Reason == nil ||
		*summary.Item.BoundaryPause.Reason != reason || summary.Actions.Continue.Eligible ||
		!containsString(summary.Actions.Continue.Blockers, "ring_paused") {
		t.Fatalf("detail=%d %s err=%v", detail.Code, detail.Body.String(), err)
	}
	continuePreviewRec := operatorRequest(t, f.mux, http.MethodPost, deployment+"/continuation-preview", "", `{}`)
	var continuePreview operator.DeploymentActionPreviewResult
	if err := json.Unmarshal(continuePreviewRec.Body.Bytes(), &continuePreview); err != nil || continuePreview.Eligibility.Eligible ||
		!containsString(continuePreview.Eligibility.Blockers, "ring_paused") {
		t.Fatalf("continue preview in a paused ring=%d %s err=%v", continuePreviewRec.Code, continuePreviewRec.Body.String(), err)
	}
	continued := operatorRequest(t, f.mux, http.MethodPost, deployment+"/continuations", "ring-paused-continue", fmt.Sprintf(`{
 "preview_digest":%q,"expected_control_revision":%d,"expected_opened_batch":1,
 "confirm_channel":"canary","reason":"try anyway"
}`, continuePreview.PreviewDigest, continuePreview.Deployment.ControlRevision))
	assertAPIError(t, continued, http.StatusConflict, store.OperatorCodeRingPaused)

	resumePreviewRec := operatorRequest(t, f.mux, http.MethodPost, base+"/resume-preview", "", `{}`)
	resumePreview := decodeRingPausePreview(t, resumePreviewRec.Body.Bytes())
	if resumePreviewRec.Code != http.StatusOK || !resumePreview.Allowed || !resumePreview.Paused || resumePreview.Revision != 2 ||
		len(resumePreview.Deployments) != 1 || resumePreview.Deployments[0].DeploymentID != created.DeploymentID {
		t.Fatalf("resume preview=%d %+v", resumePreviewRec.Code, resumePreview)
	}
	resumed := operatorRequest(t, f.mux, http.MethodPost, base+"/resume", "ring-resume-api",
		fmt.Sprintf(`{"expected_revision":2,"preview_digest":%q}`, resumePreview.PreviewDigest))
	var result operator.UpdateRingPauseResult
	if err := json.Unmarshal(resumed.Body.Bytes(), &result); err != nil || resumed.Code != http.StatusOK || result.Paused ||
		result.Revision != 3 || len(result.Deployments) != 1 || result.Deployments[0].DeploymentID != created.DeploymentID {
		t.Fatalf("resume=%d %s err=%v", resumed.Code, resumed.Body.String(), err)
	}
	notPaused := operatorRequest(t, f.mux, http.MethodPost, base+"/resume", "ring-resume-again",
		fmt.Sprintf(`{"expected_revision":3,"preview_digest":%q}`, resumePreview.PreviewDigest))
	assertAPIError(t, notPaused, http.StatusConflict, store.OperatorCodeUpdateRingNotPaused)
	if d, err := f.store.Deployment(created.DeploymentID); err != nil || d.State != store.DeploymentPaused {
		t.Fatalf("resume changed the stopped deployment: %+v err=%v", d, err)
	}

	entries, err := f.store.Audit("", 50)
	if err != nil {
		t.Fatal(err)
	}
	// The replay is audited too, as a replay that changed nothing.
	var pauses, replays, resumes int
	for _, entry := range entries {
		switch {
		case entry.Action == store.AuditRingPause && entry.OK && strings.HasPrefix(entry.Detail, "idempotency replay"):
			replays++
		case entry.Action == store.AuditRingPause && entry.OK && entry.Subject == "canary":
			pauses++
		case entry.Action == store.AuditRingResume && entry.OK && entry.Subject == "canary":
			resumes++
		}
	}
	if pauses != 1 || replays != 1 || resumes != 1 {
		t.Fatalf("audit pauses=%d replays=%d resumes=%d: %+v", pauses, replays, resumes, entries)
	}
}

// A malformed pause is audited as a transport rejection without taking the
// idempotency key, so the corrected request can use the same key.
func TestOperatorUpdateRingPauseTransportRejectionKeepsTheKey(t *testing.T) {
	f, _, _, _ := operatorDeploymentCreateFixture(t, 1)
	key := "ring-pause-transport"
	rec := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/update-rings/canary/pause", key, `{"Reason":"bad"}`)
	assertAPIError(t, rec, http.StatusBadRequest, "BAD_REQUEST")
	var ledger int
	if err := f.store.DB().QueryRow(`SELECT COUNT(*) FROM operator_idempotency WHERE idempotency_key=?`, key).Scan(&ledger); err != nil || ledger != 0 {
		t.Fatalf("transport rejection occupied key rows=%d err=%v", ledger, err)
	}
	entries, err := f.store.Audit("", 10)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, entry := range entries {
		if entry.Action == store.AuditRingPause && !entry.OK && entry.Subject == "canary" && entry.IdempotencyKey == key &&
			strings.Contains(entry.Detail, store.OperatorTransportRejectionPrefix+"BAD_REQUEST") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no transport audit for the ring pause: %+v", entries)
	}
}

func mustCreatePreview(t *testing.T, f jobsFixture, record artifactSidecar) operator.DeploymentCreatePreviewResult {
	t.Helper()
	rec := operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/deployments/preview", "",
		fmt.Sprintf(`{"channel":"canary","version":%q,"artifact_sha256":%q,"batch_size":1,"execution_timeout_seconds":600,"irreversible":false}`,
			record.Version, record.SHA256))
	var preview operator.DeploymentCreatePreviewResult
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil || rec.Code != http.StatusOK || !preview.CreateAllowed {
		t.Fatalf("create preview=%d %s err=%v", rec.Code, rec.Body.String(), err)
	}
	return preview
}

// The CLI previews a ring pause, applies it with a fresh key, refuses a
// second pause with the Hub's reason, and resumes the ring.
func TestRingsCLIPausesAndResumesAfterAPreview(t *testing.T) {
	f, record, _, _ := operatorDeploymentCreateFixture(t, 1)
	created := createOperatorDeploymentViaAPI(t, f, record, mustCreatePreview(t, f, record), "ring-cli-create")
	base, deps := fleetHealthCLIServer(t, f)
	run := func(argv ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := runRingsCommandWithDeps(t.Context(), append(argv, "--hub-url", base), &out, &errOut, deps)
		return out.String(), err
	}
	paused := func() bool {
		t.Helper()
		ring, err := f.store.UpdateRingByID("canary")
		if err != nil {
			t.Fatal(err)
		}
		return ring.Paused
	}

	out, err := run("pause", "canary", "--reason", "hold for the 2.4 fix", "--preview")
	if err != nil || paused() {
		t.Fatalf("pause --preview: err=%v paused=%t out=%s", err, paused(), out)
	}
	for _, want := range []string{"The canary ring is not paused.", "Pausing it stops these deployments before their next batch", created.DeploymentID, "preview digest sha256:", "ring revision 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("pause preview missing %q:\n%s", want, out)
		}
	}
	for _, argv := range [][]string{
		{"pause", "canary"}, {"pause", "canary", "--reason", " padded "}, {"pause", "beta", "--reason", "why"},
		{"resume", "canary", "--reason", "why"}, {"pause", "canary", "--reason", "why", "--idempotency-key", "k"},
		{"pause", "canary", "--reason", "why", "extra"},
	} {
		if _, err := run(argv...); err == nil {
			t.Errorf("rings %q succeeded", argv)
		}
	}
	if paused() {
		t.Fatal("a refused CLI call paused the ring")
	}

	out, err = run("pause", "canary", "--reason", "hold for the 2.4 fix")
	if err != nil || !paused() || !strings.Contains(out, "Paused the canary ring at ") || !strings.Contains(out, created.DeploymentID) {
		t.Fatalf("pause: err=%v paused=%t out=%s", err, paused(), out)
	}
	out, err = run("pause", "canary", "--reason", "again")
	if err == nil || !strings.Contains(err.Error(), "ring_already_paused") || !strings.Contains(out, "It is already paused.") ||
		!strings.Contains(out, "hold for the 2.4 fix") {
		t.Fatalf("second pause: err=%v out=%s", err, out)
	}
	out, err = run("resume", "canary", "--json")
	if err != nil || paused() {
		t.Fatalf("resume: err=%v paused=%t out=%s", err, paused(), out)
	}
	var result operator.UpdateRingPauseResult
	if err := json.Unmarshal([]byte(out), &result); err != nil || result.Paused || result.Action != "resume" || result.Revision != 3 {
		t.Fatalf("resume JSON %q: %+v err=%v", out, result, err)
	}
}
