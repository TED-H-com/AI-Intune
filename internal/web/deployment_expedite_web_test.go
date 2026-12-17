package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func renderDeploymentCreateReview(t *testing.T, s *Server, language string, review *deploymentCreateReview) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/deployments?view=new", nil)
	if language != "" {
		req.Header.Set("Accept-Language", language)
	}
	s.render(rec, req, "deployment_create_review.html", page{Title: "review", DeploymentCreateReview: review})
	body := html.UnescapeString(rec.Body.String())
	if !strings.Contains(body, "</html>") {
		t.Fatalf("create review was cut short: %s", tail(body, 400))
	}
	return body
}

// Only a Stable review that the wait after its canary still holds back has a
// wait to skip. A wait that is over, a canary preview, a preview with no wait
// and the expedite review itself offer nothing.
func TestStableWaitRunningOnlyWhileTheWaitHoldsAStablePreview(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	later, earlier := now.Add(20*time.Hour), now.Add(-time.Hour)
	preview := func(channel string, earliest *time.Time) operator.DeploymentCreatePreviewResult {
		return operator.DeploymentCreatePreviewResult{Channel: channel, PreviewedAt: now,
			Promotion: &operator.DeploymentPromotionPreview{EarliestAt: earliest}}
	}
	if until, ok := stableWaitRunning(preview("stable", &later)); !ok || !until.Equal(later) {
		t.Fatalf("running wait = %v %t", until, ok)
	}
	expedited := preview("stable", nil)
	expedited.Expedite = &operator.DeploymentExpeditePreview{SkippedUntil: &later}
	for name, p := range map[string]operator.DeploymentCreatePreviewResult{
		"wait over":       preview("stable", &earlier),
		"no wait":         preview("stable", nil),
		"canary":          preview("canary", &later),
		"no promotion":    {Channel: "stable", PreviewedAt: now},
		"expedite review": expedited,
	} {
		if _, ok := stableWaitRunning(p); ok {
			t.Errorf("%s offered a wait to skip", name)
		}
	}
}

// The plain Stable review offers Skip the wait with the plan carried over and
// a reason to fill in, in both languages, and only when the handler marked it.
func TestStableCreateReviewOffersSkipTheWait(t *testing.T) {
	s, _ := newServer(t)
	until := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	review := &deploymentCreateReview{
		Preview: operator.DeploymentCreatePreviewResult{
			Channel: "stable", BatchSize: 2, ExecutionTimeoutSeconds: 600,
			Artifact:  operator.DeploymentArtifactPreview{Version: "2026.9.8", SHA256: strings.Repeat("b", 64)},
			Promotion: &operator.DeploymentPromotionPreview{Blockers: []string{"stable_promotion_locked"}, EarliestAt: &until},
			Blockers:  []string{"stable_promotion_locked"},
		},
		Reason: "vendor security fix", CapabilityAllowed: true, CanSkipWait: true, WaitEndsAt: until,
	}
	when := until.Local().Format("2006-01-02 15:04")
	for language, wants := range map[string][]string{
		"en":      {mustText(t, navigationLocaleEnglish, "deployment.expedite.offer", when), "Review skipping the wait", "Why skip the wait (kept in the audit log)"},
		"zh-Hant": {"Stable 要在 Canary 發布之後等到 " + when, "檢視略過等候", "略過等候的理由（記入稽核紀錄）"},
	} {
		body := renderDeploymentCreateReview(t, s, language, review)
		for _, want := range append(wants,
			`action="/deployments/expedite-preview"`, `name="reason" value="vendor security fix"`,
			`name="channel" value="stable"`, `name="batch_size" value="2"`,
			`name="artifact_sha256" value="`+strings.Repeat("b", 64)+`"`) {
			if !strings.Contains(body, want) {
				t.Errorf("%s review is missing %q", language, want)
			}
		}
		if strings.Contains(body, `action="/deployments/expedite"`) {
			t.Errorf("%s plain review posts to the expedite apply", language)
		}
	}
	review.CanSkipWait = false
	if body := renderDeploymentCreateReview(t, s, "en", review); strings.Contains(body, "/deployments/expedite-preview") {
		t.Fatal("a review the handler did not mark offered Skip the wait")
	}
}

