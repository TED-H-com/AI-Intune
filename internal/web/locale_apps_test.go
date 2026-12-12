package web

import (
	"crypto/sha512"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/artifact/standardfixture"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// appsPages walks the Apps workload as an admin in one language: every view,
// each review the forms open, the Default AI CLIs result, an artifact, a
// failed fetch operation and a fetch review.
func appsPages(t *testing.T, acceptLanguage string) []languagePage {
	t.Helper()
	s, st := newServer(t)
	dir := t.TempDir()
	node := writeCatalogWebArtifact(t, dir, "node-runtime", "24.21.0", "")
	openclaw := writeCatalogWebArtifact(t, dir, "openclaw", "2026.9.2", ">=24.15.0 <25")
	s.SetArtifactsDir(dir)
	machineID := onlineMachine(t, st, "apps-review-device")
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		s.Routes(mux)
		req := requestWithCapabilities(http.MethodGet, path, names)
		req.Header.Set("Accept-Language", acceptLanguage)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		return postFormInLanguage(t, s, path, form, acceptLanguage)
	}
	var pages []languagePage
	add := func(name string, rec *httptest.ResponseRecorder) string {
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d:\n%s", name, rec.Code, rec.Body.String())
		}
		pages = append(pages, languagePage{name: name, response: rec})
		return rec.Body.String()
	}
	publish := func(name, path string, form url.Values) {
		if rec := post(path, form); rec.Code != http.StatusSeeOther {
			t.Fatalf("%s = %d:\n%s", name, rec.Code, rec.Body.String())
		}
	}

	add("overview", get("/apps"))
	add("openclaw", get("/apps?view=openclaw"))
	add("store-empty", get("/apps?view=store"))
	add("profiles-empty", get("/apps?view=profiles"))
	add("assignments-empty", get("/apps?view=assignments"))
	add("artifacts", get("/apps?view=artifacts"))
	add("artifact", get("/apps/artifacts/"+openclaw.SHA256))
	add("fetch", get("/apps?view=fetch"))
	add("operations-empty", get("/apps?view=operations"))

	for _, item := range []struct {
		name, sha, node string
	}{{"node-runtime@24.21.0", node.SHA256, ""}, {"openclaw@2026.9.2", openclaw.SHA256, node.Version}} {
		review := add("package-review-"+strings.SplitN(item.name, "@", 2)[0], post("/apps/store/packages/preview", url.Values{
			"artifact_sha256": {item.sha}, "node_runtime_version": {item.node}, "reason": {"publish"},
		}))
		publish(item.name, "/apps/store/packages", url.Values{
			"manifest":        {hiddenFormValue(t, review, "manifest")},
			"preview_digest":  {hiddenFormValue(t, review, "preview_digest")},
			"reason":          {hiddenFormValue(t, review, "reason")},
			"idempotency_key": {hiddenFormValue(t, review, "idempotency_key")},
			"confirm_package": {item.name},
		})
	}
	add("store", get("/apps?view=store"))
	review := add("profile-review", post("/apps/profiles/preview", url.Values{
		"profile_id": {"openclaw-standard"}, "revision": {"1"}, "package": {"openclaw@2026.9.2"}, "reason": {"publish"},
	}))
	publish("profile", "/apps/profiles", url.Values{
		"profile":         {hiddenFormValue(t, review, "profile")},
		"preview_digest":  {hiddenFormValue(t, review, "preview_digest")},
		"reason":          {hiddenFormValue(t, review, "reason")},
		"idempotency_key": {hiddenFormValue(t, review, "idempotency_key")},
		"confirm_profile": {"openclaw-standard@1"},
	})
	add("profiles", get("/apps?view=profiles"))
	add("assignments", get("/apps?view=assignments"))
	review = add("assignment-review", post("/apps/profile-assignments/preview", url.Values{
		"machine_id": {machineID}, "profile": {"openclaw-standard@1"}, "reason": {"assign"},
	}))
	publish("assignment", "/apps/profile-assignments", url.Values{
		"machine_id":       {machineID},
		"profile_id":       {hiddenFormValue(t, review, "profile_id")},
		"profile_revision": {hiddenFormValue(t, review, "profile_revision")},
		"preview_digest":   {hiddenFormValue(t, review, "preview_digest")},
		"reason":           {hiddenFormValue(t, review, "reason")},
		"idempotency_key":  {hiddenFormValue(t, review, "idempotency_key")},
		"confirm_name":     {"apps-review-device"},
	})
	add("assignments-worn", get("/apps?view=assignments"))

	add("default-review-missing", post("/apps/profiles/default-preview", url.Values{"reason": {"pin"}}))
	for name, version := range map[string]string{
		"claude-code": "2.0.10", "codex": "0.155.1", "grok": "1.0.40", "antigravity": "1.2.14", "bat-server": "3.2.10",
	} {
		standardfixture.Write(t, dir, name, version)
	}
	review = add("default-review", post("/apps/profiles/default-preview", url.Values{"reason": {"pin"}}))
	add("default-published", post("/apps/profiles/default", url.Values{
		"preview_digest":      {hiddenFormValue(t, review, "preview_digest")},
		"reason":              {hiddenFormValue(t, review, "reason")},
		"idempotency_key":     {hiddenFormValue(t, review, "idempotency_key")},
		"confirm_profile_set": {operator.DefaultProfileSetID},
	}))
	add("profiles-published", get("/apps?view=profiles"))

	previewDigest := "sha256:" + strings.Repeat("a", 64)
	created, err := st.ApplyOperatorArtifactFetch(store.OperatorArtifactFetchRequest{
		Name: "openclaw", Version: "2026.9.8", PreviewDigest: previewDigest, Reason: "intake",
		IdempotencyKey: "apps-walk", RequestDigest: "sha256:" + strings.Repeat("b", 64),
	}, func() (store.ArtifactFetchPrepared, error) {
		return store.ArtifactFetchPrepared{
			Name: "openclaw", Version: "2026.9.8", RegistryOrigin: "https://registry.invalid",
			TarballURL:      "https://registry.invalid/openclaw.tgz",
			SHA512Integrity: "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, sha512.Size)),
			EnginesNode:     ">=24", MaxBytes: 1 << 20, CurrentPreviewDigest: previewDigest,
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := st.ClaimArtifactFetchOperation(created.Operation.OperationID, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.FailArtifactFetchOperation(created.Operation.OperationID, claim.RunToken, "ARTIFACT_FETCH_TEST_FAILURE", "detail"); err != nil {
		t.Fatal(err)
	}
	add("operations", get("/apps?view=operations"))
	add("operation", get("/apps/artifact-fetches/"+created.Operation.OperationID))

	engines := ">=24"
	s.artifactOperator = &fakeArtifactWebOperator{preview: operator.ArtifactFetchPreviewResult{
		SchemaVersion: operator.ArtifactFetchPreviewSchemaVersion, PolicyVersion: artifact.FetchPolicyVersion,
		SourceKind: artifact.ArtifactSourceNPM, PreviewedAt: time.Now().UTC(), Name: "openclaw", Version: "2026.9.8",
		RegistryOrigin: artifact.ProductionRegistryOrigin, MaxBytes: artifact.DefaultArtifactMaxBytes,
		EnginesNode: &engines, PreviewDigest: "sha256:" + strings.Repeat("c", 64), EnqueueAllowed: true, Blockers: []string{},
	}}
	add("fetch-review", post("/apps/artifact-fetches/preview", url.Values{
		"name": {"openclaw"}, "version": {"2026.9.8"}, "reason": {"intake"},
	}))
	return pages
}

// TestAppsPagesRenderInTheRequestLanguage walks the Apps workload in each
// locale. Every page must say which language it is in, and the English pages
// must show no Chinese.
func TestAppsPagesRenderInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			bodies := map[string]string{}
			for _, page := range appsPages(t, test.acceptLanguage) {
				body := page.response.Body.String()
				bodies[page.name] = body
				for label, got := range map[string]string{
					"Content-Language": page.response.Header().Get("Content-Language"),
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
			}
			// The report's next step is the operator's sentence in Traditional
			// Chinese and its stand-in in English; both must name the same step.
			for page, id := range map[string]string{
				"profiles-empty":     "apps.profile_report.next.publish",
				"profiles-published": "apps.profile_report.next.neither",
			} {
				if want := mustText(t, locale, id); !strings.Contains(visibleText(bodies[page]), want) {
					t.Errorf("%s does not name the next step %q", page, want)
				}
			}
			for page, id := range map[string]string{
				"operations": "apps.fetch_state.failed",
				"artifacts":  "apps.artifact_status.available_unverified",
				"artifact":   "apps.artifact_status.ready",
			} {
				if want := mustText(t, locale, id); !strings.Contains(visibleText(bodies[page]), want) {
					t.Errorf("%s does not label its status %q", page, want)
				}
			}
		})
	}
}

