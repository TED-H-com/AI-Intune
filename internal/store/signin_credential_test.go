package store

import (
	"encoding/json"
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
