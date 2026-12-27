package web

import (
	"bytes"
	"io/fs"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestPrimaryNavigationTracksNestedPages(t *testing.T) {
	s, _ := newServer(t)
	for _, tc := range []struct{ path, href string }{
		{"/machines/compliance", "/machines#machines"},
		{"/reports/software", "/reports"}, {"/reports/enrollment", "/reports"},
		{"/reports/install", "/reports"}, {"/reports/profile", "/reports"}, {"/reports/updates", "/reports"},
		{"/tenant/schedules", "/tenant/maintenance"}, {"/tenant/certificates", "/tenant/maintenance"},
		{"/tenant/disk-alerts", "/tenant/maintenance"}, {"/tenant/offline-alerts", "/tenant/maintenance"},
		{"/tenant/verifiers", "/tenant/maintenance"},
		{"/readiness", "/machines#machines"}, {"/signins", "/apps"},
		{"/channels", "/tenant/maintenance"}, {"/secrets", "/tenant/maintenance"},
		{"/attention/loops", "/machines/diagnostics"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			body := get(t, s, tc.path)
			start := strings.Index(body, `<aside class="sidebar">`)
			end := strings.Index(body[start:], `</aside>`)
			nav := body[start : start+end]
			if strings.Count(nav, `aria-current="page"`) != 1 {
				t.Fatal("primary navigation must have exactly one current workload")
			}
			if !strings.Contains(nav, `href="`+tc.href+`" class="nav-item on" aria-current="page"`) {
				t.Fatalf("wrong selected workload for %s", tc.path)
			}
		})
	}
}

func TestAccountLayoutPreservesEscapingAndFormState(t *testing.T) {
	s, _ := newServer(t)
	for _, setup := range []bool{false, true} {
		rec := httptest.NewRecorder()
		s.RenderAccountForm(rec, AccountForm{Setup: setup, Next: `/machines?name=<script>`, Error: `<script>alert("error")</script>`})
		body := rec.Body.String()
		for _, want := range []string{`name="viewport"`, `id="main-content"`, `class="account-content"`, `role="alert"`, `name="next" value="/machines?name=&lt;script&gt;"`, `&lt;script&gt;alert`, `</main></body></html>`} {
			if !strings.Contains(body, want) {
				t.Errorf("setup=%t missing %s", setup, want)
			}
		}
		if strings.Contains(body, `<script>alert`) {
			t.Fatal("account error was not escaped")
		}
	}
	tmpl := NewAccountTemplate("test", `{{template "account-head" .Title}}<h1>{{.Title}}</h1>{{template "account-foot" .}}`)
	var b bytes.Buffer
	if err := tmpl.Execute(&b, struct{ Title string }{`<script>title</script>`}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), `<script>title`) {
		t.Fatal("account title was not escaped")
	}
}

// Unstyled aliases can pass empty-page smoke tests and break populated layouts.
func TestTemplatesUseSharedLayoutClasses(t *testing.T) {
	paths, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		t.Fatal(err)
	}
	aliases := regexp.MustCompile(`class="(?:card|page-header|kpis|kpi|n|l|bad|badge)(?:"|\s)`)
	for _, path := range paths {
		raw, err := templateFS.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if aliases.Match(raw) {
			t.Errorf("%s uses an unstyled layout alias; use the shared panel/metric/status classes", path)
		}
	}
}

func TestChannelBindingFormRequiresAvailableChannels(t *testing.T) {
	s, _ := newServer(t)
	for _, admin := range []bool{false, true} {
		for _, populated := range []bool{false, true} {
			view := &channelsView{}
			if populated {
				view.Rows = []channelRow{{ID: "review", Kind: "webhook", Status: "ready"}}
			}
			req := operatorauth.WithPrincipal(httptest.NewRequest("GET", "/channels", nil), diskWebPrincipal(admin, true, "fixture"))
			rec := httptest.NewRecorder()
			s.render(rec, req, "channels.html", page{Title: "Channels", Nav: "channels", Channels: view})
			body := rec.Body.String()
			if !strings.Contains(body, "</html>") {
				t.Fatal("incomplete channels page")
			}
			if got := strings.Contains(body, `action="/channels/bind"`); got != (admin && populated) {
				t.Errorf("admin=%t populated=%t binding form=%t", admin, populated, got)
			}
			if !admin && strings.Contains(body, `action="/channels/`) {
				t.Fatal("viewer has channel mutation actions")
			}
		}
	}
}

