package main

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// TestDailyReportAsksForTheSignInsTheDashboardAsksFor: the daily report names
// the devices that need a sign-in by the rule the dashboard's sentence uses.
func TestDailyReportAsksForTheSignInsTheDashboardAsksFor(t *testing.T) {
	f := newJobsFixture(t, "signin-needed")
	healthy := enrollViaHTTP(t, f.mux, f.store, "signin-healthy")
	now := f.store.Now()
	for id, status := range map[string]string{f.machine.id: "logged_out", healthy.id: "ok"} {
		if err := f.store.RecordObservation(id, model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: now,
			AuthHealth: []model.AuthHealth{{CLI: "claude", Slot: 1, Status: status}},
		}, now); err != nil {
			t.Fatal(err)
		}
	}
	groups, err := f.store.Signins()
	if err != nil {
		t.Fatal(err)
	}
	if needs := store.NeedingSignin(groups...); len(needs) != 1 || needs[0].MachineID != f.machine.id {
		t.Fatalf("devices that need a sign-in = %+v, want signin-needed only", needs)
	}
	body, err := (&hub{store: f.store}).buildReport(now, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "\nSign in again on signin-needed\n") {
		t.Fatalf("the report does not name the device that needs a sign-in:\n%s", body)
	}
}
