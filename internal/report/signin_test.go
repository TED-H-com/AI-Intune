package report

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
)

// TestSignInAgainNamesTheDevicesTheDashboardDoes: one line names every device
// that needs a sign-in, decided or not, ahead of the per-device sign-in lines.
func TestSignInAgainNamesTheDevicesTheDashboardDoes(t *testing.T) {
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	online := func(id, name string, signin bool) Machine {
		return Machine{ID: id, DisplayName: name, State: state.Online, StateSince: now.Add(-30 * 24 * time.Hour), NeedsSignin: signin}
	}
	expired := now.Add(-72 * time.Hour)
	credential := state.Finding{Kind: "credential", Code: "credential.health", Subject: "claude", Severity: 3, Message: "claude sign-in expired 3d ago"}
	alpha := Machine{
		ID: "alpha", DisplayName: "alpha", State: state.Degraded, StateSince: now.Add(-48 * time.Hour), NeedsSignin: true,
		Reason: credential.Message, Findings: []state.Finding{credential},
		Facts: &state.Facts{Credentials: []state.CredFact{{Provider: "claude", Status: "expired", ExpiresAt: &expired, Lifetime: 8 * time.Hour}}},
	}
	disk := state.Finding{Kind: "disk", Code: "disk.space", Severity: 2, Message: "Only 12% of disk free"}
	delta := Machine{
		ID: "delta", DisplayName: "delta", State: state.Degraded, StateSince: now.Add(-48 * time.Hour), NeedsSignin: true, Quiet: true,
		Reason: disk.Message, Findings: []state.Finding{disk}, Decided: map[string]bool{disk.Key(): true},
	}
	for _, tc := range []struct {
		name     string
		machines []Machine
		want     string
	}{
		{"no device needs one", []Machine{online("bravo", "bravo", false), online("charlie", "charlie", false)},
			"2/2 reporting\nalive; 0 changes\n"},
		{"ahead of the device's own sign-in line", []Machine{alpha, online("bravo", "bravo", true), online("charlie", "charlie", false)},
			"3/3 reporting · degraded 1\nSign in again on alpha, bravo\nalpha claude sign-in expired (since Dec 17)\n"},
		{"a device whose findings all have decisions", []Machine{delta, online("bravo", "bravo", false)},
			"2/2 reporting · degraded 1 · acknowledged or deferred 1\nSign in again on delta\nAcknowledged or deferred: delta\n"},
		{"devices with the same name", []Machine{online("0a1b2c3d-11", "build", true), online("9f8e7d6c-22", "build", true)},
			"2/2 reporting\nSign in again on build · 0a1b2c3d, build · 9f8e7d6c\n"},
		{"more than four devices", []Machine{online("e", "echo", true), online("a", "alpha", true), online("d", "delta", true), online("c", "charlie", true), online("b", "bravo", true)},
			"5/5 reporting\nSign in again on alpha, bravo, charlie and others (5 devices)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := map[state.State]int{}
			for _, m := range tc.machines {
				counts[m.State]++
			}
			in := Input{Now: now, Since: now.Add(-24 * time.Hour), Machines: tc.machines, FleetCounts: counts,
				Expected: len(tc.machines), Reporting: len(tc.machines), ReportingKnown: true}
			if got := Render(in); got != tc.want {
				t.Errorf("report =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}
