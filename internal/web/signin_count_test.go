package web

import (
	"errors"
	"html"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// recordSignin records one claude account on a device as the probe reports it:
// the credential it read, whether the CLI is there and the sign-in status.
func recordSignin(t *testing.T, s *Server, id string, at time.Time, c model.Credential, h model.AuthHealth) {
	t.Helper()
	b := batch(at)
	b.Credentials = []model.Credential{c}
	b.CLITools = []model.CLITool{{Name: h.CLI, Present: true}}
	b.AuthHealth = []model.AuthHealth{h}
	if err := s.store.RecordObservation(id, b, at); err != nil {
		t.Fatal(err)
	}
}

// One rule decides which devices need a sign-in. A saved sign-in the agent
// cannot use and a signed-out CLI both count: the dashboard names both
// devices, the Sign-ins group and its navigation count say 2, on the
// dashboard and on the device list alike.
func TestSigninCountIsTheSameOnEveryPage(t *testing.T) {
	s, st := newServer(t)
	deb := onlineMachine(t, st, "Example-deb")
	ubu := onlineMachine(t, st, "Example-ubu")
	now := st.Now().UTC().Add(-time.Second)
	recordSignin(t, s, deb, now,
		model.Credential{Provider: "claude", Source: "claude-automation", Status: model.CredFailed, Note: "invalid claude-automation token shape; want a single setup-token line"},
		model.AuthHealth{CLI: "claude", Slot: 1, Status: "unknown", Reason: "Saved sign-in invalid"})
	recordSignin(t, s, ubu, now,
		model.Credential{Provider: "claude", Status: model.CredAbsent},
		model.AuthHealth{CLI: "claude", Slot: 1, Status: "logged_out", Reason: "Sign-in is missing or expired"})

	for _, lang := range []struct{ tag, sentence, group, nav, invalid, signedOut string }{
		{"en", `<p>Sign in again on <a href="/signins">Example-deb</a>, <a href="/signins">Example-ubu</a>.</p>`, "Machines that need sign-in: 2", "Sign-ins that need you: 2", "Saved sign-in invalid", "Signed out"},
		{"zh-Hant", `<p><a href="/signins">Example-deb</a>、<a href="/signins">Example-ubu</a> 的登入需要重新處理。</p>`, "2 台機器需要登入。", "需要你處理的登入：2", "儲存的登入無效", "已登出"},
	} {
		t.Run(lang.tag, func(t *testing.T) {
			for _, path := range []string{"/", "/machines"} {
				body := html.UnescapeString(getInLanguage(t, s, path, lang.tag))
				for _, want := range []string{lang.sentence, `<span class="sr-only">` + lang.nav + `</span>`} {
					if !strings.Contains(body, want) {
						t.Errorf("%s missing %q", path, want)
					}
				}
			}
			body := html.UnescapeString(getInLanguage(t, s, "/signins", lang.tag))
			for _, want := range []string{
				`<p class="dim small">` + lang.group + `</p>`, `<span class="sr-only">` + lang.nav + `</span>`,
				`<a href="/machines/` + deb + `">Example-deb</a></td>
      <td><span class="st">` + lang.invalid + `</span>`,
				`<a href="/machines/` + ubu + `">Example-ubu</a></td>
      <td><span class="st">` + lang.signedOut + `</span>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("/signins missing %q", want)
				}
			}
			if strings.Count(body, `<p class="dim small">`+lang.group+`</p>`) != 1 {
				t.Errorf("/signins does not list both devices under one account")
			}
		})
	}
}

// A sign-in that expires soon, or that expired and renews on its next use,
// needs nothing from the operator: no page counts it and the dashboard names
// no device. Its row still shows its status.
func TestSigninCountLeavesOutSignInsThatRenew(t *testing.T) {
	s, st := newServer(t)
	idle := onlineMachine(t, st, "Example-idle")
	busy := onlineMachine(t, st, "Example-busy")
	now := st.Now().UTC().Add(-time.Second)
	expiredAt, mtime := now.Add(-time.Hour), now.Add(-9*time.Hour)
	recordSignin(t, s, idle, now,
		model.Credential{Provider: "claude", Status: model.CredExpired, ExpiresAt: &expiredAt, FileMTime: &mtime},
		model.AuthHealth{CLI: "claude", Slot: 1, Status: "logged_out", Reason: "Sign-in is missing or expired"})
	soon := now.Add(6 * time.Hour)
	recordSignin(t, s, busy, now,
		model.Credential{Provider: "claude", Status: model.CredConfigured, ExpiresAt: &soon},
		model.AuthHealth{CLI: "claude", Slot: 1, Status: "expiring", Reason: "Local sign-in expires within 24 hours"})

	for _, path := range []string{"/", "/machines", "/signins"} {
		body := html.UnescapeString(getInLanguage(t, s, path, "en"))
		for _, bad := range []string{"Sign in again on", `<span class="sr-only">Sign-ins that need you:`} {
			if strings.Contains(body, bad) {
				t.Errorf("%s says %q", path, bad)
			}
		}
		if path == "/signins" {
			for _, want := range []string{`<p class="dim small">Machines that need sign-in: 0</p>`, ">Signed out</span>", ">Expires soon</span>"} {
				if !strings.Contains(body, want) {
					t.Errorf("/signins missing %q", want)
				}
			}
		}
	}
}

// Signed in (N) counts the machine rows listed under it, not the accounts.
func TestSigninsSignedInHeadingCountsRows(t *testing.T) {
	s, st := newServer(t)
	now := st.Now().UTC().Add(-time.Second)
	for _, name := range []string{"Example-deb", "Example-ubu"} {
		configured := now.Add(48 * time.Hour)
		recordSignin(t, s, onlineMachine(t, st, name), now,
			model.Credential{Provider: "codex", Status: model.CredConfigured, ExpiresAt: &configured},
			model.AuthHealth{CLI: "codex", Slot: 1, Status: "ok"})
	}
	for _, lang := range []struct{ tag, heading string }{{"en", "<summary>Signed in (2)</summary>"}, {"zh-Hant", "<summary>已登入（2）</summary>"}} {
		if body := getInLanguage(t, s, "/signins", lang.tag); !strings.Contains(body, lang.heading) {
			t.Errorf("%s /signins missing %q", lang.tag, lang.heading)
		}
	}
}

// When Sign-ins cannot be read, the dashboard says so in place of the
// sign-in sentence instead of naming no device.
func TestHeadlineSaysWhenSigninsCannotBeRead(t *testing.T) {
	ov := store.Overview{Expected: 1, Machines: []store.MachineRow{{Machine: store.Machine{MachineID: "m-1", DisplayName: "Example-deb"}, State: state.Online}}}
	lines := make(deviceNames).headline(ov, signinRead{Err: errors.New("read failed")}, nil)
	for _, lang := range []struct {
		locale navigationLocale
		want   string
	}{{navigationLocaleEnglish, "Sign-ins are unavailable. Try again in a moment."}, {navigationLocaleTraditionalChinese, "目前無法讀取登入狀態，請稍後再試。"}} {
		found := false
		for _, line := range lines {
			found = found || mustTextOf(t, line, lang.locale) == lang.want
		}
		if !found {
			t.Errorf("headline does not say %q", lang.want)
		}
	}
	for _, line := range make(deviceNames).headline(ov, signinRead{Needs: map[string]bool{"m-1": true}}, nil) {
		if line.ID == "signins.refusal.unavailable" {
			t.Error("headline says Sign-ins are unavailable after reading them")
		}
	}
}

// A CLI installed after the device's first check, with no credential yet,
// reads the same everywhere: the dashboard and device list link the device to
// Sign-ins, Sign-ins says it is signed out, and the device page's credential
// row states that status and its next step instead of "Not installed".
func TestSigninStatusAgreesOnEveryPageOnceTheCLIIsInstalled(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "Example-late")
	absent := model.Credential{Provider: "claude", Status: model.CredAbsent}
	signedOut := model.AuthHealth{CLI: "claude", Slot: 1, Status: "logged_out", Reason: "Sign-in is missing or expired"}
	first := st.Now().UTC().Add(-time.Minute)
	b := batch(first)
	b.Credentials = []model.Credential{absent}
	b.CLITools = []model.CLITool{{Name: "claude"}}
	b.AuthHealth = []model.AuthHealth{signedOut}
	if err := st.RecordObservation(id, b, first); err != nil {
		t.Fatal(err)
	}
	credentialRowOf := func(machine, lang, heading string) string {
		t.Helper()
		section := sectionOf(t, getInLanguage(t, s, "/machines/"+machine, lang), heading, `<h2 id="cli-tools"`)
		start := strings.Index(section, "<td>claude</td>")
		if start < 0 {
			t.Fatalf("%s credential table lacks claude:\n%s", lang, section)
		}
		end := strings.Index(section[start:], "</tr>")
		if end < 0 {
			t.Fatalf("%s credential row has no end:\n%s", lang, section[start:])
		}
		return section[start : start+end]
	}
	credentialRow := func(lang, heading string) string {
		t.Helper()
		return credentialRowOf(id, lang, heading)
	}
	// Another device with the same CLI keeps its own Sign-ins row.
	other := onlineMachine(t, st, "Example-other")
	recordSignin(t, s, other, st.Now().UTC().Add(-time.Second), absent,
		model.AuthHealth{CLI: "claude", Slot: 1, Status: "ok", Account: "ops@example.com"})
	if row := credentialRow("en", "<h2>Sign-in credentials</h2>"); !strings.Contains(row, `class="st grey">Not installed</td>`) {
		t.Fatalf("before the CLI is installed the row reads:\n%s", row)
	}
	recordSignin(t, s, id, st.Now().UTC().Add(-time.Second), absent, signedOut)
	for _, lang := range []struct{ tag, heading, sentence, status, notInstalled, manage string }{
		{"en", "<h2>Sign-in credentials</h2>", `<p>Sign in again on <a href="/signins">Example-late</a>.</p>`, "Signed out", "Not installed", "Manage CLI sign-ins"},
		{"zh-Hant", "<h2>登入憑證</h2>", `<p><a href="/signins">Example-late</a> 的登入需要重新處理。</p>`, "已登出", "沒有安裝", "管理 CLI 登入"},
	} {
		status := `<span class="st">` + lang.status + `</span><p class="dim small"><span lang="en">Sign-in is missing or expired</span></p>`
		for _, path := range []string{"/", "/machines"} {
			if body := getInLanguage(t, s, path, lang.tag); !strings.Contains(body, lang.sentence) {
				t.Errorf("%s %s lacks %s", lang.tag, path, lang.sentence)
			}
		}
		if body := getInLanguage(t, s, "/signins", lang.tag); !strings.Contains(body, `<a href="/machines/`+id+`">Example-late</a></td>
      <td>`+status+`</td>`) {
			t.Errorf("%s Sign-ins does not say %s", lang.tag, status)
		}
		row := credentialRow(lang.tag, lang.heading)
		if !strings.Contains(row, `<td>`+status+`<p class="small"><a href="/signins">`+lang.manage+`</a></p></td>`) ||
			strings.Contains(row, lang.notInstalled) {
			t.Errorf("%s device page row disagrees with Sign-ins:\n%s", lang.tag, row)
		}
		if row := credentialRowOf(other, lang.tag, lang.heading); strings.Contains(row, lang.status) ||
			strings.Contains(row, lang.notInstalled) || strings.Contains(row, lang.manage) {
			t.Errorf("%s Example-other's row shows another device's sign-in:\n%s", lang.tag, row)
		}
	}
}
