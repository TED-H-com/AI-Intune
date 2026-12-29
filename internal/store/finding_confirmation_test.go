package store

import (
	"testing"
	"time"
)

func TestFindingDecisionStates(t *testing.T) {
	s, _, r := decisionFixture(t)
	decideFinding(t, s, r, "sample-decision")
	check := func(status string) {
		t.Helper()
		items, err := s.FindingDecisionStates([]int64{99, 1})
		if err != nil || len(items) != 2 || items[0].ItemID != 99 || items[0].Status != "unavailable" ||
			items[1].ItemID != 1 || items[1].Status != status || (items[1].Decision != nil) != (status == "quiet") {
			t.Fatalf("expected unavailable and %s, got %+v, %v", status, items, err)
		}
	}
	check("quiet")
	now := s.Now()
	s.nowFn = func() time.Time { return *r.Until }
	check("needs-action")
	s.nowFn = func() time.Time { return now }
	findingExec(t, s, "UPDATE finding_items SET severity=severity+1")
	check("needs-action")
	findingExec(t, s, "UPDATE finding_items SET severity=severity-1,resolved_at=?,resolution='cleared'", fmtTime(now))
	check("resolved")
}
