package web

import (
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/certificates"
	"github.com/TED-H-com/AI-Intune/internal/chat"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// TestCertificateAndChannelPagesRenderInTheRequestLanguage walks the last two
// pages that used to be English only. Endpoints, owners, channel names,
// machine IDs and credential references are data; every flag, next step,
// kind and status the Hub knows is a word.
func TestCertificateAndChannelPagesRenderInTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	expiring := certificates.Monitor{ID: "expiring-monitor", Revision: 1, Config: certificates.Config{Endpoint: "example.test:443", Expected: []string{"example.test", "www.example.test"}, Owner: "Example service team", Days: []int{30, 14, 7}},
		Result: certificates.Result{AttemptedAt: now, ObservedAt: now, NotAfter: now.Add(6 * 24 * time.Hour), Issuer: "CN=Example Test CA", SANs: []string{"example.test"}, Gaps: []string{"www.example.test"}}}
	failing := certificates.Monitor{ID: "failing-monitor", Revision: 1, Config: certificates.Config{Endpoint: "down.example.test:443", Expected: []string{"down.example.test"}, Owner: "Example service team", Days: []int{30, 14, 7}},
		Result: certificates.Result{AttemptedAt: now, ProbeError: "dial tcp: i/o timeout"}}
	queued := certificates.Monitor{ID: "queued-monitor", Revision: 1, Config: certificates.Config{Endpoint: "new.example.test:443", Expected: []string{"new.example.test"}, Days: []int{30, 14, 7}}}
	monitors := &certificatesPage{Manage: true, Items: []certificates.Status{certificates.Evaluate(expiring, now), certificates.Evaluate(failing, now), certificates.Evaluate(queued, now)}, Keys: map[string]string{}}
	monitors.Edit = expiring
	expires := now.Add(10 * time.Minute)
	channels := &channelsView{
		Rows:      []channelRow{{"ops-webhook", "webhook", "ready"}, {"ops-discord", "discord", "unavailable"}},
		Bindings:  []store.ChannelBinding{{ChannelID: "ops-webhook", MachineID: "machine-fixture"}},
		Bots:      []store.ChannelBot{{Name: "fixture-bot", Kind: "telegram", MachineID: "machine-fixture", AgentType: "openclaw", TokenRef: "env://BOT_TOKEN", Status: "active", Notes: "Night shift"}},
		Inbound:   []chat.Status{{ID: "ops-telegram", Kind: "telegram", Enabled: true}, {ID: "ops-discord", Kind: "discord"}},
		Approvals: []store.ChatApproval{{ChannelID: "ops-telegram", Target: "machine-fixture", Expires: expires.Unix()}},
		Allowlist: []store.ChatUser{{ChannelID: "ops-telegram", UserID: "1001", AccountID: "fixture-account"}},
	}
	render := func(name string, admin bool, data page) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			req := operatorauth.WithPrincipal(httptest.NewRequest(http.MethodGet, "/", nil), diskWebPrincipal(admin, true, "fixture-account"))
			req.Header.Set("Accept-Language", acceptLanguage)
			rec := httptest.NewRecorder()
			s.render(rec, req, name, data)
			return rec
		}
	}
	get := func(path string) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			return adminGetInLanguage(t, s, path, acceptLanguage)
		}
	}
	walkMaintenancePages(t, []maintenanceWalkPage{
		{"certificates, none yet", get("/tenant/certificates"), []displayText{
			localized("certificates.heading"), localized("certificates.intro"), localized("certificates.empty"), localized("certificates.empty_admin"),
			localized("certificates.form.add"), localized("certificates.form.endpoint"), localized("certificates.form.days"), localized("certificates.form.save"),
		}},
		{"certificates with findings", render("certificates.html", true, page{Title: "Certificates", TitleText: localized("certificates.heading"), Nav: "tenant-certificates", Certificates: monitors}), []displayText{
			localized("certificates.monitored"), localized("certificates.days_left", 6), localized("certificates.time", "2026-10-07 12:00"),
			localized("certificates.last_attempt", localized("certificates.time", "2026-10-01 12:00")), localized("certificates.last_attempt", localized("certificates.queued")),
			localized("certificates.last_certificate", localized("certificates.not_observed")), localized("certificates.unknown"),
			localized("certificates.flag.san_gap"), localized("certificates.flag.expires_within", 7), localized("certificates.next.renew"),
			localized("certificates.flag.stale"), localized("certificates.flag.probe_failed"), localized("certificates.next.connectivity"),
			localized("certificates.missing", "www.example.test"), localized("certificates.probe"), localized("certificates.remove"), localized("certificates.form.edit"),
		}},
		{"certificates for a viewer", render("certificates.html", false, page{Title: "Certificates", TitleText: localized("certificates.heading"), Nav: "tenant-certificates", Certificates: &certificatesPage{}}), []displayText{
			localized("certificates.empty"), localized("certificates.empty_viewer"),
		}},
		{"channels, none yet", get("/channels"), []displayText{
			localized("channels.heading"), localized("channels.intro"), localized("channels.empty"), localized("channels.bindings_empty"), localized("channels.bots_empty"),
			localized("channels.inbound_off"), localized("channels.approvals_empty"), localized("channels.allowlist_empty"), localized("channels.form.heading"),
			localized("channels.form.intro_lead"), localized("channels.form.discord_note"), localized("channels.bot_form.heading"), localized("channels.allowlist_intro"),
		}},
		{"channels in use", render("channels.html", true, page{Title: "Channels", TitleText: localized("channels.heading"), Nav: "channels", Channels: channels}), []displayText{
			localized("channels.kind.webhook"), localized("channels.status.ready"), localized("channels.kind.discord"), localized("channels.status.unavailable"),
			localized("channels.test"), localized("channels.remove"), localized("channels.remove_binding"), localized("channels.add_binding"),
			localized("channels.kind.telegram"), localized("channels.agent.openclaw"), localized("channels.bot_status.active"), localized("channels.remove_bot"),
			localized("channels.enabled"), localized("channels.off"), localized("channels.approval.ack"), localized("certificates.time", "2026-10-01 12:10"),
			localized("channels.allowlist_remove"), localized("channels.allow_form.save"),
		}},
		{"channels for a viewer", render("channels.html", false, page{Title: "Channels", TitleText: localized("channels.heading"), Nav: "channels", Channels: &channelsView{}}), []displayText{
			localized("channels.empty"), localized("channels.bindings_empty"), localized("channels.inbound_off"),
		}},
	})
}

