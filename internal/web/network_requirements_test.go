package web

import (
	"html"
	"net/http"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
)

// The page's fetch table is the Hub's own table, row for row, and every row
// says in words what the Hub reads there.
func TestNetworkRequirementsFetchTableIsTheHubsOwn(t *testing.T) {
	view := buildNetworkRequirements("https://hub.example.test")
	endpoints := artifact.FetchEndpoints()
	if len(view.Fetches) != len(endpoints) {
		t.Fatalf("page has %d fetch rows, the Hub's table has %d", len(view.Fetches), len(endpoints))
	}
	for i, e := range endpoints {
		row := view.Fetches[i]
		if row.PackageID != e.PackageID || row.Host != e.Host {
			t.Errorf("row %d = %s %s, want %s %s", i, row.PackageID, row.Host, e.PackageID, e.Host)
		}
		if _, ok := messages[row.Reads]; !ok {
			t.Errorf("row %d (%s %s): no words for %q", i, e.PackageID, e.Host, e.Reads)
		}
	}
	if strings.Join(view.FetchHosts, " ") != strings.Join(artifact.FetchHosts(), " ") {
		t.Errorf("allowlist = %v, want %v", view.FetchHosts, artifact.FetchHosts())
	}
	for _, row := range view.Optional {
		for _, id := range []string{row.HostText, row.Feature, row.Setting} {
			if _, ok := messages[id]; id != "" && !ok {
				t.Errorf("optional row %q: catalog has no message %q", row.Host, id)
			}
		}
		if (row.Host == "") == (row.HostText == "") {
			t.Errorf("optional row %q/%q needs exactly one of a host or words for it", row.Host, row.HostText)
		}
	}
}

// Devices reach the host and port of the public address, with the scheme's
// port when the address names none.
func TestNetworkRequirementsHubAddress(t *testing.T) {
	for base, want := range map[string]struct {
		address  string
		loopback bool
	}{
		"https://hub.example.test":      {"hub.example.test:443", false},
		"http://100.64.0.7:8770":        {"100.64.0.7:8770", false},
		"http://127.0.0.1:8770":         {"127.0.0.1:8770", true},
		"https://[2001:db8::1]":         {"[2001:db8::1]:443", false},
		"":                              {"", false},
		"https://hub.example.test:8443": {"hub.example.test:8443", false},
	} {
		view := buildNetworkRequirements(base)
		if view.HubAddress != want.address || view.HubLoopback != want.loopback {
			t.Errorf("%q: address %q loopback %v, want %q %v", base, view.HubAddress, view.HubLoopback, want.address, want.loopback)
		}
	}
}

func TestNetworkRequirementsPageInBothLanguages(t *testing.T) {
	s, _ := newServer(t)
	s.SetHubBase("https://hub.example.test/")
	en := getWithLanguage(t, s, networkRequirementsPath, nil, "en")
	if en.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", en.Code, en.Body.String())
	}
	if got := en.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	body := html.UnescapeString(en.Body.String())
	for _, want := range []string{
		"<h1>Network requirements</h1>", "hub.example.test:443", "From the public address https://hub.example.test.",
		"Package fetches", "Release metadata and package file", "Optional Hub connections", "api.telegram.org",
		"The R2 or S3 endpoint you set", `href="` + networkRequirementsDoc + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("English page is missing %q", want)
		}
	}
	allowlist := strings.Join(artifact.FetchHosts(), "\n") + "\n"
	if !strings.Contains(body, allowlist) {
		t.Errorf("English page does not list the fetch hosts one per line:\n%s", allowlist)
	}
	for _, e := range artifact.FetchEndpoints() {
		if !strings.Contains(body, `<td class="mono">`+e.PackageID+`</td>`) || !strings.Contains(body, `<td class="mono">`+e.Host+`</td>`) {
			t.Errorf("English page is missing the row %s %s", e.PackageID, e.Host)
		}
	}
	// The language switch names Traditional Chinese in Chinese on purpose.
	if hasHan(strings.ReplaceAll(withoutReasonScript(body), `<span lang="zh-Hant">繁體中文</span>`, "")) {
		t.Errorf("English page shows Chinese text")
	}
	if strings.Contains(body, "network.") {
		t.Errorf("English page shows a catalog id")
	}
	zh := html.UnescapeString(getWithLanguage(t, s, networkRequirementsPath, nil, "zh-Hant").Body.String())
	for _, want := range []string{"<h1>網路需求</h1>", "套件擷取", "版本資訊和套件檔", "Hub 的選用連線", "你設定的 R2 或 S3 端點"} {
		if !strings.Contains(zh, want) {
			t.Errorf("Chinese page is missing %q", want)
		}
	}
}

// A Hub that answers only on its own computer is no use to other devices,
// and the page says so.
func TestNetworkRequirementsWarnsAboutALoopbackHub(t *testing.T) {
	s, _ := newServer(t)
	s.SetHubBase("http://127.0.0.1:8770")
	body := html.UnescapeString(getWithLanguage(t, s, networkRequirementsPath, nil, "en").Body.String())
	if !strings.Contains(body, "only an Agent on that computer can reach it") {
		t.Error("page does not warn that a loopback Hub is out of reach")
	}
	s.SetHubBase("")
	body = html.UnescapeString(getWithLanguage(t, s, networkRequirementsPath, nil, "en").Body.String())
	if !strings.Contains(body, "This Hub has no public address set (CLAWCTL_PUBLIC_URL)") {
		t.Error("page does not explain the missing address")
	}
}

func TestNetworkRequirementsRefusesAQuery(t *testing.T) {
	s, _ := newServer(t)
	rec := getWithLanguage(t, s, networkRequirementsPath+"?host=x", nil, "en")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "takes no query parameters") {
		t.Errorf("refusal does not say why: %s", rec.Body.String())
	}
}
