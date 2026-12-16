package web

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// ringSoakApplyForm is the confirm form a soak review carries.
func ringSoakApplyForm(t *testing.T, body string) url.Values {
	t.Helper()
	form := url.Values{}
	for _, name := range []string{"business_days", "reason", "preview_digest", "expected_revision", "idempotency_key"} {
		// A browser sends the attribute's decoded value.
		form.Set(name, html.UnescapeString(hiddenFormValue(t, body, name)))
	}
	return form
}

// Stable's wait is changed from the Stable ring page through a review that
// names the latest Canary release and what the change does to it; only an
// admin sees the form, Canary has none, and the change is audited.
func TestRingSoakIsReviewedNamesTheCanaryReleaseAndIsAudited(t *testing.T) {
	s, st := newServer(t)
	base := "/updates/rings/stable"
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	admin := renderWithCapabilities(t, s, base, names)
	if !showsEnglish(t, admin, "update_ring.soak.heading") || !strings.Contains(admin, `action="`+base+`/soak-preview"`) ||
		!strings.Contains(admin, `name="business_days" min="1" max="10" step="1" value="1"`) {
		t.Fatalf("admin Stable page did not offer the wait form: %s", pageContent(admin))
	}
	operatorPage := renderWithCapabilities(t, s, base, operatorauth.CapabilityNames{View: names.View, Operate: names.Operate})
	if strings.Contains(operatorPage, `action="`+base+`/soak-preview"`) || !showsEnglish(t, operatorPage, "update_ring.soak.admins_only") {
		t.Fatalf("operator Stable page offered the wait form: %s", pageContent(operatorPage))
	}
	if canary := renderWithCapabilities(t, s, "/updates/rings/canary", names); strings.Contains(canary, "/soak-preview") ||
		strings.Contains(canary, catalogText(t, "en", "update_ring.soak.heading")) {
		t.Fatalf("Canary page offered a wait form")
	}

	for _, path := range []string{base + "/soak-preview", base + "/soak"} {
		if rec := doGet(t, s, path); rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s = %d, want 405", path, rec.Code)
		}
	}
	for form, want := range map[string]url.Values{
		"update_ring.soak.refusal.days":   {"business_days": {"11"}, "reason": {"why"}},
		"update_ring.soak.refusal.reason": {"business_days": {"2"}, "reason": {"  "}},
	} {
		if rec := postForm(t, s, base+"/soak-preview", want); rec.Code != http.StatusBadRequest ||
			!strings.Contains(html.UnescapeString(rec.Body.String()), strings.Split(catalogText(t, "en", form, 1, 10), "%")[0]) {
			t.Fatalf("soak preview %v = %d %s", want, rec.Code, pageContent(rec.Body.String()))
		}
	}
	if rec := postForm(t, s, base+"/soak-preview", url.Values{"business_days": {"02"}, "reason": {"why"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("soak preview with a non-canonical day count = %d", rec.Code)
	}
	if rec := postForm(t, s, "/updates/rings/canary/soak-preview", url.Values{"business_days": {"2"}, "reason": {"why"}}); rec.Code != http.StatusBadRequest ||
		!showsEnglish(t, rec.Body.String(), "update_ring.soak.refusal.invalid") {
		t.Fatalf("soak preview of Canary = %d %s", rec.Code, pageContent(rec.Body.String()))
	}
	if rec := postForm(t, s, "/updates/rings/beta/soak-preview", url.Values{"business_days": {"2"}, "reason": {"why"}}); rec.Code != http.StatusNotFound {
		t.Fatalf("soak preview of an unknown ring = %d", rec.Code)
	}
	none := postFormInLanguage(t, s, base+"/soak-preview", url.Values{"business_days": {"2"}, "reason": {"why"}}, "zh-Hant")
	if none.Code != http.StatusOK || !strings.Contains(none.Body.String(), "Canary 還沒有完成任何版本") {
		t.Fatalf("soak preview with no Canary release = %d %s", none.Code, pageContent(none.Body.String()))
	}

	// A finished Canary release: the review names it and the gate's reasons
	// after the change, in the page's language.
	d, jobs, _ := webDeployment(t, st, "canary", "soak-first")
	finished := time.Now().UTC().Add(-time.Hour)
	if _, err := st.DB().Exec(`UPDATE jobs SET state=?, terminal_at=? WHERE job_id=?`, deploy.Succeeded, finished.Format(time.RFC3339), jobs[0].JobID); err != nil {
		t.Fatal(err)
	}
	if changed, err := st.SetDeploymentState(d.DeploymentID, store.DeploymentRunning, store.DeploymentFinished, finished); err != nil || !changed {
		t.Fatalf("finish changed=%v err=%v", changed, err)
	}
	const reason = "watch the <2026.9> line longer"
	preview := postForm(t, s, base+"/soak-preview", url.Values{"business_days": {"2"}, "reason": {reason}})
	body := preview.Body.String()
	if preview.Code != http.StatusOK || preview.Header().Get("Cache-Control") != "no-store" ||
		!showsEnglish(t, body, "update_ring.soak.title") || !showsEnglish(t, body, "update_ring.soak.review.rule") ||
		!showsEnglish(t, body, "update_ring.soak.review.both_blocked") || !showsEnglish(t, body, "update_ring.soak.review.reasons_after") ||
		!strings.Contains(body, `href="/deployments/`+d.DeploymentID+`"`) || !strings.Contains(body, catalogText(t, "en", "update_rings.wait.days", 2)) ||
		strings.Contains(body, "<2026.9>") || !strings.Contains(body, "</html>") {
		t.Fatalf("soak preview=%d: %s", preview.Code, pageContent(body))
	}
	zh := postFormInLanguage(t, s, base+"/soak-preview", url.Values{"business_days": {"2"}, "reason": {reason}}, "zh-Hant")
	if zh.Code != http.StatusOK || !strings.Contains(zh.Body.String(), "不論是否變更，這個版本目前都還不能在 Stable 開始") ||
		!strings.Contains(zh.Body.String(), "</html>") {
		t.Fatalf("zh soak preview=%d: %s", zh.Code, pageContent(zh.Body.String()))
	}
	if ring, err := st.UpdateRingByID("stable"); err != nil || ring.SoakBusinessDays != 1 {
		t.Fatalf("soak preview changed the ring: %+v err=%v", ring, err)
	}
	apply := ringSoakApplyForm(t, body)
	if apply.Get("reason") != reason || apply.Get("business_days") != "2" {
		t.Fatalf("review carried %v", apply)
	}
	stale := url.Values{}
	for k, v := range apply {
		stale[k] = v
	}
	stale.Set("preview_digest", "sha256:"+strings.Repeat("0", 64))
	stale.Set("idempotency_key", "web-ring-soak-stale")
	if rec := postForm(t, s, base+"/soak", stale); rec.Code != http.StatusPreconditionFailed ||
		!showsEnglish(t, rec.Body.String(), "action.refusal.preview_stale") {
		t.Fatalf("soak with a stale digest = %d %s", rec.Code, rec.Body.String())
	}
	missing := url.Values{}
	for k, v := range apply {
		if k != "expected_revision" {
			missing[k] = v
		}
	}
	if rec := postForm(t, s, base+"/soak", missing); rec.Code != http.StatusBadRequest {
		t.Fatalf("soak without a revision = %d", rec.Code)
	}

	done := postForm(t, s, base+"/soak", apply)
	if done.Code != http.StatusOK || done.Header().Get("Cache-Control") != "no-store" ||
		!showsEnglish(t, done.Body.String(), "update_ring.soak.done") || !showsEnglish(t, done.Body.String(), "update_ring.soak.done_summary") ||
		!strings.Contains(done.Body.String(), catalogText(t, "en", "update_rings.wait.one_day")) {
		t.Fatalf("soak = %d %s", done.Code, pageContent(done.Body.String()))
	}
	ring, err := st.UpdateRingByID("stable")
	if err != nil || ring.SoakBusinessDays != 2 || ring.Revision != 2 {
		t.Fatalf("ring after soak=%+v err=%v", ring, err)
	}
	if replay := postForm(t, s, base+"/soak", apply); replay.Code != http.StatusOK ||
		!showsEnglish(t, replay.Body.String(), "update_ring.soak.done.replayed") {
		t.Fatalf("soak replay = %d %s", replay.Code, replay.Body.String())
	}
	same := postForm(t, s, base+"/soak-preview", url.Values{"business_days": {"2"}, "reason": {"again"}})
	if same.Code != http.StatusOK || strings.Contains(same.Body.String(), `name="preview_digest"`) ||
		!showsEnglish(t, same.Body.String(), "update_ring.blocker.soak_unchanged") {
		t.Fatalf("soak preview of the same wait = %d %s", same.Code, pageContent(same.Body.String()))
	}
	if page := renderWithCapabilities(t, s, base, names); !strings.Contains(page, `value="2" required`) ||
		!strings.Contains(page, catalogText(t, "en", "update_rings.wait.days", 2)) {
		t.Fatalf("Stable page does not show the new wait: %s", pageContent(page))
	}

	entries, err := st.Audit("", 50)
	var soaks int
	for _, entry := range entries {
		if entry.OK && entry.Action == store.AuditRingSoak && entry.Subject == "stable" && !strings.HasPrefix(entry.Detail, "idempotency replay") {
			soaks++
		}
	}
	if err != nil || soaks != 1 {
		t.Fatalf("soak audit=%d err=%v: %+v", soaks, err, entries)
	}
	events, _ := st.HubEventsBetween(d.CreatedAt, time.Now().UTC().Add(time.Second))
	var changedEvent bool
	for _, event := range events {
		changedEvent = changedEvent || event.Kind == store.HubUpdateRingSoakChanged
	}
	if !changedEvent {
		t.Fatalf("soak Hub event missing: %+v", events)
	}
	if history := getInLanguage(t, s, "/audit", ""); !showsEnglish(t, history, "history.audit.action.ring_soak") {
		t.Fatalf("audit page does not name the soak change")
	}
}
