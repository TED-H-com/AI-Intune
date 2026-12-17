package store

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// TestCheckinRecordsOpenClawLaunchdCapability keeps openclaw_launchd_v1 with
// the check-in that carried it and nowhere else: a Mac Agent that says it
// can install OpenClaw as a LaunchAgent is recorded, a later check-in without
// it is not, and a check-in sent twice records it once.
func TestCheckinRecordsOpenClawLaunchdCapability(t *testing.T) {
	s := newDeployTestStore(t)
	registerDeployMachine(t, s, "mac-1")
	uptime := int64(60)
	at := deployTestNow
	checkin := func(sent time.Time, launchd bool) {
		t.Helper()
		if err := s.RecordCheckin("mac-1", model.Checkin{
			SchemaVersion: model.SchemaVersion, SentAt: sent, AgentVersion: "test", BootID: "boot",
			UptimeSeconds: &uptime, OpenClawLaunchdV1: launchd,
		}, sent); err != nil {
			t.Fatal(err)
		}
	}
	count := func(sent time.Time) int {
		t.Helper()
		var n int
		if err := s.DB().QueryRow(`SELECT COUNT(*) FROM machine_job_capabilities
		  WHERE machine_id='mac-1' AND sent_at=? AND capability=? AND supported=1`,
			fmtTime(sent), model.OpenClawLaunchdCapability).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	checkin(at, true)
	checkin(at, true)
	if got := count(at); got != 1 {
		t.Fatalf("capability rows for the first check-in = %d, want 1", got)
	}
	later := at.Add(time.Minute)
	checkin(later, false)
	if got := count(later); got != 0 {
		t.Fatalf("capability rows for a check-in without it = %d, want 0", got)
	}
	if model.OpenClawLaunchdCapability != "openclaw_launchd_v1" {
		t.Fatalf("capability name = %q", model.OpenClawLaunchdCapability)
	}
}
