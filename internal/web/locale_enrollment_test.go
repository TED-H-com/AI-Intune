package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

var (
	htmlLangRE        = regexp.MustCompile(`<html lang="([^"]*)">`)
	mainLangRE        = regexp.MustCompile(`<main\b[^>]*\blang="([^"]*)"`)
	deviceFilterRE    = regexp.MustCompile(`(?s)<form method="get" action="/machines"[^>]*\blang="([^"]*)">.*?</form>`)
	deviceHeadingRE   = regexp.MustCompile(`(?s)<div class="section-title" lang="([^"]*)">.*?</div>`)
	deviceTableRE     = regexp.MustCompile(`(?s)<div class="panel table-panel" lang="([^"]*)"[^>]*>.*?</table>\s*<div class="pagination"[^>]*>.*?</div>\s*</div>`)
	spokenAttributeRE = regexp.MustCompile(`\b(?:placeholder|aria-label|title|alt)="([^"]*)"`)
	// englishPhraseRE is three English words in a row: a phrase, not a name.
	englishPhraseRE = regexp.MustCompile(`[A-Za-z][A-Za-z'-]*(?:,? +[A-Za-z][A-Za-z'-]*){2,}`)
)

// languagePage is one response on the first-run enrollment path. status is
// the code the page must answer with; 0 means 200.
type languagePage struct {
	name     string
	response *httptest.ResponseRecorder
	status   int
}

// TestEnrollmentPathRendersInTheRequestLanguage walks the first-run path a
// buyer takes, from the enrollment page to the one-time ticket, in each
// locale. Every page must say which language it is in and show nothing from
// the other one.
func TestEnrollmentPathRendersInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag, name string }{
		{"en-US,en;q=0.9", "en", "edge-node"},
		{"zh-TW,zh;q=0.9", "zh-Hant", "邊緣節點"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			pages, filters, devices := enrollmentPathPages(t, test.acceptLanguage, navigationLocale(test.tag), test.name)
			for _, page := range pages {
				body := page.response.Body.String()
				want := page.status
				if want == 0 {
					want = http.StatusOK
				}
				if page.response.Code != want || !strings.Contains(body, "</html>") {
					t.Fatalf("%s = %d, want %d:\n%s", page.name, page.response.Code, want, tail(body, 400))
				}
				for label, got := range map[string]string{
					"Content-Language": page.response.Header().Get("Content-Language"),
					"<html lang>":      submatch(htmlLangRE, body),
					"<main lang>":      submatch(mainLangRE, body),
				} {
					if got != test.tag {
						t.Errorf("%s declares %s %q, want %q", page.name, label, got, test.tag)
					}
				}
				assertOneLanguage(t, page.name, body, test.tag)
				if page.name == "ticket preview" && test.tag == "zh-Hant" {
					if !strings.Contains(body, "確認後，邊緣節點 會立刻寫進名冊並計入裝置總數。") || strings.Contains(body, "分母") {
						t.Error("ticket preview must explain when the device counts toward the total")
					}
				}
			}

			match := deviceFilterRE.FindStringSubmatch(filters)
			if match == nil || match[1] != test.tag {
				t.Fatalf("device filter does not declare %q:\n%s", test.tag, filters)
			}
			assertOneLanguage(t, "device filter", match[0], test.tag)
			text := visibleText(match[0])
			for _, id := range append(stateFilterLabelIDs(), "devices.filter.channel.canary", "devices.filter.channel.stable") {
				if want := mustText(t, navigationLocale(test.tag), id); !strings.Contains(text, want) {
					t.Errorf("device filter is missing the %s label %q", test.tag, want)
				}
			}
			for _, raw := range []string{"NeverReported", "IdentityConflict", "Degraded"} {
				if strings.Contains(text, raw) {
					t.Errorf("device filter shows the raw state %q", raw)
				}
			}

			assertDeviceTable(t, devices, navigationLocale(test.tag), "reports.enrollment.stage.no_ticket")
		})
	}
}

// assertDeviceTable checks that the device table on the device list, a region
// of a page that is still Traditional Chinese, follows the request language.
func assertDeviceTable(t *testing.T, body string, locale navigationLocale, enrollmentLabel string) {
	t.Helper()
	tag := string(locale)
	text := ""
	for name, pattern := range map[string]*regexp.Regexp{"device table heading": deviceHeadingRE, "device table": deviceTableRE} {
		match := pattern.FindStringSubmatch(body)
		if match == nil || match[1] != tag {
			t.Fatalf("%s does not declare %q:\n%s", name, tag, body)
		}
		assertOneLanguage(t, name, match[0], tag)
		text += visibleText(match[0])
	}
	for _, want := range []localizedText{
		localized("devices.heading"), localized("devices.column.assigned_user"),
		localized("devices.retired"), localized("devices.state.online"),
		localized(enrollmentLabel), localized("devices.yes"),
		localized("devices.assigned_user.none"), localized("devices.filter.channel.none"),
	} {
		if want := mustText(t, locale, want.ID, want.Args...); !strings.Contains(text, want) {
			t.Errorf("device table is missing the %s text %q", tag, want)
		}
	}
	for _, raw := range []string{"NeverReported", "Online", "true", "false", "rev "} {
		if locale == navigationLocaleTraditionalChinese && strings.Contains(text, raw) {
			t.Errorf("device table shows the raw value %q", raw)
		}
	}
}

