package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Changing Stable's soak is previewed, applied once with its digest and
// revision, replayed by its key and audited; Canary has no soak and the
// wait stays within 1 to 10 business days.
func TestOperatorUpdateRingSoakChangesHowLongStableWaits(t *testing.T) {
	f, _, _, _ := operatorDeploymentCreateFixture(t, 1)
	base := "/v1/operator/update-rings/stable"
	const reason = "watch the 2026.9 line longer on Canary"

	assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, base+"/soak-preview", "", `{"business_days":2,"reason":" "}`),
		http.StatusBadRequest, store.OperatorCodeReasonRequired)
	for _, body := range []string{`{"business_days":0,"reason":"why"}`, `{"business_days":11,"reason":"why"}`} {
		assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, base+"/soak-preview", "", body),
			http.StatusBadRequest, "BAD_UPDATE_RING_SOAK")
	}
	assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/update-rings/canary/soak-preview", "",
		`{"business_days":2,"reason":"why"}`), http.StatusBadRequest, "BAD_UPDATE_RING_SOAK")
	assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, "/v1/operator/update-rings/beta/soak-preview", "",
		`{"business_days":2,"reason":"why"}`), http.StatusNotFound, "UPDATE_RING_NOT_FOUND")
	for path, body := range map[string]string{
		base + "/soak-preview?x=1": `{"business_days":2,"reason":"why"}`,
		base + "/soak-preview":     `{"business_days":2,"reason":"why","extra":true}`,
	} {
		assertAPIError(t, operatorRequest(t, f.mux, http.MethodPost, path, "", body), http.StatusBadRequest, "BAD_REQUEST")
	}

	previewRec := operatorRequest(t, f.mux, http.MethodPost, base+"/soak-preview", "",
		fmt.Sprintf(`{"business_days":3,"reason":%q}`, reason))
	if previewRec.Code != http.StatusOK || previewRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("soak preview=%d headers=%v body=%s", previewRec.Code, previewRec.Header(), previewRec.Body.String())
	}
	var preview operator.UpdateRingSoakPreviewResult
	if err := json.Unmarshal(previewRec.Body.Bytes(), &preview); err != nil || preview.Ring != "stable" ||
		preview.BusinessDays != 1 || preview.NewBusinessDays != 3 || !preview.Allowed || preview.Revision != 1 ||
		preview.PreviewDigest == "" || preview.Blockers == nil {
		t.Fatalf("soak preview=%+v err=%v", preview, err)
	}

	stale := operatorRequest(t, f.mux, http.MethodPost, base+"/soak", "ring-soak-stale",
		fmt.Sprintf(`{"business_days":3,"reason":%q,"expected_revision":1,"preview_digest":%q}`, reason, strings.Repeat("0", 64)))
	assertAPIError(t, stale, http.StatusPreconditionFailed, store.OperatorCodeUpdateRingPreviewStale)
	body := fmt.Sprintf(`{"business_days":3,"reason":%q,"expected_revision":1,"preview_digest":%q}`, reason, preview.PreviewDigest)
	fresh := operatorRequest(t, f.mux, http.MethodPost, base+"/soak", "ring-soak-api", body)
	if fresh.Code != http.StatusOK || fresh.Header().Get("Idempotency-Replayed") != "" {
		t.Fatalf("soak=%d headers=%v body=%s", fresh.Code, fresh.Header(), fresh.Body.String())
	}
	var changed operator.UpdateRingSoakResult
	if err := json.Unmarshal(fresh.Body.Bytes(), &changed); err != nil || changed.BusinessDays != 3 ||
		changed.PreviousBusinessDays != 1 || changed.Revision != 2 || changed.Replayed || changed.Reason != reason {
		t.Fatalf("soak result=%+v err=%v", changed, err)
	}
	replay := operatorRequest(t, f.mux, http.MethodPost, base+"/soak", "ring-soak-api", body)
	if replay.Code != http.StatusOK || replay.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("soak replay=%d headers=%v body=%s", replay.Code, replay.Header(), replay.Body.String())
	}
	unchanged := operatorRequest(t, f.mux, http.MethodPost, base+"/soak-preview", "",
		fmt.Sprintf(`{"business_days":3,"reason":%q}`, reason))
	var same operator.UpdateRingSoakPreviewResult
	if err := json.Unmarshal(unchanged.Body.Bytes(), &same); err != nil || same.Allowed ||
		len(same.Blockers) != 1 || same.Blockers[0] != "soak_unchanged" || same.Revision != 2 {
		t.Fatalf("unchanged soak preview=%+v err=%v", same, err)
	}
	again := operatorRequest(t, f.mux, http.MethodPost, base+"/soak", "ring-soak-again",
		fmt.Sprintf(`{"business_days":3,"reason":%q,"expected_revision":2,"preview_digest":%q}`, reason, same.PreviewDigest))
	assertAPIError(t, again, http.StatusConflict, store.OperatorCodeUpdateRingSoakUnchanged)

	ring, err := f.store.UpdateRingByID("stable")
	if err != nil || ring.SoakBusinessDays != 3 || ring.Revision != 2 {
		t.Fatalf("stable ring=%+v err=%v", ring, err)
	}
	entries, err := f.store.Audit("", 100)
	if err != nil {
		t.Fatal(err)
	}
	var ok, failed int
	for _, entry := range entries {
		if entry.Action != store.AuditRingSoak || entry.Subject != "stable" {
			continue
		}
		if entry.OK && !strings.Contains(entry.Detail, "replay") {
			ok++
			if entry.Reason != reason || entry.WhoUser == "" {
				t.Fatalf("soak audit row=%+v", entry)
			}
		} else if !entry.OK {
			failed++
		}
	}
	if ok != 1 || failed < 2 {
		t.Fatalf("soak audit ok=%d failed=%d", ok, failed)
	}
}

