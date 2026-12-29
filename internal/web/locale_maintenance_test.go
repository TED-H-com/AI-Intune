package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/restoredrill"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// maintenanceWalkPage is one page of the maintenance walk and the catalog
// texts it must show in the request language.
type maintenanceWalkPage struct {
	name string
	get  func(acceptLanguage string) *httptest.ResponseRecorder
	ids  []displayText
}

func adminGetInLanguage(t *testing.T, s *Server, path, acceptLanguage string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	s.Routes(mux)
	rec := httptest.NewRecorder()
	req := verifiedWebRequest(httptest.NewRequest(http.MethodGet, path, nil), "example.com/cap/clawctl-admin")
	if acceptLanguage != "" {
		req.Header.Set("Accept-Language", acceptLanguage)
	}
	mux.ServeHTTP(rec, req)
	return rec
}

// walkMaintenancePages renders every page in English and Traditional Chinese.
// Each declares the request language, the English one shows no Chinese, and
// each shows its catalog texts; backup, device and artifact names are data.
func walkMaintenancePages(t *testing.T, pages []maintenanceWalkPage) {
	t.Helper()
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		locale := navigationLocale(test.tag)
		for _, page := range pages {
			response := page.get(test.acceptLanguage)
			body := response.Body.String()
			if !strings.Contains(body, "</html>") {
				t.Fatalf("%s %s = %d:\n%s", test.tag, page.name, response.Code, tail(body, 400))
			}
			for label, got := range map[string]string{
				"Content-Language": response.Result().Header.Get("Content-Language"),
				"<html lang>":      submatch(htmlLangRE, body),
				"<main lang>":      submatch(mainLangRE, body),
			} {
				if got != test.tag {
					t.Errorf("%s declares %s %q, want %q", page.name, label, got, test.tag)
				}
			}
			if test.tag == "en" {
				assertOneLanguage(t, page.name, body, test.tag)
			}
			text := html.UnescapeString(body)
			for _, id := range page.ids {
				if want := strings.TrimSpace(mustTextOf(t, id, locale)); !strings.Contains(text, want) {
					t.Errorf("%s is missing the %s text %q", page.name, test.tag, want)
				}
			}
		}
	}
}

