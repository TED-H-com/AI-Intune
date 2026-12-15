package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const webRemovalRoot = "/home/example-user/.local/share/clawctl/claude-code"

func managedAppsPanel(body string) string {
	start := strings.Index(body, `id="managed-apps"`)
	if start < 0 {
		return ""
	}
	if end := strings.Index(body[start:], `id="action-`); end > 0 {
		return body[start : start+end]
	}
	return body[start:]
}

// removalMain is the page's main content; the language switch outside it
// names the other language in that language.
func removalMain(body string) string {
	start := strings.Index(body, `id="main-content"`)
	end := strings.Index(body, "</main>")
	if start < 0 || end < start {
		return body
	}
	return body[start:end]
}

// removableMachine is an online Linux device whose Agent removes apps and
// has reported AI-Intune's copy of Claude Code.
func removableMachine(t *testing.T, st *store.Store, name string) string {
	t.Helper()
	id := onlineMachine(t, st, name)
	if _, err := st.DB().Exec(`UPDATE machine_registry SET os='Ubuntu 24.04.1 LTS' WHERE machine_id=?`, id); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	c := checkin(now)
	c.PackageRemovalV1 = true
	if err := st.RecordCheckin(id, c, now); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordObservation(id, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		ManagedPackages: []model.ManagedPackage{{PackageID: "claude-code", Root: webRemovalRoot,
			Present: true, Current: "2.1.278", Releases: 1}},
		CLITools: []model.CLITool{{Name: "claude", Present: true, OnPath: true,
			Path: webRemovalRoot + "/current/bin/claude", RealPath: webRemovalRoot + "/releases/2.1.278/bin/claude"}},
	}, now); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestTheMachinePageListsAppsAIIntuneInstalledInBothLanguages(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-panel")
	english := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "en"))
	for _, want := range []string{
		"Apps AI-Intune installed", "Claude Code", "Installed, release 2.1.278",
		`action="/apps/packages/claude-code/removal-preview"`, `name="scope_type" value="machine"`,
		`name="scope_id" value="` + id + `"`, "Review removing Claude Code",
		"deletes only AI-Intune&#39;s copy",
	} {
		if !strings.Contains(english, want) {
			t.Fatalf("English panel lacks %q:\n%s", want, english)
		}
	}
	if hasHan(stripTags(english)) {
		t.Fatalf("English panel has Chinese text:\n%s", english)
	}
	chinese := managedAppsPanel(getInLanguage(t, s, "/machines/"+id, "zh-Hant"))
	for _, want := range []string{"AI-Intune 裝的 App", "已安裝，版本 2.1.278", "檢視移除 Claude Code"} {
		if !strings.Contains(chinese, want) {
			t.Fatalf("zh-Hant panel lacks %q:\n%s", want, chinese)
		}
	}

	plain := onlineMachine(t, st, "removal-none")
	if panel := managedAppsPanel(getInLanguage(t, s, "/machines/"+plain, "en")); !strings.Contains(panel,
		"has not reported any app that AI-Intune installed") || strings.Contains(panel, "<form") {
		t.Fatalf("panel with no apps:\n%s", panel)
	}
}

