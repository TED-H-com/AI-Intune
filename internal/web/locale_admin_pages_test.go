package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/secrets"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// TestAdminPagesRenderInTheRequestLanguage walks the secrets, bot view,
// host readiness and host setup pages, which used to be English only, in
// both languages. Machine names, references and agent output are data.
func TestAdminPagesRenderInTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	now := time.Now().UTC()
	if err := st.UpsertMachine(store.Machine{MachineID: "linux-a", DisplayName: "Alpha", OS: "linux", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	result := &model.HostApplyResult{Schema: "clawctl-fleet-apply/v1", MachineType: "laptop", ProfileSource: "default:laptop", AppliedAt: now,
		ProfileDigest: "sha256:" + strings.Repeat("a", 64), RebootRequired: true, Items: map[string]model.HostApplyItem{}}
	for _, name := range []string{"lid_ignore", "disable_sleep", "power_profile", "wifi_power_save_off", "journald_max_mb", "unattended_upgrades", "scoped_sudoers", "linger", "root_disk_clean_timer"} {
		result.Items[name] = model.HostApplyItem{Status: "unmanaged"}
	}
	result.Items["linger"] = model.HostApplyItem{Status: "failed", Detail: "loginctl exit 1"}
	if err := st.RecordObservation("linux-a", model.ObservationBatch{MeasuredAt: now, HostProfileApply: result}, now); err != nil {
		t.Fatal(err)
	}
	checklist, err := st.HostChecklist("linux-a", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	s.SetSecretProvider(bwsStatusProvider{status: secrets.BackendStatus{Configured: true, Reachable: true, LastErrorClass: "cache_io"}})
	get := func(path string) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			return adminGetInLanguage(t, s, path, acceptLanguage)
		}
	}
	viewer := func(path string) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			mux := http.NewServeMux()
			s.Routes(mux)
			req := operatorauth.WithPrincipal(httptest.NewRequest(http.MethodGet, path, nil), diskWebPrincipal(false, false, ""))
			req.Header.Set("Accept-Language", acceptLanguage)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec
		}
	}
	walkMaintenancePages(t, []maintenanceWalkPage{
		{"secrets", get("/secrets"), []displayText{
			localized("secrets.heading"), localized("secrets.intro"),
			localized("secrets.backend", localized("secrets.bws.connected_issue", localized("secrets.bws.error.cache_io"))),
			localized("secrets.col.reference"), localized("secrets.status.error"), localized("secrets.test"),
		}},
		{"bot view", get("/machines/linux-a?view=bot"), []displayText{
			localized("bot.heading"), localized("bot.intro"), localized("bot.back"), localized("bot.token_routes"), localized("bot.empty_evidence"),
		}},
		{"host readiness", get("/readiness"), []displayText{
			localized("readiness.page.heading"), localized("readiness.page.fixing", checklist.Auto), localized("readiness.page.fleet_heading"),
			localized("readiness.page.expected_units"), localized("readiness.page.auto_remediate_note"), localized("readiness.page.save_fleet"),
			localized("readiness.heading"),
		}},
		{"host readiness, read only", viewer("/readiness"), []displayText{
			localized("readiness.page.summary_backup", ""), localized("readiness.page.summary_clis", "claude codex grok agy"),
			localized("readiness.page.summary_units", localized("readiness.page.none")),
		}},
		{"host setup profile", get("/machines/host-profile"), []displayText{
			localized("host_profile.heading"), localized("host_profile.intro"), localized("host_profile.field.lid_ignore"),
			localized("host_profile.off_undo"), localized("host_profile.power.power_saver"), localized("host_profile.save"),
			localized("host_profile.type.laptop"), localized("host_profile.source.default_laptop"), localized("host_profile.state.failed"),
			localized("host_profile.item_detail", localized("host_profile.field.linger"), localized("host_profile.item.failed"), "loginctl exit 1"),
			localized("host_profile.restart_needed"),
		}},
	})
}

// TestAdminPagePlainErrorsFollowTheRequestLanguage checks the refusals of
// the secrets, readiness and host setup pages, which have no page to render
// into, in each language.
func TestAdminPagePlainErrorsFollowTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	if err := st.UpsertMachine(store.Machine{MachineID: "linux-a", DisplayName: "Alpha", OS: "linux", CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	names, _ := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	post := func(path string, form url.Values, admin bool) *http.Request {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return operatorauth.WithPrincipal(req, diskWebPrincipal(admin, false, ""))
	}
	for _, test := range []struct{ acceptLanguage, tag string }{{"en-US,en;q=0.9", "en"}, {"zh-TW,zh;q=0.9", "zh-Hant"}} {
		for _, c := range []struct {
			name   string
			req    *http.Request
			status int
			id     string
		}{
			{"secrets as a viewer", requestWithCapabilities(http.MethodGet, "/secrets", operatorauth.CapabilityNames{View: names.View}), http.StatusForbidden, "secrets.refusal.access"},
			{"readiness change as a viewer", post("/readiness", url.Values{"machine": {"linux-a"}}, false), http.StatusForbidden, "readiness.refusal.access"},
			{"readiness with an unknown field", post("/readiness", url.Values{"machine": {"linux-a"}, "force": {"1"}}, true), http.StatusBadRequest, "readiness.refusal.form"},
			{"readiness targets out of bounds", post("/readiness", url.Values{"machine": {"linux-a"}, "sudoers_path": {"/tmp/x"}}, true), http.StatusBadRequest, "readiness.refusal.targets"},
			{"host setup with no choice", post("/machines/host-profile", url.Values{"lid_ignore": {"maybe"}}, true), http.StatusBadRequest, "host_profile.refusal.choice"},
			{"host setup with a small journal", post("/machines/host-profile", url.Values{"journald_max_mb": {"1"}}, true), http.StatusBadRequest, "host_profile.refusal.journal"},
			{"host setup with an unknown power mode", post("/machines/host-profile", url.Values{"power_profile": {"shell"}}, true), http.StatusBadRequest, "host_profile.refusal.power"},
		} {
			c.req.Header.Set("Accept-Language", test.acceptLanguage)
			c.req.Header.Set("Origin", "http://example.com")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, c.req)
			want := mustTextOf(t, localized(c.id), navigationLocale(test.tag))
			if rec.Code != c.status || strings.TrimSpace(html.UnescapeString(rec.Body.String())) != want {
				t.Errorf("%s %s = %d %q, want %d %q", test.tag, c.name, rec.Code, rec.Body.String(), c.status, want)
			}
			if got := rec.Header().Get("Content-Language"); got != test.tag {
				t.Errorf("%s %s declares Content-Language %q", test.tag, c.name, got)
			}
		}
	}
}
