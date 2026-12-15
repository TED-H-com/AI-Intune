package web

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// TestLoopsPageAndPanelInBothLanguages keeps the Attention / Loops page and
// the loop episodes panel it shares with the device page in the reader's
// language, with an open episode on the page.
func TestLoopsPageAndPanelInBothLanguages(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "loop-device")
	now := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	activity := model.CallActivity{ProcessSignature: strings.Repeat("a", 64), CallSignature: strings.Repeat("b", 64)}
	for i := 0; i <= 60; i++ {
		activity.TotalCalls = int64(i)
		at := now.Add(time.Duration(i) * time.Second)
		if err := st.RecordCheckin(id, model.Checkin{SentAt: at, CallActivity: []model.CallActivity{activity}}, at); err != nil {
			t.Fatal(err)
		}
	}
	if episodes, err := st.LoopEpisodes(id); err != nil || len(episodes) != 1 {
		t.Fatalf("the sample activity should open one episode: %v %v", episodes, err)
	}
	for _, test := range []struct {
		tag    string
		locale navigationLocale
	}{{"en", navigationLocaleEnglish}, {"zh-Hant", navigationLocaleTraditionalChinese}} {
		page := getInLanguage(t, s, "/attention/loops", test.tag)
		main := page
		if i := strings.Index(page, `id="main-content"`); i >= 0 {
			main = page[i:]
			if j := strings.Index(main, "</main>"); j >= 0 {
				main = main[:j]
			}
		}
		assertOneLanguage(t, test.tag+" loops page", main, test.tag)
		for _, id := range []string{"loops.policy.heading", "loops.episodes.heading", "loops.open", "loops.acknowledge"} {
			if want := mustText(t, test.locale, id); !strings.Contains(main, want) {
				t.Errorf("%s loops page is missing %q", test.tag, want)
			}
		}
		device := getInLanguage(t, s, "/machines/"+id, test.tag)
		start := strings.Index(device, `<div class="panel" id="loops">`)
		if start < 0 {
			t.Fatalf("%s device page has no loop episodes panel", test.tag)
		}
		end := strings.Index(device[start:], "</table></div>")
		if end < 0 {
			t.Fatalf("%s device page loop panel does not end", test.tag)
		}
		panel := device[start : start+end]
		assertOneLanguage(t, test.tag+" device loop panel", panel, test.tag)
		if want := mustText(t, test.locale, "loops.episodes.filtered", id); !strings.Contains(panel, want) {
			t.Errorf("%s device loop panel is missing %q", test.tag, want)
		}
		for name, html := range map[string]string{"loops page": main, "device loop panel": panel} {
			for _, line := range strings.Split(stripTags(html), "\n") {
				if bad := findCJKSpaceCJK(line); bad != "" {
					t.Errorf("%s %s has a space between Chinese text: %q", test.tag, name, bad)
				}
			}
		}
	}
}
