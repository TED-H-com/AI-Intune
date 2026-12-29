package store

import (
	"reflect"
	"testing"
	"time"
)

func checkConfirming(t *testing.T, c FindingCounts, want int, since time.Time) {
	t.Helper()
	if c.Confirming != want || (want == 0) != (c.ConfirmingAt == nil) || want > 0 && !c.ConfirmingAt.Equal(since.Add(findingDelay)) {
		t.Fatalf("confirming=%d at %v, want %d from %v", c.Confirming, c.ConfirmingAt, want, since)
	}
}

func TestFindingConfirmingScope(t *testing.T) {
	s, id, start := findingFixture(t)
	second := start.Add(time.Minute)
	findingTick(t, s, start)
	other := mustEnroll(t, s, "sample-host-2", start)
	// A low disk check-in without an observation gives two more findings.
	diskTick(t, s, other, second, 5)
	s = reopenFindingStore(t, s)
	now := start.Add(2 * time.Minute)
	findingTick(t, s, now)
	for _, tc := range []struct {
		machine, code string
		n             int
		since         time.Time
	}{
		{"", "", 3, start},
		{id, "", 1, start},
		{"sample-host-2", "", 2, second},
		{other, "disk.space", 1, second},
		{id, "disk.space", 0, time.Time{}},
	} {
		items, c, more, err := s.ListFindings(now, FindingFilter{Machine: tc.machine, Code: tc.code, Status: "resolved", BeforeID: 1})
		if err != nil || more || len(items) != 0 {
			t.Fatal(len(items), more, err)
		}
		checkConfirming(t, c.FindingCounts, tc.n, tc.since)
		checkConfirming(t, c.Fleet, 3, start)
		if tc.code == "" {
			_, totals, err := s.AttentionItems(now, tc.machine)
			if err != nil {
				t.Fatal(err)
			}
			checkConfirming(t, totals, tc.n, tc.since)
		}
	}
}

func TestFindingConfirmingCurrentRead(t *testing.T) {
	s, id, at := findingFixture(t)
	observeAt(t, s, id, at)
	diskTick(t, s, id, at, 10)
	check := func(want, open int) {
		t.Helper()
		_, c, _, err := s.ListFindings(s.Now(), FindingFilter{})
		if err != nil || c.NeedsAction != open {
			t.Fatal(c, err)
		}
		checkConfirming(t, c.FindingCounts, want, at)
		checkConfirming(t, c.Fleet, want, at)
		ov, err := s.Overview(s.Now())
		if err != nil {
			t.Fatal(err)
		}
		dashboard, byMachine, _, err := s.DashboardFindingCounts(s.Now(), ov.Machines)
		if err != nil || dashboard.NeedsAction != open || byMachine[id] != open {
			t.Fatal(dashboard, byMachine, err)
		}
		checkConfirming(t, dashboard, want, at)
	}
	check(1, 0)
	next := at.Add(time.Minute)
	s.nowFn = func() time.Time { return next }
	if err := s.RecordCheckin(id, healthyCheckin(next), next); err != nil {
		t.Fatal(err)
	}
	check(0, 0)
	diskTick(t, s, id, at.Add(2*time.Minute), 10)
	// Model the window after the item commits and before snapshot publication.
	findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 SELECT machine_id,finding_key,'disk',code,'',since,severity,? FROM finding_pending`, fmtTime(at.Add(findingDelay)))
	check(0, 1)
}

func TestFindingConfirmingDecision(t *testing.T) {
	s, id, at := findingFixture(t)
	observeAt(t, s, id, at)
	tick := func(min int, free int64) {
		t.Helper()
		diskTick(t, s, id, at.Add(time.Duration(min)*time.Minute), free)
	}
	tick(0, 10)
	tick(5, 10)
	seedFindingDecision(t, s, "disk.space", s.Now())
	tick(6, 50)
	tick(11, 50)
	tick(12, 10)
	_, c, err := s.AttentionItems(s.Now(), "")
	if err != nil || c.Resolved != 1 {
		t.Fatal(c, err)
	}
	checkConfirming(t, c, 0, time.Time{})
	tick(13, 5)
	_, c, err = s.AttentionItems(s.Now(), "")
	if err != nil {
		t.Fatal(err)
	}
	checkConfirming(t, c, 1, at.Add(12*time.Minute))
}

func TestDashboardFindingCountsByMachine(t *testing.T) {
	s, first, request := decisionFixture(t)
	second := mustEnroll(t, s, "sample-host-2", s.Now())
	for _, id := range []string{first, second} {
		findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 SELECT ?,'disk|disk.space|','disk','disk.space','',first_seen_at,2,changed_at FROM finding_items WHERE item_id=1`, id)
	}
	const decidedKey = "reachability|reachability.never-reported|"
	check := func(now time.Time, a, b int, decided FindingDecisionsByMachine) {
		t.Helper()
		ov, err := s.Overview(now)
		if err != nil {
			t.Fatal(err)
		}
		counts, devices, got, err := s.DashboardFindingCounts(now, ov.Machines)
		if err != nil || counts.NeedsAction != a+b || devices[first] != a || devices[second] != b {
			t.Fatalf("total %d, by device %v, want %d and %d: %v", counts.NeedsAction, devices, a, b, err)
		}
		if !reflect.DeepEqual(got, decided) {
			t.Fatalf("decided %+v, want %+v", got, decided)
		}
	}
	check(s.Now(), 2, 1, FindingDecisionsByMachine{})
	decideFinding(t, s, request, "sample-decision")
	decidedAt := s.Now().UTC().Truncate(time.Second)
	acknowledged := FindingDecisionsByMachine{first: {decidedKey: {
		Decision: "acknowledged", Actor: "operator", ActorName: "operator", DecidedAt: decidedAt, Until: request.Until.UTC().Truncate(time.Second),
	}}}
	check(s.Now(), 1, 1, acknowledged)
	// The deadline ends the decision.
	check(*request.Until, 2, 1, FindingDecisionsByMachine{})
	// A worse finding ends it too.
	findingExec(t, s, "UPDATE finding_items SET severity=4 WHERE item_id=1")
	check(s.Now(), 2, 1, FindingDecisionsByMachine{})
	findingExec(t, s, "UPDATE finding_items SET severity=3 WHERE item_id=1")
	check(s.Now(), 1, 1, acknowledged)
	if err := s.RetireMachine(second, s.Now()); err != nil {
		t.Fatal(err)
	}
	check(s.Now(), 1, 0, acknowledged)
	if err := s.RetireMachine(first, s.Now()); err != nil {
		t.Fatal(err)
	}
	check(s.Now(), 0, 0, FindingDecisionsByMachine{})
}
