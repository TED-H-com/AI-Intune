package main

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestJobCreateCLISaysWhenTheDeviceIsNotReporting(t *testing.T) {
	line := "The device has not checked in since " + jobsTestNow.Format(time.RFC3339) +
		". The job starts when the device next asks the Hub for work; its timeout counts from that start."
	for _, kind := range []string{"device-sync", "collect-diagnostics", "noop"} {
		for _, tc := range []struct {
			name   string
			at     time.Time
			silent bool
		}{
			{"silent", jobsTestNow, true},
			{"reporting", time.Now().UTC().Truncate(time.Second), false},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				f := observedOperatorFixture(t)
				enabled := true
				if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
					SchemaVersion: model.SchemaVersion, SentAt: tc.at, AgentVersion: "test", BootID: "boot", AgentSeq: 1,
					JobsEnabled: &enabled, DeviceSyncV1: true, CollectDiagnosticsV1: true,
				}, tc.at); err != nil {
					t.Fatal(err)
				}
				server := httptest.NewServer(f.mux)
				t.Cleanup(server.Close)
				base, deps := machineHTTPTestDeps(t, server)
				run := func(extra ...string) string {
					t.Helper()
					var out, errOut bytes.Buffer
					args := append([]string{"--hub-url", base, "--kind", kind, "--machine", f.machine.id, "--preview"}, extra...)
					if err := runJobCreateCommandWithDeps(t.Context(), args, &out, &errOut, deps); err != nil {
						t.Fatalf("preview: %v stderr=%s", err, errOut.String())
					}
					return out.String()
				}
				text := run()
				if strings.Contains(text, line) != tc.silent {
					t.Fatalf("preview text=%s", text)
				}
				jobCreateArgs(t, text, "review device")
				raw := run("--json")
				if strings.Contains(raw, `"not_reporting_since":"`+jobsTestNow.Format(time.RFC3339)+`"`) != tc.silent {
					t.Fatalf("preview JSON=%s", raw)
				}
			})
		}
	}
}