// The CLI previews a change to Stable's wait, applies it with a fresh key,
// refuses the same wait again with the Hub's reason, and refuses Canary.
func TestRingsCLIChangesStablesWaitAfterAPreview(t *testing.T) {
	f, _, _, _ := operatorDeploymentCreateFixture(t, 1)
	base, deps := fleetHealthCLIServer(t, f)
	run := func(argv ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := runRingsCommandWithDeps(t.Context(), append(argv, "--hub-url", base), &out, &errOut, deps)
		return out.String(), err
	}
	soak := func() int {
		t.Helper()
		ring, err := f.store.UpdateRingByID("stable")
		if err != nil {
			t.Fatal(err)
		}
		return ring.SoakBusinessDays
	}

	out, err := run("soak", "stable", "--business-days", "2", "--reason", "watch longer", "--preview")
	if err != nil || soak() != 1 {
		t.Fatalf("soak --preview: err=%v soak=%d out=%s", err, soak(), out)
	}
	for _, want := range []string{"Stable waits 1 full business day after Canary finishes", "Changing it to 2 full business days (reason: \"watch longer\").",
		"No Canary release has finished yet", "preview digest sha256:", "ring revision 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("soak preview missing %q:\n%s", want, out)
		}
	}
	for _, argv := range [][]string{
		{"soak", "stable", "--business-days", "2"}, {"soak", "stable", "--business-days", "0", "--reason", "why"},
		{"soak", "stable", "--business-days", "11", "--reason", "why"}, {"soak", "canary", "--business-days", "2", "--reason", "why"},
		{"soak", "stable", "--business-days", "2", "--reason", " padded "},
		{"soak", "stable", "--business-days", "2", "--reason", "why", "--idempotency-key", "k"},
		{"soak", "stable", "--business-days", "2", "--reason", "why", "extra"},
	} {
		if _, err := run(argv...); err == nil {
			t.Errorf("rings %q succeeded", argv)
		}
	}
	if soak() != 1 {
		t.Fatal("a refused CLI call changed the wait")
	}

	out, err = run("soak", "stable", "--business-days", "2", "--reason", "watch longer")
	if err != nil || soak() != 2 || !strings.Contains(out, "Stable now waits 2 full business days after Canary finishes; it waited 1 full business day.") {
		t.Fatalf("soak: err=%v soak=%d out=%s", err, soak(), out)
	}
	out, err = run("soak", "stable", "--business-days", "2", "--reason", "again")
	if err == nil || !strings.Contains(err.Error(), "soak_unchanged") || !strings.Contains(out, "It already waits that long") {
		t.Fatalf("same soak: err=%v out=%s", err, out)
	}
	out, err = run("soak", "stable", "--business-days", "1", "--reason", "back to one", "--json")
	if err != nil || soak() != 1 {
		t.Fatalf("soak --json: err=%v soak=%d out=%s", err, soak(), out)
	}
	var result operator.UpdateRingSoakResult
	if err := json.Unmarshal([]byte(out), &result); err != nil || result.BusinessDays != 1 || result.PreviousBusinessDays != 2 || result.Revision != 3 {
		t.Fatalf("soak JSON %q: %+v err=%v", out, result, err)
	}
}
