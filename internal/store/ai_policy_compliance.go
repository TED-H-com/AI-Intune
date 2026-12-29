package store

import (
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/compliance"
)

func (s *Store) machineAIPolicyFact(machineID string, now time.Time) (compliance.AIPolicyFact, error) {
	var m aiMachine
	if err := m.scan(s.rdb.QueryRow(aiMachineQuery+"m.machine_id=?", machineID)); err != nil {
		return compliance.AIPolicyFact{}, fmt.Errorf("store: ai policy compliance facts: %w", err)
	}
	e := m.effectiveRole()
	rc := m.receipts(e)
	fact := compliance.AIPolicyFact{
		Role:           e.Role,
		Delivered:      rc.Delivered.State,
		DeliveredError: rc.Delivered.Error,
		Applied:        rc.Applied.State,
		AppliedError:   rc.Applied.Error,
		Checked:        rc.Checked.State,
		InEffect:       rc.InEffect,
		Issued:         m.latest.Revision > 0 && !m.outdated(e),
	}
	if fact.Issued {
		fact.IssueAge = max(0, now.Sub(parseTime(m.latest.IssuedAt)))
	}
	_, reported, answered, ok, err := latestCheckinSettings(s.rdb, machineID, now)
	if err != nil || !ok {
		return fact, err
	}
	intervals, err := effectiveMachineIntervals(s.rdb, machineID, reported, answered)
	if err != nil {
		return compliance.AIPolicyFact{}, err
	}
	fact.CheckinInterval = intervals.checkin
	fact.ObservationInterval = intervals.observation
	return fact, nil
}