// The expedite review names the canary, the business days and when the wait
// would end, keeps the reason for the confirm and posts to the expedite apply.
// A viewer without admin sees the review and no confirm.
func TestExpediteReviewNamesWhatIsSkipped(t *testing.T) {
	s, _ := newServer(t)
	until := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	canary := "dep-canary-1"
	review := &deploymentCreateReview{
		Preview: operator.DeploymentCreatePreviewResult{
			Channel: "stable", BatchSize: 1, ExecutionTimeoutSeconds: 600, CreateAllowed: true, PreviewDigest: "digest-1",
			Artifact:  operator.DeploymentArtifactPreview{Version: "2026.9.8", SHA256: strings.Repeat("c", 64)},
			Promotion: &operator.DeploymentPromotionPreview{Allowed: true},
			Expedite:  &operator.DeploymentExpeditePreview{CanaryDeploymentID: &canary, SoakBusinessDays: 2, SkippedUntil: &until},
		},
		Reason: "vendor security fix", IdempotencyKey: "web-deployment-expedite-1",
		CapabilityAllowed: true, Expedite: true,
	}
	when := until.Local().Format("2006-01-02 15:04")
	for language, wants := range map[string][]string{
		"en":      {"Skip the Stable wait for 2026.9.8", "What is skipped", "2 business days", when, "Skip the wait and create the deployment"},
		"zh-Hant": {"略過 2026.9.8 的 Stable 等候", "略過的內容", "2 個工作天", when, "略過等候並建立部署"},
	} {
		body := renderDeploymentCreateReview(t, s, language, review)
		for _, want := range append(wants, `href="/deployments/dep-canary-1"`, `action="/deployments/expedite"`,
			`name="reason" value="vendor security fix"`, `name="preview_digest" value="digest-1"`) {
			if !strings.Contains(body, want) {
				t.Errorf("%s expedite review is missing %q", language, want)
			}
		}
		if strings.Contains(body, `action="/deployments"`) || strings.Contains(body, "/deployments/expedite-preview") {
			t.Errorf("%s expedite review posts to the plain create or offers itself again", language)
		}
	}
	review.CapabilityAllowed = false
	if body := renderDeploymentCreateReview(t, s, "en", review); strings.Contains(body, `action="/deployments/expedite"`) {
		t.Fatal("a viewer without admin got the expedite confirm")
	}

	over := *review
	over.CapabilityAllowed = true
	over.Preview.CreateAllowed, over.Preview.Blockers = false, []string{"stable_wait_over"}
	over.Preview.Expedite = &operator.DeploymentExpeditePreview{CanaryDeploymentID: &canary, SoakBusinessDays: 1, WaitAlreadyOver: true}
	body := renderDeploymentCreateReview(t, s, "en", &over)
	for _, want := range []string{"Already over", "<dd>1 business day</dd>", mustText(t, navigationLocaleEnglish, "deployment.blocker.stable_wait_over")} {
		if !strings.Contains(body, want) {
			t.Errorf("wait-over review is missing %q", want)
		}
	}
	if strings.Contains(body, `action="/deployments/expedite"`) || strings.Contains(body, "stable_wait_over") {
		t.Fatal("wait-over review offered the confirm or showed the wire token")
	}
}

// The expedite preview needs a reason before it asks the Hub anything, and a
// channel other than Stable is refused by the operator service.
func TestExpeditePreviewRefusesWithoutAReasonOrOffStable(t *testing.T) {
	s, st := newServer(t)
	form := url.Values{
		"channel": {"stable"}, "version": {"2026.9.8"}, "artifact_sha256": {strings.Repeat("d", 64)},
		"batch_size": {"1"}, "execution_timeout_seconds": {"600"}, "irreversible": {"false"}, "reason": {"  "},
	}
	rec := postForm(t, s, "/deployments/expedite-preview", form)
	body := html.UnescapeString(rec.Body.String())
	if rec.Code != http.StatusBadRequest || rec.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(body, "Write why the wait is skipped.") || !strings.Contains(body, "Skip the wait preview not created") {
		t.Fatalf("blank reason preview=%d: %s", rec.Code, body)
	}
	form.Set("reason", "vendor security fix")
	form.Set("channel", "canary")
	rec = postFormInLanguage(t, s, "/deployments/expedite-preview", form, "zh-Hant")
	body = html.UnescapeString(rec.Body.String())
	if rec.Code != http.StatusBadRequest || !strings.Contains(body, "沒有建立略過等候的預覽") {
		t.Fatalf("canary expedite preview=%d: %s", rec.Code, body)
	}
	if got := tableCounts(t, st, "deployments")["deployments"]; got != 0 {
		t.Fatalf("expedite previews created %d deployments", got)
	}
}

