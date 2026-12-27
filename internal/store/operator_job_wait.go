package store

import "time"

// JobWait says what a job created now would wait for before the device
// starts it. Every field is empty when the device would take it at once.
type JobWait struct {
	// NotReportingSince is the device's last check-in when it is past its
	// check-in deadline now, by the rule the device page uses.
	NotReportingSince *time.Time `json:"not_reporting_since,omitempty"`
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
	return wait, nil
}
