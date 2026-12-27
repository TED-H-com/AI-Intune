package store

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

func TestUnreachableBetween(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 9, 12, 16, 0, 0, 0, time.UTC)
	since := now.Add(-time.Hour)
	both := since.Add(2 * time.Minute)
	const a, b = "sample-host-1", "sample-host-2"
	mustUpsertChangeMachine(t, s, a, since)
	mustUpsertChangeMachine(t, s, b, since)
	before, between := since.Add(-time.Minute), now.Add(-time.Minute)
	for _, received := range []time.Time{before, both, between, now.Add(time.Second)} {
		checkin := model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: received.Add(-time.Second)}
		if err := s.RecordCheckin(a, checkin, received); err != nil {
			t.Fatal(err)
		}
	}
	for _, span := range []struct {
		id    string
		state state.State
		at    time.Time
	}{
		{a, state.Unreachable, since},
		{a, state.Online, since.Add(time.Minute)},
		{a, state.Unreachable, both},
		{a, state.Degraded, both.Add(time.Minute)},
		{a, state.Unreachable, now},
		{b, state.Unreachable, both},
		{b, state.Online, both.Add(time.Minute)},
		{b, state.Unreachable, now.Add(time.Second)},
	} {
		if err := s.RecordStateTransition(span.id, span.state, "test transition", span.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RetireMachine(b, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	got, err := s.UnreachableBetween(since, now)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]Outage{
		a: {{EnteredAt: both, LastCheckin: before}, {EnteredAt: now, LastCheckin: between}},
		b: {{EnteredAt: both}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("outages = %v, want %v", got, want)
	}
	empty, err := s.UnreachableBetween(now, now)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty window: got %v, err %v", empty, err)
	}
}

func TestUnreachableBetweenPlan(t *testing.T) {
	s := newTestStore(t)
	var sql string
	var args []any
	var statements int
	if err := s.TraceSQL(func(q string, a []any, _ time.Duration) {
		statements++
		sql, args = q, a
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 12, 16, 0, 0, 0, time.UTC)
	if _, err := s.UnreachableBetween(now.Add(-time.Hour), now); err != nil {
		t.Fatal(err)
	}
	if statements != 1 {
		t.Fatalf("outage read issued %d statements, want 1", statements)
	}
	plan := explainChangeReadPlan(t, s, sql, args...)
	const want = "SEARCH h USING INDEX ix_state_change_read (entered_at>? AND entered_at<?); " +
		"CORRELATED SCALAR SUBQUERY 1; SEARCH c USING COVERING INDEX ix_checkin_recent (machine_id=? AND received_at<?)"
	if plan != want {
		t.Fatalf("want one indexed time range and a check-in seek per outage, got %s", plan)
	}
}

func TestUnreachableBetweenRejectsPartialRead(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 9, 12, 16, 0, 0, 0, time.UTC)
	for _, id := range []string{"sample-host-1", "sample-host-2"} {
		mustUpsertChangeMachine(t, s, id, now)
		if err := s.RecordStateTransition(id, state.Unreachable, "missed check-in", now); err != nil {
			t.Fatal(err)
		}
	}
	cutRowsShort(t, s, &s.rdb, "FROM machine_state_history", 1)
	got, err := s.UnreachableBetween(now.Add(-time.Hour), now)
	if !errors.Is(err, errRowsCutShort) || got != nil {
		t.Fatalf("interrupted read returned %v, %v; want no outages and the read error", got, err)
	}
}
