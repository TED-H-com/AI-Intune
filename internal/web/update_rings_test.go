package web

import (
	"html"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

var updateRingsHan = regexp.MustCompile(`\p{Han}`)

// pageContent is a page without its shell, whose language switch names
// 繁體中文 in every language.
func pageContent(body string) string {
	if i := strings.Index(body, `class="page-heading"`); i >= 0 {
		body = body[i:]
	}
	return withoutReasonScript(body)
}

// ringFleet enrolls one machine in each ring and one in none, pauses Stable,
// and starts a Canary deployment, so every part of the ring pages has data.
func ringFleet(t *testing.T, st *store.Store) (canary, stable, none, deploymentID string) {
	t.Helper()
	canary = onlineMachine(t, st, "ring-canary-box")
	stable = onlineMachine(t, st, "ring-stable-box")
	none = onlineMachine(t, st, "ring-none-box")
	if err := st.SetMachineChannel(stable, "stable"); err != nil {
		t.Fatal(err)
	}
	createWebJob(t, st, canary, false)
	if err := st.DB().QueryRow(`SELECT deployment_id FROM deployments WHERE channel='canary'`).Scan(&deploymentID); err != nil {
		t.Fatal(err)
	}
	pausedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if _, err := st.DB().Exec(`UPDATE update_rings SET paused=1,paused_at=?,paused_by=?,pause_reason=?,revision=2 WHERE ring_id='stable'`,
		pausedAt.Format(time.RFC3339), "user:ted", "waiting on the <OpenClaw> fix"); err != nil {
		t.Fatal(err)
	}
	return canary, stable, none, deploymentID
}

// Updates > Rings shows both rings in order with their machines, wait,
// pause and deployments, and lists the active machines no deployment reaches.
func TestUpdateRingsPageShowsBothRingsAndTheMachinesInNoRing(t *testing.T) {
	s, st := newServer(t)
	canary, stable, none, deploymentID := ringFleet(t, st)

	for _, locale := range []string{"en", "zh-Hant"} {
		body := getInLanguage(t, s, "/updates/rings", locale)
		for _, id := range []string{
			"update_rings.heading", "update_rings.summary", "update_rings.ring.canary", "update_rings.ring.stable",
			"update_rings.wait.first", "update_rings.wait.one_day", "update_rings.state.open", "update_rings.state.paused",
			"update_rings.no_ring", "update_rings.no_ring.summary.one", "nav.update_rings",
		} {
			if want := html.EscapeString(catalogText(t, locale, id)); !strings.Contains(body, want) {
				t.Errorf("%s: %s missing: %q", locale, id, want)
			}
		}
		pause := catalogText(t, locale, "update_rings.paused_by", catalogText(t, locale, "update_rings.ring.stable"), "user:ted",
			time.Now().Add(-time.Hour).Truncate(time.Second).Local().Format("2006-01-02 15:04"), "waiting on the <OpenClaw> fix")
		if !strings.Contains(body, html.EscapeString(pause)) {
			t.Errorf("%s: the Stable pause line is missing: %q", locale, pause)
		}
		for _, href := range []string{`href="/updates/rings/canary"`, `href="/updates/rings/stable"`, `href="/deployments/` + deploymentID + `"`, `href="/machines?channel=none"`, `href="/machines/` + none + `"`} {
			if !strings.Contains(body, href) {
				t.Errorf("%s: link %s missing", locale, href)
			}
		}
		// Only the machine in no ring is listed on this page.
		for _, member := range []string{canary, stable} {
			if strings.Contains(body, `href="/machines/`+member+`"`) {
				t.Errorf("%s: a ring member %s is listed as in no ring", locale, member)
			}
		}
		if locale == "en" && updateRingsHan.MatchString(pageContent(body)) {
			t.Errorf("en: the rings page has Chinese text: %q", updateRingsHan.FindString(pageContent(body)))
		}
	}
}

// A ring page shows that ring's machines and deployments and nothing of the
// other ring's.
func TestUpdateRingPageShowsItsMachinesAndDeployments(t *testing.T) {
	s, st := newServer(t)
	canary, stable, none, deploymentID := ringFleet(t, st)

	for _, locale := range []string{"en", "zh-Hant"} {
		body := getInLanguage(t, s, "/updates/rings/canary", locale)
		for _, want := range []string{
			catalogText(t, locale, "update_ring.heading", catalogText(t, locale, "update_rings.ring.canary")),
			catalogText(t, locale, "update_ring.summary.canary"),
			catalogText(t, locale, "update_ring.step_of", 1),
			catalogText(t, locale, "update_ring.rolling_out"),
			catalogText(t, locale, "update_ring.no_ring_count.one"),
		} {
			if !strings.Contains(body, html.EscapeString(want)) {
				t.Errorf("%s canary: %q missing", locale, want)
			}
		}
		if !strings.Contains(body, `href="/machines/`+canary+`"`) || !strings.Contains(body, `href="/deployments/`+deploymentID+`"`) {
			t.Errorf("%s canary: its machine or deployment is missing", locale)
		}
		for _, other := range []string{stable, none} {
			if strings.Contains(body, `href="/machines/`+other+`"`) {
				t.Errorf("%s canary: lists %s, which is not in Canary", locale, other)
			}
		}

		body = getInLanguage(t, s, "/updates/rings/stable", locale)
		for _, want := range []string{
			catalogText(t, locale, "update_ring.summary.stable"),
			catalogText(t, locale, "update_ring.step_of", 2),
			catalogText(t, locale, "update_rings.wait.one_day"),
			catalogText(t, locale, "update_rings.state.paused"),
			catalogText(t, locale, "update_ring.nothing_rolling_out"),
			catalogText(t, locale, "update_ring.no_deployments"),
		} {
			if !strings.Contains(body, html.EscapeString(want)) {
				t.Errorf("%s stable: %q missing", locale, want)
			}
		}
		if !strings.Contains(body, `href="/machines/`+stable+`"`) || strings.Contains(body, `href="/deployments/`+deploymentID+`"`) {
			t.Errorf("%s stable: wrong machines or deployments", locale)
		}
		if locale == "en" && updateRingsHan.MatchString(pageContent(body)) {
			t.Errorf("en: the Stable page has Chinese text: %q", updateRingsHan.FindString(pageContent(body)))
		}
	}
}

// A ring that does not exist is a 404 that names the rings, and a query on
// either page is a link nobody made.
func TestUpdateRingPagesRefuseUnknownRingsAndQueries(t *testing.T) {
	s, _ := newServer(t)
	for _, locale := range []string{"en", "zh-Hant"} {
		for _, c := range []struct {
			path string
			code int
			id   string
		}{
			{"/updates/rings/beta", http.StatusNotFound, "update_rings.not_found"},
			{"/updates/rings/Canary", http.StatusNotFound, "update_rings.not_found"},
			{"/updates/rings?ring=canary", http.StatusBadRequest, "gaps.link_invalid"},
			{"/updates/rings/canary?view=all", http.StatusBadRequest, "gaps.link_invalid"},
		} {
			rec := getWithLanguage(t, s, c.path, nil, locale)
			if rec.Code != c.code {
				t.Errorf("%s GET %s = %d, want %d", locale, c.path, rec.Code, c.code)
				continue
			}
			if want := html.EscapeString(catalogText(t, locale, c.id)); !strings.Contains(rec.Body.String(), want) {
				t.Errorf("%s GET %s: %q missing from:\n%s", locale, c.path, want, rec.Body.String())
			}
		}
	}
}

// The Updates rail carries Update rings on every Updates page and marks it
// on the ring pages.
func TestUpdatesRailCarriesUpdateRings(t *testing.T) {
	s, _ := newServer(t)
	for path, current := range map[string]bool{"/updates": false, "/updates/rings": true, "/updates/rings/stable": true} {
		body := getInLanguage(t, s, path, "en")
		link := `<a href="/updates/rings" class="subnav-item`
		if !strings.Contains(body, link) {
			t.Errorf("%s: the rail has no Update rings link", path)
		}
		marked := regexp.MustCompile(`href="/updates/rings" class="subnav-item[^"]*"[^>]*aria-current="page"`).MatchString(body)
		if marked != current {
			t.Errorf("%s: Update rings marked current = %v, want %v", path, marked, current)
		}
	}
}