func TestMonitorOnlyAndRetiredDevicesOfferNoRemoval(t *testing.T) {
	s, st := newServer(t)
	watched := removableMachine(t, st, "removal-watched")
	if _, err := st.DB().Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?`, watched); err != nil {
		t.Fatal(err)
	}
	panel := managedAppsPanel(getInLanguage(t, s, "/machines/"+watched, "en"))
	if !strings.Contains(panel, "monitor only, so AI-Intune does not remove apps") || strings.Contains(panel, "<form") ||
		!strings.Contains(panel, "Claude Code") {
		t.Fatalf("monitor-only panel:\n%s", panel)
	}
	retired := removableMachine(t, st, "removal-retired")
	if err := st.RetireMachine(retired, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	panel = managedAppsPanel(getInLanguage(t, s, "/machines/"+retired, "en"))
	if !strings.Contains(panel, "This device is retired, so AI-Intune does not remove apps") || strings.Contains(panel, "<form") {
		t.Fatalf("retired panel:\n%s", panel)
	}
	// The review page still answers, and says why nothing would change.
	preview := postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview",
		url.Values{"scope_type": {"machine"}, "scope_id": {watched}, "reason": {"tidy up"}}, "en")
	body := preview.Body.String()
	if preview.Code != http.StatusOK || !strings.Contains(body, "monitor only, so AI-Intune does not change it") ||
		!strings.Contains(body, "nothing to confirm") || strings.Contains(body, `action="/apps/packages/claude-code/removals"`) {
		t.Fatalf("monitor-only preview=%d body=%s", preview.Code, body)
	}
}

func TestRemovingFromTheConsoleReviewsThenSendsTheJob(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-apply")
	form := url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"the team moved to another tool"}}
	preview := postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview", form, "en")
	body := preview.Body.String()
	for _, want := range []string{
		"Remove Claude Code", "From the device removal-apply.", "1 to remove, 0 already gone, 0 not changed",
		"AI-Intune removes its copy of Claude Code. Sign-in state, tokens and settings stay.",
		`action="/apps/packages/claude-code/removals"`, "the team moved to another tool",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("preview lacks %q: %d %s", want, preview.Code, body)
		}
	}
	if preview.Code != http.StatusOK || preview.Header().Get("Cache-Control") != "no-store" || hasHan(stripTags(removalMain(body))) {
		t.Fatalf("preview=%d headers=%v", preview.Code, preview.Header())
	}
	chinese := postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview", form, "zh-Hant").Body.String()
	for _, want := range []string{"移除 Claude Code", "從裝置 removal-apply。", "1 台要移除"} {
		if !strings.Contains(chinese, want) {
			t.Fatalf("zh-Hant preview lacks %q:\n%s", want, chinese)
		}
	}
	apply := postForm(t, s, "/apps/packages/claude-code/removals", url.Values{
		"scope_type": {"machine"}, "scope_id": {id}, "reason": {"the team moved to another tool"},
		"preview_digest":  {hiddenFormValue(t, body, "preview_digest")},
		"idempotency_key": {hiddenFormValue(t, body, "idempotency_key")},
	})
	if apply.Code != http.StatusSeeOther || apply.Header().Get("Location") != "/machines/"+id+"#managed-apps" {
		t.Fatalf("apply=%d headers=%v body=%s", apply.Code, apply.Header(), apply.Body.String())
	}
	entries, err := st.Audit(id, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 || entries[0].Action != store.AuditPackageRemoval || !entries[0].OK || entries[0].SourceKind != "web" {
		t.Fatalf("audit=%+v", entries)
	}
	// A second review sees the waiting job and offers nothing to confirm.
	again := postFormInLanguage(t, s, "/apps/packages/claude-code/removal-preview", form, "en").Body.String()
	if !strings.Contains(again, "has not finished yet") || !strings.Contains(again, "nothing to confirm") {
		t.Fatalf("second preview:\n%s", again)
	}
	// A stale digest is refused in words, not applied.
	stale := postFormInLanguage(t, s, "/apps/packages/claude-code/removals", url.Values{
		"scope_type": {"machine"}, "scope_id": {id}, "reason": {"again"},
		"preview_digest":  {hiddenFormValue(t, body, "preview_digest")},
		"idempotency_key": {"web-package-removal-stale"},
	}, "en")
	if stale.Code != http.StatusPreconditionFailed || hasHan(stripTags(removalMain(stale.Body.String()))) {
		t.Fatalf("stale=%d body=%s", stale.Code, stale.Body.String())
	}
}

func TestPackageRemovalReviewRefusesBadInput(t *testing.T) {
	s, st := newServer(t)
	id := removableMachine(t, st, "removal-bad")
	for name, tc := range map[string]struct {
		path string
		form url.Values
		want int
	}{
		"unknown app":     {"/apps/packages/no-such-app/removal-preview", url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"x"}}, http.StatusNotFound},
		"unknown device":  {"/apps/packages/claude-code/removal-preview", url.Values{"scope_type": {"machine"}, "scope_id": {"no-such"}, "reason": {"x"}}, http.StatusNotFound},
		"fleet scope":     {"/apps/packages/claude-code/removal-preview", url.Values{"scope_type": {"fleet"}, "scope_id": {"x"}, "reason": {"x"}}, http.StatusBadRequest},
		"no reason":       {"/apps/packages/claude-code/removal-preview", url.Values{"scope_type": {"machine"}, "scope_id": {id}}, http.StatusBadRequest},
		"apply no digest": {"/apps/packages/claude-code/removals", url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"x"}, "idempotency_key": {"k"}}, http.StatusPreconditionRequired},
	} {
		rec := postFormInLanguage(t, s, tc.path, tc.form, "en")
		if rec.Code != tc.want || hasHan(stripTags(removalMain(rec.Body.String()))) {
			t.Errorf("%s: status=%d want %d body=%s", name, rec.Code, tc.want, rec.Body.String())
		}
	}
	for _, path := range []string{"/apps/packages/claude-code/removal-preview", "/apps/packages/claude-code/removals"} {
		if rec := getWithLanguage(t, s, path, nil, "en"); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s status=%d", path, rec.Code)
		}
	}
}
