package web

import (
	"html"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

// A sign-in that expired beyond the renewal grace reads "sign-in expired" in
// the status summary on the dashboard, the device list and the device page,
// in the words of the device's finding.
func TestSigninExpiredStatusLabel(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "Example-deb")
	now := st.Now().UTC().Add(-time.Second)
	expiredAt := now.Add(-time.Hour)
	recordSignin(t, s, id, now,
		model.Credential{Provider: "claude", Status: model.CredExpired, ExpiresAt: &expiredAt},
		model.AuthHealth{CLI: "claude", Slot: 1, Status: "logged_out", Reason: "Sign-in is missing or expired"})

	for _, lang := range []struct{ tag, label, unnamed string }{
		{"en", "claude sign-in expired", "Provider sign-in expired"},
		{"zh-Hant", "claude 的登入已過期", "提供者的登入已過期"},
	} {
		t.Run(lang.tag, func(t *testing.T) {
			for path, want := range map[string]string{
				"/":               `<span class="small attention-reasons">— ` + lang.label + `</span>`,
				"/machines":       `<span class="small dim attention-reasons">— ` + lang.label + `</span>`,
				"/machines/" + id: `<span class="small attention-reasons">— ` + lang.label + `</span></h1>`,
			} {
				body := html.UnescapeString(getInLanguage(t, s, path, lang.tag))
				if !strings.Contains(body, want) {
					t.Errorf("%s missing %q", path, want)
				}
				for _, old := range []string{"login expired", "claude 登入已過期"} {
					if strings.Contains(body, old) {
						t.Errorf("%s says %q", path, old)
					}
				}
			}
			reasons := attentionReasons(state.Degraded, []state.CredFact{{Provider: "unlisted", Status: "expired"}}, nil)
			if got, err := (navigationLocaleView{locale: navigationLocale(lang.tag)}).Join(reasons); err != nil || got != lang.unnamed {
				t.Errorf("unnamed provider summary = %q, %v; want %q", got, err, lang.unnamed)
			}
		})
	}
}

// A saved sign-in file the agent cannot use reads "saved sign-in invalid" in
// the device's finding and reason as well as in its status summary.
func TestSavedSigninInvalidFindingOnEveryPage(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "Example-deb")
	now := st.Now().UTC().Add(-time.Second)
	const note = "invalid claude-automation token shape; want a single setup-token line"
	recordSignin(t, s, id, now,
		model.Credential{Provider: "claude", Source: "claude-automation", Status: model.CredFailed, Note: note},
		model.AuthHealth{CLI: "claude", Slot: 1, Status: "unknown", Reason: "Saved sign-in invalid"})

	for _, lang := range []struct{ tag, summary, finding, worst, old string }{
		{"en", "claude saved sign-in invalid", "claude saved sign-in invalid: " + note, "Check Example-deb first: ", "credential invalid"},
		{"zh-Hant", "claude 儲存的登入無效", "claude 儲存的登入無效：" + note, "最該看的是 Example-deb：", "憑證無效"},
	} {
		t.Run(lang.tag, func(t *testing.T) {
			device := "/machines/" + id
			for path, wants := range map[string][]string{
				"/": {
					"<p>" + lang.worst + lang.finding + "</p>",
					`<span class="small attention-reasons">— ` + lang.summary + `</span>`,
					`<td class="reason">` + lang.finding + "\n",
				},
				"/machines": {
					"<p>" + lang.worst + lang.finding + "</p>",
					`<span class="small dim attention-reasons">— ` + lang.summary + `</span>`,
					"<span>" + lang.finding + "</span>",
				},
				device: {
					`<span class="small attention-reasons">— ` + lang.summary + `</span></h1>`,
					" · " + lang.finding + " · ",
					"<span>" + lang.finding + "</span>",
				},
			} {
				body := html.UnescapeString(getInLanguage(t, s, path, lang.tag))
				for _, want := range wants {
					if !strings.Contains(body, want) {
						t.Errorf("%s missing %q", path, want)
					}
				}
				if strings.Contains(body, lang.old) {
					t.Errorf("%s says %q", path, lang.old)
				}
			}
		})
	}
}