// TestAppsPagesKeepTheirTraditionalChineseWording pins sentences the
// Traditional Chinese Apps pages showed before they read the catalog, so the
// move to the catalog changes no word there.
func TestAppsPagesKeepTheirTraditionalChineseWording(t *testing.T) {
	bodies := map[string]string{}
	for _, page := range appsPages(t, "zh-Hant") {
		bodies[page.name] = visibleText(page.response.Body.String())
	}
	for page, wants := range map[string][]string{
		"overview":          {"應用概觀", "機器觀測到的版本數", "去重後的機器版本。"},
		"openclaw":          {"偵測規則：版本命令、service 啟動事實、執行中程序與 health 回應", "未知"},
		"store-empty":       {"Store 還沒有 package。先", "取得支援的 artifact", "，再回到本頁發布 package。"},
		"profiles-empty":    {"還沒有 Profile。先", operator.ProfileReportCaveat},
		"assignments-empty": {"需要至少一台 active 機器與一個 Profile。", "還沒有被指派過任何 profile"},
		"assignments-worn":  {"1 / 1 台身上有一份 profile。"},
		"profiles":          {operator.ProfileStateTitle(operator.ProfileUnassigned), "0 / 1 台"},
		"artifacts":         {"List verification：no-follow metadata、檔案類型、大小。Detail verification：SHA-256。"},
		"default-review":    {"確認 Default AI CLIs", "輸入 default-ai-clis 確認"},
		"default-published": {"Default AI CLIs 已發布"},
		"fetch-review":      {"確認 fetch openclaw@2026.9.8", "輸入 package 與 exact version 以確認。"},
	} {
		for _, want := range wants {
			if !strings.Contains(bodies[page], want) {
				t.Errorf("Traditional Chinese %s lost %q", page, want)
			}
		}
	}
}

