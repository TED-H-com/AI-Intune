package main

import "testing"

// The lines are the shapes the Agent's own call sites write, as they arrive at
// the log hook with the standard log prefix. Hosts and ids are examples.
func TestAgentErrorCodeOnFleetLogLines(t *testing.T) {
	const prefix = "2026/12/22 13:00:55 "
	for _, tc := range []struct{ line, code, level string }{
		{`cannot send check-in (will retry): Post "https://hub.example/v1/checkins": context deadline exceeded`, "agent.hub_call.failed", "error"},
		{`failed to fetch next job: Get "https://hub.example/v1/jobs/next": context deadline exceeded`, "agent.hub_call.failed", "error"},
		// The same failed upload gets two codes, depending on how the Hub was unreachable.
		{`cannot send observation (will retry): Post "https://hub.example/v1/observations": context deadline exceeded`, "agent.observation.stalled", "warn"},
		{`cannot send observation (will retry): Post "https://hub.example/v1/observations": dial tcp 100.64.0.1:8788: connect: connection refused`, "agent.hub_call.failed", "error"},
		// Retry progress: one reason is recorded as an error, the others are not recorded.
		{`hub retry method=POST path=/v1/checkins attempt=2 reason=timeout delay=1.67s`, "agent.runtime.failed", "error"},
		{`hub retry method=GET path=/v1/jobs/next attempt=1 reason=connection delay=812ms`, "", ""},
		{`hub retry method=POST path=/v1/observations attempt=3 reason=HTTP_503 delay=4.2s`, "", ""},
		{`hub busy, retrying in 30s`, "", ""},
		{`job runner loop disabled (jobs_enabled=false)`, "", ""},
		{`job 4f2a6c1e lease expired at complete; returning to poll`, "agent.job.failed", "error"},
		{`job 4f2a6c1e finished as failed; MaxApplied not advanced`, "agent.job.failed", "error"},
		{`job 4f2a6c1e terminal state succeeded replayed by Hub`, "", ""},
		{`credential rotation did not complete (will retry at the next check-in): unexpected EOF`, "", ""},
		{`rotated the agent credential; the previous one stops working shortly`, "", ""},
		{`heartbeat measurement failed: statfs /: permission denied`, "agent.runtime.failed", "error"},
		{`observation partially failed: openclaw: exit status 1`, "agent.observation.failed", "warn"},
		{`applied new settings: check-in 2m0s, observation 30m0s`, "", ""},
		{`new settings applied, but failed to write back to agent.json (will revert to old intervals on restart): permission denied`, "agent.runtime.failed", "error"},
		{`Execution remains blocked: policy could not be accepted`, "agent.runtime.failed", "error"},
		// "installed" contains "stalled".
		{`terminal link: BAT Server is installed but not answering; retrying`, "agent.runtime.failed", "error"},
		{`another clawctl-agent holds the terminal record; terminal link will retry`, "", ""},
		{`terminal link ended; retrying`, "", ""},
		{`soft memory limit set to 96 MiB (100663296 bytes); GOMEMLIMIT is unset`, "", ""},
	} {
		if code, level := agentErrorCode(prefix + tc.line); code != tc.code || level != tc.level {
			t.Errorf("%q = %q %q, want %q %q", tc.line, code, level, tc.code, tc.level)
		}
	}
}
