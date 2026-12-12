package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

// A Hub without Tailscale shows that tailnet discovery is off on every page
// with a tailnet panel, instead of an amber "list unavailable" error.
func TestTailnetPanelsSayDiscoveryIsOffWithoutTailscale(t *testing.T) {
	s, _ := newServer(t)
	s.SetTailnetStatus(tailnet.Status{
		NotInstalled: true,
		Unavailable:  "tailscale command is not installed on this Hub, so there is no second machine list for comparison",
	})
	sentences := map[string]string{
		"en":      "Tailnet discovery is off: Tailscale is not installed on this Hub, so the device registry is the only device list.",
		"zh-Hant": "這台 Hub 沒有使用 Tailnet 探索：Hub 上沒有安裝 Tailscale，所以名冊是唯一的機器清單。",
	}
	for tag, sentence := range sentences {
		for _, path := range []string{"/", "/machines/enrollment", "/settings/tailnet"} {
			response := adminGetInLanguage(t, s, path, tag)
			body := response.Body.String()
			if response.Code != http.StatusOK || !strings.Contains(body, sentence) {
				t.Fatalf("%s %s: status=%d, want %q in:\n%s", tag, path, response.Code, sentence, body)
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
