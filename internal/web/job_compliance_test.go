package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/compliance"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// governWebDevice withholds jobs from a device with less than 60% free disk.
func governWebDevice(t *testing.T, st *store.Store, machineID string) {
	t.Helper()
	policy := compliance.Policy{SchemaVersion: compliance.SchemaVersion,
		Rules:   []compliance.Rule{{Kind: compliance.RuleDiskFreeMinPercent, MinFreePercent: 60}},
		Actions: []compliance.Action{{Kind: compliance.ActionBlockJobs}}}
	expected := int64(0)
	digest, err := store.CompliancePolicyPreviewDigest("floor", expected, policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOperatorCompliancePolicy(store.OperatorCompliancePolicyRequest{
		PolicyID: "floor", Policy: policy, ExpectedRevision: &expected, PreviewDigest: digest,
		ConfirmPolicyID: "floor", Reason: "review", PublishedBy: "sample-operator",
		IdempotencyKey: "web-policy", RequestDigest: "sha256:" + strings.Repeat("a", 64),
		Audit: store.AuditEntry{SourceAddr: "test"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOperatorComplianceAssignment(store.OperatorComplianceAssignmentRequest{
		Scope: compliance.ScopeMachine, ScopeID: machineID, PolicyID: "floor", PolicyRevision: 1,
		PreviewDigest:  store.ComplianceAssignmentPreviewDigest(compliance.ScopeMachine, machineID, "floor", 1),
		ConfirmScopeID: machineID, Reason: "review", AssignedBy: "sample-operator",
		IdempotencyKey: "web-assignment", RequestDigest: "sha256:" + strings.Repeat("b", 64),
		Audit: store.AuditEntry{SourceAddr: "test"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestJobConfirmationsAndJobPageSayAComplianceHoldWithholdsTheJob(t *testing.T) {
	cases := []struct {
		action, name, timeout string
		edit                  func(*model.Checkin)
	}{
		{"device-sync", "sync-withheld", "60", func(c *model.Checkin) { c.DeviceSyncV1 = true }},
		{"collect-diagnostics", "collect-withheld", "60", func(c *model.Checkin) { c.CollectDiagnosticsV1 = true }},
		{"diagnostic-noop", "noop-withheld", "90", func(*model.Checkin) {}},
	}
	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			s, st := newServer(t)
			at := time.Now().UTC().Truncate(time.Second).Add(-time.Second)
			id := enroll(t, st, tc.name, at.Add(-time.Hour))
			latest := checkin(at)
			tc.edit(&latest)
			if err := st.RecordCheckin(id, latest, at); err != nil {
				t.Fatal(err)
			}
			governWebDevice(t, st, id)
			form := url.Values{"timeout": {tc.timeout}, "reason": {"walkthrough"}}
			en := postForm(t, s, "/machines/"+id+"/"+tc.action+"-preview", form)
			body := en.Body.String()
			if en.Code != http.StatusOK ||
				!strings.Contains(body, "Compliance policy floor is withholding jobs from this device. The job waits until the device complies.") ||
				!strings.Contains(body, "Unmet: 50% free, below the 60% minimum.") ||
				strings.Contains(body, "has not checked in since") ||
				!strings.Contains(body, `action="/machines/`+id+`/`+tc.action+`-jobs"`) {
				t.Fatalf("en status=%d body=%s", en.Code, body)
			}
			zh := postFormInLanguage(t, s, "/machines/"+id+"/"+tc.action+"-preview", form, "zh-Hant")
			if !strings.Contains(zh.Body.String(), "合規性原則 floor 正在停發這台裝置的工作單。裝置符合規定後，工作單才會開始。") ||
				!strings.Contains(zh.Body.String(), "未符合：剩餘空間 50%，低於下限 60%。") {
				t.Fatalf("zh body=%s", zh.Body.String())
			}
			created := postForm(t, s, "/machines/"+id+"/"+tc.action+"-jobs", url.Values{
				"timeout": {tc.timeout}, "confirm": {tc.name}, "reason": {"walkthrough"},
				"preview_digest":  {hiddenFormValue(t, body, "preview_digest")},
				"idempotency_key": {hiddenFormValue(t, body, "idempotency_key")},
			})
			// Collect diagnostics lands on the job's diagnostics page; the job page is its parent.
			job := strings.TrimSuffix(created.Header().Get("Location"), "/diagnostics")
			if created.Code != http.StatusSeeOther || !strings.HasPrefix(job, "/jobs/") {
				t.Fatalf("confirm status=%d body=%s", created.Code, created.Body.String())
			}
			page := getInLanguage(t, s, job, "en")
			if !strings.Contains(page, "Not started. Compliance policy floor is withholding jobs from this device; the device picks the job up after it complies.") ||
				strings.Contains(page, "The device picks it up the next time it asks the Hub for work.") {
				t.Fatalf("job page=%s", page)
			}
			if page := getInLanguage(t, s, job, "zh-Hant"); !strings.Contains(page, "尚未開始。合規性原則 floor 正在停發這台裝置的工作單；裝置符合規定後才會領取。") {
				t.Fatalf("zh job page=%s", page)
			}
			complying := checkin(at.Add(time.Second))
			tc.edit(&complying)
			complying.DiskFreeBytes, complying.AgentSeq = complying.DiskTotalBytes, 2
			if err := st.RecordCheckin(id, complying, at.Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if page := getInLanguage(t, s, job, "en"); !strings.Contains(page, "The device picks it up the next time it asks the Hub for work.") ||
				strings.Contains(page, "withholding jobs") {
				t.Fatalf("job page after compliance=%s", page)
			}
		})
	}
}
