package main

import (
	"log"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestBuildReportOutagesGolden(t *testing.T) {
	h := newHub(t, "")
	now := time.Date(2026, 9, 12, 16, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	first, second := since.Add(time.Minute), now.Add(-2*time.Hour)
	for _, id := range []string{"sample-host-1", "sample-host-2", "retired-host"} {
		if err := h.store.UpsertMachine(store.Machine{MachineID: id, DisplayName: id, CreatedAt: since.Add(-time.Hour)}); err != nil {
			t.Fatal(err)
		}
		for _, at := range []time.Time{first, second} {
			if err := h.store.RecordStateTransition(id, state.Unreachable, "missed check-in", at); err != nil {
				t.Fatal(err)
			}
			if err := h.store.RecordStateTransition(id, state.Online, "checked in", at.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
		if err := h.store.RecordCheckin(id, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now}, now); err != nil {
			t.Fatal(err)
		}
		if err := h.store.RecordObservation(id, model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: now}, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.store.RetireMachine("retired-host", now); err != nil {
		t.Fatal(err)
	}
	if err := h.store.RecordHubEvent(store.HubStarted, "Hub restarted", since.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := h.store.RecordHubEvent(store.HubLoopStall, "reconciliation stalled", second); err != nil {
		t.Fatal(err)
	}

	got, err := h.buildReport(now, since)
	if err != nil {
		t.Fatal(err)
	}
	const want = `2/2 reporting
sample-host-1, sample-host-2 within the same second (from yesterday 16:01) went quiet together and came back — the Hub itself was not listening: yesterday 15:59 Hub restarted
sample-host-1, sample-host-2 within the same second (from 14:00) went quiet together and came back — the Hub itself was not listening: 14:00 reconciliation stalled
`
	if got != want {
		t.Fatalf("daily report differs from golden output: got %q, want %q", got, want)
	}
}

func TestBuildReportOutagesDoNotReadObservations(t *testing.T) {
	h := newHub(t, "")
	now := time.Date(2026, 9, 12, 16, 0, 0, 0, time.UTC)
	const id = "sample-host-1"
	if err := h.store.UpsertMachine(store.Machine{MachineID: id, DisplayName: id, CreatedAt: now.Add(-48 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.RecordStateTransition(id, state.Unreachable, "missed check-in", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	var observations []string
	if err := h.store.TraceSQL(func(query string, _ []any, _ time.Duration) {
		if strings.Contains(strings.ToLower(query), "observed_state") {
			observations = append(observations, query)
		}
	}); err != nil {
		t.Fatal(err)
	}

	// The live verdict differs from the recorded span, so no previous-state
	// detail read is needed. Only Overview should read observations.
	if _, err := h.store.Overview(now); err != nil {
		t.Fatal(err)
	}
	overview := observations
	observations = nil
	if _, err := h.buildReport(now, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(overview) == 0 || !slices.Equal(observations, overview) {
		t.Fatalf("observed_state statements in report = %d, want only the %d from Overview", len(observations), len(overview))
	}
}

func TestBuildReportOutagesReadFailure(t *testing.T) {
	h := newHub(t, "")
	now := time.Date(2026, 9, 12, 16, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	// An empty roster lets Overview finish without looking up open spans.
	want, err := h.buildReport(now, since)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.DB().Exec("DROP TABLE machine_state_history"); err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })
	got, err := h.buildReport(now, since)
	if err != nil || got != want {
		t.Fatalf("report changed on outage read failure: %v", err)
	}
	if !strings.Contains(logs.String(), "failed to read state transitions; cannot evaluate concurrent outages in this report: ") {
		t.Fatal("missing outage read failure diagnostic")
	}
}
