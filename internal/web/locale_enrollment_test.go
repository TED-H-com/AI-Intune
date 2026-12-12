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

	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

var (
	htmlLangRE        = regexp.MustCompile(`<html lang="([^"]*)">`)
	mainLangRE        = regexp.MustCompile(`<main\b[^>]*\blang="([^"]*)"`)
	deviceFilterRE    = regexp.MustCompile(`(?s)<form method="get" action="/machines"[^>]*\blang="([^"]*)">.*?</form>`)
	spokenAttributeRE = regexp.MustCompile(`\b(?:placeholder|aria-label|title|alt)="([^"]*)"`)
	// englishPhraseRE is three English words in a row: a phrase, not a name.
	englishPhraseRE = regexp.MustCompile(`[A-Za-z][A-Za-z'-]*(?:,? +[A-Za-z][A-Za-z'-]*){2,}`)
)

// languagePage is one response on the first-run enrollment path.
type languagePage struct {
	name     string
	response *httptest.ResponseRecorder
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
			pages, filters := enrollmentPathPages(t, test.acceptLanguage, navigationLocale(test.tag), test.name)
			for _, page := range pages {
				body := page.response.Body.String()
				if page.response.Code != http.StatusOK || !strings.Contains(body, "</html>") {
					t.Fatalf("%s = %d:\n%s", page.name, page.response.Code, tail(body, 400))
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
		})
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
	preview := postFormInLanguage(t, s, "/enrollments/preview", url.Values{"name": {"trial-box"}}, acceptLanguage)
	ticket := postFormInLanguage(t, s, "/enrollments", url.Values{
		"name":            {"trial-box"},
		"preview_digest":  {hiddenFormValue(t, preview.Body.String(), "preview_digest")},
		"idempotency_key": {hiddenFormValue(t, preview.Body.String(), "idempotency_key")},
	}, acceptLanguage)
	pages := []hubAddressPage{{languagePage{"loopback ticket", ticket}, "token.loopback_installer", []any{"http://127.0.0.1:8787"}, nil}}
	for _, refused := range []struct {
		name, base, id string
		args           []any
	}{
		{"enrollment page refusing an http URL", "http://localhost:8787", "enrollment.unavailable.loopback", []any{"http://localhost:8787", "http://127.0.0.1:8787", "127.0.0.1:8787"}},
		{"enrollment page refusing an https URL", "https://hub", "enrollment.unavailable.https", []any{"https://hub"}},
	} {
		s.SetHubBase(refused.base)
		page := getWithLanguage(t, s, "/machines/enrollment", nil, acceptLanguage)
		pages = append(pages, hubAddressPage{languagePage{refused.name, page}, refused.id, refused.args, EnrollmentRefusal(refused.base)})
	}
	return pages
}

// enrollmentPathPages returns every page of the enrollment path, requested
// with acceptLanguage, and the device list that holds the enrollment filters.
// It fails unless each page reaches the state it stands for in locale.
func enrollmentPathPages(t *testing.T, acceptLanguage string, locale navigationLocale, name string) ([]languagePage, string) {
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

	get := func(path string) *httptest.ResponseRecorder {
		return getWithLanguage(t, s, path, nil, acceptLanguage)
	}
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		return postFormInLanguage(t, s, path, form, acceptLanguage)
	}
	pages := []languagePage{{"enrollment page", get("/machines/enrollment")}}

	preview := post("/enrollments/preview", url.Values{"name": {name}, "reason": {name}, "monitor_only": {"true"}})
	pages = append(pages, languagePage{"ticket preview", preview})
	create := url.Values{
		"name": {name}, "reason": {name}, "monitor_only": {"true"},
		"preview_digest":  {hiddenFormValue(t, preview.Body.String(), "preview_digest")},
		"idempotency_key": {hiddenFormValue(t, preview.Body.String(), "idempotency_key")},
	}
	pages = append(pages,
		languagePage{"ticket", post("/enrollments", create)},
		languagePage{"ticket replay", post("/enrollments", create)},
		languagePage{"limit review below the registry", post("/machines/enrollment/limit-preview", url.Values{"max_machines": {"1"}, "reason": {name}})},
		languagePage{"limit review with headroom", post("/machines/enrollment/limit-preview", url.Values{"max_machines": {"20"}, "reason": {name}})},
	)
	confirm := previewEnrollmentLimitForm(t, s, url.Values{"max_machines": {"2"}, "reason": {name}})
	if applied := postForm(t, s, "/machines/enrollment/limits", confirm); applied.Code != http.StatusOK {
		t.Fatalf("apply enrollment limit = %d:\n%s", applied.Code, applied.Body.String())
	}
	pages = append(pages, languagePage{"enrollment page at its limit", get("/machines/enrollment")})

	s.SetTailnetStatus(tailnet.Status{Unavailable: "tailscale command is not installed on this Hub"})
	pages = append(pages, languagePage{"enrollment page without the tailnet", get("/machines/enrollment")})

	for _, want := range []struct{ page, id string }{
		{"ticket", "token.shown_once"},
		{"ticket replay", "token.replay"},
		{"limit review below the registry", "enrollment.limit_review.below_registry"},
		{"enrollment page at its limit", "enrollment.limit.reached"},
		{"enrollment page", "enrollment.tailnet.retired_online"},
	} {
		for _, page := range pages {
			if page.name == want.page && !strings.Contains(page.response.Body.String(), html.EscapeString(mustText(t, locale, want.id))) {
				t.Errorf("%s does not reach the state that shows %s", page.name, want.id)
			}
		}
	}
	return pages, get("/machines?state=NeverReported").Body.String()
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

func stateFilterLabelIDs() []string {
	ids := make([]string, 0, len(machineStateLabelIDs))
	for _, id := range machineStateLabelIDs {
		ids = append(ids, id)
	}
	return ids
}
