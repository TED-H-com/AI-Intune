package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

// TestInterfacePreview exports real server-rendered pages for local browser review.
// It uses an isolated store and never connects to a running Hub.
func TestInterfacePreview(t *testing.T) {
	dir := os.Getenv("CLAWCTL_INTERFACE_PREVIEW_DIR")
	if dir == "" {
		t.Skip("set CLAWCTL_INTERFACE_PREVIEW_DIR to export interface fixtures")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	s, pages := interfacePreviewServer(t)
	for name, path := range pages {
		t.Run(name, func(t *testing.T) {
			body := getInLanguage(t, s, path, "zh-Hant")
			if err := os.WriteFile(filepath.Join(dir, name+".html"), []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, name := range []string{"dashboard", "enrollment", "devices", "device", "verifiers", "verifier", "compliance", "ai-policy", "ai-role", "configuration", "deployments", "reports", "software", "install", "profile", "usage", "errors", "error-records", "audit", "changes"} {
		if err := os.WriteFile(filepath.Join(dir, name+"-en.html"), []byte(getInLanguage(t, s, pages[name], "en")), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		path, _, devices := enrollmentPathPages(t, string(locale), locale, "review-node")
		for _, page := range path {
			exportInterfaceFixture(t, dir, "enrollment-path-"+string(locale)+"-"+strings.ReplaceAll(page.name, " ", "-"), page.response)
		}
		if err := os.WriteFile(filepath.Join(dir, "enrollment-path-"+string(locale)+"-device-list.html"), []byte(devices), 0600); err != nil {
			t.Fatal(err)
		}
		for _, page := range hubAddressPages(t, string(locale)) {
			exportInterfaceFixture(t, dir, "hub-address-"+string(locale)+"-"+strings.ReplaceAll(page.name, " ", "-"), page.response)
		}
		for _, page := range dashboardPages(t, string(locale)) {
			exportInterfaceFixture(t, dir, "dashboard-populated-"+string(locale)+"-"+strings.ReplaceAll(page.name, " ", "-"), page.response)
		}
	}
	for name, form := range map[string]AccountForm{
		"login":          {Next: "/"},
		"setup":          {Setup: true, Next: "/"},
		"setup-supplied": {Setup: true, SetupCodeSupplied: true, Next: "/"},
	} {
		rec := httptest.NewRecorder()
		s.RenderAccountForm(rec, form)
		if err := os.WriteFile(filepath.Join(dir, name+".html"), rec.Body.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// interfacePreviewServer returns an isolated server and the pages that
// TestInterfacePreview exports and TestRenderedInterfaceCopy reads.
func interfacePreviewServer(t *testing.T) (*Server, map[string]string) {
	t.Helper()
	s, st := newServer(t)
	s.SetTailnetStatus(tailnet.Status{Available: true, Peers: []tailnet.Peer{{Hostname: "review-candidate", StableID: "review-peer", IP: "100.64.0.2", Online: true}}})
	id := onlineMachine(t, st, "design-review-device")
	aiWebSigner(t, st)
	publishAIWebFixture(t, s, aiWebDraft("client"))
	assignAIWebFixture(t, s, "machine", id, "role:client:1")
	assignAIWebFixture(t, s, "channel", "canary", "role:client:1")
	verifier, _, err := st.RegisterVerifier(store.VerifierKindFleetPeerAgent, "design-review-peer", id, "")
	if err != nil {
		t.Fatal(err)
	}
	s.operator.SetErrorIngestEnabled(true)
	return s, map[string]string{
		"errors": "/reports/errors", "error-records": "/reports/errors/records?fingerprint=sample",
		"dashboard": "/", "devices": "/machines", "device": "/machines/" + id, "disk": "/machines/" + id + "/disk",
		"apps": "/apps", "reports": "/reports", "enrollment": "/machines/enrollment",
		"jobs": "/jobs", "deployments": "/deployments", "maintenance": "/tenant/maintenance",
		"readiness": "/readiness", "signins": "/signins", "channels": "/channels",
		"schedules": "/tenant/schedules", "audit": "/audit", "configuration": "/machines/configuration",
		"compliance": "/machines/compliance", "diagnostics": "/machines/diagnostics",
		"ai-policy": "/ai-policy", "ai-role": "/ai-policy/roles/client",
		"schedule-form": "/tenant/schedules/new", "software": "/reports/software", "install": "/reports/install", "update-report": "/reports/updates",
		"profile": "/reports/profile", "changes": "/reports/changes", "tickets": "/reports/tickets", "usage": "/reports/usage",
		"disk-alerts": "/tenant/disk-alerts", "disk-policies": "/tenant/disk-policies", "disk-clean": "/tenant/disk-clean", "approvals": "/tenant/approvals",
		"certificates": "/tenant/certificates", "tailnet": "/settings/tailnet", "loops": "/attention/loops",
		"secrets": "/secrets", "updates": "/updates", "lifecycle": "/machines/lifecycle",
		"verifiers": "/tenant/verifiers", "verifier": "/tenant/verifiers/" + verifier.VerifierID,
	}
}

// TestInterfacePopulatedPreview exercises layouts hidden by empty-state fixtures.
func TestInterfacePopulatedPreview(t *testing.T) {
	dir := os.Getenv("CLAWCTL_INTERFACE_PREVIEW_DIR")
	if dir == "" {
		t.Skip("set CLAWCTL_INTERFACE_PREVIEW_DIR to export populated fixtures")
	}
	s, st := newServer(t)
	s.SetTailnetStatus(tailnet.Status{Available: true})
	id := onlineMachine(t, st, "engineering-workstation-with-a-long-display-name")
	now := time.Now().UTC()
	s.operator.SetErrorIngestEnabled(true)
	// The longest fingerprint the Hub stores.
	fp := strings.Repeat("sample-", 18) + "id"
	if len(fp) != errlog.MaxFingerprintBytes {
		t.Fatalf("sample fingerprint is %d bytes", len(fp))
	}
	if _, err := st.InsertErrors(t.Context(), []errlog.Record{{
		MachineID: id, TS: now, Component: "agent", Fingerprint: fp, Level: "warn", Version: "1.0", Code: "sample.failure",
		Msg: "Connection interrupted.\n" + strings.Repeat("sample ", 100), Count: 7, Context: map[string]any{"attempt": 3},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"en", "zh-Hant"} {
		exportInterfaceFixture(t, dir, "errors-populated-"+lang, getWithLanguage(t, s, "/reports/errors", nil, lang))
		records := getWithLanguage(t, s, "/reports/errors/records?fingerprint="+fp, nil, lang)
		if records.Code != http.StatusOK {
			t.Fatalf("%s record list: HTTP %d", lang, records.Code)
		}
		exportInterfaceFixture(t, dir, "error-records-populated-"+lang, records)
	}
	if err := st.RecordSigninHealth(id, []model.AuthHealth{
		{CLI: "agy", Slot: 1, Account: "engineering-operations@example.com", Status: "logged_out"},
		{CLI: "codex", Slot: 1, Account: "engineering-operations@example.com", Status: "ok"},
	}, now); err != nil {
		t.Fatal(err)
	}
	session, err := st.StartSignin(context.Background(), id, "agy", 1, store.AuditEntry{})
	if err != nil {
		t.Fatal(err)
	}
	st.SigninCommands(id)
	if err = st.UpdateSignin(id, model.SigninUpdate{ID: session.ID, State: "waiting_for_code", URL: "https://accounts.google.com/o/oauth2/auth?fixture=1"}); err != nil {
		t.Fatal(err)
	}
	for _, admin := range []bool{false, true} {
		role := "viewer"
		if admin {
			role = "admin"
		}
		req := operatorauth.WithPrincipal(httptest.NewRequest("GET", "/signins", nil), diskWebPrincipal(admin, true, "fixture"))
		rec := httptest.NewRecorder()
		s.signinsPage(rec, req)
		exportInterfaceFixture(t, dir, "signins-"+role, rec)
		rec = httptest.NewRecorder()
		req = operatorauth.WithPrincipal(httptest.NewRequest("GET", "/channels", nil), diskWebPrincipal(admin, true, "fixture"))
		s.render(rec, req, "channels.html", page{Title: "Channels", Nav: "channels", Channels: &channelsView{
			Rows:      []channelRow{{ID: "operations-alerts", Kind: "webhook", Status: "ready"}},
			Bindings:  []store.ChannelBinding{{ChannelID: "operations-alerts", MachineID: id}},
			Bots:      []store.ChannelBot{{Name: "operations-bot", Kind: "discord", MachineID: id, AgentType: "hermes", TokenRef: "env://REVIEW_BOT", Status: "active"}},
			Allowlist: []store.ChatUser{{ChannelID: "operations-alerts", UserID: "review-user", AccountID: "review-operator"}},
		}})
		exportInterfaceFixture(t, dir, "channels-"+role, rec)
	}
	if _, err := st.DB().Exec(`INSERT INTO machine_registry(machine_id,display_name,hostname,created_at) VALUES('unused-registration-with-a-long-machine-identifier','engineering-workstation-with-a-long-display-name','engineering-workstation.example.internal',?)`, now.Add(-30*time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lifecycle-populated.html"), []byte(get(t, s, "/machines/lifecycle")), 0600); err != nil {
		t.Fatal(err)
	}
	const longName = "engineering-workstation-with-a-long-display-name"
	for fixture, review := range map[string]struct{ acceptLanguage, reason string }{
		"enrollment-review":    {"zh-Hant", "納管工程團隊工作站，套用已核准的應用程式設定與監控。"},
		"enrollment-review-en": {"en", "Manage the engineering workstation with the approved app settings and monitoring."},
	} {
		rec := httptest.NewRecorder()
		req := verifiedWebRequest(httptest.NewRequest("GET", "/machines/enrollment", nil), "example.com/cap/clawctl-admin")
		req.Header.Set("Accept-Language", review.acceptLanguage)
		s.render(rec, req, "enrollment_preview.html", page{TitleText: localized("enrollment.preview.heading", longName), Nav: "machines-enrollment", EnrollPreview: &enrollPreviewResult{
			Name: longName, Reason: review.reason, TTLHours: 2, ExpiresAt: "2026-11-08 16:00", CreatesExpectedMachine: true, RevocationKeepsRegistryRow: true,
		}})
		exportInterfaceFixture(t, dir, fixture, rec)
	}
	for _, f := range diskActionFixtures() {
		exportInterfaceFixture(t, dir, f.name, renderDiskActionFixture(s, f))
	}
	for _, locale := range []string{"en", "zh-Hant"} {
		for name, page := range aiPolicyPreviewPages(t, locale) {
			exportInterfaceFixture(t, dir, name+"-"+locale, page)
		}
		for _, page := range diskCleanPages(t, locale) {
			exportInterfaceFixture(t, dir, "disk-clean-"+locale+"-"+page.name, page.response)
		}
		for _, page := range appsPages(t, locale) {
			exportInterfaceFixture(t, dir, "apps-"+locale+"-"+page.name, page.response)
		}
	}
	for _, locale := range []struct{ tag, name, reason string }{
		{"en", "peer-check-en", "Stable gate for the canary ring"},
		{"zh-Hant", "peer-check-zh", "提供 canary 部署的 stable 升級門檻"},
	} {
		for _, page := range verifierFlowPages(t, s, st, locale.tag, locale.name, locale.reason) {
			exportInterfaceFixture(t, dir, "verifier-"+page.name+"-"+locale.tag, page.rec)
		}
	}
	viewer := renderWithCapabilities(t, s, "/tenant/verifiers", viewerNames(t))
	if err := os.WriteFile(filepath.Join(dir, "verifiers-viewer.html"), []byte(viewer), 0600); err != nil {
		t.Fatal(err)
	}
}

// Keep one device on the first revision while the two canary devices move
// to the second. Capture each review before applying the change it describes.
func aiPolicyPreviewPages(t *testing.T, lang string) map[string]*httptest.ResponseRecorder {
	t.Helper()
	const role = "engineering-review-and-test-role"
	const device = "engineering-workstation-with-a-long-display-name"
	const release = "engineering-workstation-stable-build-and-release"
	s, st := newServer(t)
	aiWebSigner(t, st)
	pinned := aiWebDevice(t, st, release, "stable", "managed")
	aiWebDevice(t, st, device, "canary", "managed")
	aiWebDevice(t, st, "monitor-workstation", "canary", "monitor_only")
	publishAIWebFixture(t, s, aiWebDraft(role))
	assignAIWebFixture(t, s, "machine", pinned, aiRoleChoice(role, 1))
	assignAIWebFixture(t, s, "channel", "canary", aiRoleChoice(role, 1))

	next := aiWebRevision(role)
	draft := url.Values{"draft": {aiRoleDraftText(next)}}
	pages := map[string]*httptest.ResponseRecorder{
		"ai-role-review": postFormInLanguage(t, s, "/ai-policy/role-preview", draft, lang),
	}
	publish := aiWebReviewFields(t, pages["ai-role-review"], "draft", "expected_revision")
	publish.Set("confirm_role", role)
	aiWebRedirect(t, postFormInLanguage(t, s, "/ai-policy/roles", publish, lang), "/ai-policy/roles/"+role, false)
	pages["ai-role-review-unchanged"] = postFormInLanguage(t, s, "/ai-policy/role-preview", draft, lang)
	choice := aiRoleChoice(role, 2)
	pages["ai-assignment-review"] = postFormInLanguage(t, s, "/ai-policy/assignment-preview", aiWebTarget("channel", "canary", choice), lang)
	assign := aiWebReviewFields(t, pages["ai-assignment-review"], "scope", "scope_id", "choice", "expected_assignment_revision")
	assign.Set("confirm_scope_id", "canary")
	aiWebRedirect(t, postFormInLanguage(t, s, "/ai-policy/assignments", assign, lang), "/ai-policy#devices", false)
	pages["ai-policy-populated"] = getWithLanguage(t, s, "/ai-policy", nil, lang)
	pages["ai-role-populated"] = getWithLanguage(t, s, "/ai-policy/roles/"+role, nil, lang)
	for _, name := range []string{"ai-policy-populated", "ai-role-populated"} {
		aiWebContains(t, pages[name].Body.String(), release, role, `action="/ai-policy/role-preview"`, `action="/ai-policy/assignment-preview"`)
	}
	aiWebContains(t, pages["ai-assignment-review"].Body.String(), device, "monitor-workstation")
	for name, page := range pages {
		body := aiWebPage(t, page, http.StatusOK)
		if got := submatch(mainLangRE, body); got != lang {
			t.Errorf("%s main language = %q, want %q", name, got, lang)
		}
	}
	return pages
}

func exportInterfaceFixture(t *testing.T, dir, name string, rec *httptest.ResponseRecorder) {
	t.Helper()
	// Refusals on the enrollment path are pages too; the walk test checks
	// each status, so a fixture only has to be a whole page.
	if rec.Code == http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "</html>") {
		t.Fatalf("incomplete fixture %s (status %d)", name, rec.Code)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".html"), rec.Body.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}
