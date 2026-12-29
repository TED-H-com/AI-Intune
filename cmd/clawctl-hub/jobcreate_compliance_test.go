package main

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/compliance"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestJobCreateCLISaysAComplianceHoldWithholdsTheJob(t *testing.T) {
	for _, kind := range []string{"device-sync", "collect-diagnostics", "noop"} {
		t.Run(kind, func(t *testing.T) {
			f := observedOperatorFixture(t)
			now := time.Now().UTC().Truncate(time.Second)
			enabled := true
			if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
				SchemaVersion: model.SchemaVersion, SentAt: now, AgentVersion: "test", BootID: "boot", AgentSeq: 1,
				JobsEnabled: &enabled, DeviceSyncV1: true, CollectDiagnosticsV1: true, DiskFreeBytes: 10, DiskTotalBytes: 100,
			}, now); err != nil {
				t.Fatal(err)
			}
			policy := compliance.Policy{SchemaVersion: compliance.SchemaVersion,
				Rules:   []compliance.Rule{{Kind: compliance.RuleDiskFreeMinPercent, MinFreePercent: 60}},
				Actions: []compliance.Action{{Kind: compliance.ActionBlockJobs}}}
			expected := int64(0)
			digest, err := store.CompliancePolicyPreviewDigest("floor", expected, policy)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.store.ApplyOperatorCompliancePolicy(store.OperatorCompliancePolicyRequest{
				PolicyID: "floor", Policy: policy, ExpectedRevision: &expected, PreviewDigest: digest,
				ConfirmPolicyID: "floor", Reason: "review", PublishedBy: "sample-operator",
				IdempotencyKey: "cli-policy", RequestDigest: "sha256:" + strings.Repeat("a", 64),
				Audit: store.AuditEntry{SourceAddr: "test"},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.store.ApplyOperatorComplianceAssignment(store.OperatorComplianceAssignmentRequest{
				Scope: compliance.ScopeMachine, ScopeID: f.machine.id, PolicyID: "floor", PolicyRevision: 1,
				PreviewDigest:  store.ComplianceAssignmentPreviewDigest(compliance.ScopeMachine, f.machine.id, "floor", 1),
				ConfirmScopeID: f.machine.id, Reason: "review", AssignedBy: "sample-operator",
				IdempotencyKey: "cli-assignment", RequestDigest: "sha256:" + strings.Repeat("b", 64),
				Audit: store.AuditEntry{SourceAddr: "test"},
			}); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(f.mux)
			t.Cleanup(server.Close)
			base, deps := machineHTTPTestDeps(t, server)
			run := func(extra ...string) string {
				t.Helper()
				var out, errOut bytes.Buffer
				args := append([]string{"--hub-url", base, "--kind", kind, "--machine", f.machine.id, "--preview"}, extra...)
				if err := runJobCreateCommandWithDeps(t.Context(), args, &out, &errOut, deps); err != nil {
					t.Fatalf("preview: %v stderr=%s", err, errOut.String())
				}
				return out.String()
			}
			text := run()
			if !strings.Contains(text, "Compliance policy floor is withholding jobs from this device. The job waits until the device complies.\n"+
				"Unmet: 10% free, below the 60% minimum.\n") || strings.Contains(text, "has not checked in since") {
				t.Fatalf("preview text=%s", text)
			}
			jobCreateArgs(t, text, "review device")
			if raw := run("--json"); !strings.Contains(raw, `"compliance_hold":{"policy_id":"floor","policy_revision":1,"unmet":[`) {
				t.Fatalf("preview JSON=%s", raw)
			}
		})
	}
}