// A confirm whose digest no longer matches is refused under the expedite's
// own headline and audit action, and creates nothing.
func TestExpediteApplyRefusesAStaleReviewUnderItsOwnAction(t *testing.T) {
	s, st := newServer(t)
	form := url.Values{
		"channel": {"stable"}, "version": {"2026.9.8"}, "artifact_sha256": {strings.Repeat("d", 64)},
		"batch_size": {"1"}, "execution_timeout_seconds": {"600"}, "irreversible": {"false"},
		"reason": {"vendor security fix"}, "preview_digest": {"stale-digest"}, "idempotency_key": {"web-deployment-expedite-stale"},
		"confirm_channel": {"stable"}, "confirm_version": {"2026.9.8"},
	}
	rec := postForm(t, s, "/deployments/expedite", form)
	body := html.UnescapeString(rec.Body.String())
	if rec.Code < 400 || rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(body, "Stable wait not skipped") {
		t.Fatalf("stale expedite apply=%d: %s", rec.Code, body)
	}
	if got := tableCounts(t, st, "deployments")["deployments"]; got != 0 {
		t.Fatalf("stale expedite created %d deployments", got)
	}
	entries, err := st.Audit("", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Action == store.AuditDeploymentCreate {
			t.Fatalf("expedite apply wrote a create audit row: %+v", entry)
		}
	}
}

// A Stable deployment that skipped the wait carries an Expedited badge and
// says who skipped it, why, after which canary and when the wait would have
// ended, and which attempt a retry carried it over from.
func TestDeploymentPageShowsTheExpeditedBadge(t *testing.T) {
	s, st := newServer(t)
	// The Stable fixture moves its machine out of canary, so it goes first.
	stable, stableJobs, _ := webDeployment(t, st, "stable", "expedite-stable-target")
	if _, err := st.DB().Exec(`UPDATE jobs SET state=?, terminal_at=? WHERE job_id=?`,
		deploy.Succeeded, time.Now().UTC().Format(time.RFC3339), stableJobs[0].JobID); err != nil {
		t.Fatal(err)
	}
	if changed, err := st.SetDeploymentState(stable.DeploymentID, store.DeploymentRunning, store.DeploymentFinished, time.Now().UTC()); err != nil || !changed {
		t.Fatalf("finish stable changed=%t err=%v", changed, err)
	}
	canary, _, _ := webDeployment(t, st, "canary", "expedite-canary-target")
	plain := get(t, s, "/deployments/"+stable.DeploymentID)
	if strings.Contains(plain, "Expedited") || strings.Contains(plain, `id="stable-wait-skipped"`) {
		t.Fatal("a deployment that waited shows the Expedited badge")
	}
	approvedAt := time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)
	until := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	if _, err := st.DB().Exec(`INSERT INTO deployment_expedites
 (deployment_id,canary_deployment_id,reason,approved_by_subject,approved_at,skipped_business_days,skipped_until,inherited_from)
 VALUES (?,?,?,?,?,?,?,?)`, stable.DeploymentID, canary.DeploymentID, "vendor security fix", "tailscale-user:42",
		approvedAt.Format(time.RFC3339Nano), 2, until.Format(time.RFC3339Nano), canary.DeploymentID); err != nil {
		t.Fatal(err)
	}
	approved, ends := approvedAt.Local().Format("2006-01-02 15:04"), until.Local().Format("2006-01-02 15:04")
	for language, wants := range map[string][]string{
		"": {">Expedited<", "Stable wait skipped", "tailscale-user:42 skipped the 2 business-day wait on " + approved,
			"could not have started before " + ends, "Reason: vendor security fix", "carries the skip over from an earlier attempt"},
		"zh-Hant": {">已略過等候<", "已略過 Stable 等候", "tailscale-user:42 略過了 2 個工作天的等候（" + approved + "）",
			"最早要到 " + ends + " 才能開始", "理由：vendor security fix", "這次重試沿用先前嘗試的略過"},
	} {
		body := html.UnescapeString(getInLanguage(t, s, "/deployments/"+stable.DeploymentID, language))
		for _, want := range append(wants, `class="expedited-badge"`, `href="/deployments/`+canary.DeploymentID+`"`) {
			if !strings.Contains(body, want) {
				t.Errorf("%q deployment page is missing %q", language, want)
			}
		}
	}
	if canaryPage := get(t, s, "/deployments/"+canary.DeploymentID); strings.Contains(canaryPage, `id="stable-wait-skipped"`) {
		t.Fatal("the canary's own page shows the expedite of the Stable deployment")
	}
}
