package store

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// TestCheckinRecordsOpenClawCapabilities keeps openclaw_launchd_v1 and
// openclaw_scheduled_task_v1 with the check-in that carried them and nowhere
// else: an Agent that says it can install OpenClaw as a LaunchAgent, or in
// the Windows gateway task, is recorded, a later check-in without it is not,
// and a check-in sent twice records it once.
func TestCheckinRecordsOpenClawCapabilities(t *testing.T) {
	for _, tc := range []struct {
		capability, want string
		set              func(*model.Checkin)
	}{
		{model.OpenClawLaunchdCapability, "openclaw_launchd_v1", func(c *model.Checkin) { c.OpenClawLaunchdV1 = true }},
		{model.OpenClawScheduledTaskCapability, "openclaw_scheduled_task_v1", func(c *model.Checkin) { c.OpenClawScheduledTaskV1 = true }},
	} {
		t.Run(tc.want, func(t *testing.T) {
			s := newDeployTestStore(t)
			registerDeployMachine(t, s, "machine-1")
			uptime := int64(60)
			at := deployTestNow
			checkin := func(sent time.Time, capable bool) {
				t.Helper()
				c := model.Checkin{
					SchemaVersion: model.SchemaVersion, SentAt: sent, AgentVersion: "test", BootID: "boot",
					UptimeSeconds: &uptime,
				}
				if capable {
					tc.set(&c)
				}
				if err := s.RecordCheckin("machine-1", c, sent); err != nil {
					t.Fatal(err)
				}
			}
			count := func(sent time.Time, capability string) int {
				t.Helper()
				var n int
				if err := s.DB().QueryRow(`SELECT COUNT(*) FROM machine_job_capabilities
				  WHERE machine_id='machine-1' AND sent_at=? AND capability=? AND supported=1`,
					fmtTime(sent), capability).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			checkin(at, true)
			checkin(at, true)
			if got := count(at, tc.capability); got != 1 {
				t.Fatalf("capability rows for the first check-in = %d, want 1", got)
			}
			// The other OpenClaw capability is not recorded with it.
			for _, other := range []string{model.OpenClawLaunchdCapability, model.OpenClawScheduledTaskCapability} {
				if other != tc.capability && count(at, other) != 0 {
					t.Fatalf("%s recorded with %s", other, tc.capability)
				}
			}
			later := at.Add(time.Minute)
			checkin(later, false)
			if got := count(later, tc.capability); got != 0 {
				t.Fatalf("capability rows for a check-in without it = %d, want 0", got)
			}
			if tc.capability != tc.want {
				t.Fatalf("capability name = %q", tc.capability)
			}
		})
	}
}
