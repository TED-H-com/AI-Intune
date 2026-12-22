package operator

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func fleetHealthStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// fleetHealthEnroll enrolls one machine that redeemed its ticket at at. The
// registry row's created_at is not at: the Store stamps it with its own wall
// clock during this call and refuses any later lifecycle time before it. A
// test that retires or restores the machine reads its clock after enrolling.
func fleetHealthEnroll(t *testing.T, st *store.Store, name string, at time.Time) string {
	t.Helper()
	token, err := st.CreateEnrollToken(name, time.Hour)
	if err != nil {
		t.Fatalf("enroll token %s: %v", name, err)
	}
	id, _, err := st.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: token,
		Hostname: name, OS: "linux", Arch: "amd64", UnixUser: "example-user",
	}, at)
	if err != nil {
		t.Fatalf("redeem %s: %v", name, err)
	}
	return id
}

// fleetHealthCheckins records n check-ins from one Agent run between first and
// last. sentOffset must be whole seconds: sent_at is stored to the second and
// is part of the check-in's unique key, so two runs need different offsets.
func fleetHealthCheckins(t *testing.T, st *store.Store, machineID string, started, first, last time.Time, n int, sentOffset time.Duration) {
	t.Helper()
	step := last.Sub(first) / time.Duration(n-1)
	for i := 0; i < n; i++ {
		received := first.Add(step * time.Duration(i))
		if i == n-1 {
			received = last
		}
		checkin := model.Checkin{SentAt: received.Add(sentOffset), BootID: "boot-1", AgentStartedAt: started}
		if err := st.RecordCheckin(machineID, checkin, received); err != nil {
			t.Fatalf("checkin: %v", err)
		}
	}
}

func TestFleetHealthReportsWhatTheDashboardShows(t *testing.T) {
	st := fleetHealthStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	// Two Agent runs on one device, both still reporting.
	dual := fleetHealthEnroll(t, st, "dual-agent-box", now.Add(-7*time.Hour))
	fleetHealthCheckins(t, st, dual, now.Add(-3*time.Hour), now.Add(-3*time.Hour), now.Add(-time.Minute), 12, 0)
	fleetHealthCheckins(t, st, dual, now.Add(-2*time.Hour), now.Add(-2*time.Hour), now.Add(-2*time.Minute), 12, 7*time.Second)

	if err := st.RecordHubEvent(store.HubStarted, "previous run was alive 3m ago", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	result, err := New(st).FleetHealth(now)
	if err != nil {
		t.Fatal(err)
	}
	if result.SchemaVersion != FleetHealthSchemaVersion || !result.EvaluatedAt.Equal(now) {
		t.Fatalf("header = %d %s", result.SchemaVersion, result.EvaluatedAt)
	}
	if !result.DeadSignals.Available || !result.DoubleAgents.Available || !result.HubEvents.Available {
		t.Fatalf("every section should read: %+v", result)
	}
	if result.DeadSignals.WindowSeconds != 6*3600 || result.DeadSignals.MinRows != store.DeadSignalMinRows ||
		result.DoubleAgents.WindowSeconds != 24*3600 || result.DoubleAgents.MinOverlapSeconds != 300 {
		t.Fatalf("windows = %+v %+v", result.DeadSignals, result.DoubleAgents)
	}

	if len(result.DoubleAgents.Items) != 1 {
		t.Fatalf("double agents = %+v", result.DoubleAgents.Items)
	}
	double := result.DoubleAgents.Items[0]
	if double.MachineID != dual || double.DisplayName != "dual-agent-box" || double.Peak != 2 ||
		!double.Ongoing || len(double.Runs) != 2 || double.OverlapSeconds < 3600 {
		t.Fatalf("double agent = %+v", double)
	}
	if !strings.HasPrefix(double.Reason, "dual-agent-box: up to 2 agents reported at the same time") {
		t.Fatalf("double agent reason = %q", double.Reason)
	}
	if double.Runs[0].Checkins != 12 || double.Runs[1].Checkins != 12 {
		t.Fatalf("runs = %+v", double.Runs)
	}

	// The check-ins carry no observation age, so that pipeline reads as dead.
	found := false
	for _, item := range result.DeadSignals.Items {
		if item.MachineID == dual && item.Table == "machine_checkins" && item.Column == "observation_age_seconds" {
			found = item.DisplayName == "dual-agent-box" && item.Rows == 24 &&
				strings.HasPrefix(item.Reason, "observation_age_seconds is empty in all 24 records")
		}
	}
	if !found {
		t.Fatalf("dead signals = %+v", result.DeadSignals.Items)
	}

	if result.HubEvents.Total != 1 || result.HubEvents.Truncated || len(result.HubEvents.Items) != 1 ||
		result.HubEvents.Items[0].Kind != store.HubStarted || !result.HubEvents.To.Equal(now) ||
		!result.HubEvents.From.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("hub events = %+v", result.HubEvents)
	}
}