func TestMaintenancePagesRenderInTheRequestLanguage(t *testing.T) {
	empty, _ := newServer(t)
	s, st := newServer(t)
	directory := filepath.Join(t.TempDir(), "backups")
	maintenanceRestoreDrillBackup(t, directory)
	stamp := filepath.Join(t.TempDir(), "restore-drill.stamp")
	service := operator.New(st)
	service.ConfigureRestoreDrill(restoredrill.Runner{BackupsDir: directory, StampPath: stamp, Live: st})
	s.SetOperatorService(service)
	s.SetDrillStampReader(func() (time.Time, bool) { return restoredrill.ReadStamp(stamp) })

	now := time.Now().UTC().Truncate(time.Second)
	id := onlineMachine(t, st, "host-a")
	for _, at := range []time.Time{now.Add(-20 * 24 * time.Hour), now.Add(-18 * 24 * time.Hour)} {
		if err := st.RecordCheckin(id, checkin(at), at); err != nil {
			t.Fatal(err)
		}
	}
	diskCheckin := checkin(now)
	diskCheckin.MaintenanceDiskCleanV1 = true
	if err := st.RecordCheckin(id, diskCheckin, now); err != nil {
		t.Fatal(err)
	}
	assignWebDiskRule(t, st, id, 20, now)
	published := publishWebDiskProfile(t, st, id)
	dry := applyWebDiskDryRun(t, st, id, published.Revision)
	succeedWebDiskJob(t, st, dry.JobIDs[0], webDiskSummary(t, published.ConfigDigest), now)

	get := func(server *Server, path string) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			return adminGetInLanguage(t, server, path, acceptLanguage)
		}
	}
	post := func(server *Server, path string, form url.Values) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			return postFormInLanguage(t, server, path, form, acceptLanguage)
		}
	}
	reason := url.Values{"reason": {"locale walk"}}
	walkMaintenancePages(t, []maintenanceWalkPage{
		{"empty maintenance", get(empty, "/tenant/maintenance"), []displayText{
			localized("maintenance.heading"), localized("maintenance.retention.never_run"), localized("maintenance.restore.unknown"),
			localized("maintenance.restore.empty"), localized("maintenance.disk_clean.empty"), localized("maintenance.retention.preview"),
			localized("maintenance.drill.no_readable_backup"), localized("time.days", 30),
		}},
		{"empty updates", get(empty, "/updates"), []displayText{
			localized("maintenance.updates.heading"), localized("maintenance.updates.empty"), localized("maintenance.updates.no_members"),
			localized("maintenance.updates.no_deployment"), localized("maintenance.updates.no_previews"), localized("apps.artifacts.count", 0, 0),
		}},
		{"empty cleanup preview", post(empty, "/tenant/maintenance/retention/prune-preview", reason), []displayText{
			localized("maintenance.prune.nothing"), localized("action.back.maintenance"),
		}},
		{"maintenance with a disk cleanup row", get(s, "/tenant/maintenance"), []displayText{
			localized("maintenance.restore.preview"), localized("maintenance.disk_clean.matches"), localized("maintenance.disk_clean.free", 50, 20), localized("maintenance.disk_clean.root_attention", "journal full"),
		}},
		{"cleanup review", post(s, "/tenant/maintenance/retention/prune-preview", reason), []displayText{
			localized("maintenance.prune_review.heading"), localized("maintenance.prune_review.irreversible"),
			localized("maintenance.checkins"), localized("maintenance.prune_review.submit", 2), localized("maintenance.confirm.after"),
		}},
		{"restore drill review", post(s, "/tenant/maintenance/restore-drill-preview", reason), []displayText{
			localized("maintenance.drill_review.heading"), localized("maintenance.drill_review.live_kept"), localized("maintenance.drill_review.submit"),
		}},
		{"cleanup with a malformed confirmation", post(s, "/tenant/maintenance/retention/prunes", url.Values{
			"evaluated_at": {"not-a-time"}, "idempotency_key": {"locale-walk-malformed"},
		}), []displayText{localized("maintenance.prune.failed"), localized("maintenance.prune.evaluated_at_invalid")}},
	})

	preview := postFormInLanguage(t, s, "/tenant/maintenance/restore-drill-preview", reason, "en")
	created := postForm(t, s, "/tenant/maintenance/restore-drills", url.Values{
		"preview_digest":  {hiddenFormValue(t, preview.Body.String(), "preview_digest")},
		"reason":          {hiddenFormValue(t, preview.Body.String(), "reason")},
		"idempotency_key": {hiddenFormValue(t, preview.Body.String(), "idempotency_key")},
		"confirm":         {"VERIFY clawctl-20260911T120000Z-before-web.sqlite"},
	})
	operationPath := created.Header().Get("Location")
	if created.Code != http.StatusSeeOther || operationPath == "" {
		t.Fatalf("created=%d body=%s", created.Code, created.Body.String())
	}
	walkMaintenancePages(t, []maintenanceWalkPage{
		{"queued restore drill", get(s, operationPath), []displayText{
			localized("maintenance.drill.state.queued"), localized("maintenance.drill.refresh"), localized("maintenance.drill.in_progress"),
		}},
		{"maintenance with an active drill", get(s, "/tenant/maintenance"), []displayText{
			localized("maintenance.restore.active"), localized("maintenance.restore.recent_heading"), localized("maintenance.drill.phase.queued"),
		}},
		{"second drill while one is active", post(s, "/tenant/maintenance/restore-drills", url.Values{
			"preview_digest": {hiddenFormValue(t, preview.Body.String(), "preview_digest")}, "reason": {"locale walk"},
			"idempotency_key": {"locale-walk-second-drill"}, "confirm": {"VERIFY clawctl-20260911T120000Z-before-web.sqlite"},
		}), []displayText{localized("maintenance.drill.failed"), localized("maintenance.refusal.drill_active")}},
	})
	if processed, err := service.RunQueuedRestoreDrillOperations(t.Context()); err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
	walkMaintenancePages(t, []maintenanceWalkPage{
		{"succeeded restore drill", get(s, operationPath), []displayText{
			localized("maintenance.drill.state.succeeded"), localized("maintenance.drill.restorable"), localized("maintenance.drill.phase.complete"),
		}},
		{"maintenance after a drill", get(s, "/tenant/maintenance"), []displayText{
			localized("maintenance.restore.recent"), localized("maintenance.drill.state.succeeded"),
		}},
	})
}

