package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const removalAPITestRoot = "/home/example-user/.local/share/clawctl/claude-code"

// removalReadyFixture is the operator fixture's device on Linux, with an
// Agent that removes apps and a measurement of AI-Intune's copy of Claude
// Code.
func removalReadyFixture(t *testing.T) jobsFixture {
	t.Helper()
	f := observedOperatorFixture(t)
	if _, err := f.store.DB().Exec(`UPDATE machine_registry SET os='Ubuntu 24.04.1 LTS' WHERE machine_id=?`, f.machine.id); err != nil {
		t.Fatal(err)
	}
	uptime := int64(60)
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: jobsTestNow, AgentVersion: "test", BootID: "boot",
		UptimeSeconds: &uptime, PackageRemovalV1: true,
	}, jobsTestNow); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecordObservation(f.machine.id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: jobsTestNow,
		ManagedPackages: []model.ManagedPackage{{PackageID: "claude-code", Root: removalAPITestRoot,
			Present: true, Current: "2.1.278", Releases: 1}},
		CLITools: []model.CLITool{{Name: "claude", Present: true, OnPath: true,
			Path: removalAPITestRoot + "/current/bin/claude", RealPath: removalAPITestRoot + "/releases/2.1.278/bin/claude"}},
	}, jobsTestNow); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestOperatorPackageRemovalAPIPreviewApplyAndReplay(t *testing.T) {
	f := removalReadyFixture(t)
	base := "/v1/operator/packages/claude-code"
	scope := `"scope_type":"machine","scope_id":"` + f.machine.id + `"`

	rec := operatorCredentialRequest(t, f, http.MethodPost, base+"/removal-preview", "", "{"+scope+"}")
	var preview store.OperatorPackageRemovalPreview
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &preview) != nil ||
		preview.Removing != 1 || len(preview.Devices) != 1 || preview.Devices[0].Outcome != store.PackageRemovalRemove {
		t.Fatalf("preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := "{" + scope + `,"preview_digest":"` + preview.PreviewDigest + `","reason":"the team moved to another tool"}`
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/removals", "api-remove", body)
	var result store.OperatorPackageRemovalResult
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &result) != nil ||
		len(result.Devices) != 1 || result.Devices[0].JobID == "" || result.Replayed {
		t.Fatalf("apply status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/removals", "api-remove", body)
	if rec.Code != http.StatusOK || rec.Header().Get("Idempotency-Replayed") != "true" ||
		!strings.Contains(rec.Body.String(), `"replayed":true`) || !strings.Contains(rec.Body.String(), result.Devices[0].JobID) {
		t.Fatalf("replay status=%d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
	// The same key with another body is a different request.
	other := "{" + scope + `,"preview_digest":"` + preview.PreviewDigest + `","reason":"another reason"}`
	if rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/removals", "api-remove", other); rec.Code != http.StatusConflict {
		t.Fatalf("key reuse status=%d body=%s", rec.Code, rec.Body.String())
	}
	// A second preview now sees the pending job and refuses the device.
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/removal-preview", "", "{"+scope+"}")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"refusal":"job_pending"`) {
		t.Fatalf("second preview status=%d body=%s", rec.Code, rec.Body.String())
	}
	var again store.OperatorPackageRemovalPreview
	if err := json.Unmarshal(rec.Body.Bytes(), &again); err != nil {
		t.Fatal(err)
	}
	rec = operatorCredentialRequest(t, f, http.MethodPost, base+"/removals", "api-none",
		"{"+scope+`,"preview_digest":"`+again.PreviewDigest+`","reason":"x"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "PACKAGE_REMOVAL_NO_DEVICE") {
		t.Fatalf("nothing to remove status=%d body=%s", rec.Code, rec.Body.String())
	}

	for name, tc := range map[string]struct {
		path, key, body string
		want            int
	}{
		"unknown package": {"/v1/operator/packages/no-such-app/removal-preview", "", "{" + scope + "}", http.StatusNotFound},
		"bad scope":       {base + "/removal-preview", "", `{"scope_type":"fleet","scope_id":"x"}`, http.StatusBadRequest},
		"unknown machine": {base + "/removal-preview", "", `{"scope_type":"machine","scope_id":"no-such-machine"}`, http.StatusNotFound},
		"extra field":     {base + "/removal-preview", "", "{" + scope + `,"force":true}`, http.StatusBadRequest},
		"no key":          {base + "/removals", "", body, http.StatusBadRequest},
		"no digest":       {base + "/removals", "k-no-digest", "{" + scope + `,"reason":"x"}`, http.StatusPreconditionRequired},
		"stale digest":    {base + "/removals", "k-stale", "{" + scope + `,"preview_digest":"sha256:` + strings.Repeat("0", 64) + `","reason":"x"}`, http.StatusPreconditionFailed},
		// The old preview is stale once the job is pending.
		"old preview": {base + "/removals", "k-old", "{" + scope + `,"preview_digest":"` + preview.PreviewDigest + `","reason":"x"}`, http.StatusPreconditionFailed},
	} {
		rec := operatorCredentialRequest(t, f, http.MethodPost, tc.path, tc.key, tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s: status=%d want %d body=%s", name, rec.Code, tc.want, rec.Body.String())
		}
	}
}

func TestCatalogRemoveCLIPreviewsAndRemovesOverHTTP(t *testing.T) {
	f := removalReadyFixture(t)
	server := httptest.NewServer(f.mux)
	defer server.Close()
	base, deps := machineHTTPTestDeps(t, server)
	t.Setenv("CLAWCTL_DB", filepath.Join(t.TempDir(), "must-not-be-created.sqlite"))
	run := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := runCatalogCommandWithDeps(t.Context(), append([]string{"remove"}, args...), &out, &errOut, deps)
		return out.String(), err
	}

	if _, err := run("claude-code", "--hub-url", base, "--machine", f.machine.id); err == nil ||
		!strings.Contains(err.Error(), "--reason is required") {
		t.Fatalf("missing reason err=%v", err)
	}
	if _, err := run("claude-code", "--hub-url", base, "--machine", f.machine.id, "--channel", "stable", "--preview"); err == nil ||
		!strings.Contains(err.Error(), "either --machine or --channel") {
		t.Fatalf("two scopes err=%v", err)
	}
	out, err := run("claude-code", "--hub-url", base, "--machine", f.machine.id, "--preview")
	if err != nil || !strings.Contains(out, `"Claude Code"`) || !strings.Contains(out, "1 to remove") ||
		!strings.Contains(out, "removes. ") || !strings.Contains(out, "preview digest sha256:") {
		t.Fatalf("preview out=%q err=%v", out, err)
	}
	out, err = run("claude-code", "--hub-url", base, "--machine", f.machine.id, "--reason", "the team moved to another tool")
	if err != nil || !strings.Contains(out, "removal job") || !strings.Contains(out, "1 removal job(s) sent") ||
		!strings.Contains(out, "request key cli-package-removal") {
		t.Fatalf("remove out=%q err=%v", out, err)
	}
	// Nothing is left to remove, so the CLI stops before confirming.
	if _, err := run("claude-code", "--hub-url", base, "--machine", f.machine.id, "--reason", "again"); err == nil ||
		!strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("second remove err=%v", err)
	}
	out, err = run("claude-code", "--hub-url", base, "--machine", f.machine.id, "--preview", "--json")
	var preview operatorclient.PackageRemovalPreview
	if err != nil || json.Unmarshal([]byte(out), &preview) != nil || preview.Refused != 1 ||
		preview.Devices[0].Refusal != store.PackageRemovalRefusedJobPending {
		t.Fatalf("json preview out=%q err=%v", out, err)
	}
}
