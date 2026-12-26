package web

import (
	"html"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

// TestDashboardRendersInTheRequestLanguage walks the dashboard and the device
// list, the first pages after sign-in, in each locale with every section
// populated. Each page must say which language it is in and show nothing from
// the other one.
func TestDashboardRendersInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			for _, page := range dashboardPages(t, test.acceptLanguage) {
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
				text := html.UnescapeString(body)
				for _, id := range []string{
					"dashboard.kpi.managed", "dashboard.status.heading", "dashboard.deployments.heading",
					"dashboard.findings.heading", "dashboard.double_agents.heading", "dashboard.dead_signals.heading",
					"dashboard.tools.heading", "dashboard.restore_drill.unknown",
				} {
					if want := mustText(t, locale, id); !strings.Contains(text, want) {
						t.Errorf("%s is missing the %s text %q", page.name, test.tag, want)
					}
				}
				for _, want := range []localizedText{
					localized("dashboard.headline.registry_missing", 3, 2, localizedList{localized("dashboard.headline.never_reported", 1)}),
					localized("dashboard.headline.sign_in_again", localizedList{"edge-credential"}),
					localized("dashboard.hub_in_fleet", "edge-active"),
				} {
					if want := mustText(t, locale, want.ID, want.Args...); !strings.Contains(text, want) {
						t.Errorf("%s does not say %q", page.name, want)
					}
				}
			}
		})
	}
}

// dashboardPages returns the dashboard and the device list, requested with
// acceptLanguage, for a fleet that fills every dashboard section: a device
// with two agents reporting at once and a stuck deployment, a device whose
// sign-in expired, a device that never reported, a retired device the tailnet
// still sees, a tailnet candidate and a Hub that runs on a managed device.
func dashboardPages(t *testing.T, acceptLanguage string) []languagePage {
	t.Helper()
	s, st := newServer(t)
	activeID := onlineMachine(t, st, "edge-active")
	credentialID := onlineMachine(t, st, "edge-credential")
	if _, _, err := st.CreateEnrollTokenFor("edge-never", time.Hour); err != nil {
		t.Fatal(err)
	}
	retiredID := onlineMachine(t, st, "edge-retired")
	now := time.Now().UTC().Truncate(time.Second)
	if err := st.RetireMachine(retiredID, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		firstReceived := now.Add(-34*time.Minute + time.Duration(i)*3*time.Minute)
		secondReceived := firstReceived.Add(30 * time.Second)
		first := checkin(firstReceived)
		first.AgentStartedAt = now.Add(-2 * time.Hour)
		if err := st.RecordCheckin(activeID, first, firstReceived); err != nil {
			t.Fatal(err)
		}
		second := checkin(secondReceived)
		second.AgentStartedAt = now.Add(-90 * time.Minute)
		if err := st.RecordCheckin(activeID, second, secondReceived); err != nil {
			t.Fatal(err)
		}
	}
	jobID, token, jobNow := createWebJob(t, st, activeID, false)
	failWebJob(t, st, activeID, jobID, token, jobNow)
	expiredAt := now.Add(-20 * time.Hour)
	observation := batch(now)
	observation.Credentials = []model.Credential{{
		Provider: "claude", Status: model.CredExpired, FileMTime: &expiredAt, ExpiresAt: &expiredAt,
	}}
	if err := st.RecordObservation(credentialID, observation, now); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordHubEvent(store.JobTimeout, "job "+jobID, now); err != nil {
		t.Fatal(err)
	}
	s.hubHost = "edge-active"
	s.SetTailnetStatus(tailnet.Status{
		Available: true,
		Peers: []tailnet.Peer{
			{Hostname: "edge-retired", StableID: "retired", IP: "100.64.0.9", Online: true},
			{Hostname: "edge-candidate", StableID: "candidate", IP: "100.64.0.2", OS: "linux", Online: true},
		},
	})
	if _, err := st.DB().Exec(`UPDATE machine_registry SET tailscale_ip='100.64.0.9' WHERE machine_id=?`, retiredID); err != nil {
		t.Fatal(err)
	}
	var pages []languagePage
	for name, path := range map[string]string{"dashboard": "/", "device list": "/machines"} {
		pages = append(pages, languagePage{name: name, response: getWithLanguage(t, s, path, nil, acceptLanguage)})
	}
	return pages
}

// TestDashboardLinksToTheRetiredRoster: the dashboard counts retired devices
// and links to their list; it does not repeat the whole retired table.
func TestDashboardLinksToTheRetiredRoster(t *testing.T) {
	s, st := newServer(t)
	onlineMachine(t, st, "still-managed")
	retiredID := onlineMachine(t, st, "long-gone")
	if err := st.RetireMachine(retiredID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"en", "zh-Hant"} {
		locale := navigationLocale(tag)
		body := getInLanguage(t, s, "/", tag)
		start := strings.Index(body, `<h2 id="retired"`)
		if start < 0 {
			t.Fatalf("%s dashboard has no retired section", tag)
		}
		section := body[start:]
		section = section[:strings.Index(section, `<h2 id="findings"`)]
		for _, want := range []string{
			mustText(t, locale, "dashboard.retired.summary", 1),
			`<a href="/machines?lifecycle=retired#machines">` + mustText(t, locale, "dashboard.retired.view") + ` →</a>`,
		} {
			if !strings.Contains(html.UnescapeString(section), want) {
				t.Errorf("%s retired section is missing %q:\n%s", tag, want, section)
			}
		}
		if strings.Contains(section, "<table") || strings.Contains(section, retiredID) {
			t.Errorf("%s dashboard still lists retired devices one by one:\n%s", tag, section)
		}
	}
}

func TestDashboardTicketTokenShownOnceAfterCreation(t *testing.T) {
	for lang, want := range map[string]string{"en": "Preview the impact first. The ticket token appears only once, after you create the ticket. Save it then.", "zh-Hant": "請先預覽影響。註冊票建立後，權杖只會顯示一次，請當場儲存。"} {
		s, _ := newServer(t)
		if !strings.Contains(getInLanguage(t, s, "/", lang), want) {
			t.Errorf("%s: empty roster must say when to save the token", lang)
		}
	}
}
