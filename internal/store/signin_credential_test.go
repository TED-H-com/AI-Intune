package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

func TestSigninAbsentCredentialMatchesHealth(t *testing.T) {
	for _, provider := range []struct{ cli, subject, source string }{
		{"claude", "claude", "claude-automation"}, {"codex", "codex", ""}, {"grok", "grok", ""},
		{"agy", "gemini", "agy"}, {"agy", "gemini", ""},
	} {
		for _, tc := range []struct {
			name              string
			status            model.CredStatus
			overdue, lifetime time.Duration
		}{
			{"unreported", "", 0, 0}, {"absent", model.CredAbsent, 0, 0}, {"configured", model.CredConfigured, 0, 0},
			{"soon", model.CredExpiresSoon, 0, 0}, {"unknown", model.CredUnknown, 0, 0}, {"failed", model.CredFailed, 0, 0},
			{"future", model.CredExpired, -time.Hour, 0}, {"grace", model.CredExpired, time.Minute, time.Hour},
			{"boundary", model.CredExpired, time.Hour, time.Hour}, {"cap", model.CredExpired, 24 * time.Hour, 48 * time.Hour},
			{"missing expiry", model.CredExpired, 0, 0}, {"missing mtime", model.CredExpired, time.Minute, 0},
		} {
			t.Run(provider.subject+"/"+provider.source+"/"+tc.name, func(t *testing.T) {
				st, id := signinFixture(t)
				now := time.Now().UTC().Truncate(time.Second)
				st.nowFn = func() time.Time { return now }
				if err := st.RecordCheckin(id, model.Checkin{SentAt: now}, now); err != nil {
					t.Fatal(err)
				}
				c := model.Credential{Provider: provider.subject, Source: provider.source, Status: tc.status}
				if tc.overdue != 0 {
					exp := now.Add(-tc.overdue)
					c.ExpiresAt = &exp
					if tc.lifetime != 0 {
						mtime := exp.Add(-tc.lifetime)
						c.FileMTime = &mtime
					}
				}
				batch := model.ObservationBatch{MeasuredAt: now, Credentials: []model.Credential{c}, CLITools: []model.CLITool{{Name: provider.cli}},
					AuthHealth: []model.AuthHealth{{CLI: provider.cli, Slot: 1, Status: "logged_out", ExpiresAt: c.ExpiresAt}}}
				if err := st.RecordObservation(id, batch, now); err != nil {
					t.Fatal(err)
				}
				facts, err := st.Facts(id, now)
				if err != nil || len(facts.Credentials) != 1 || !facts.EverCheckedIn {
					t.Fatalf("missing facts: %v", err)
				}
				want := 0
				var issue model.CredStatus
				for _, f := range state.Derive(facts).Findings {
					if f.Kind == "credential" && f.Subject == provider.subject && f.Severity >= 3 {
						want, issue = 1, c.Status
					}
				}
				groups, err := st.Signins()
				if err != nil || len(groups) != 1 || len(groups[0].Hosts) != 1 || !groups[0].Hosts[0].NotInstalled {
					t.Fatalf("absent CLI: %v", err)
				}
				var got struct {
					Issue model.CredStatus `json:"saved_signin_issue"`
				}
				b, err := json.Marshal(groups[0])
				if err != nil || json.Unmarshal(b, &got) != nil {
					t.Fatal("invalid group")
				}
				if groups[0].Needs != want || got.Issue != issue {
					t.Errorf("needs=%d issue=%q, health wants %d %q", groups[0].Needs, got.Issue, want, issue)
				}
			})
		}
	}
}

func TestSigninSeparateSavedIssueFromOtherHostsAndSlots(t *testing.T) {
	st, id := signinFixture(t)
	now := st.Now()
	expired := now.Add(-48 * time.Hour)
	primary := model.AuthHealth{CLI: "agy", Slot: 1, Status: "logged_out", Account: "sample@example.invalid"}
	secondary := model.AuthHealth{CLI: "agy", Slot: 2, Status: "logged_out"}
	if err := st.RecordObservation(id, model.ObservationBatch{MeasuredAt: now, CLITools: []model.CLITool{{Name: "agy"}},
		Credentials: []model.Credential{{Provider: "gemini", Status: model.CredExpired, ExpiresAt: &expired}},
		AuthHealth:  []model.AuthHealth{primary, secondary}}, now); err != nil {
		t.Fatal(err)
	}
	installed := mustEnroll(t, st, "sample-host-2", now)
	if err := st.RecordObservation(installed, model.ObservationBatch{MeasuredAt: now, CLITools: []model.CLITool{{Name: "agy", Present: true}},
		Credentials: []model.Credential{{Provider: "gemini", Status: model.CredExpired, ExpiresAt: &expired}},
		AuthHealth:  []model.AuthHealth{primary}}, now); err != nil {
		t.Fatal(err)
	}
	groups, err := st.Signins()
	if err != nil || len(groups) != 3 {
		t.Fatalf("want separate groups, got %d: %v", len(groups), err)
	}
	for _, g := range groups {
		if len(g.Hosts) != 1 {
			t.Fatal("mixed groups")
		}
		h := g.Hosts[0]
		if (g.SavedSigninIssue == model.CredExpired) != (h.MachineID == id && h.Slot == 1) || h.NotInstalled != (h.MachineID == id) || (g.Needs == 1) != (h.Slot == 1) {
			t.Errorf("wrong group for slot %d, needs %d, issue %q", h.Slot, g.Needs, g.SavedSigninIssue)
		}
	}
}