func TestFleetHealthOnAQuietFleetSaysNothingWasFoundNotThatAllIsWell(t *testing.T) {
	st := fleetHealthStore(t)
	result, err := New(st).FleetHealth(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	// Empty sections are empty lists, never null, and still say they were read.
	for _, want := range []string{
		`"dead_signals":{"available":true,"window_seconds":21600,"min_rows":10,"items":[]}`,
		`"double_agents":{"available":true,"window_seconds":86400,"min_overlap_seconds":300,"items":[]}`,
		`"total":0,"truncated":false,"items":[]`,
	} {
		if !strings.Contains(string(encoded), want) {
			t.Errorf("fleet health JSON lacks %s:\n%s", want, encoded)
		}
	}
}

func TestFleetHealthKeepsTheNewestHubEventsAndCountsTheRest(t *testing.T) {
	st := fleetHealthStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	total := FleetHealthHubEventLimit + 5
	for i := 0; i < total; i++ {
		at := now.Add(-time.Duration(total-i) * time.Minute)
		if err := st.RecordHubEvent(store.HubReconcileSlow, fmt.Sprintf("round %d", i), at); err != nil {
			t.Fatal(err)
		}
	}
	result, err := New(st).FleetHealth(now)
	if err != nil {
		t.Fatal(err)
	}
	events := result.HubEvents
	if !events.Available || events.Total != total || !events.Truncated || len(events.Items) != FleetHealthHubEventLimit {
		t.Fatalf("hub events = available %v total %d truncated %v items %d",
			events.Available, events.Total, events.Truncated, len(events.Items))
	}
	if events.Items[0].Detail != "round 5" || events.Items[len(events.Items)-1].Detail != fmt.Sprintf("round %d", total-1) {
		t.Fatalf("kept %q .. %q, want the newest events oldest first",
			events.Items[0].Detail, events.Items[len(events.Items)-1].Detail)
	}
}

func TestFleetHealthMarksSectionsItCouldNotReadInsteadOfFailing(t *testing.T) {
	st := fleetHealthStore(t)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	result, err := New(st).FleetHealth(time.Now())
	if err != nil {
		t.Fatalf("an unreadable section must not fail the whole read: %v", err)
	}
	if result.DeadSignals.Available || result.DoubleAgents.Available || result.HubEvents.Available {
		t.Fatalf("a closed store cannot be read, sections = %+v", result)
	}
	if result.DeadSignals.Items == nil || result.DoubleAgents.Items == nil || result.HubEvents.Items == nil {
		t.Fatal("unavailable sections still carry empty lists")
	}
}

func TestFleetHealthRefusesAZeroClock(t *testing.T) {
	if _, err := New(fleetHealthStore(t)).FleetHealth(time.Time{}); err == nil {
		t.Fatal("a zero evaluation time must be refused")
	}
}

func TestDoubleAgentProjectionReplacesWhitespaceOnlyPrefixWithoutRewritingSentenceSpacing(t *testing.T) {
	raw := []store.DoubleAgent{{
		MachineID: "machine-a", DisplayName: "   ", Reason: "    two agents reported at the same time",
	}}
	projected := projectFleetDoubleAgents(raw)
	if len(projected) != 1 || projected[0].DisplayName != "(unnamed machine)" ||
		projected[0].Reason != "(unnamed machine) two agents reported at the same time" {
		t.Fatalf("whitespace-only double-agent projection=%+v", projected)
	}
	if raw[0].DisplayName != "   " || raw[0].Reason != "    two agents reported at the same time" {
		t.Fatal("double-agent projection mutated Store-owned input")
	}
}

func TestFleetHealthScrubsControlAndFormatCharactersFromNamesAndText(t *testing.T) {
	name := "box\u202eevil\a"
	doubles := projectFleetDoubleAgents([]store.DoubleAgent{{
		MachineID: "machine-b", DisplayName: name, Reason: name + ": up to 2 agents",
	}})
	dead := projectFleetDeadSignals([]store.DeadSignal{{
		MachineID: "machine-b", DisplayName: name, Reason: "empty\u2066 column",
	}})
	events := projectFleetHubEvents([]store.HubEvent{{Kind: "started", Detail: "detail\u200f\x1b[31m"}})
	for label, text := range map[string]string{
		"double name": doubles[0].DisplayName, "double reason": doubles[0].Reason,
		"dead name": dead[0].DisplayName, "dead reason": dead[0].Reason, "event detail": events[0].Detail,
	} {
		for _, forbidden := range []string{"\u202e", "\a", "\u2066", "\u200f", "\x1b"} {
			if strings.Contains(text, forbidden) {
				t.Errorf("%s kept %q: %q", label, forbidden, text)
			}
		}
	}
	if doubles[0].DisplayName != "box�evil�" || doubles[0].Reason != "box�evil�: up to 2 agents" {
		t.Fatalf("double agent = %+v", doubles[0])
	}
}