// TestMaintenanceCleanupResultFollowsTheRequestLanguage applies a cleanup in
// English and replays it in Traditional Chinese: the replay does not delete
// again, and each result page is in the language it was asked for.
func TestMaintenanceCleanupResultFollowsTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "cleanup-machine")
	now := time.Now().UTC()
	for _, at := range []time.Time{now.Add(-20 * 24 * time.Hour), now.Add(-18 * 24 * time.Hour)} {
		if err := st.RecordCheckin(id, checkin(at), at); err != nil {
			t.Fatal(err)
		}
	}
	preview := postFormInLanguage(t, s, "/tenant/maintenance/retention/prune-preview", url.Values{"reason": {"routine retention"}}, "en")
	form := url.Values{"confirm": {"DELETE 2 ROWS"}}
	for _, name := range []string{"evaluated_at", "observations_seconds", "checkins_seconds", "occupancy_seconds", "expected_revision", "preview_digest", "reason", "idempotency_key"} {
		form.Set(name, hiddenFormValue(t, preview.Body.String(), name))
	}
	revision := func() int64 {
		var value int64
		if err := st.DB().QueryRow(`SELECT COALESCE(MAX(prune_id),0) FROM retention_log`).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	mismatch := url.Values{}
	for name, values := range form {
		mismatch[name] = values
	}
	mismatch.Set("confirm", "DELETE 3 ROWS")
	mismatch.Set("idempotency_key", "locale-cleanup-mismatch")
	for _, step := range []struct {
		name, acceptLanguage string
		form                 url.Values
		want                 func() []localizedText
	}{
		{"mismatched confirmation", "en", mismatch, func() []localizedText {
			return []localizedText{localized("maintenance.prune.failed"), localized("maintenance.refusal.confirmation")}
		}},
		{"cleanup", "en", form, func() []localizedText {
			return []localizedText{localized("maintenance.prune.done"), localized("maintenance.prune.done.detail", 2, 0, revision()), localized("action.retained")}
		}},
		{"replay", "zh-Hant", form, func() []localizedText {
			return []localizedText{localized("maintenance.prune.done"), localized("maintenance.prune.replayed", 2, revision())}
		}},
	} {
		response := postFormInLanguage(t, s, "/tenant/maintenance/retention/prunes", step.form, step.acceptLanguage)
		body := response.Body.String()
		if got := response.Result().Header.Get("Content-Language"); got != step.acceptLanguage {
			t.Errorf("%s Content-Language=%q, want %q", step.name, got, step.acceptLanguage)
		}
		if step.acceptLanguage == "en" {
			assertOneLanguage(t, step.name, body, "en")
		}
		text := html.UnescapeString(body)
		for _, id := range step.want() {
			if want := mustTextOf(t, id, navigationLocale(step.acceptLanguage)); !strings.Contains(text, want) {
				t.Errorf("%s = %d is missing %q:\n%s", step.name, response.Code, want, tail(body, 600))
			}
		}
	}
}

