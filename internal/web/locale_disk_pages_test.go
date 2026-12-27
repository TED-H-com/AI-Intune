package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/diskreport"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// TestDiskPagesRenderInTheRequestLanguage walks the seven disk pages that
// used to be English only: the deep report, the action and restore
// confirmations, quarantine, the fleet alerts, the policy editor and its
// review, and the approval decision review. Paths, IDs, digests and reasons
// are data; every label, state and script notice the Hub knows is a word.
func TestDiskPagesRenderInTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	policy := createDiskWebPolicy(t, s, st)
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	item := diskreport.Item{ID: "archive-1", Category: "duplicate-archives", PrivatePath: "/home/example/archives/release.tar.gz", AllocatedBytes: 2 << 30, LogicalBytes: 2 << 30, OwnerUID: 1000,
		SuggestedAction: "quarantine", Reversible: true, Confidence: "high", LastUsed: "2026-08-01T12:00:00Z", LastUsedSource: "atime", EvidenceStrength: "weak", OwnerApp: "unknown",
		Identity: diskreport.Identity{Dev: 2049, Inode: 12345, Size: 2 << 30, MtimeNS: now.Add(-30 * 24 * time.Hour).UnixNano(), CtimeNS: now.UnixNano()}}
	held := diskreport.Item{ID: "backup-1", Category: "app-update-backups", PrivatePath: "/home/example/app/tool.bak", AllocatedBytes: 1 << 20, LogicalBytes: 1 << 20, OwnerUID: 1000,
		SuggestedAction: "investigate", Confidence: "low", LastUsedSource: "atime", EvidenceStrength: "weak", OwnerApp: "unknown", AgeBucket: "90+ days", ExclusionReason: "generation references unknown; review required"}
	report := store.DiskReportPage{DiskReportSummary: store.DiskReportSummary{ID: "report-fixture", MachineID: "machine-fixture", CreatedAt: "2026-10-01T12:00:00Z", Digest: "sha256:" + strings.Repeat("a", 64), ItemCount: 2,
		Report: diskreport.Report{Partial: true, Truncated: true, InaccessibleRoots: []string{"reviewed-root-3"},
			Notices:  []string{"Access times are weak under relatime/noatime.", "Reviewed roots/subtrees skipped: no O_NOATIME permission"},
			Excluded: map[string]diskreport.Aggregate{"protected": {Count: 7, AllocatedBytes: 10485760}}}}, Items: []diskreport.Item{item, held}}
	manifest := store.DiskManifest{ID: "manifest-fixture", MachineID: "machine-fixture", Action: "quarantine", PolicyID: policy.ID, PolicyRevision: policy.Revision, Reason: "Retain an obsolete release archive", Deadline: now.Add(30 * time.Minute), Items: []diskreport.Item{item}}
	restore := manifest
	restore.ID, restore.Action = "restore-fixture", "restore"
	preview := store.DiskActionPreview{ManifestID: manifest.ID, Digest: report.Digest, AllocatedBytes: item.AllocatedBytes, LogicalBytes: item.LogicalBytes}
	quarantined := []store.DiskQuarantineItem{
		{ManifestID: manifest.ID, ItemID: item.ID, MachineID: manifest.MachineID, State: "quarantined", DisplayPath: "~/…/release.tar.gz", AllocatedBytes: item.AllocatedBytes, QuarantinedAt: now, ExpiresAt: now.Add(7 * 24 * time.Hour), RemainingSeconds: 6 * 86400},
		{ManifestID: "recovery-fixture", ItemID: "conflict-1", MachineID: manifest.MachineID, State: "needs_recovery", DisplayPath: "~/…/conflict.tar.gz", AllocatedBytes: 4096, QuarantinedAt: now, ExpiresAt: now.Add(7 * 24 * time.Hour), RemainingSeconds: 3 * 3600},
	}
	edit := store.DefaultDiskPolicy()
	edit.SafeTier.UserTmpMinDays = 15
	edit.Growth = &store.DiskGrowthPolicy{GBPerHour: 20, WindowMinutes: 45}
	editBody, _ := json.Marshal(edit)
	reviewed := store.DiskPolicyResult{Policy: store.OpsPolicy{ID: policy.ID, Revision: policy.Revision + 1, Digest: policy.Digest, Body: editBody}, ExpectedRevision: policy.Revision, ExpiresAt: now.Add(10 * time.Minute),
		PreviewDigest: report.Digest, Warnings: []string{"Execution requires reviewed disk adapters and deployment-configured canary evidence."}, PreviousBody: policy.Body, RemovedProtectPaths: []string{"/srv/data"}}
	first := reviewed
	first.PreviousBody, first.ExpectedRevision = nil, 0
	approval := store.OpsApproval{ID: "approval-fixture", State: "pending", Actor: "example-admin", MachineID: "machine-fixture", Operation: "quarantine", PolicyID: policy.ID, PolicyRevision: policy.Revision, PolicyDigest: policy.Digest, ItemDigest: report.Digest, CreatedAt: now, Deadline: now.Add(30 * time.Minute)}
	decision := store.OpsApprovalDecisionResult{Approval: approval, Request: store.OpsApprovalDecisionRequest{ID: approval.ID, Decision: "rejected", PolicyRevision: policy.Revision, PolicyDigest: policy.Digest, ItemDigest: approval.ItemDigest, Deadline: approval.Deadline, Reason: "kept for the audit"}, PreviewDigest: report.Digest}
	alerts := diskLocalePages()["disk"].DiskMachine.Status.Alerts

	render := func(name string, data page) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			req := operatorauth.WithPrincipal(httptest.NewRequest(http.MethodGet, "/", nil), diskWebPrincipal(true, true, "fixture-account"))
			req.Header.Set("Accept-Language", acceptLanguage)
			rec := httptest.NewRecorder()
			s.render(rec, req, name, data)
			return rec
		}
	}
	walkMaintenancePages(t, []maintenanceWalkPage{
		{"deep disk report", render("disk_report.html", page{Title: "Deep disk analysis", TitleText: localized("disk.report.heading"), DiskReport: &diskReportView{Report: report, Admin: true, Decisions: map[string]string{"archive-1": "quarantine: consumed"}}}), []displayText{
			localized("disk.report.heading"), localized("disk.report.partial"), localized("disk.report.truncated"), localized("disk.report.all_categories"),
			localized("disk.report.category.duplicate_archives"), localized("disk.report.confidence.high"), localized("disk.report.action.investigate"),
			localized("disk.report.evidence.weak"), localized("disk.report.age.older"), localized("disk.report.owner.unknown"),
			localized("disk.report.exclusion.generation"), localized("disk.report.notice.weak_atime"),
			localized("disk.report.notice.noatime_skipped", "Reviewed roots/subtrees"), localized("disk.report.decision.quarantine_used"),
			localized("disk.report.preview_selected"),
		}},
		{"disk action confirmation", render("disk_action.html", page{Title: "Confirm disk action", TitleText: diskActionTitle("quarantine"), DiskAction: &diskActionView{Manifest: manifest, Preview: preview, RequestJSON: `{"id":"approval-fixture"}`, Key: "fixture-key", WritesEnabled: true}}), []displayText{
			localized("disk.action.heading.quarantine"), localized("disk.action.subtitle", "machine-fixture"), localized("disk.action.quarantine_note"),
			localized("disk.report.category.duplicate_archives"), localized("disk.type_confirm", "quarantine"), localized("disk.cancel"),
		}},
		{"disk restore confirmation, writes off", render("disk_action.html", page{Title: "Confirm disk action", TitleText: diskActionTitle("restore"), DiskAction: &diskActionView{Manifest: restore, Preview: preview, RequestJSON: `{"id":"restore"}`, Key: "fixture-key"}}), []displayText{
			localized("disk.action.heading.restore"), localized("disk.action.restore_note"), localized("disk.writes_off"),
		}},
		{"quarantine", render("disk_quarantine.html", page{Title: "Quarantine", TitleText: localized("disk.quarantine.heading"), DiskQuarantine: &diskQuarantineView{Machine: "machine-fixture", Admin: true, Items: quarantined}}), []displayText{
			localized("disk.quarantine.heading"), localized("disk.quarantine.state.quarantined"), localized("disk.quarantine.state.needs_recovery"),
			localized("disk.quarantine.expiry.days", 6), localized("disk.quarantine.expiry.hours", 3), localized("disk.quarantine.recovery"),
			localized("disk.quarantine.preview_restore"),
		}},
		{"fleet disk alerts", render("disk_alerts.html", page{Title: "Disk alerts", TitleText: localized("disk.alerts.page.heading"), DiskAlerts: &diskAlertsPage{Items: alerts}}), []displayText{
			localized("disk.alerts.page.heading"), localized("disk.alerts.page.intro_link"), localized("disk.alerts.condition"),
			localized("disk.alert.mount_critical", "/"), localized("disk.alerts.ack_review"),
		}},
		{"disk policies", render("disk_policies.html", page{Title: "Disk policies", TitleText: localized("disk.policies.heading"), DiskPolicies: &diskPoliciesPage{Items: []store.OpsPolicy{policy}, Selected: &policy, Canonical: string(policy.Body), Edit: edit, ID: policy.ID, ExpectedRevision: policy.Revision, WritesEnabled: true}}), []displayText{
			localized("disk.policies.heading"), localized("disk.policies.intro"), localized("disk.policies.current"),
			localized("disk.policies.canonical", policy.ID, policy.Revision), localized("disk.policies.edit"), localized("disk.policies.docker"),
			localized("disk.policies.growth_note"), localized("disk.policies.thresholds_note"), localized("disk.policies.preview"),
		}},
		{"disk policies, writes off", render("disk_policies.html", page{Title: "Disk policies", TitleText: localized("disk.policies.heading"), DiskPolicies: &diskPoliciesPage{Items: []store.OpsPolicy{policy}, Selected: &policy, Canonical: string(policy.Body), Edit: edit, ID: policy.ID, ExpectedRevision: policy.Revision}}), []displayText{
			localized("disk.policies.heading"), localized("disk.policies.intro_read"), localized("disk.writes_off"), localized("disk.policies.current"),
			localized("disk.policies.canonical", policy.ID, policy.Revision),
		}},
		{"disk policies, none and writes off", render("disk_policies.html", page{Title: "Disk policies", TitleText: localized("disk.policies.heading"), DiskPolicies: &diskPoliciesPage{Edit: edit, ID: "disk-default"}}), []displayText{
			localized("disk.policies.intro_read"), localized("disk.writes_off"), localized("disk.policies.empty_read"),
		}},
		{"disk policy review", render("disk_policy_review.html", page{Title: "Review disk policy", TitleText: localized("disk.policy_review.heading", policy.ID), DiskPolicyReview: &diskPolicyReviewPage{Preview: reviewed, Changes: operator.DiskPolicyChanges(reviewed.PreviousBody, reviewed.Policy.Body), Body: string(editBody), Reason: "retain older temporary files", IdempotencyKey: "fixture-policy-key", WritesEnabled: true}}), []displayText{
			localized("disk.policy_review.heading", policy.ID), localized("disk.policy_review.intro", policy.Revision, policy.Revision+1),
			localized("disk.policy_review.field.user_tmp"), localized("disk.policy_review.field.growth"), localized("disk.policy_review.hub_default"),
			localized("disk.policy_review.growth", 20, 45), localized("disk.policy_review.warning.canary"), localized("disk.policy_review.remove_legend"),
			localized("disk.policy_review.apply", policy.Revision+1),
		}},
		{"first disk policy review", render("disk_policy_review.html", page{Title: "Review disk policy", TitleText: localized("disk.policy_review.heading", policy.ID), DiskPolicyReview: &diskPolicyReviewPage{Preview: first, Changes: operator.DiskPolicyChanges(nil, first.Policy.Body), Body: string(editBody), Reason: "first policy", IdempotencyKey: "fixture-first-key"}}), []displayText{
			localized("disk.policy_review.field.data_mounts"), localized("disk.policy_review.not_set"), localized("disk.writes_off"),
		}},
		{"approval decision review", render("disk_approval_review.html", page{Title: "Review approval decision", TitleText: localized("disk.approval_review.heading"), DiskApprovalReview: &diskApprovalReviewPage{Preview: decision, IdempotencyKey: "fixture-decision-key", WritesEnabled: true}}), []displayText{
			localized("disk.approval_review.heading"), localized("disk.approval_review.intro", "approval-fixture", localized("approvals.state.rejected")),
			approvalOperationText("quarantine"), localized("disk.approval_review.note"), localized("disk.approval_review.apply.rejected"),
		}},
	})
}

// TestDiskAlertsPaginationRefusalFollowsTheRequestLanguage checks the plain
// refusal for a disk alerts address with an unknown or repeated parameter.
func TestDiskAlertsPaginationRefusalFollowsTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	for _, test := range []struct{ acceptLanguage, tag string }{{"en-US,en;q=0.9", "en"}, {"zh-TW,zh;q=0.9", "zh-Hant"}} {
		for _, query := range []string{"?page=2", "?after=a&after=b"} {
			rec := adminGetInLanguage(t, s, "/tenant/disk-alerts"+query, test.acceptLanguage)
			want := mustTextOf(t, localized("disk.alerts.page.refusal"), navigationLocale(test.tag))
			if rec.Code != http.StatusBadRequest || !refusalMatches(rec, "/tenant/disk-alerts"+query, want) {
				t.Errorf("%s %s = %d %q, want 400 %q", test.tag, query, rec.Code, rec.Body.String(), want)
			}
			if got := rec.Header().Get("Content-Language"); got != test.tag {
				t.Errorf("%s %s declares Content-Language %q", test.tag, query, got)
			}
		}
	}
}