// TestHubAddressCopyRendersInTheRequestLanguage checks the two sentences that
// carry the Hub's own address: where to run the installer for a loopback Hub,
// and which values to set when agents refuse the Hub's public URL. Each must
// name those values in the request's language and nothing in the other one.
func TestHubAddressCopyRendersInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			for _, page := range hubAddressPages(t, test.acceptLanguage) {
				body := page.response.Body.String()
				if page.response.Code != http.StatusOK {
					t.Fatalf("%s = %d:\n%s", page.name, page.response.Code, tail(body, 400))
				}
				assertOneLanguage(t, page.name, body, test.tag)
				text := strings.Join(strings.Fields(visibleText(body)), " ")
				want := mustText(t, locale, page.id, page.args...)
				if page.refusal == nil {
					if !strings.Contains(text, want) {
						t.Errorf("%s does not say %q", page.name, want)
					}
					continue
				}
				if strings.Contains(body, `action="/enrollments/preview"`) {
					t.Errorf("%s offers a ticket the Hub refuses to create", page.name)
				}
				if want = mustText(t, locale, "enrollment.unavailable") + " " + want; !strings.Contains(text, want) {
					t.Errorf("%s does not show %q", page.name, want)
				}
				if test.tag == "en" && !strings.Contains(text, page.refusal.Error()) {
					t.Errorf("English %s banner differs from the operator API refusal %q", page.name, page.refusal.Error())
				}
			}
		})
	}
}

// hubAddressPage is a page whose copy names the Hub's address, with the
// catalog sentence and values it must show. refusal is the Hub's own refusal
// for an enrollment page that cannot issue tickets.
type hubAddressPage struct {
	languagePage
	id      string
	args    []any
	refusal error
}

// hubAddressPages returns, requested with acceptLanguage, the ticket page of a
// loopback Hub and the enrollment page of each kind of Hub URL agents refuse.
func hubAddressPages(t *testing.T, acceptLanguage string) []hubAddressPage {
	t.Helper()
	s, _, _ := configuredAgentBundleServer(t)
	s.SetHubBase("http://127.0.0.1:8787")
	preview := postFormInLanguage(t, s, "/enrollments/preview", url.Values{"name": {"trial-box"}, "monitor_only": {"false"}}, acceptLanguage)
	ticket := postFormInLanguage(t, s, "/enrollments", url.Values{
		"name":            {"trial-box"},
		"monitor_only":    {hiddenFormValue(t, preview.Body.String(), "monitor_only")},
		"preview_digest":  {hiddenFormValue(t, preview.Body.String(), "preview_digest")},
		"idempotency_key": {hiddenFormValue(t, preview.Body.String(), "idempotency_key")},
	}, acceptLanguage)
	pages := []hubAddressPage{{languagePage{name: "loopback ticket", response: ticket}, "token.loopback_installer", []any{"http://127.0.0.1:8787"}, nil}}
	for _, refused := range []struct {
		name, base, id string
		args           []any
	}{
		{"enrollment page refusing an http URL", "http://localhost:8787", "enrollment.unavailable.loopback", []any{"http://localhost:8787", "http://127.0.0.1:8787", "127.0.0.1:8787"}},
		{"enrollment page refusing an https URL", "https://hub", "enrollment.unavailable.https", []any{"https://hub"}},
	} {
		s.SetHubBase(refused.base)
		page := getWithLanguage(t, s, "/machines/enrollment", nil, acceptLanguage)
		pages = append(pages, hubAddressPage{languagePage{name: refused.name, response: page}, refused.id, refused.args, EnrollmentRefusal(refused.base)})
	}
	return pages
}

