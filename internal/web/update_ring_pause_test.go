package web

import (
	"html"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// ringPauseApplyForm is the confirm form a pause or resume review carries.
func ringPauseApplyForm(t *testing.T, body string, withReason bool) url.Values {
	t.Helper()
	form := url.Values{
		"preview_digest":    {hiddenFormValue(t, body, "preview_digest")},
		"expected_revision": {hiddenFormValue(t, body, "expected_revision")},
		"idempotency_key":   {hiddenFormValue(t, body, "idempotency_key")},
	}
	if withReason {
		// A browser sends the attribute's decoded value.
		form.Set("reason", html.UnescapeString(hiddenFormValue(t, body, "reason")))
	}
	return form
}

// A ring is paused from its page through a review, with a reason that the
// ring and the deployment it stops both show. Resume clears the ring only:
// the stopped deployment stays paused and the receipt links it.
func TestRingPauseIsReviewedStopsTheNextBatchAndResumeLeavesTheDeploymentPaused(t *testing.T) {
	s, st := newServer(t)
	d, jobs, _ := webDeployment(t, st, "canary", "ring-first", "ring-second")
	base := "/updates/rings/canary"

	for _, path := range []string{base + "/pause-preview", base + "/pause", base + "/resume-preview", base + "/resume"} {
		if rec := doGet(t, s, path); rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("GET %s = %d, want 405", path, rec.Code)
		}
	}
	open := getInLanguage(t, s, base, "")
	if !showsEnglish(t, open, "update_ring.pause.heading") || !showsEnglish(t, open, "update_ring.pause.summary") ||
		!strings.Contains(open, `action="`+base+`/pause-preview"`) || strings.Contains(open, `action="`+base+`/resume-preview"`) {
		t.Fatalf("open ring page did not offer Pause only: %s", pageContent(open))
	}

	empty := postFormInLanguage(t, s, base+"/pause-preview", url.Values{"reason": {"  "}}, "zh-Hant")
	if empty.Code != http.StatusBadRequest || !strings.Contains(empty.Body.String(), "暫停更新環必須留下理由") {
		t.Fatalf("empty ring pause reason = %d %s", empty.Code, empty.Body.String())
	}
	long := postForm(t, s, base+"/pause-preview", url.Values{"reason": {strings.Repeat("x", 501)}})
	if long.Code != http.StatusBadRequest || !showsEnglish(t, long.Body.String(), "deployment.refusal.reason_long") {
		t.Fatalf("long ring pause reason = %d %s", long.Code, long.Body.String())
	}
	if rec := postForm(t, s, base+"/pause-preview?x=1", url.Values{"reason": {"why"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("pause preview with a query = %d", rec.Code)
	}
	if rec := postForm(t, s, "/updates/rings/beta/pause-preview", url.Values{"reason": {"why"}}); rec.Code != http.StatusNotFound ||
		!showsEnglish(t, rec.Body.String(), "update_rings.not_found") {
		t.Fatalf("pause preview of an unknown ring = %d %s", rec.Code, rec.Body.String())
	}

	const reason = "waiting on the <OpenClaw> 2.4 fix"
	preview := postForm(t, s, base+"/pause-preview", url.Values{"reason": {reason}})
	body := preview.Body.String()
	if preview.Code != http.StatusOK || preview.Header().Get("Cache-Control") != "no-store" ||
		!showsEnglish(t, body, "update_ring.pause.title", "Canary") || !showsEnglish(t, body, "update_ring.review.pause_rule") ||
		!showsEnglish(t, body, "update_ring.review.pause_effect") || !strings.Contains(body, `href="/deployments/`+d.DeploymentID+`"`) ||
		strings.Contains(body, "<OpenClaw>") {
		t.Fatalf("pause preview=%d cache=%q: %s", preview.Code, preview.Header().Get("Cache-Control"), pageContent(body))
	}
	if ring, err := st.UpdateRingByID("canary"); err != nil || ring.Paused {
		t.Fatalf("pause preview changed the ring: %+v err=%v", ring, err)
	}
	apply := ringPauseApplyForm(t, body, true)
	if apply.Get("reason") != reason {
		t.Fatalf("review carried reason %q, want %q", apply.Get("reason"), reason)
	}

	badRevision := url.Values{}
	for k, v := range apply {
		badRevision[k] = v
	}
	badRevision.Set("expected_revision", "01")
	if rec := postForm(t, s, base+"/pause", badRevision); rec.Code != http.StatusBadRequest ||
		!showsEnglish(t, rec.Body.String(), "update_ring.form.revision") {
		t.Fatalf("pause with a non-canonical revision = %d %s", rec.Code, rec.Body.String())
	}
	stale := url.Values{}
	for k, v := range apply {
		stale[k] = v
	}
	stale.Set("preview_digest", "sha256:"+strings.Repeat("0", 64))
	stale.Set("idempotency_key", "web-ring-stale-key")
	if rec := postForm(t, s, base+"/pause", stale); rec.Code != http.StatusPreconditionFailed ||
		!showsEnglish(t, rec.Body.String(), "action.refusal.preview_stale") {
		t.Fatalf("pause with a stale digest = %d %s", rec.Code, rec.Body.String())
	}

	done := postForm(t, s, base+"/pause", apply)
	if done.Code != http.StatusOK || done.Header().Get("Cache-Control") != "no-store" ||
		!showsEnglish(t, done.Body.String(), "update_ring.done.pause") ||
		!showsEnglish(t, done.Body.String(), "update_ring.done.pause_summary", "Canary") {
		t.Fatalf("pause = %d %s", done.Code, pageContent(done.Body.String()))
	}
	ring, err := st.UpdateRingByID("canary")
	if err != nil || !ring.Paused || ring.PauseReason != reason || ring.PausedBy == "" || ring.Revision != 2 {
		t.Fatalf("ring after pause=%+v err=%v", ring, err)
	}
	if replay := postForm(t, s, base+"/pause", apply); replay.Code != http.StatusOK ||
		!showsEnglish(t, replay.Body.String(), "update_ring.done.pause.replayed") {
		t.Fatalf("pause replay = %d %s", replay.Code, replay.Body.String())
	}
	again := postForm(t, s, base+"/pause-preview", url.Values{"reason": {"another"}})
	if again.Code != http.StatusOK || strings.Contains(again.Body.String(), `name="preview_digest"`) ||
		!showsEnglish(t, again.Body.String(), "update_ring.blocker.ring_already_paused") {
		t.Fatalf("pause preview of a paused ring = %d %s", again.Code, pageContent(again.Body.String()))
	}

	paused := getInLanguage(t, s, base, "zh-Hant")
	if !strings.Contains(paused, `action="`+base+`/resume-preview"`) || strings.Contains(paused, `action="`+base+`/pause-preview"`) ||
		!strings.Contains(paused, "恢復這個環") {
		t.Fatalf("paused ring page did not offer Resume only: %s", pageContent(paused))
	}

	// The job already sent finishes; the next batch does not open, and the
	// deployment stops with the ring's reason.
	now := time.Now().UTC().Truncate(time.Second)
	succeedDeploymentJob(t, st, jobs[0], now)
	_, openErr := st.OpenDeploymentBatch(d.DeploymentID, 2, now)
	kind, deterministic := store.DeploymentBoundaryPauseKind(openErr)
	if !deterministic || kind != store.DeploymentPauseRing {
		t.Fatalf("open batch in a paused ring err=%v kind=%q", openErr, kind)
	}
	if changed, err := st.PauseDeploymentAtBoundary(d.DeploymentID, 1, kind, openErr.Error(), now); err != nil || !changed {
		t.Fatalf("ring boundary pause changed=%v err=%v", changed, err)
	}
	deployment := "/deployments/" + d.DeploymentID
	for locale, wants := range map[string][]string{
		"en":      {"The Canary ring was paused, so this deployment stopped after batch 1", "Reason the ring was paused: " + reason, "because a person paused the Canary ring"},
		"zh-Hant": {"Canary 環已暫停，所以這個部署在第 1 批之後停住", "暫停更新環的理由：" + reason, "因為有人員暫停了 Canary 環"},
	} {
		page := getInLanguage(t, s, deployment, locale)
		for _, want := range wants {
			if !strings.Contains(htmlUnescape(page), want) {
				t.Errorf("%s deployment page missing %q", locale, want)
			}
		}
		if !strings.Contains(page, `href="/updates/rings/canary"`) || strings.Contains(page, "safety gate") {
			t.Errorf("%s deployment page did not link the ring or still blames the safety gate", locale)
		}
	}
	cont := postForm(t, s, deployment+"/continue-preview", url.Values{})
	if cont.Code != http.StatusOK || strings.Contains(cont.Body.String(), `name="preview_digest"`) ||
		!showsEnglish(t, cont.Body.String(), "deployment.blocker.ring_paused") {
		t.Fatalf("continue preview in a paused ring = %d %s", cont.Code, pageContent(cont.Body.String()))
	}

	resume := postFormInLanguage(t, s, base+"/resume-preview", url.Values{}, "zh-Hant")
	if resume.Code != http.StatusOK || !strings.Contains(resume.Body.String(), "恢復 Canary 環") ||
		!strings.Contains(resume.Body.String(), `href="/deployments/`+d.DeploymentID+`"`) {
		t.Fatalf("resume preview = %d %s", resume.Code, pageContent(resume.Body.String()))
	}
	if rec := postForm(t, s, base+"/resume-preview", url.Values{"reason": {"no"}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("resume preview with a reason field = %d", rec.Code)
	}
	resumed := postForm(t, s, base+"/resume", ringPauseApplyForm(t, resume.Body.String(), false))
	if resumed.Code != http.StatusOK || !showsEnglish(t, resumed.Body.String(), "update_ring.done.resume") ||
		!showsEnglish(t, resumed.Body.String(), "update_ring.done.resume_effect") ||
		!strings.Contains(resumed.Body.String(), `href="/deployments/`+d.DeploymentID+`"`) {
		t.Fatalf("resume = %d %s", resumed.Code, pageContent(resumed.Body.String()))
	}
	if ring, err := st.UpdateRingByID("canary"); err != nil || ring.Paused {
		t.Fatalf("ring after resume=%+v err=%v", ring, err)
	}
	if view, err := st.DeploymentView(d.DeploymentID, time.Now().UTC()); err != nil || view.State != store.DeploymentPaused {
		t.Fatalf("resume changed the stopped deployment: %+v err=%v", view, err)
	}

	entries, err := st.Audit("", 50)
	seen := map[store.AuditAction]bool{}
	for _, entry := range entries {
		if entry.OK && entry.Subject == "canary" {
			seen[entry.Action] = true
		}
	}
	if err != nil || !seen[store.AuditRingPause] || !seen[store.AuditRingResume] {
		t.Fatalf("ring audit missing: %+v err=%v", entries, err)
	}
	events, _ := st.HubEventsBetween(d.CreatedAt, time.Now().UTC().Add(time.Second))
	kinds := map[string]bool{}
	for _, event := range events {
		kinds[event.Kind] = true
	}
	if !kinds[store.HubUpdateRingPaused] || !kinds[store.HubUpdateRingResumed] {
		t.Fatalf("ring Hub events missing: %+v", events)
	}
	history := getInLanguage(t, s, "/audit", "")
	if !showsEnglish(t, history, "history.audit.action.ring_pause") || !showsEnglish(t, history, "history.audit.action.ring_resume") {
		t.Fatalf("audit page does not name the ring actions")
	}
}

// The Updates page says first that a paused ring cannot start a deployment,
// before the previews of what it would do once resumed.
func TestUpdatesPageSaysFirstThatAPausedRingCannotStartADeployment(t *testing.T) {
	s, st := newServer(t)
	dir := t.TempDir()
	writeWebCatalogArtifact(t, dir, "2026.9.2", []byte("ring pause updates artifact"), true)
	s.SetArtifactsDir(dir)
	if err := st.SetMachineChannel(onlineMachine(t, st, "paused-ring-device"), "canary"); err != nil {
		t.Fatal(err)
	}
	if body := getInLanguage(t, s, "/updates", ""); strings.Contains(body, catalogText(t, "en", "maintenance.updates.ring_paused", "Canary")) {
		t.Fatalf("open ring already reads as paused: %s", pageContent(body))
	}
	preview := postForm(t, s, "/updates/rings/canary/pause-preview", url.Values{"reason": {"holding for the 2.4 fix"}})
	if preview.Code != http.StatusOK {
		t.Fatalf("pause preview = %d %s", preview.Code, preview.Body.String())
	}
	if done := postForm(t, s, "/updates/rings/canary/pause", ringPauseApplyForm(t, preview.Body.String(), true)); done.Code != http.StatusOK {
		t.Fatalf("pause = %d %s", done.Code, done.Body.String())
	}
	for _, lang := range []string{"en", "zh-Hant"} {
		body := getInLanguage(t, s, "/updates", lang)
		label := catalogText(t, lang, "update_rings.ring.canary")
		note := strings.Index(body, catalogText(t, lang, "maintenance.updates.ring_paused", label))
		firstPreview := strings.Index(body, `<span class="mono">2026.9.2</span>`)
		if note < 0 || firstPreview < 0 || note > firstPreview || !strings.Contains(body, `href="/updates/rings/canary"`) {
			t.Fatalf("%s Updates page note=%d preview=%d: %s", lang, note, firstPreview, pageContent(body))
		}
		if n := strings.Count(body, catalogText(t, lang, "deployment.create.ring_paused.label")); n != 1 {
			t.Fatalf("%s Updates page names %d paused rings, want only Canary", lang, n)
		}
	}
}
