package store

import (
	"errors"
	"time"
)

// JobWait says what a job created now would wait for before the device
// starts it. Every field is empty when the device would take it at once.
type JobWait struct {
	// NotReportingSince is the device's last check-in when it is past its
	// check-in deadline now, by the rule the device page uses.
	NotReportingSince *time.Time `json:"not_reporting_since,omitempty"`
	// ComplianceHold names the compliance policy withholding jobs from the
	// device; the job waits until the device complies.
	ComplianceHold *ComplianceHold `json:"compliance_hold,omitempty"`
}

// jobWait reads what a job created at now would wait for on machineID.
func (s *Store) jobWait(machineID string, now time.Time) (JobWait, error) {
	var wait JobWait
	schedule, ok, err := s.NextCheckin(machineID, now)
	if err != nil {
		return wait, err
	}
	if ok && now.After(schedule.Deadline) {
		last := schedule.Last.UTC()
		wait.NotReportingSince = &last
	}
	// A retired device has no compliance state; its preview is already blocked.
	if wait.ComplianceHold, err = s.ComplianceWithholding(machineID); err != nil && !errors.Is(err, ErrNotFound) {
		return wait, err
	}
	return wait, nil
}