// One rule decides whether someone needs to sign in to an account on a
// machine; the dashboard, the Sign-ins count and clawctl-hub signins read it.
// A signed-out account, a saved sign-in the agent cannot use, a sign-in
// expired beyond the renewal grace, an unreadable agy sign-in and a failed
// request need one. A sign-in that expires soon or renews on its next use
// does not, and neither does a CLI the probe did not find unless its saved
// sign-in has such a problem.
func TestSigninNeededIsOneRule(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	expired := func(overdue, lifetime time.Duration) model.Credential {
		at, mtime := now.Add(-overdue), now.Add(-overdue-lifetime)
		return model.Credential{Provider: "claude", Status: model.CredExpired, ExpiresAt: &at, FileMTime: &mtime}
	}
	for _, tc := range []struct {
		name      string
		cli       string
		installed bool
		cred      *model.Credential
		status    string
		want      bool
	}{
		{"signed out, nothing saved", "claude", true, &model.Credential{Provider: "claude", Status: model.CredAbsent}, "logged_out", true},
		{"signed out, no credential reported", "gh", true, nil, "logged_out", true},
		{"saved sign-in invalid", "claude", true, &model.Credential{Provider: "claude", Source: "claude-automation", Status: model.CredFailed}, "unknown", true},
		{"expired beyond the renewal grace", "claude", true, ptr(expired(8*time.Hour, 8*time.Hour)), "logged_out", true},
		{"expired, renews on next use", "claude", true, ptr(expired(time.Hour, 8*time.Hour)), "logged_out", false},
		{"unreadable agy sign-in", "agy", true, &model.Credential{Provider: "gemini", Source: "agy", Status: model.CredUnknown, Note: "bad_json: unparseable agy credential"}, "unknown", true},
		{"last request failed", "codex", true, &model.Credential{Provider: "codex", Status: model.CredFailed}, "failing", true},
		{"last request failed, no credential reported", "codex", true, nil, "failing", true},
		{"expires soon", "grok", true, &model.Credential{Provider: "grok", Status: model.CredConfigured}, "expiring", false},
		{"signed in", "codex", true, &model.Credential{Provider: "codex", Status: model.CredConfigured}, "ok", false},
		{"signed in after the last reading failed", "claude", true, &model.Credential{Provider: "claude", Source: "claude-automation", Status: model.CredFailed}, "ok", false},
		{"status unknown", "gh", true, nil, "unknown", false},
		{"not installed, nothing saved", "claude", false, &model.Credential{Provider: "claude", Status: model.CredAbsent}, "logged_out", false},
		{"not installed, saved sign-in expired", "claude", false, ptr(expired(8*time.Hour, 8*time.Hour)), "logged_out", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, id := signinFixture(t)
			st.nowFn = func() time.Time { return now }
			batch := model.ObservationBatch{MeasuredAt: now, AuthHealth: []model.AuthHealth{{CLI: tc.cli, Slot: 1, Status: tc.status}}}
			if tc.cli != "gh" {
				batch.CLITools = []model.CLITool{{Name: tc.cli, Present: tc.installed}}
			}
			if tc.cred != nil {
				batch.Credentials = []model.Credential{*tc.cred}
			}
			if err := st.RecordObservation(id, batch, now); err != nil {
				t.Fatal(err)
			}
			groups, err := st.Signins()
			if err != nil || len(groups) != 1 || len(groups[0].Hosts) != 1 {
				t.Fatalf("groups %#v: %v", groups, err)
			}
			wantNeeds := 0
			if tc.want {
				wantNeeds = 1
			}
			if got := groups[0].Hosts[0].NeedsSignin; got != tc.want || groups[0].Needs != wantNeeds || len(NeedingSignin(groups...)) != wantNeeds {
				t.Errorf("needs_signin=%v needs=%d, want %v and %d", got, groups[0].Needs, tc.want, wantNeeds)
			}
			b, err := json.Marshal(groups[0].Hosts[0])
			if err != nil || strings.Contains(string(b), `"needs_signin":true`) != tc.want {
				t.Errorf("host JSON %s", b)
			}
		})
	}
}

// Needs counts machines. One machine signed out of the same account in two
// slots needs one sign-in on that machine, not two.
func TestSigninNeedsCountsEachMachineOnce(t *testing.T) {
	st, id := signinFixture(t)
	other := mustEnroll(t, st, "Another host", time.Now().UTC())
	now := time.Now().UTC()
	account := "person@example.invalid"
	if err := st.RecordSigninHealth(id, []model.AuthHealth{
		{CLI: "agy", Slot: 1, Account: account, Status: "logged_out"},
		{CLI: "agy", Slot: 2, Account: account, Status: "logged_out"},
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordSigninHealth(other, []model.AuthHealth{{CLI: "agy", Slot: 1, Account: account, Status: "logged_out"}}, now); err != nil {
		t.Fatal(err)
	}
	groups, err := st.Signins()
	if err != nil || len(groups) != 1 || len(groups[0].Hosts) != 3 {
		t.Fatalf("groups %#v: %v", groups, err)
	}
	if groups[0].Needs != 2 || len(NeedingSignin(groups...)) != 2 {
		t.Fatalf("needs=%d machines=%d, want 2 machines", groups[0].Needs, len(NeedingSignin(groups...)))
	}
}

func ptr[T any](v T) *T { return &v }
