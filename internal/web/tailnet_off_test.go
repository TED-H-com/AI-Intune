package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

// A Hub without Tailscale states that tailnet discovery is off on every page
// with a tailnet panel, instead of an amber "list unavailable" error, and
// offers no tailnet candidates.
func TestTailnetPanelsSayDiscoveryIsOffWithoutTailscale(t *testing.T) {
	s, _ := newServer(t)
	s.SetTailnetStatus(tailnet.Status{
		NotInstalled: true,
		Unavailable:  "tailscale command is not installed on this Hub, so there is no second machine list for comparison",
	})
	sentences := map[string]string{
		"en":      "<p>Tailnet discovery: off</p>",
		"zh-Hant": "<p>Tailnet 探索：關閉</p>",
	}
	for tag, sentence := range sentences {
		for _, path := range []string{"/", "/machines/enrollment", "/settings/tailnet"} {
			response := adminGetInLanguage(t, s, path, tag)
			body := response.Body.String()
			if response.Code != http.StatusOK || strings.Count(body, sentence) != 1 {
				t.Fatalf("%s %s: status=%d, want %q once in:\n%s", tag, path, response.Code, sentence, body)
			}
			for _, candidates := range []string{"review tailnet candidates", "Review candidates", "查看 Tailnet 候選", "查看候選機器"} {
				if strings.Contains(body, candidates) {
					t.Errorf("%s %s offers tailnet candidates with discovery off: %q", tag, path, candidates)
				}
			}
			for _, unwanted := range []string{"tailscale command is not installed", "Tailnet list unavailable", "List unavailable", "無法取得 Tailnet 清單", "清單無法取得", "Tailnet 清單不可用"} {
				if strings.Contains(body, unwanted) {
					t.Errorf("%s %s still reports a tailnet error %q", tag, path, unwanted)
				}
			}
			assertOneLanguage(t, path, body, tag)
		}
	}
}
