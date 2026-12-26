package operatorclient

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestDeviceNameReadsAcceptLongStoredNames(t *testing.T) {
	now := time.Now().UTC()
	name := strings.Repeat("機", 100)
	report := enrollmentClientReport(now)
	report.Rows[0].DisplayName = name
	timeline := reportClientTimeline(now)
	timeline.DisplayName = name
	catalogue := machineActionCatalogue(now)
	catalogue.DisplayName = name
	credential := credentialClientStatus(store.AgentCredentialActive)
	credential.DisplayName = name
	for path, err := range map[string]error{
		"enrollment": validateEnrollmentReport(report),
		"timeline":   validateMachineTimeline(timeline, timeline.MachineID, timeline.Window.Days),
		"actions":    validateMachineActionCatalogue(catalogue, catalogue.MachineID),
		"lifecycle":  validateLifecycleIdentity("m1", name, "m1", 0, 0, ""),
		"credential": validateAgentCredentialStatus(credential, credential.MachineID),
	} {
		if err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestDeviceNameClientPreservesInvalidUTF8Refusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid name reached HTTP after JSON encoding")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	c := operatorClientForServer(t, server)
	if _, err := c.PreviewEnrollToken(t.Context(), EnrollmentTokenPreviewRequest{DisplayName: "sample\xff", TTLSeconds: 3600}); err == nil {
		t.Error("preview accepted invalid name")
	}
	if _, err := c.CreateEnrollToken(t.Context(), "sample-create", EnrollmentTokenCreateRequest{DisplayName: "sample\xff", TTLSeconds: 3600}); err == nil {
		t.Error("create accepted invalid name")
	}
}

func TestDeviceNameIdentityConfirmation(t *testing.T) {
	now := time.Now().UTC()
	name := strings.Repeat("機", 100)
	preview := operator.MachineIdentityPreviewResult{
		MachineID: "sample-device", DisplayName: name, PreviewedAt: now, KeptHint: "b", PreviewDigest: renameClientDigest(),
		ConflictEnds: true, OtherReportRestoresConflict: true, Hints: []store.IdentityPreviewHint{
			{Hint: "b", FirstSeen: &now, LastSeen: &now, ReportCount: 1, Active: true},
			{Hint: "a", FromRegistry: true, Active: true},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			writeRenameClientJSON(t, w, preview)
			return
		}
		writeRenameClientJSON(t, w, operator.MachineIdentityResult{
			MachineID: preview.MachineID, DisplayName: name, PreviewDigest: preview.PreviewDigest,
			IdentityDecision: store.IdentityDecision{KeptHint: "b", Actor: "sample-operator", DecidedAt: now},
		})
	}))
	defer server.Close()
	client := operatorClientForServer(t, server)
	if _, err := client.PreviewMachineIdentity(t.Context(), preview.MachineID, operator.MachineIdentityPreviewInput{KeptHint: "b"}); err != nil {
		t.Error(err)
	}
	if _, err := client.PutMachineIdentity(t.Context(), preview.MachineID, "sample-request", operator.MachineIdentityInput{KeptHint: "b", ConfirmDisplayName: name, Reason: "test", PreviewDigest: preview.PreviewDigest}); err != nil {
		t.Error(err)
	}
}

func TestDeviceNamePriorTicketReplay(t *testing.T) {
	name, digest := strings.Repeat("機", 100), enrollmentClientTestDigest()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Idempotency-Replayed", "true")
		fmt.Fprintf(w, `{"machine_id":"sample-device","display_name":%q,"created_at":"2026-01-02T12:00:00Z","expires_at":"2026-01-02T13:00:00Z","ttl_seconds":3600,"preview_digest":%q,"secret_available":false,"replayed":true,"recovery_required":true,"recovery_action":"revoke_and_reissue"}`, name, digest)
	}))
	defer server.Close()
	client := operatorClientForServer(t, server)
	replay, err := client.CreateEnrollToken(t.Context(), "sample-replay", EnrollmentTokenCreateRequest{DisplayName: name, TTLSeconds: 3600, PreviewDigest: digest})
	if err != nil || !replay.Replayed || replay.DisplayName != name || replay.SecretAvailable {
		t.Errorf("prior ticket receipt unavailable: %v", err)
	}
}
