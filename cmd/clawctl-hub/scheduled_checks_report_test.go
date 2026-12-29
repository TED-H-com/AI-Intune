package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestBuildReportScheduledChecksAndCoverage(t *testing.T) {
	// Both 256-byte names have the same first 255 bytes.
	prefix := strings.Repeat("機", 85)
	targeted, untargeted := prefix+"A", prefix+"B"
	f := newJobsFixture(t, targeted)
	now := time.Now().UTC().Truncate(time.Second)
	enabled, disabled := true, false
	other := enrollViaHTTP(t, f.mux, f.store, untargeted)
	for _, m := range []struct {
		id      string
		enabled *bool
	}{
		{f.machine.id, &enabled},
		{other.id, &enabled},
		{enrollViaHTTP(t, f.mux, f.store, "Monitor only").id, &disabled},
	} {
		c := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: m.enabled, ScriptV1: true}
		if err := f.store.RecordCheckin(m.id, c, now); err != nil {
			t.Fatal(err)
		}
	}
	// A canonical enabled schedule with no job receipt exercises the Hub wiring.
	entry, _ := scriptcatalog.Lookup("fleet-probe-v1")
	req := store.ScheduleRequest{Name: "fleet-daily-health", ScriptID: entry.ID, ScriptSHA256: entry.SHA256, Args: json.RawMessage(`{}`), Targets: []string{f.machine.id}, Cron: "*/5 * * * *", TZ: "UTC", Enabled: false, Reason: "report fixture"}
	actor := store.AuditEntry{AuthSubject: "test-operator", AuthCapability: "operate"}
	preview, err := f.store.ScheduleManage(req, "upsert", false, "", actor)
	if err != nil {
		t.Fatal(err)
	}
	req.PreviewDigest = preview.PreviewDigest
	created, err := f.store.ScheduleManage(req, "upsert", true, "report-schedule", actor)
	if err != nil {
		t.Fatal(err)
	}
	slot := now.Truncate(5 * time.Minute)
	if _, err := f.store.DB().Exec(`UPDATE schedules SET enabled=1,updated_at=?,next_run_at=? WHERE id=?`, slot.Add(-time.Hour).Format(time.RFC3339), slot.Format(time.RFC3339), created.Schedule.ID); err != nil {
		t.Fatal(err)
	}
	body, err := (&hub{store: f.store}).buildReport(now, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	_, checks, ok := strings.Cut(body, "Scheduled checks\n")
	if !ok {
		t.Fatal("missing Scheduled checks section")
	}
	for _, want := range []string{targeted + " — fleet-daily-health: not run", untargeted + ": not targeted by any enabled schedule"} {
		if !strings.Contains(checks, want) {
			t.Errorf("missing %q in Scheduled checks", want)
		}
	}
	if strings.Contains(checks, "Monitor only: not targeted") {
		t.Fatal("monitor-only agent listed as untargeted")
	}
	if strings.Contains(checks, targeted+": not targeted") {
		t.Fatal("targeted agent listed as untargeted")
	}

	// Give both registrations the same maximum-length name. The ID suffix
	// must survive name scrubbing on either side of the coverage check.
	if _, err := f.store.DB().Exec("UPDATE machine_registry SET display_name=? WHERE machine_id=?", targeted, other.id); err != nil {
		t.Fatal(err)
	}
	body, err = (&hub{store: f.store}).buildReport(now, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		targeted + " · " + f.machine.id[:8] + " — fleet-daily-health: not run",
		targeted + " · " + other.id[:8] + ": not targeted by any enabled schedule",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in Scheduled checks", want)
		}
	}
}