type diskActionFixture struct {
	name, template string
	data           page
	want, absent   []string
}

// diskActionFixtures are the disk pages in each state that decides which
// actions render. TestInterfacePopulatedPreview exports them for review.
func diskActionFixtures() []diskActionFixture {
	writesOff := store.DiskOpsStatus{MachineID: "machine-fixture", Thresholds: store.DefaultDiskPolicy().Thresholds}
	writesOn := writesOff
	writesOn.WritesEnabled = true
	policies := []store.OpsPolicy{{ID: "disk-default", Revision: 1}}
	schedules := []store.Schedule{
		{ID: "safe-clean", Name: "safe-disk-user", ScriptID: "disk-safe-clean-v2", Cron: "17 3 * * *", Revision: 1},
		{ID: "safe-compare", Name: "compare-disk-user", ScriptID: "disk-safe-preview-v2", Cron: "17 4 * * *", Revision: 1, Enabled: true},
		{ID: "deep-report", Name: "deep-disk-weekly", ScriptID: "disk-deep-report-v1", Cron: "17 5 * * 0", Revision: 1, Enabled: true},
	}
	machine := func(status store.DiskOpsStatus, policies []store.OpsPolicy) page {
		return page{Title: "Disk", DiskMachine: &diskMachinePage{CleanupAvailable: status.WritesEnabled, Status: status, Policies: policies, Schedules: schedules}}
	}
	review := func(status store.DiskOpsStatus, readOnly bool) page {
		return page{Title: "Review disk operation", DiskMachine: &diskMachinePage{Status: status, ReadOnly: readOnly, Review: localized("disk.op.cleanup"), Request: `{"script_id":"disk-safe-clean-v2"}`, Digest: "sha256:" + strings.Repeat("a", 64), Key: "fixture-key", Operation: "script"}}
	}
	deadline := time.Date(2026, 10, 1, 12, 30, 0, 0, time.UTC)
	action := func(writes bool) page {
		m := store.DiskManifest{ID: "manifest-fixture", MachineID: "machine-fixture", Action: "quarantine", PolicyID: "disk-default", PolicyRevision: 1, Reason: "Retain an obsolete release archive", Deadline: deadline}
		return page{Title: "Confirm disk action", DiskAction: &diskActionView{Manifest: m, Preview: store.DiskActionPreview{ManifestID: m.ID, Digest: "sha256:" + strings.Repeat("b", 64)}, RequestJSON: `{"id":"approval-fixture","decision":"approved"}`, Key: "fixture-key", WritesEnabled: writes}}
	}
	approval := func(writes bool) page {
		a := store.OpsApproval{ID: "approval-fixture", State: "pending", MachineID: "machine-fixture", Operation: "quarantine", PolicyID: "disk-default", PolicyRevision: 1, Deadline: deadline}
		decision := store.OpsApprovalDecisionResult{Approval: a, Request: store.OpsApprovalDecisionRequest{ID: a.ID, Decision: "approved", PolicyRevision: 1, Deadline: deadline, Reason: "reviewed the exact item manifest"}, PreviewDigest: "sha256:" + strings.Repeat("c", 64)}
		return page{Title: "Review approval decision", Nav: "tenant-approvals", DiskApprovalReview: &diskApprovalReviewPage{Preview: decision, IdempotencyKey: "fixture-key", WritesEnabled: writes}}
	}
	policy := func(writes bool) page {
		preview := store.DiskPolicyResult{Policy: store.OpsPolicy{ID: "disk-default", Revision: 2}, ExpectedRevision: 1, ExpiresAt: deadline, PreviewDigest: "sha256:" + strings.Repeat("d", 64)}
		return page{Title: "Review disk policy", Nav: "tenant-disk-policies", DiskPolicyReview: &diskPolicyReviewPage{Preview: preview, Body: "{}", Reason: "retain older temporary files", IdempotencyKey: "fixture-key", WritesEnabled: writes}}
	}
	const writesNextStep = "<p>Disk changes are off on this Hub.</p>"
	return []diskActionFixture{
		{"disk-no-policy", "disk_machine.html", page{Title: "Disk", DiskMachine: &diskMachinePage{Status: writesOn}}, []string{"No disk policy yet."}, []string{`name="policy_id"`, "Create a disk policy first"}},
		{"disk-writes-disabled", "disk_machine.html", machine(writesOff, policies), []string{writesNextStep, `value="preview"`, `name="schedule_id" value="safe-compare"`, `name="schedule_id" value="deep-report"`}, []string{`value="cleanup"`, `name="schedule_id" value="safe-clean"`, "--disk-ops-v2-writes"}},
		{"disk-writes-enabled", "disk_machine.html", machine(writesOn, policies), []string{`value="cleanup"`, `name="schedule_id" value="safe-clean"`, `name="schedule_id" value="safe-compare"`, `name="schedule_id" value="deep-report"`}, nil},
		{"disk-review-writes-disabled", "disk_machine.html", review(writesOff, false), []string{writesNextStep}, []string{"Apply reviewed operation", "Disk writes are disabled.", "--disk-ops-v2-writes"}},
		{"disk-review-read-only", "disk_machine.html", review(writesOff, true), []string{"Apply reviewed operation"}, []string{writesNextStep}},
		{"disk-action-writes-disabled", "disk_action.html", action(false), []string{writesNextStep}, []string{`action="/disk-actions/apply"`, "--disk-ops-v2-writes"}},
		{"disk-action", "disk_action.html", action(true), []string{`action="/disk-actions/apply"`}, []string{writesNextStep}},
		{"disk-approval-review-writes-disabled", "disk_approval_review.html", approval(false), []string{writesNextStep}, []string{`action="/tenant/approvals/apply"`, "--disk-ops-v2-writes"}},
		{"disk-approval-review", "disk_approval_review.html", approval(true), []string{`action="/tenant/approvals/apply"`}, []string{writesNextStep}},
		{"disk-policy-review-writes-disabled", "disk_policy_review.html", policy(false), []string{writesNextStep}, []string{`action="/tenant/disk-policies/apply"`, "--disk-ops-v2-writes"}},
		{"disk-policy-review", "disk_policy_review.html", policy(true), []string{`action="/tenant/disk-policies/apply"`}, []string{writesNextStep}},
	}
}

