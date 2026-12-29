package web

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// leadCases are devices whose judge reason has to win over an equal finding:
// two expired sign-ins, a critical disk next to a missing declared output, and
// an expiring sign-in listed after an equal OpenClaw finding the judge does not
// promote. other is a finding of the same device that a decision can cover
// without touching the lead.
func leadCases(at time.Time) []struct {
	name, lead, other string
	facts             state.Facts
} {
	healthy := func() state.Facts {
		return state.Facts{
			Now: at, EverCheckedIn: true, LastCheckinReceived: at.Add(-30 * time.Second),
			CheckinInterval: state.CheckinInterval, HasObservation: true, LastObservation: at.Add(-2 * time.Minute),
			DiskFreeBytes: 500 << 30, DiskTotalBytes: 1000 << 30,
			OpenClawObserved: true, OpenClawPresent: true, OpenClawRunning: true, OpenClawProcessScan: "complete",
			HasTaskSignal: true, LastTaskEnded: at.Add(-10 * time.Minute),
		}
	}
	claudeExpired, codexExpired, soon := at.Add(-72*time.Hour), at.Add(-48*time.Hour), at.Add(3*time.Hour)
	signins := healthy()
	signins.Credentials = []state.CredFact{
		{Provider: "claude", Status: "expired", ExpiresAt: &claudeExpired, Lifetime: 8 * time.Hour},
		{Provider: "codex", Status: "expired", ExpiresAt: &codexExpired, Lifetime: 8 * time.Hour},
	}
	disk := healthy()
	disk.DiskFreeBytes, disk.DiskTotalBytes = 17<<30, 512<<30
	disk.Artifacts = []state.ArtifactFact{{Unit: "export.service", Artifact: "/var/lib/export/out.json", Why: "the nightly export", MaxAge: 26 * time.Hour, Checked: true}}
	scan := healthy()
	scan.OpenClawRunning, scan.OpenClawProcessScan, scan.OpenClawRunReason = false, "unavailable", "process scan unavailable"
	scan.Credentials = []state.CredFact{{Provider: "claude", Status: "expires_soon", ExpiresAt: &soon}}
	scan.RecentOOMKills = 1
	return []struct {
		name, lead, other string
		facts             state.Facts
	}{
		{"equal sign-ins", "credential|credential.health|claude", "credential|credential.health|codex", signins},
		{"disk and missing output", "disk|disk.space|", "workload|workload.artifact|export.service\x1f/var/lib/export/out.json", disk},
		{"lead after an equal finding", "credential|credential.health|claude", "memory|memory.oom|", scan},
	}
}

func findingByKey(t *testing.T, findings []state.Finding, key string) state.Finding {
	t.Helper()
	for _, f := range findings {
		if f.Key() == key {
			return f
		}
	}
	t.Fatalf("no finding %s in %+v", key, findings)
	return state.Finding{}
}

// TestDashboardAndAssessmentNameTheJudgeLead keeps the first screen's "start
// with" sentence and the device's current assessment on the same finding, with
// and without a decision on another finding of the device.
func TestDashboardAndAssessmentNameTheJudgeLead(t *testing.T) {
	at := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	for _, tc := range leadCases(at) {
		t.Run(tc.name, func(t *testing.T) {
			j := state.Derive(tc.facts)
			if j.State != state.Degraded {
				t.Fatalf("state = %s (%s)", j.State, j.Reason)
			}
			lead, other := findingByKey(t, j.Findings, tc.lead), findingByKey(t, j.Findings, tc.other)
			row := store.MachineRow{Machine: store.Machine{MachineID: "alpha", DisplayName: "alpha", Expected: true}, State: j.State, Reason: j.Reason, Facts: tc.facts, Findings: j.Findings}
			zulu := state.Finding{Kind: "disk", Code: "disk.space", Severity: 3, Message: "zulu disk full"}
			ov := store.Overview{Expected: 2, Machines: []store.MachineRow{row, {Machine: store.Machine{MachineID: "zulu", DisplayName: "zulu", Expected: true}, State: state.Degraded, Reason: zulu.Message, Findings: []state.Finding{zulu}}}}
			for _, decisions := range []fleetFindingDecisions{nil, {"alpha": {other.Key(): store.FindingDecision{Decision: "deferred", Until: at.Add(24 * time.Hour)}}}} {
				for locale, prefix := range map[navigationLocale]string{navigationLocaleEnglish: "Devices that need attention: 2. Start with alpha: ", navigationLocaleTraditionalChinese: "2 台需要注意，先看 alpha："} {
					want := mustTextOf(t, findingText(lead), locale)
					if got := mustTextOf(t, judgeReasonText(row), locale); got != want {
						t.Errorf("%s: assessment = %q, want the lead %q", locale, got, want)
					}
					lines := make(deviceNames).headline(ov, signinRead{}, decisions)
					var got string
					for _, line := range lines {
						if text := mustTextOf(t, line, locale); strings.HasPrefix(text, prefix) {
							got = strings.TrimPrefix(text, prefix)
						}
					}
					if got != want {
						t.Errorf("%s with %d decisions: start with %q, want the lead %q", locale, len(decisions), got, want)
					}
				}
			}
		})
	}
}