// TestAppsStandInsCoverEveryOperatorState checks that each state the operator
// can put on the Apps pages has English text, that Traditional Chinese shows
// the operator's own sentence, and that a next step appears in English
// exactly when the operator wrote one.
func TestAppsStandInsCoverEveryOperatorState(t *testing.T) {
	render := func(text chineseSourceText, locale navigationLocale) string {
		t.Helper()
		got, err := text.render(locale)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, state := range operator.ProfileStates() {
		row := operator.ProfileRow{State: state, Title: operator.ProfileStateTitle(state), NextStep: operator.ProfileStateNextStep(state)}
		if got := render(profileRowTitle(row), navigationLocaleTraditionalChinese); got != row.Title {
			t.Errorf("Traditional Chinese %s title = %q, want the operator's %q", state, got, row.Title)
		}
		if render(profileRowTitle(row), navigationLocaleEnglish) == "" {
			t.Errorf("profile state %s has no English title", state)
		}
		if _, ok := profileStateTextIDs[state]; !ok {
			t.Errorf("profile state %s has no catalog stand-in", state)
		}
		if hasEnglish := profileStateTextIDs[state].nextStep != ""; hasEnglish != (row.NextStep != "") {
			t.Errorf("profile state %s: English next step %v, operator next step %q", state, hasEnglish, row.NextStep)
		}
	}
	for _, state := range operator.ProfilePackageStates() {
		pkg := operator.ProfilePackage{State: state, Title: operator.ProfilePackageStateTitle(state)}
		if got := render(profilePackageTitle(pkg), navigationLocaleTraditionalChinese); got != pkg.Title {
			t.Errorf("Traditional Chinese %s title = %q, want the operator's %q", state, got, pkg.Title)
		}
		if _, ok := profilePackageStateTextIDs[state]; !ok {
			t.Errorf("package state %s has no catalog stand-in", state)
		}
	}
	for _, status := range []operator.ArtifactReadStatus{
		operator.ArtifactAvailableUnverified, operator.ArtifactReady, operator.ArtifactUnavailable, operator.ArtifactInvalid,
	} {
		if artifactStatusLabelID(status) == "" {
			t.Errorf("artifact status %s has no label", status)
		}
	}
	for _, state := range []store.ArtifactFetchState{
		store.ArtifactFetchQueued, store.ArtifactFetchRunning, store.ArtifactFetchSucceeded, store.ArtifactFetchFailed,
	} {
		if artifactFetchStateLabelID(state) == "" {
			t.Errorf("fetch state %s has no label", state)
		}
	}
	for _, phase := range []store.ArtifactFetchPhase{
		store.ArtifactFetchPhaseQueued, store.ArtifactFetchPhaseDownloading, store.ArtifactFetchPhaseVerifying,
		store.ArtifactFetchPhasePublishing, store.ArtifactFetchPhaseComplete,
	} {
		if artifactFetchPhaseLabelID(phase) == "" {
			t.Errorf("fetch phase %s has no label", phase)
		}
	}
}
