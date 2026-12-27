package store

import (
	"database/sql"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
)

type operatorChannelState struct {
	displayName string
	channel     string
	revision    int64
	retiredAt   string
	blocker     string
	activeJobs  int64
}

// A nil target asks about changing the channel to a different value.
func readOperatorChannel(q queryRower, machineID string, target *string) (operatorChannelState, error) {
	var state operatorChannelState
	var retired sql.NullString
	var observed bool
	err := q.QueryRow(`SELECT display_name,COALESCE(channel,''),channel_revision,retired_at,
	 EXISTS(SELECT 1 FROM observed_state WHERE machine_id=m.machine_id),
	 (SELECT COUNT(*) FROM jobs WHERE machine_id=m.machine_id AND state NOT IN (?,?,?,?,?))
	 FROM machine_registry m WHERE machine_id=?`,
		deploy.Succeeded, deploy.Failed, deploy.Rejected, deploy.LeaseExpired, deploy.ManualIntervention, machineID).
		Scan(&state.displayName, &state.channel, &state.revision, &retired, &observed, &state.activeJobs)
	if err != nil {
		return operatorChannelState{}, err
	}
	switch {
	case retired.Valid:
		state.blocker = OperatorCodeMachineRetired
		state.retiredAt = retired.String
	case !observed:
		state.blocker = OperatorCodeNeverObserved
	case state.activeJobs > 0 && (target == nil || *target != state.channel):
		state.blocker = OperatorCodeMachineActiveJob
	}
	return state, nil
}

// OperatorChannelBlocker returns the refusal code for a channel change and the unfinished job count.
func (s *Store) OperatorChannelBlocker(machineID string) (string, int64, error) {
	state, err := readOperatorChannel(s.rdb, machineID, nil)
	return state.blocker, state.activeJobs, err
}
