package state

import (
	"testing"
	"time"
)

// leadFacts are the two cases the dashboard, the device list and the daily
// report must agree on: two expired sign-ins of equal severity, and a
// critical disk next to a missing declared output.
func leadFacts() map[string]Facts {
	claudeExpired := now.Add(-72 * time.Hour)
	codexExpired := now.Add(-48 * time.Hour)
	signins := healthy()
	signins.Credentials = []CredFact{
		{Provider: "claude", Status: "expired", ExpiresAt: &claudeExpired, Lifetime: 8 * time.Hour},
		{Provider: "codex", Status: "expired", ExpiresAt: &codexExpired, Lifetime: 8 * time.Hour},
	}
	disk := healthy()
	disk.DiskFreeBytes, disk.DiskTotalBytes = 17<<30, 512<<30
	disk.Artifacts = []ArtifactFact{{Unit: "export.service", Artifact: "/var/lib/export/out.json", Why: "the nightly export", MaxAge: 26 * time.Hour, Checked: true}}
	return map[string]Facts{"signins": signins, "disk": disk}
}

// TestTheLeadIsTheFirstOfTheMostSevereDegradations: among degradations of
// equal severity the reason states the first one the judge found, which is
// the first of them in Findings.
func TestTheLeadIsTheFirstOfTheMostSevereDegradations(t *testing.T) {
	for name, f := range leadFacts() {
		t.Run(name, func(t *testing.T) {
			j := Derive(f)
			if j.State != Degraded {
				t.Fatalf("state = %s (%s), want %s", j.State, j.Reason, Degraded)
			}
			var critical []Finding
			for _, finding := range j.Findings {
				if !finding.Advisory && finding.Severity == 3 {
					critical = append(critical, finding)
				}
			}
			if len(critical) != 2 {
				t.Fatalf("critical findings = %+v, want two", critical)
			}
			want := map[string]string{"signins": "credential|credential.health|claude", "disk": "disk|disk.space|"}[name]
			if critical[0].Key() != want {
				t.Fatalf("first critical finding = %s, want %s", critical[0].Key(), want)
			}
			if j.Reason != critical[0].Message {
				t.Errorf("reason = %q, want the first critical finding %q", j.Reason, critical[0].Message)
			}
		})
	}
}