func renderDiskActionFixture(s *Server, f diskActionFixture) *httptest.ResponseRecorder {
	r := operatorauth.WithPrincipal(httptest.NewRequest("GET", "/", nil), diskWebPrincipal(true, false, ""))
	rec := httptest.NewRecorder()
	s.render(rec, r, f.template, f.data)
	return rec
}

var disabledControl = regexp.MustCompile(`<[a-z]+\b[^>]*\sdisabled(?:[\s=>]|/>)`)

// An action the operator cannot use is left out, never rendered disabled.
func TestDiskPagesOmitUnavailableActions(t *testing.T) {
	s, _ := newServer(t)
	for _, f := range diskActionFixtures() {
		t.Run(f.name, func(t *testing.T) {
			rec := renderDiskActionFixture(s, f)
			body := rec.Body.String()
			if rec.Code != 200 || !strings.Contains(body, "</html>") {
				t.Fatalf("incomplete page (status %d)", rec.Code)
			}
			if control := disabledControl.FindString(body); control != "" {
				t.Errorf("renders a disabled control: %s", control)
			}
			for _, want := range f.want {
				if !strings.Contains(body, want) {
					t.Errorf("missing %s", want)
				}
			}
			for _, absent := range f.absent {
				if strings.Contains(body, absent) {
					t.Errorf("shows %s", absent)
				}
			}
		})
	}
}