func enrollmentPathServer(t *testing.T) *Server {
	t.Helper()
	s, _, _ := configuredAgentBundleServer(t)
	s.SetHubBase("http://100.64.0.1:8787")
	st := s.store
	retired := onlineMachine(t, st, "retired-node")
	onlineMachine(t, st, "active-node")
	if err := st.RetireMachine(retired, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE machine_registry SET tailscale_ip='100.64.0.9' WHERE machine_id=?`, retired); err != nil {
		t.Fatal(err)
	}
	if err := st.IgnorePeer("lab-printer", "printer"); err != nil {
		t.Fatal(err)
	}
	s.SetTailnetStatus(tailnet.Status{
		Available: true,
		Self:      tailnet.Peer{Hostname: "retired-node", IP: "100.64.0.9", Online: true},
		Peers: []tailnet.Peer{
			{Hostname: "candidate-node", StableID: "candidate", IP: "100.64.0.2", OS: "linux", Online: true},
			{Hostname: "lab-printer", StableID: "printer", IP: "100.64.0.3", Online: false},
		},
	})
	return s
}

// enrollmentPathPages returns every page of the enrollment path, requested
// with acceptLanguage, the device list that holds the enrollment filters, and
// the device list of the whole registry. Refusals count as pages of the path:
// a buyer meets them when a preview goes stale or a value is wrong. It fails
// unless each page reaches the state it stands for in locale.
func enrollmentPathPages(t *testing.T, acceptLanguage string, locale navigationLocale, name string) ([]languagePage, string, string) {
	t.Helper()
	s := enrollmentPathServer(t)
	st := s.store

	get := func(path string) *httptest.ResponseRecorder {
		return getWithLanguage(t, s, path, nil, acceptLanguage)
	}
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		return postFormInLanguage(t, s, path, form, acceptLanguage)
	}
	pages := []languagePage{{name: "enrollment page", response: get("/machines/enrollment")}}

	preview := post("/enrollments/preview", url.Values{"name": {name}, "reason": {name}, "monitor_only": {"true"}})
	pages = append(pages, languagePage{name: "ticket preview", response: preview})
	create := url.Values{
		"name": {name}, "reason": {name}, "monitor_only": {"true"},
		"preview_digest":  {hiddenFormValue(t, preview.Body.String(), "preview_digest")},
		"idempotency_key": {hiddenFormValue(t, preview.Body.String(), "idempotency_key")},
	}
	stale := url.Values{
		"name": {name + "-2"}, "reason": {name}, "monitor_only": {"true"},
		"preview_digest":  {"sha256:" + strings.Repeat("a", 64)},
		"idempotency_key": {"walk-stale-preview"},
	}
	pages = append(pages,
		languagePage{name: "ticket", response: post("/enrollments", create)},
		languagePage{name: "ticket replay", response: post("/enrollments", create)},
		languagePage{name: "ticket preview refusing a padded name", response: post("/enrollments/preview", url.Values{"name": {" " + name}, "monitor_only": {"false"}}), status: http.StatusBadRequest},
		languagePage{name: "ticket refused after a stale preview", response: post("/enrollments", stale), status: http.StatusPreconditionFailed},
		languagePage{name: "stale ticket resubmitted", response: post("/enrollments", stale), status: http.StatusPreconditionFailed},
		languagePage{name: "limit review below the registry", response: post("/machines/enrollment/limit-preview", url.Values{"max_machines": {"1"}, "reason": {name}})},
		languagePage{name: "limit review with headroom", response: post("/machines/enrollment/limit-preview", url.Values{"max_machines": {"20"}, "reason": {name}})},
		languagePage{name: "limit review refusing a negative limit", response: post("/machines/enrollment/limit-preview", url.Values{"max_machines": {"-1"}, "reason": {name}}), status: http.StatusBadRequest},
	)
	confirm := previewEnrollmentLimitForm(t, s, url.Values{"max_machines": {"2"}, "reason": {name}})
	pages = append(pages,
		languagePage{name: "limit applied", response: post("/machines/enrollment/limits", confirm)},
		languagePage{name: "limit resubmitted", response: post("/machines/enrollment/limits", confirm)},
		languagePage{name: "enrollment page at its limit", response: get("/machines/enrollment")},
	)

	ticketed := ""
	entries, err := st.Audit("", 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Action == store.AuditEnrollToken && entry.OK && entry.Subject == name {
			ticketed = entry.MachineID
		}
	}
	if ticketed == "" {
		t.Fatalf("no enrollment ticket audit for %q: %+v", name, entries)
	}
	assertDeviceTable(t, get("/machines?lifecycle=any").Body.String(), locale, "devices.state.waiting_to_enroll")
	revokePreview := post("/machines/"+ticketed+"/revoke-token/preview", url.Values{"reason": {name}})
	revoke := url.Values{
		"reason":          {name},
		"preview_digest":  {hiddenFormValue(t, revokePreview.Body.String(), "preview_digest")},
		"idempotency_key": {hiddenFormValue(t, revokePreview.Body.String(), "idempotency_key")},
	}
	pages = append(pages,
		languagePage{name: "revocation preview", response: revokePreview},
		languagePage{name: "ticket revoked", response: post("/machines/"+ticketed+"/revoke-token", revoke)},
		languagePage{name: "revocation resubmitted", response: post("/machines/"+ticketed+"/revoke-token", revoke)},
		languagePage{name: "revocation preview without a pending ticket", response: post("/machines/"+ticketed+"/revoke-token/preview", url.Values{"reason": {name}}), status: http.StatusConflict},
	)

	s.SetTailnetStatus(tailnet.Status{Unavailable: "tailscale command is not installed on this Hub"})
	pages = append(pages, languagePage{name: "enrollment page without the tailnet", response: get("/machines/enrollment")})
	devices := get("/machines?lifecycle=any").Body.String()

	s.SetHubBase("http://localhost:8787")
	pages = append(pages, languagePage{name: "ticket preview refused at an http Hub URL", response: post("/enrollments/preview", url.Values{"name": {name}, "monitor_only": {"false"}}), status: http.StatusConflict})

	for _, want := range []struct {
		page string
		text localizedText
	}{
		{"ticket", localized("token.shown_once")},
		{"ticket replay", localized("token.replay")},
		{"ticket preview refusing a padded name", localized("action.refusal.display_name")},
		{"ticket refused after a stale preview", localized("action.refusal.preview_stale")},
		{"stale ticket resubmitted", localized("action.refusal.replayed")},
		{"limit review below the registry", localized("enrollment.limit_review.below_registry")},
		{"limit review refusing a negative limit", localized("action.refusal.limit_invalid", operator.MaxEnrollmentLimitMachines)},
		{"limit applied", localized("action.limit.updated")},
		{"limit resubmitted", localized("action.limit.replayed")},
		{"enrollment page at its limit", localized("enrollment.limit.reached")},
		{"enrollment page", localized("enrollment.tailnet.retired_online")},
		{"revocation preview", localized("revoke.effect")},
		{"ticket revoked", localized("action.revoke.done")},
		{"revocation resubmitted", localized("action.revoke.replayed")},
		{"revocation preview without a pending ticket", localized("action.refusal.no_pending_ticket")},
		{"ticket preview refused at an http Hub URL", localized("enrollment.unavailable.loopback", "http://localhost:8787", "http://127.0.0.1:8787", "127.0.0.1:8787")},
	} {
		for _, page := range pages {
			if page.name == want.page && !strings.Contains(page.response.Body.String(), html.EscapeString(mustText(t, locale, want.text.ID, want.text.Args...))) {
				t.Errorf("%s does not reach the state that shows %s", page.name, want.text.ID)
			}
		}
	}
	return pages, get("/machines?state=NeverReported").Body.String(), devices
}

// assertOneLanguage fails when the text a person sees or hears on a page is
// not in the page's language. A region marked with another lang attribute is
// that region's language, not the page's.
func assertOneLanguage(t *testing.T, name, body, tag string) {
	t.Helper()
	other := "zh-Hant"
	if tag == "zh-Hant" {
		other = "en"
	}
	markedOther := regexp.MustCompile(`(?s)<span lang="` + other + `">[^<]*</span>`)
	body = markedOther.ReplaceAllString(body, "")
	text := visibleText(body)
	for _, attribute := range spokenAttributeRE.FindAllStringSubmatch(body, -1) {
		text += "\n" + html.UnescapeString(attribute[1])
	}
	if tag == "en" {
		for _, line := range strings.Split(text, "\n") {
			if strings.IndexFunc(line, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0 {
				t.Errorf("English %s shows Chinese text: %q", name, strings.TrimSpace(line))
			}
		}
		return
	}
	for _, line := range strings.Split(text, "\n") {
		if words := englishPhraseRE.FindString(line); words != "" {
			t.Errorf("Traditional Chinese %s shows English text %q", name, words)
		}
	}
}

// visibleText is the text of body a browser shows, without scripts, styles
// and machine output such as ids, digests and commands.
func visibleText(body string) string {
	return html.UnescapeString(stripTags(interfaceEvidenceMarkup.ReplaceAllString(body, "")))
}

func submatch(pattern *regexp.Regexp, body string) string {
	if match := pattern.FindStringSubmatch(body); match != nil {
		return match[1]
	}
	return ""
}

func mustText(t *testing.T, locale navigationLocale, id string, args ...any) string {
	t.Helper()
	text, err := locale.text(id, args...)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// showsEnglish reports whether body shows the English text of catalog
// message id. Requests without a language header render English.
func showsEnglish(t *testing.T, body, id string, args ...any) bool {
	t.Helper()
	return strings.Contains(html.UnescapeString(body), mustText(t, navigationLocaleEnglish, id, args...))
}

func stateFilterLabelIDs() []string {
	ids := make([]string, 0, len(machineStateLabelIDs))
	for _, id := range machineStateLabelIDs {
		ids = append(ids, id)
	}
	return ids
}
