package web

import (
	"bytes"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/maintenance"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const diskFixturePassword = "example fixture password 123!"

func diskWebPrincipal(admin, local bool, id string) operatorauth.Principal {
	names, _ := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	grants := operatorauth.CapabilityNames{View: names.View}
	cap := names.View
	if admin {
		grants.Admin = names.Admin
		cap = names.Admin
	}
	p := operatorauth.Principal{SourceAddr: "192.0.2.10", NodeStableID: "fixture-node", DeviceName: "browser", TailnetUserID: "fixture-human", TailnetUserLogin: "example-admin", AuthMethod: operatorauth.AuthMethodLocalAPI, AuthorizedCapability: cap, GrantedCapabilities: grants}
	if local {
		p.AuthMethod = operatorauth.AuthMethodLocalAccountSession
		p.TailnetUserID = "local:" + id
	}
	return p
}
func diskWebRequest(t *testing.T, s *Server, method, path string, form url.Values, p operatorauth.Principal, optout bool) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	s.Routes(mux)
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = operatorauth.WithPrincipal(r, p)
	if optout {
		r = WithMFAEnforcementDisabled(r)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}
func diskWebEditForm() url.Values {
	p := store.DefaultDiskPolicy()
	return url.Values{"id": {"disk-default"}, "expected_revision": {"0"}, "user_tmp_min_days": {strconv.Itoa(p.SafeTier.UserTmpMinDays)}, "var_tmp_min_days": {strconv.Itoa(p.SafeTier.VarTmpMinDays)}, "docker_min_hours": {strconv.Itoa(p.SafeTier.DockerMinHours)}, "journald_max_mib": {strconv.Itoa(p.SafeTier.JournaldMaxMiB)}, "cargo_min_days": {strconv.Itoa(p.SafeTier.CargoMinDays)}, "warn_percent": {strconv.Itoa(p.Thresholds.WarnPercent)}, "critical_percent": {strconv.Itoa(p.Thresholds.CriticalPercent)}, "deep_report_above_percent": {strconv.Itoa(p.Thresholds.DeepReportAbovePercent)}, "max_items": {strconv.Itoa(p.ScanBudgets.MaxItems)}, "max_entries": {strconv.Itoa(p.ScanBudgets.MaxEntries)}, "max_seconds": {strconv.Itoa(p.ScanBudgets.MaxSeconds)}, "protect_paths": {"/srv/data"}, "reason": {"review safe defaults"}}
}
func diskWebHidden(t *testing.T, body string, names ...string) url.Values {
	t.Helper()
	out := url.Values{}
	for _, name := range names {
		out.Set(name, html.UnescapeString(hiddenFormValue(t, body, name)))
	}
	return out
}

var diskPolicyHidden = []string{"id", "body", "expected_revision", "expires_at", "preview_digest", "reason", "idempotency_key"}
var diskDecisionHidden = []string{"id", "decision", "policy_revision", "policy_digest", "item_digest", "deadline", "reason", "preview_digest", "idempotency_key"}

func createDiskWebPolicy(t *testing.T, s *Server, st *store.Store) store.OpsPolicy {
	t.Helper()
	st.ConfigureDiskOpsV2Writes(true)
	p := diskWebPrincipal(true, false, "")
	w := diskWebRequest(t, s, "POST", diskPoliciesBack+"/preview", diskWebEditForm(), p, false)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	form := diskWebHidden(t, w.Body.String(), diskPolicyHidden...)
	form.Set("confirm_id", "disk-default")
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/apply", form, p, false)
	if w.Code != 303 {
		t.Fatal(w.Body.String())
	}
	policy, err := s.operator.DiskPolicy("disk-default")
	if err != nil {
		t.Fatal(err)
	}
	return policy
}
func createDiskWebApproval(t *testing.T, s *Server, st *store.Store, id string) store.OpsApproval {
	t.Helper()
	p, err := s.operator.DiskPolicy("disk-default")
	if err != nil {
		t.Fatal(err)
	}
	machine := onlineMachine(t, st, "example-device")
	a, err := s.operator.CreateDiskOpsApproval(store.OpsApproval{ID: id, MachineID: machine, Operation: "quarantine", PolicyID: p.ID, PolicyRevision: p.Revision, PolicyDigest: p.Digest, ItemDigest: "sha256:" + strings.Repeat("a", 64)}, operator.Actor{AuthSubject: "tailscale-user:fixture-human", AuthMethod: operatorauth.AuthMethodLocalAPI, AuthCapability: "admin", AuthDecision: string(operatorauth.Authorized)})
	if err != nil {
		t.Fatal(err)
	}
	return a
}
func TestDiskPolicyWebHumanPreviewDiffApplyAndHistory(t *testing.T) {
	s, st := newServer(t)
	p := diskWebPrincipal(true, false, "")
	w := diskWebRequest(t, s, "GET", diskPoliciesBack, nil, p, false)
	for _, want := range []string{"Disk policies", "<p>Review immutable revisions.</p>", "<p>Disk changes are off on this Hub.</p>", "<td colspan=\"5\">No disk policies yet.</td>"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("missing %s", want)
		}
	}
	for _, absent := range []string{"Preview changes", `action="/tenant/disk-policies/preview"`, "--disk-ops-v2-writes", "configure safe disk maintenance", "Create a policy using the safe defaults below."} {
		if strings.Contains(w.Body.String(), absent) {
			t.Fatalf("disk changes off but the page shows %s", absent)
		}
	}
	st.ConfigureDiskOpsV2Writes(true)
	w = diskWebRequest(t, s, "GET", diskPoliciesBack, nil, p, false)
	for _, want := range []string{"Disk policies", "Preview changes", "7 days", "No disk policies yet. Create a policy using the safe defaults below."} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("missing %s", want)
		}
	}
	if strings.Contains(w.Body.String(), "Disk changes are off") {
		t.Fatal("disk changes on but the page says they are off")
	}
	createDiskWebPolicy(t, s, st)
	w = diskWebRequest(t, s, "GET", diskPoliciesBack+"/disk-default", nil, p, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Canonical policy") || !strings.Contains(w.Body.String(), "sha256:") {
		t.Fatal(w.Body.String())
	}
	form := diskWebEditForm()
	form.Set("expected_revision", "1")
	form.Set("user_tmp_min_days", "15")
	form.Set("reason", "review <script>example</script> change")
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/preview", form, p, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), ">10</td>") || !strings.Contains(w.Body.String(), ">15</td>") || strings.Contains(w.Body.String(), "<script>") {
		t.Fatal("diff or escaping", w.Body.String())
	}
	apply := diskWebHidden(t, w.Body.String(), diskPolicyHidden...)
	apply.Set("confirm_id", "disk-default")
	for _, status := range []int{303, 303} {
		w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/apply", apply, p, false)
		if w.Code != status {
			t.Fatal(w.Body.String())
		}
	}
	policy, err := s.operator.DiskPolicy("disk-default")
	if err != nil || policy.Revision != 2 {
		t.Fatal(policy, err)
	}
	w = diskWebRequest(t, s, "GET", diskPoliciesBack+"/disk-default?revision=1", nil, p, false)
	if !strings.Contains(w.Body.String(), "immutable historical revision") || strings.Contains(w.Body.String(), "action=\"/tenant/disk-policies/preview\"") {
		t.Fatal("historical revision editable")
	}
	if !strings.Contains(w.Body.String(), `<a href="/tenant/disk-policies/disk-default">Edit the current revision</a>`) {
		t.Fatal("historical revision does not lead to editing the current one")
	}
	st.ConfigureDiskOpsV2Writes(false)
	w = diskWebRequest(t, s, "GET", diskPoliciesBack+"/disk-default?revision=1", nil, p, false)
	if !strings.Contains(w.Body.String(), `<a href="/tenant/disk-policies/disk-default">Open the current revision</a>`) || strings.Contains(w.Body.String(), "Edit the current revision") {
		t.Fatal("historical revision offers editing while disk changes are off")
	}
	created := policy.CreatedAt.Local().Format("2006-01-02 15:04")
	if !strings.Contains(w.Body.String(), "<td>"+created+"</td>") || strings.Contains(w.Body.String(), " UTC</td>") {
		t.Fatalf("revision time is not shown as %s", created)
	}
}
func TestDiskPolicyWebLocalReauthenticationAndDisabledApply(t *testing.T) {
	s, st := newServer(t)
	account, err := st.CreateFirstAdmin("example-admin", diskFixturePassword)
	if err != nil {
		t.Fatal(err)
	}
	p := diskWebPrincipal(true, true, account.AccountID)
	w := diskWebRequest(t, s, "POST", diskPoliciesBack+"/preview", diskWebEditForm(), p, true)
	if w.Code != 200 || strings.Contains(w.Body.String(), `action="/tenant/disk-policies/apply"`) || !strings.Contains(w.Body.String(), "<p>Disk changes are off on this Hub.</p>") || strings.Contains(w.Body.String(), "--disk-ops-v2-writes") {
		t.Fatal("apply offered while disk writes are disabled", w.Code, w.Body.String())
	}
	st.ConfigureDiskOpsV2Writes(true)
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/preview", diskWebEditForm(), p, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "current password") {
		t.Fatal(w.Body.String())
	}
	apply := diskWebHidden(t, w.Body.String(), diskPolicyHidden...)
	apply.Set("confirm_id", "disk-default")
	st.ConfigureDiskOpsV2Writes(false)
	apply.Set("password", "incorrect fixture password")
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/apply", apply, p, true)
	if w.Code != 403 || strings.Contains(w.Body.String(), "incorrect fixture password") {
		t.Fatal("reauth failed open")
	}
	rows, err := st.Audit("", 1)
	if err != nil || len(rows) != 1 || rows[0].Action != store.AuditDiskPolicyApply || rows[0].OK || !rows[0].IsOperatorTransportRejection() {
		t.Fatal("expected policy apply reauthentication rejection", err)
	}
	apply.Set("password", diskFixturePassword)
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/apply", apply, p, true)
	if w.Code != 412 {
		t.Fatal("writes not disabled", w.Code, w.Body.String())
	}
	st.ConfigureDiskOpsV2Writes(true)
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/apply", apply, p, false)
	if w.Code != 403 {
		t.Fatal("MFA requirement bypassed")
	}
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/apply", apply, p, true)
	if w.Code != 303 {
		t.Fatal(w.Body.String())
	}
	var leaked int
	if err = st.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE detail LIKE ?`, "%"+diskFixturePassword+"%").Scan(&leaked); err != nil || leaked != 0 {
		t.Fatal("password reached audit")
	}
}
func TestDiskApprovalWebDecisionsBindingsFiltersAndViewOnly(t *testing.T) {
	s, st := newServer(t)
	createDiskWebPolicy(t, s, st)
	a := createDiskWebApproval(t, s, st, "approval-example")
	p := diskWebPrincipal(true, false, "")
	w := diskWebRequest(t, s, "GET", diskApprovalsBack+"?state=pending", nil, p, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "approval-example") || !showsEnglish(t, w.Body.String(), "approvals.approve") {
		t.Fatal(w.Body.String())
	}
	view := diskWebPrincipal(false, false, "")
	w = diskWebRequest(t, s, "GET", diskApprovalsBack, nil, view, false)
	if strings.Contains(w.Body.String(), "action=\"/tenant/approvals/preview\"") || strings.Contains(w.Body.String(), "href=\"/tenant/disk-policies\"") {
		t.Fatal("view showed admin mutations or navigation")
	}
	w = diskWebRequest(t, s, "POST", diskApprovalsBack+"/preview", url.Values{"id": {a.ID}, "decision": {"approved"}, "reason": {"review items"}}, view, false)
	if w.Code != 403 {
		t.Fatal("view approved")
	}
	for _, decision := range []string{"approved", "rejected"} {
		if decision == "rejected" {
			a = createDiskWebApproval(t, s, st, "approval-reject-example")
		}
		w = diskWebRequest(t, s, "POST", diskApprovalsBack+"/preview", url.Values{"id": {a.ID}, "decision": {decision}, "reason": {"review items"}}, p, false)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		apply := diskWebHidden(t, w.Body.String(), diskDecisionHidden...)
		apply.Set("confirm_id", a.ID)
		altered := url.Values{}
		for k, v := range apply {
			altered[k] = append([]string{}, v...)
		}
		altered.Set("item_digest", "sha256:"+strings.Repeat("b", 64))
		w = diskWebRequest(t, s, "POST", diskApprovalsBack+"/apply", altered, p, false)
		if w.Code != 412 {
			t.Fatal("tampered binding accepted", w.Code)
		}
		for _, status := range []int{303, 303} {
			w = diskWebRequest(t, s, "POST", diskApprovalsBack+"/apply", apply, p, false)
			if w.Code != status {
				t.Fatal(w.Body.String())
			}
		}
		w = diskWebRequest(t, s, "GET", diskApprovalsBack+"?state="+decision, nil, p, false)
		if !strings.Contains(w.Body.String(), a.ID) || strings.Contains(w.Body.String(), "action=\"/tenant/approvals/preview\"") {
			t.Fatal("decision/filter mismatch")
		}
	}
	w = diskWebRequest(t, s, "GET", diskApprovalsBack+"?state=unexpected", nil, p, false)
	if w.Code != 400 {
		t.Fatal("unknown state accepted")
	}
}
func TestDiskWebRejectsUnknownDuplicateFieldsAndTokens(t *testing.T) {
	s, _ := newServer(t)
	p := diskWebPrincipal(true, false, "")
	form := diskWebEditForm()
	form.Set("unknown", "true")
	w := diskWebRequest(t, s, "POST", diskPoliciesBack+"/preview", form, p, false)
	if w.Code != 400 {
		t.Fatal("unknown field accepted")
	}
	form = diskWebEditForm()
	form.Add("id", "other")
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/preview", form, p, false)
	if w.Code != 400 {
		t.Fatal("duplicate field accepted")
	}
	form = diskWebEditForm()
	p.AuthMethod = operatorauth.AuthMethodServiceToken
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/preview", form, p, false)
	if w.Code != 403 {
		t.Fatal("token used human page")
	}
}

// TestDiskOpsScreenshotFixtures writes the exact shared templates with generic
// fixture data. ops/screenshots/phase2-disk.sh invokes it and renders with Chrome.
func TestDiskOpsScreenshotFixtures(t *testing.T) {
	dir := os.Getenv("CLAWCTL_SCREENSHOT_DIR")
	if dir == "" {
		t.Skip("set CLAWCTL_SCREENSHOT_DIR to export fixture HTML")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	s, st := newServer(t)
	policy := createDiskWebPolicy(t, s, st)
	now := time.Now().UTC().Truncate(time.Second)
	p := diskWebPrincipal(true, true, "fixture-account")
	r := operatorauth.WithPrincipal(httptest.NewRequest("GET", diskPoliciesBack, nil), p)
	items := []store.OpsApproval{}
	for _, state := range []string{"pending", "approved", "rejected", "expired", "consumed"} {
		a := store.OpsApproval{ID: "approval-" + state, State: state, Actor: "example-admin", MachineID: "example-machine-id", Operation: "quarantine", PolicyID: policy.ID, PolicyRevision: policy.Revision, PolicyDigest: policy.Digest, ItemDigest: "sha256:" + strings.Repeat("a", 64), CreatedAt: now, Deadline: now.Add(30 * time.Minute)}
		if state == "expired" {
			a.Deadline = now.Add(-time.Minute)
		}
		if state == "approved" || state == "rejected" || state == "consumed" {
			a.DecisionActor = "example-admin"
			a.DecisionReason = "reviewed the exact manifest"
		}
		if state == "consumed" {
			a.JobID = "example-job-id"
		}
		items = append(items, a)
	}
	req := store.DiskPolicyRequest{ID: policy.ID, ExpectedRevision: &policy.Revision, Reason: "retain older temporary files"}
	edit := store.DefaultDiskPolicy()
	edit.SafeTier.UserTmpMinDays = 15
	edit.ProtectPaths = []string{"/srv/data"}
	req.Body, _ = json.Marshal(edit)
	preview, err := s.operator.DiskPolicyUpsert(req, false, "", operator.Actor{AuthSubject: "local-user:fixture-account", AuthMethod: operatorauth.AuthMethodLocalAccountSession, AuthCapability: "admin", AuthDecision: string(operatorauth.Authorized)})
	if err != nil {
		t.Fatal(err)
	}
	removalEdit := edit
	removalEdit.ProtectPaths = []string{}
	req.Body, _ = json.Marshal(removalEdit)
	req.Reason = "remove the configured data protection after review"
	removalPreview, e := s.operator.DiskPolicyUpsert(req, false, "", operator.Actor{AuthSubject: "local-user:fixture-account", AuthMethod: operatorauth.AuthMethodLocalAccountSession, AuthCapability: "admin", AuthDecision: string(operatorauth.Authorized)})
	if e != nil {
		t.Fatal(e)
	}
	decision := store.OpsApprovalDecisionResult{Approval: items[0], Request: store.OpsApprovalDecisionRequest{ID: items[0].ID, Decision: "approved", PolicyRevision: policy.Revision, PolicyDigest: policy.Digest, ItemDigest: items[0].ItemDigest, Deadline: items[0].Deadline, Reason: "reviewed the exact item manifest"}, PreviewDigest: "sha256:" + strings.Repeat("b", 64)}
	fixtures := []struct {
		name, template string
		data           page
	}{
		{"disk-policies", "disk_policies.html", page{Title: "Disk policies", Nav: "tenant-disk-policies", DiskPolicies: &diskPoliciesPage{Items: []store.OpsPolicy{policy}, Selected: &policy, Canonical: string(policy.Body), Edit: edit, ID: policy.ID, ExpectedRevision: policy.Revision, ProtectPaths: "/srv/data", WritesEnabled: true}}},
		{"disk-policy-preview", "disk_policy_review.html", page{Title: "Review disk policy", Nav: "tenant-disk-policies", DiskPolicyReview: &diskPolicyReviewPage{Preview: preview, Changes: operator.DiskPolicyChanges(preview.PreviousBody, preview.Policy.Body), Body: string(preview.Policy.Body), Reason: "retain older temporary files", IdempotencyKey: "fixture-policy-key", WritesEnabled: true}}},
		{"approvals", "disk_approvals.html", page{Title: "Approvals", Nav: "tenant-approvals", DiskApprovals: &diskApprovalsPage{Items: items, WritesEnabled: true}}},
		{"disk-policy-removal-preview", "disk_policy_review.html", page{Title: "Review protection removal", Nav: "tenant-disk-policies", DiskPolicyReview: &diskPolicyReviewPage{Preview: removalPreview, Changes: operator.DiskPolicyChanges(removalPreview.PreviousBody, removalPreview.Policy.Body), Body: string(removalPreview.Policy.Body), Reason: req.Reason, IdempotencyKey: "fixture-removal-key", WritesEnabled: true}}},
		{"approval-preview", "disk_approval_review.html", page{Title: "Review approval decision", Nav: "tenant-approvals", DiskApprovalReview: &diskApprovalReviewPage{Preview: decision, IdempotencyKey: "fixture-decision-key", WritesEnabled: true}}},
		{"disk-policies-disabled", "disk_policies.html", page{Title: "Disk policies", Nav: "tenant-disk-policies", DiskPolicies: &diskPoliciesPage{Items: []store.OpsPolicy{}, Edit: store.DefaultDiskPolicy(), ID: "disk-default"}}},
	}
	for _, f := range fixtures {
		w := httptest.NewRecorder()
		s.render(w, r, f.template, f.data)
		body := w.Body.Bytes()
		if !bytes.Contains(body, []byte("</html>")) || bytes.Contains(bytes.ReplaceAll(body, []byte("<script data-audit-reason>"), nil), []byte("<script")) {
			t.Fatal("incomplete or scripted fixture", f.name)
		}
		if err := os.WriteFile(filepath.Join(dir, f.name+".html"), body, 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiskPolicyWebRemovalConfirmation(t *testing.T) {
	s, st := newServer(t)
	policy := createDiskWebPolicy(t, s, st)
	p := diskWebPrincipal(true, false, "")
	form := diskWebEditForm()
	form.Set("expected_revision", strconv.FormatInt(policy.Revision, 10))
	form.Set("protect_paths", "")
	w := diskWebRequest(t, s, "POST", diskPoliciesBack+"/preview", form, p, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Remove protection: ") || !strings.Contains(w.Body.String(), `type="checkbox" name="acknowledge_removed_paths" value="/srv/data" required`) {
		t.Fatal("missing per-path acknowledgement", w.Code, w.Body.String())
	}
	apply := diskWebHidden(t, w.Body.String(), diskPolicyHidden...)
	apply.Set("confirm_id", policy.ID)
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/apply", apply, p, false)
	if w.Code != 412 {
		t.Fatal("unchecked removal accepted", w.Code, w.Body.String())
	}
	apply.Set("acknowledge_removed_paths", "/srv/other")
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/apply", apply, p, false)
	if w.Code != 412 {
		t.Fatal("wrong acknowledgement accepted", w.Code)
	}
	apply.Set("acknowledge_removed_paths", "/srv/data")
	w = diskWebRequest(t, s, "POST", diskPoliciesBack+"/apply", apply, p, false)
	if w.Code != 303 {
		t.Fatal("checked removal rejected", w.Code, w.Body.String())
	}
}

func TestDiskMachineScreenshotFixtures(t *testing.T) {
	dir := os.Getenv("CLAWCTL_SCREENSHOT_DIR")
	s, _ := newServer(t)
	r := operatorauth.WithPrincipal(httptest.NewRequest("GET", "/machines/machine-fixture/disk", nil), diskWebPrincipal(true, false, ""))
	status := store.DiskOpsStatus{MachineID: "machine-fixture", Mounts: []store.DiskMountUsage{{Mount: "/", TotalBytes: 100000000000, AvailableBytes: 12000000000, Percent: 88}}, Thresholds: store.DefaultDiskPolicy().Thresholds, WritesEnabled: true}
	var summary store.DiskSafeEnvelope
	summary.Summary.FreedBytes = 524288000
	summary.Summary.CandidateBytes = 537919488
	summary.Summary.TS = "2026-10-01T12:00:00Z"
	summary.Summary.Categories = map[string]maintenance.SummaryCategory{"uv": {Status: "skipped", CandidateBytes: 1048576, Note: "deferred: cache lock held by 2"}, "npm": {Status: "ok", CandidateBytes: 536870912, FreedBytes: 524288000, Note: "native GC completed"}, "cargo": {Status: "skipped", Note: "unsupported: native age-aware GC unavailable"}, "docker": {Status: "error", Note: "native tool reported an error; retained for review"}}
	status.LastSafeTier = &summary
	preview := summary
	preview.Summary.FreedBytes = 0
	preview.Summary.Categories = map[string]maintenance.SummaryCategory{}
	for name, category := range summary.Summary.Categories {
		category.FreedBytes = 0
		preview.Summary.Categories[name] = category
	}
	status.Preview = &preview
	for _, f := range []struct {
		name string
		view *diskMachinePage
	}{
		{"disk-machine", &diskMachinePage{Status: status, Policies: []store.OpsPolicy{{ID: "disk-default", Revision: 1}}, Schedules: []store.Schedule{{ID: "schedule-fixture", Name: "safe-disk-user", Cron: "17 3 * * *", Enabled: true, Revision: 1, LastJobIDs: []string{"job-fixture"}}}}},
		{"disk-cleanup-review", &diskMachinePage{Status: status, Review: localized("disk.op.cleanup"), Request: `{"scope":"user","policy_id":"disk-default","machine_id":"machine-fixture"}`, Digest: "sha256:" + strings.Repeat("a", 64), Key: "fixture-key", Operation: "script"}},
	} {
		w := httptest.NewRecorder()
		s.render(w, r, "disk_machine.html", page{Title: "Disk", DiskMachine: f.view})
		body := w.Body.Bytes()
		if !bytes.Contains(body, []byte("</html>")) || bytes.Contains(bytes.ReplaceAll(body, []byte("<script data-audit-reason>"), nil), []byte("<script")) || bytes.Contains(body, []byte("ZgotmplZ")) {
			t.Fatalf("invalid fixture %s: %s", f.name, body)
		}
		if f.name == "disk-machine" && (!bytes.Contains(body, []byte("cache lock held by 2")) || !bytes.Contains(body, []byte("value=\"88\""))) {
			t.Fatal("missing usage or skips")
		}
		if dir != "" {
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, f.name+".html"), body, 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestDiskMachineWebRenderAndForgedForms(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "example-device")
	path := "/machines/" + id + "/disk"
	w := diskWebRequest(t, s, "GET", path, nil, diskWebPrincipal(false, false, ""), false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Mount usage") || !strings.Contains(w.Body.String(), "Preview") || !strings.Contains(w.Body.String(), "Daily schedule templates") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, form := range []url.Values{{"action": {"apply"}, "operation": {"script"}, "request": {`{"targets":["other-machine"]}`}}, {"action": {"unexpected"}}} {
		w = diskWebRequest(t, s, "POST", path+"/actions", form, diskWebPrincipal(true, false, ""), false)
		if w.Code == 200 || w.Code == 303 {
			t.Fatal("forged form accepted")
		}
	}
}

// The disk page and its reviews are headed with the device's name; the
// machine ID is the secondary line under the heading.
func TestDiskPageIsHeadedWithTheDeviceName(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "example-device")
	mux := http.NewServeMux()
	s.Routes(mux)
	for lang, heading := range map[string]string{"en": "Disk · example-device", "zh-Hant": "磁碟 · example-device"} {
		r := httptest.NewRequest("GET", "/machines/"+id+"/disk", nil)
		r.Header.Set("Accept-Language", lang)
		r = operatorauth.WithPrincipal(r, diskWebPrincipal(false, false, ""))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", lang, w.Code, tail(body, 400))
		}
		if title := submatch(regexp.MustCompile(`<title>([^<]*)</title>`), body); !strings.HasPrefix(title, heading) {
			t.Errorf("%s: title %q, want it to start with %q", lang, title, heading)
		}
		if want := `<h1>` + heading + `</h1><p class="mono small dim">` + id + `</p>`; strings.Count(body, want) != 1 {
			t.Errorf("%s: want the heading %q", lang, want)
		}
		if strings.Contains(body, `<h1>`+strings.SplitN(heading, " · ", 2)[0]+` · `+id) {
			t.Errorf("%s: the heading names the device by its machine ID", lang)
		}
	}
}

func TestDiskMachineWebCleanupRefusesLocalOwner(t *testing.T) {
	s, st := newServer(t)
	policy := createDiskWebPolicy(t, s, st)
	id := onlineMachine(t, st, "example-device")
	now := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	c := checkin(now)
	c.ScriptV1 = true
	c.DiskOpsV2 = true
	enabled := true
	c.JobsEnabled = &enabled
	if err := st.RecordCheckin(id, c, now); err != nil {
		t.Fatal(err)
	}
	p := diskWebPrincipal(true, false, "")
	path := "/machines/" + id + "/disk/actions"
	form := url.Values{"action": {"cleanup"}, "policy_id": {policy.ID}, "scope": {"user"}, "reason": {"review safe cleanup"}}
	w := diskWebRequest(t, s, "POST", path, form, p, false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Run safe cleanup") {
		t.Fatal("preview", w.Code, w.Body.String())
	}
	if want := `<h1>Disk · example-device</h1><p class="mono small dim">` + id + `</p>`; !strings.Contains(w.Body.String(), want) {
		t.Errorf("review lacks the heading %q", want)
	}
	apply := diskWebHidden(t, w.Body.String(), "action", "operation", "request", "digest", "key")
	w = diskWebRequest(t, s, "POST", path, apply, p, false)
	if w.Code != 412 || !strings.Contains(w.Body.String(), "not hub-owned") {
		t.Fatal("local owner apply admitted", w.Code, w.Body.String())
	}

}

func TestDiskMachinePolishedSizesBadgesAndEmptyStates(t *testing.T) {
	s, _ := newServer(t)
	r := operatorauth.WithPrincipal(httptest.NewRequest("GET", "/machines/fixture/disk", nil), diskWebPrincipal(true, false, ""))
	status := store.DiskOpsStatus{MachineID: "fixture", Thresholds: store.DefaultDiskPolicy().Thresholds, Mounts: []store.DiskMountUsage{{Mount: "/", TotalBytes: 1073741824, AvailableBytes: 1048576, Percent: 99}}}
	evidence := &store.DiskSafeEnvelope{}
	evidence.Summary.FreedBytes = 2048
	evidence.Summary.Categories = map[string]maintenance.SummaryCategory{"uv": {Status: "skipped", Note: "cache lock held"}, "npm": {Status: "ok"}, "docker": {Status: "error"}}
	status.LastSafeTier, status.Preview = evidence, evidence
	status.WritesEnabled = true
	for _, review := range []localizedText{{}, localized("disk.op.cleanup")} {
		w := httptest.NewRecorder()
		s.render(w, r, "disk_machine.html", page{Title: "Disk", DiskMachine: &diskMachinePage{Status: status, Policies: []store.OpsPolicy{{ID: "disk-default", Revision: 1}}, Review: review}})
		body := w.Body.String()
		for _, want := range []string{`title="1073741824 bytes">1.0 GiB`, `title="1048576 bytes">1.0 MiB`, `title="2048 bytes">2.0 KiB`, `disk-badge disk-ok`, `disk-badge disk-skipped`, `disk-badge disk-error`, `<fieldset>`, `disk-button-row`} {
			if !strings.Contains(body, want) {
				t.Fatalf("review %q lacks %s", review.ID, want)
			}
		}
	}
	w := httptest.NewRecorder()
	s.render(w, r, "disk_machine.html", page{Title: "Disk", DiskMachine: &diskMachinePage{Status: store.DiskOpsStatus{MachineID: "fixture"}}})
	for _, want := range []string{"No mount measurement yet", "No observation result yet", "No safe-tier cleanup", "No disk policy yet", "No safe cleanup schedules", "No safe cleanup jobs"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatal("missing empty state", want)
		}
	}
}

func TestDiskFormRejectionActions(t *testing.T) {
	routes := (&Server{}).diskOpsRoutes(http.NewServeMux())
	for _, route := range routes {
		path, ok := strings.CutPrefix(route, "POST ")
		if !ok {
			continue
		}
		t.Run(path, func(t *testing.T) {
			s, st := newServer(t)
			want := store.AuditOpsApproval
			switch path {
			case diskPoliciesBack + "/preview":
				want = store.AuditDiskPolicyPreview
			case diskPoliciesBack + "/apply":
				want = store.AuditDiskPolicyApply
			}
			if strings.Contains(path, "{id}") {
				path = strings.ReplaceAll(path, "{id}", onlineMachine(t, st, "sample-host-1"))
			}
			before := auditWebRowCount(t, st)
			w := diskWebRequest(t, s, "POST", path, url.Values{"unexpected": {"x"}}, diskWebPrincipal(true, false, ""), false)
			if w.Code != http.StatusBadRequest || auditWebRowCount(t, st) != before+1 {
				t.Fatalf("status %d, want 400 and one audit row", w.Code)
			}
			rows, err := st.Audit("", 1)
			if err != nil || len(rows) != 1 || rows[0].OK || !rows[0].IsOperatorTransportRejection() {
				t.Fatalf("expected a transport rejection, err %v", err)
			}
			if rows[0].Action != want {
				t.Errorf("recorded %s, want %s", rows[0].Action, want)
			}
		})
	}
}

func TestDiskInvalidListAndPageLinks(t *testing.T) {
	for _, tc := range []struct {
		path string
		list bool
	}{
		{"/tenant/approvals?bad=x", true},
		{"/tenant/approvals?state=bad", true},
		{"/tenant/approvals?state=%zz", true},
		{"/disk-reports/sample?limit=x", true},
		{"/disk-reports/sample?category=bad", true},
		{"/disk-reports/sample?extra=x", true},
		{"/tenant/disk-policies?bad=x", false},
		{"/tenant/disk-policies/sample?revision=x", false},
		{"/machines/sample-host-1/quarantine?bad=x", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			s, st := newServer(t)
			mux := http.NewServeMux()
			s.Routes(mux)
			for _, lang := range []string{"en", "zh-TW"} {
				title, detail, banned := "Link not valid", "This link is not valid. Open the page again.", "Disk operation not completed"
				if tc.list {
					detail = "This list link is not valid. Reset the filters."
				}
				if lang == "zh-TW" {
					title, detail, banned = "連結無效", "這個連結無效，請重新開啟頁面。", "磁碟操作未完成"
					if tc.list {
						detail = "這個清單連結無效，請重設篩選條件。"
					}
				}
				switch tc.path {
				case "/tenant/approvals?state=bad":
					detail = "pending, approved, rejected, expired, consumed"
					if lang == "zh-TW" {
						detail = "pending、approved、rejected、expired、consumed"
					}
				case "/disk-reports/sample?category=bad":
					detail = "app-update-backups, installer-leftovers"
					if lang == "zh-TW" {
						detail = "app-update-backups、installer-leftovers"
					}
				}
				before := auditWebRowCount(t, st)
				r := httptest.NewRequest(http.MethodGet, tc.path, nil)
				r.Header.Set("Accept-Language", lang)
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, operatorauth.WithPrincipal(r, diskWebPrincipal(true, false, "")))
				if n := auditWebRowCount(t, st) - before; n != 0 {
					t.Errorf("GET wrote %d audit rows", n)
				}
				body := w.Body.String()
				if w.Code != 400 || !strings.Contains(body, "<h1>"+title+"</h1>") || !strings.Contains(body, detail) || strings.Contains(body, banned) || !strings.Contains(body, `href="`+r.URL.Path+`"`) {
					t.Errorf("%s status %d, want link refusal and return to %s", lang, w.Code, r.URL.Path)
				}
				assertRenderedInterfaceCopy(t, lang+" invalid disk link", body)
			}
		})
	}
}