// TestCertificateAndChannelRefusalsFollowTheRequestLanguage checks the
// refusals both pages give for a form they cannot take.
func TestCertificateAndChannelRefusalsFollowTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	mux := http.NewServeMux()
	s.Routes(mux)
	names, _ := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	post := func(path string, form url.Values, acceptLanguage string, admin, origin bool) *httptest.ResponseRecorder {
		caps := operatorauth.CapabilityNames{View: names.View, Operate: names.Operate}
		if admin {
			caps.Admin = names.Admin
		}
		req := requestWithCapabilities(http.MethodPost, path, caps)
		req.Body = http.NoBody
		if form != nil {
			req.Body = io.NopCloser(strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if origin {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		req.Header.Set("Accept-Language", acceptLanguage)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	cases := []struct {
		name   string
		path   string
		form   url.Values
		admin  bool
		origin bool
		status int
		id     string
	}{
		{"certificate change by a viewer", "/tenant/certificates", url.Values{"operation": {"probe"}}, false, true, http.StatusForbidden, "certificates.refusal.access"},
		{"certificate form with an unknown field", "/tenant/certificates", url.Values{"operation": {"probe"}, "extra": {"x"}}, true, true, http.StatusBadRequest, "certificates.refusal.form"},
		{"certificate days that are not numbers", "/tenant/certificates", url.Values{"operation": {"save"}, "endpoint": {"example.test:443"}, "days": {"soon"}}, true, true, http.StatusBadRequest, "certificates.refusal.days"},
		{"unknown certificate action", "/tenant/certificates", url.Values{"operation": {"rename"}}, true, true, http.StatusBadRequest, "certificates.refusal.action"},
		{"channel change by a viewer", "/channels/save", url.Values{"id": {"x"}}, false, true, http.StatusForbidden, "channels.refusal.access"},
		{"channel change without origin evidence", "/channels/save", url.Values{"id": {"x"}}, true, false, http.StatusForbidden, "channels.refusal.origin"},
		{"test of a channel that is gone", "/channels/test", url.Values{"id": {"missing"}}, true, true, http.StatusNotFound, "channels.refusal.not_found"},
	}
	for _, test := range []struct{ acceptLanguage, tag string }{{"en-US,en;q=0.9", "en"}, {"zh-TW,zh;q=0.9", "zh-Hant"}} {
		for _, c := range cases {
			rec := post(c.path, c.form, test.acceptLanguage, c.admin, c.origin)
			want := mustTextOf(t, localized(c.id), navigationLocale(test.tag))
			body := html.UnescapeString(rec.Body.String())
			if rec.Code != c.status {
				t.Errorf("%s, %s = HTTP %d, want %d", test.tag, c.name, rec.Code, c.status)
			}
			if c.path == "/tenant/certificates" {
				headline := mustText(t, navigationLocale(test.tag), "flows.certificates.save_failed")
				for _, text := range []string{"<nav", "<h1>" + headline + "</h1>", `<p class="status-detail">` + want + "</p>", `<a href="/tenant/certificates">←`} {
					if !strings.Contains(body, text) {
						t.Errorf("%s, %s missing %q", test.tag, c.name, text)
					}
				}
				assertOneLanguage(t, c.name, rec.Body.String(), test.tag)
			} else if !consoleRefusalMatches(rec, want) {
				t.Errorf("%s, %s expected %q", test.tag, c.name, want)
			}
			if got := rec.Header().Get("Content-Language"); got != test.tag {
				t.Errorf("%s, %s declares Content-Language %q", test.tag, c.name, got)
			}
		}
		// A refusal page says what failed in its headline, in the page
		// language, with no English subject line above it.
		// A channel change carries its key and the settings revision, so
		// what it checks is the change itself: the page says what failed and
		// what to look at.
		channelForm := func(values url.Values, name string) url.Values {
			values.Set("idempotency_key", "web-channels-"+name+"-"+test.tag)
			values.Set("expected_revision", "1")
			return values
		}
		for _, page := range []struct {
			name, path, headline, detail string
			form                         url.Values
		}{
			{"probe of a certificate monitor that is gone", "/tenant/certificates", "flows.certificates.save_failed", "", url.Values{"operation": {"probe"}, "id": {"missing"}, "revision": {"1"}, "idempotency_key": {"web-certificate-missing-" + test.tag}}},
			{"new deployment preview with no form", "/deployments/preview", "deployment.refusal.create_preview", "", url.Values{}},
			{"channel with a bad name", "/channels/save", "channels.failed.channel", "channels.refusal.update", channelForm(url.Values{"id": {"bad name!"}, "kind": {"webhook"}}, "bad-name")},
			{"binding to a channel that is not set up", "/channels/bind", "channels.failed.channel", "channels.refusal.not_found", channelForm(url.Values{"id": {"missing"}, "machine_id": {"machine-example"}}, "bind")},
			{"bot with no token reference", "/channels/bot-save", "channels.failed.bot", "channels.refusal.bot", channelForm(url.Values{"name": {"bot"}, "kind": {"telegram"}}, "bot")},
			{"user mapping for no account", "/channels/allow-save", "channels.failed.allowlist", "channels.refusal.allowlist", channelForm(url.Values{"id": {"missing"}, "user_id": {"1"}, "account_id": {"missing"}}, "allow")},
			{"channel form with no key", "/channels/save", "channels.failed.channel", "settings_write.refusal.incomplete", url.Values{"id": {"example"}, "kind": {"webhook"}}},
			{"channel form read before a change", "/channels/remove", "channels.failed.channel", "settings_write.refusal.changed", url.Values{"id": {"example"}, "idempotency_key": {"web-channels-stale-" + test.tag}, "expected_revision": {"5"}}},
		} {
			rec := post(page.path, page.form, test.acceptLanguage, true, true)
			body := rec.Body.String()
			want := mustTextOf(t, localized(page.headline), navigationLocale(test.tag))
			if rec.Code < http.StatusBadRequest || !strings.Contains(html.UnescapeString(body), want) || strings.Contains(body, "<p><b>") {
				t.Errorf("%s, %s = %d, want a refusal headed %q with no subject line\n%s", test.tag, page.name, rec.Code, want, tail(body, 600))
				continue
			}
			if page.detail != "" {
				if detail := mustTextOf(t, localized(page.detail), navigationLocale(test.tag)); !strings.Contains(html.UnescapeString(body), detail) {
					t.Errorf("%s, %s does not say %q\n%s", test.tag, page.name, detail, tail(body, 900))
				}
				if back := mustTextOf(t, localized("channels.back"), navigationLocale(test.tag)); !strings.Contains(html.UnescapeString(body), back) {
					t.Errorf("%s, %s has no link back to the channels page", test.tag, page.name)
				}
			}
			assertOneLanguage(t, test.tag+" "+page.name, body, test.tag)
		}
	}
}
