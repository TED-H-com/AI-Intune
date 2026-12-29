package main

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
)

func TestDailyReportIncludesEveryActiveMachineInDenominator(t *testing.T) {
	f := newJobsFixture(t, "managed-machine")
	observer := enrollViaHTTP(t, f.mux, f.store, "observer-outside-denominator")
	if _, err := f.store.DB().Exec(`UPDATE machine_registry SET expected=0 WHERE machine_id=?`, observer.id); err != nil {
		t.Fatal(err)
	}

	body, err := (&hub{store: f.store}).buildReport(jobsTestNow, jobsTestNow.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, "observer-outside-denominator") {
		t.Fatalf("daily report omitted an active machine because of legacy expected=false:\n%s", body)
	}
	if !strings.Contains(body, "0/2 reporting") {
		t.Fatalf("daily report denominator/reporting header drifted:\n%s", body)
	}
}

func TestDailyReportIdentityConflict(t *testing.T) {
	f := identityHub(t)
	now := time.Now().UTC()
	if err := f.store.RecordStateTransition(f.machine.id, state.IdentityConflict, "stored reason", now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	report, err := (&hub{store: f.store}).dailyReportAt(now, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.Body, "Identity conflict: this device reports more than one machine identity") {
		t.Error("missing live identity conflict reason")
	}
}
