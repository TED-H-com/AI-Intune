package web

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

func TestCredentialFailurePages(t *testing.T) {
	for _, tc := range []struct {
		cli, provider, source, note string
		installed, live             bool
	}{
		{"claude", "claude", "claude-automation", "invalid claude-automation token shape; want a single setup-token line", true, false},
		{"agy", "gemini", "agy", "mode 0644, want 0600", false, false},
		{"claude", "claude", "provider", "", true, true},
	} {
		t.Run(tc.source, func(t *testing.T) {
			s, st := newServer(t)
			id := onlineMachine(t, st, "sample-device")
			now := st.Now().UTC().Add(-time.Second)
			if err := st.SaveFleetReadinessProfile(model.FleetReadinessProfile{ExpectedCLIs: []string{tc.cli}}); err != nil {
				t.Fatal(err)
			}
			config, err := st.EffectiveReadinessConfig(id)
			if err != nil {
				t.Fatal(err)
			}
			c := model.Credential{Provider: tc.provider, Source: tc.source, Status: model.CredFailed, Note: tc.note, VerificationMethod: model.VerifyFileParse}
			h := model.AuthHealth{CLI: tc.cli, Slot: 1, Status: "unknown"}
			if tc.live {
				verified := now.Add(-time.Hour)
				c.VerificationMethod, c.VerifiedAt, h.Status = model.VerifyLiveRequest, &verified, "failing"
			}
			b := batch(now)
			b.Credentials = []model.Credential{c}
			b.CLITools = []model.CLITool{{Name: tc.cli, Present: tc.installed}}
			b.AuthHealth = []model.AuthHealth{h}
			no := false
			b.Readiness = &model.ReadinessFacts{Config: config, SignedIn: map[string]*bool{tc.cli: &no}}
			if err := st.RecordObservation(id, b, now); err != nil {
				t.Fatal(err)
			}
			for _, lang := range []struct{ tag, invalid, summary, request, last, step string }{
				{"en", "Saved sign-in invalid", " saved sign-in invalid", "request failed", "Last request failed", "Replace the saved sign-in with a valid one or remove it. The device reports again at its next check-in."},
				{"zh-Hant", "儲存的登入無效", " 儲存的登入無效", "請求失敗", "最近一次請求失敗", "請將儲存的登入換成有效的登入，或將其移除。裝置會在下次報到時再次回報。"},
			} {
				t.Run(lang.tag, func(t *testing.T) {
					summary, label, forbidden := tc.provider+lang.summary, lang.invalid, lang.request
					if tc.live {
						summary, label, forbidden = tc.provider+" "+lang.request, lang.last, lang.invalid
					}
					device := "/machines/" + id
					for _, path := range []string{"/", "/machines", device, "/signins", "/readiness", "/reports/changes?kind=credential"} {
						body := getInLanguage(t, s, path, lang.tag)
						if strings.Contains(body, forbidden) {
							t.Errorf("%s unexpectedly says %q", path, forbidden)
						}
						switch path {
						case "/", "/machines", device:
							if !strings.Contains(body, summary) {
								t.Errorf("%s missing summary %q", path, summary)
							}
						default:
							if !strings.Contains(body, label) {
								t.Errorf("%s missing %q", path, label)
							}
						}
						if path == device {
							_, row, found := strings.Cut(body, ">"+label+"</td>")
							row, _, _ = strings.Cut(row, "</tr>")
							if !found {
								t.Errorf("missing credential status cell %q", label)
							} else if strings.Contains(row, lang.step) == tc.live {
								t.Errorf("credential row wrong saved sign-in guidance")
							}
						}
						if path == device || path == "/signins" || path == "/readiness" {
							if strings.Contains(body, lang.step) == tc.live {
								t.Errorf("%s wrong saved sign-in guidance", path)
							}
						}
					}
				})
			}
		})
	}
}

func TestUnnamedInvalidSavedSignin(t *testing.T) {
	reasons := attentionReasons(state.Degraded, []state.CredFact{{Provider: "unlisted", Source: "agy", Status: "failed"}}, nil)
	for lang, want := range map[navigationLocale]string{navigationLocaleEnglish: "Saved sign-in invalid", navigationLocaleTraditionalChinese: "儲存的登入無效"} {
		got, err := navigationLocaleView{locale: lang}.Join(reasons)
		if err != nil || got != want {
			t.Errorf("%s summary = %q, %v", lang, got, err)
		}
	}
}

// Devices failing the same sign-in check for different reasons get separate fixes.
func TestReadinessSplitsSigninActions(t *testing.T) {
	s, st := newServer(t)
	if err := st.SaveFleetReadinessProfile(model.FleetReadinessProfile{ExpectedCLIs: []string{"claude"}}); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"claude-automation", "provider"} {
		id := onlineMachine(t, st, source+"-device")
		config, err := st.EffectiveReadinessConfig(id)
		if err != nil {
			t.Fatal(err)
		}
		now := st.Now().UTC().Add(-time.Second)
		c := model.Credential{Provider: "claude", Source: source, Status: model.CredFailed, VerificationMethod: model.VerifyFileParse}
		h := model.AuthHealth{CLI: "claude", Slot: 1, Status: "unknown"}
		if source == "provider" {
			verified := now.Add(-time.Hour)
			c.VerificationMethod, c.VerifiedAt, h.Status = model.VerifyLiveRequest, &verified, "failing"
		}
		b := batch(now)
		b.Credentials, b.AuthHealth = []model.Credential{c}, []model.AuthHealth{h}
		b.CLITools = []model.CLITool{{Name: "claude", Present: true}}
		no := false
		b.Readiness = &model.ReadinessFacts{Config: config, SignedIn: map[string]*bool{"claude": &no}}
		if err := st.RecordObservation(id, b, now); err != nil {
			t.Fatal(err)
		}
	}
	// The grouped summary comes before the per-device panel, which repeats each action.
	groups, _, _ := strings.Cut(getInLanguage(t, s, "/readiness", "en"), `id="readiness"`)
	for _, action := range []string{operator.SavedSigninAction, operator.RequestFailedAction} {
		if !strings.Contains(groups, action) {
			t.Errorf("readiness groups missing %q", action)
		}
	}
}
