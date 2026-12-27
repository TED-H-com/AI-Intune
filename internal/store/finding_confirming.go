package store

import (
	"maps"
	"time"
)

type confirmingFinding struct {
	code  string
	since time.Time
}

type confirmingFindings map[findingIdentity]confirmingFinding

// Readers remove keys already open in their own query. The tracker may have
// committed those items before publishing its next snapshot.
func (s *Store) confirmingCandidates() confirmingFindings {
	if snapshot := s.findings.confirming.Load(); snapshot != nil {
		return maps.Clone(*snapshot)
	}
	return nil
}

func (c *FindingCounts) confirm(since time.Time) {
	c.Confirming++
	at := since.Add(findingDelay)
	if c.ConfirmingAt == nil || at.Before(*c.ConfirmingAt) {
		c.ConfirmingAt = &at
	}
}

// DashboardFindingCounts returns fleet totals, the number of items needing
// action on each device and each device's open findings with a decision in
// effect, from the same read of the open queue.
func (s *Store) DashboardFindingCounts(now time.Time, machines []MachineRow) (FindingCounts, map[string]int, FindingDecisionsByMachine, error) {
	candidates := s.confirmingCandidates()
	n, byMachine, decided, err := s.openFindingSummary(now, "", candidates)
	if err != nil {
		return FindingCounts{}, nil, nil, err
	}
	c := FindingCounts{NeedsAction: n}
	if len(candidates) > 0 {
		live := currentFindings(machines)
		for k, p := range candidates {
			if _, present := live[k]; present {
				c.confirm(p.since)
			}
		}
	}
	return c, byMachine, decided, nil
}