// TestRestoreDrillFailureFollowsItsCode renders a failed drill: a known
// failure code reads as its catalog sentence in both languages, and an unknown
// code shows the recorded detail on a page in the detail's language and points
// at the code on the other.
func TestRestoreDrillFailureFollowsItsCode(t *testing.T) {
	s, _ := newServer(t)
	code, detail := operator.RestoreDrillFailureEmptyRegistry, "The backup opens, but its registry is empty."
	unknownCode, legacyDetail := "RESTORE_DRILL_SOMETHING_NEW", "備份可開啟但名冊為空"
	now := time.Now().UTC()
	for _, test := range []struct {
		name         string
		code, detail *string
		en, zh       string
	}{
		{"known code", &code, &detail, mustText(t, navigationLocaleEnglish, "maintenance.drill.failure.empty_registry"),
			mustText(t, navigationLocaleTraditionalChinese, "maintenance.drill.failure.empty_registry")},
		{"known code, earlier detail", &code, &legacyDetail, detail,
			mustText(t, navigationLocaleTraditionalChinese, "maintenance.drill.failure.empty_registry")},
		{"unknown code", &unknownCode, &detail, detail, mustText(t, navigationLocaleTraditionalChinese, "maintenance.drill.failure.other")},
		{"unknown code, earlier detail", &unknownCode, &legacyDetail, mustText(t, navigationLocaleEnglish, "maintenance.drill.failure.other"), legacyDetail},
		{"no detail", nil, nil, mustText(t, navigationLocaleEnglish, "maintenance.drill.no_detail"), mustText(t, navigationLocaleTraditionalChinese, "maintenance.drill.no_detail")},
	} {
		operation := store.RestoreDrillOperation{
			OperationID: "operation-failed-0001", State: store.RestoreDrillFailed, Phase: store.RestoreDrillPhaseComplete,
			Backup:    store.RestoreDrillBackup{Name: "clawctl-backup.sqlite", SizeBytes: 4096, ModifiedAt: now, SHA256: strings.Repeat("a", 64)},
			ErrorCode: test.code, ErrorDetail: test.detail, CreatedAt: now, FinishedAt: &now,
		}
		for tag, want := range map[string]string{"en": test.en, "zh-Hant": test.zh} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/tenant/maintenance/restore-drills/operation-failed-0001", nil)
			req.Header.Set("Accept-Language", tag)
			s.render(rec, req, "maintenance_restore_drill_operation.html", page{
				Title: "還原演練", TitleText: localized("maintenance.drill.heading", "operation-fa"), Nav: "tenant-maintenance",
				RestoreDrillOperation: &operation,
			})
			body := rec.Body.String()
			if !strings.Contains(html.UnescapeString(body), want) {
				t.Errorf("%s %s does not show %q:\n%s", test.name, tag, want, tail(body, 600))
			}
			if tag == "en" {
				assertOneLanguage(t, test.name, body, "en")
			}
		}
	}
}

func TestUpdatesPageRendersInTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	dir := t.TempDir()
	writeWebCatalogArtifact(t, dir, "2026.9.2", []byte("updates locale artifact"), true)
	s.SetArtifactsDir(dir)
	for name, channel := range map[string]string{"canary-device": "canary", "stable-device": "stable"} {
		if err := st.SetMachineChannel(onlineMachine(t, st, name), channel); err != nil {
			t.Fatal(err)
		}
	}
	walkMaintenancePages(t, []maintenanceWalkPage{
		{"updates", func(acceptLanguage string) *httptest.ResponseRecorder {
			return getWithLanguage(t, s, "/updates", nil, acceptLanguage)
		}, []displayText{
			localized("maintenance.updates.artifacts"), localized("apps.artifacts.count", 1, 1), localized("maintenance.updates.references.count", 0, 0),
			localized("maintenance.updates.channel", "canary"), localized("maintenance.updates.observed_version"),
			localized("deployment.promotion.label"),
			localized("deployment.promotion.blocked", deploymentBlockers([]string{"stable_promotion_locked"})),
		}},
	})
}

func TestMaintenanceRefusalWordsTheMaintenanceCodes(t *testing.T) {
	for code, want := range maintenanceRefusalTexts {
		texts := maintenanceRefusal(&store.OperatorRequestError{Code: code, Detail: "原始拒絕"})
		if len(texts) != 1 || refusalTextID(texts[0]) != want.ID {
			t.Errorf("%s reads %v, want %s", code, texts, want.ID)
		}
		replayed := maintenanceRefusal(&store.OperatorRequestError{Code: code, Replayed: true})
		if len(replayed) != 2 || refusalTextID(replayed[0]) != "action.refusal.replayed" || refusalTextID(replayed[1]) != want.ID {
			t.Errorf("replayed %s reads %v", code, replayed)
		}
	}
	if texts := maintenanceRefusal(&store.OperatorRequestError{Code: store.OperatorCodeArtifactFetchPreviewStale}); len(texts) != 1 ||
		refusalTextID(texts[0]) != refusalTextID(operatorRefusal(&store.OperatorRequestError{Code: store.OperatorCodeArtifactFetchPreviewStale})[0]) {
		t.Errorf("a code outside maintenance reads %v, want the shared wording", texts)
	}
}

// refusalTextID is the catalog ID of a refusal line, or "" for text that is
// not a catalog message.
func refusalTextID(text displayText) string {
	if message, ok := text.(localizedText); ok {
		return message.ID
	}
	return ""
}
