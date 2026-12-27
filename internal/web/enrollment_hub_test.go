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

	"github.com/TED-H-com/AI-Intune/internal/agenthub"
)

// The Hub hands out a ticket, an installer command or a keyed installer only
// for a Hub URL that its own agent accepts at enrollment.
func TestHubHandsOutOnlyHubURLsItsAgentAccepts(t *testing.T) {
	for _, tc := range []struct {
		base   string
		issues bool
	}{
		{"https://hub.example.com", true},
		{"https://hub.example.com:8443", true},
		{"http://100.64.0.1:8787", true},
		{"http://127.0.0.1:8787", true},
		{"http://[::1]:8787", true},
		{"http://localhost:8787", false},
		{"http://127.0.0.2:8787", false},
		{"https://203.0.113.1", false},
		{"https://[2001:db8::1]", false},
		{"https://hub", false},
	} {
		t.Run(tc.base, func(t *testing.T) {
			s, _, _ := configuredWindowsAgentBundleServer(t)
			s.SetHubBase(tc.base)
			preview := postForm(t, s, "/enrollments/preview", url.Values{"name": {"trial-box"}, "monitor_only": {"false"}})
			if !tc.issues {
				assertEnrollmentRefused(t, preview, tc.base)
				assertEnrollmentRefused(t, postForm(t, s, "/enrollments", url.Values{
					"name": {"trial-box"}, "monitor_only": {"false"}, "preview_digest": {"sha256:x"}, "idempotency_key": {"k"},
				}), tc.base)
				id, token, err := s.store.CreateEnrollTokenFor("store-ticket", time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				keyed := postForm(t, s, "/machines/"+id+"/keyed-installer", url.Values{"token": {token}, "arch": {"amd64"}})
				assertEnrollmentRefused(t, keyed, tc.base)
				if strings.Contains(get(t, s, "/machines/enrollment"), `action="/enrollments/preview"`) {
					t.Fatal("enrollment page offers a ticket the Hub refuses to create")
				}
				return
			}
			rec, _ := createEnrollment(t, s, "trial-box", "local trial")
			if rec.Code != http.StatusOK {
				t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			for _, command := range regexp.MustCompile(`--hub ([^\s<]+)`).FindAllStringSubmatch(body, -1) {
				if _, err := agenthub.Parse(command[1]); err != nil {
					t.Errorf("ticket page command --hub %s: agent refuses it: %v", command[1], err)
				}
			}
			if agenthub.Loopback(tc.base) {
				if strings.Contains(body, "install-agent-windows.ps1") {
					t.Error("loopback ticket offers the Windows installer, which cannot reach this Hub")
				}
				if !strings.Contains(html.UnescapeString(body), "Only the Hub's own machine can reach "+tc.base) {
					t.Error("loopback ticket does not say where to run the installer")
				}
			}
			machineID := regexp.MustCompile(`/machines/([^/"]+)/keyed-installer`).FindStringSubmatch(body)
			if machineID == nil {
				t.Fatal("ticket page has no keyed installer")
			}
			keyed := postForm(t, s, "/machines/"+machineID[1]+"/keyed-installer", url.Values{"token": {hiddenFormValue(t, body, "token")}, "arch": {"amd64"}})
			if keyed.Code != http.StatusOK {
				t.Fatalf("keyed installer status=%d body=%s", keyed.Code, keyed.Body.String())
			}
			hub := ""
			for _, entry := range keyedTestEntries(t, keyed.Body.Bytes()) {
				if entry.Header.Name == "hub-url" {
					hub = strings.TrimSuffix(string(entry.Body), "\n")
				}
			}
			if _, err := agenthub.Parse(hub); err != nil {
				t.Fatalf("keyed installer hub-url %q: agent refuses it: %v", hub, err)
			}
		})
	}
}

func assertEnrollmentRefused(t *testing.T, rec *httptest.ResponseRecorder, base string) {
	t.Helper()
	body := rec.Body.String()
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d, want %d; body=%s", rec.Code, http.StatusConflict, body)
	}
	if !strings.Contains(body, "CLAWCTL_PUBLIC_URL") || !strings.Contains(body, base) {
		t.Fatalf("refusal does not name CLAWCTL_PUBLIC_URL %s: %s", base, body)
	}
}
