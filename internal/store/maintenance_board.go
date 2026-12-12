package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/maintenance"
)

// diskCleanBoardLimit is how many of the newest rollouts the board lists.
const diskCleanBoardLimit = 50

// DiskCleanBoard is what an operator reads before a disk-clean write: each
// scope's newest revision with the machines it may target, and the newest
// rollouts. It is read in one snapshot and writes nothing.
type DiskCleanBoard struct {
	Revisions []DiskCleanRevisionView
	Rollouts  []DiskCleanRolloutView
}

// DiskCleanRevisionView is one scope's newest published revision. Targets are
// the machines a dry run or canary of it may name: the scope machine, or every
// active machine in the scope channel.
type DiskCleanRevisionView struct {
	ScopeType     string
	ScopeID       string
	Revision      int64
	ConfigDigest  string
	PublishedBy   string
	PublishedAt   time.Time
	Profile       maintenance.Profile
	Targets       []DiskCleanTargetView
	OpenRolloutID string
}

// DiskCleanTargetView is one machine a revision may target. DryRunPassed is
// the canary precondition: a succeeded dry run of this revision whose summary
// digest matches.
type DiskCleanTargetView struct {
	MachineID    string
	DisplayName  string
	DryRunPassed bool
}

// DiskCleanRolloutView is one rollout in the state the next reconcile would
// give it, so the board and the control previews agree on what an operator
// may do. OpenedBatch is 1 while only the canary has a job and 2 once every
// target has one.
type DiskCleanRolloutView struct {
	RolloutID       string
	ScopeType       string
	ScopeID         string
	Revision        int64
	State           string
	OpenedBatch     int
	CanaryMachineID string
	Targets         int
	RunningJobs     int
	UpdatedAt       time.Time
}

// CanContinue is the continue precondition: the canary succeeded and nothing
// else is open yet.
func (v DiskCleanRolloutView) CanContinue() bool {
	return v.State == diskCleanStatePaused && v.OpenedBatch == 1
}

// CanAbandon is the abandon precondition: the rollout is not over and none of
// its jobs is still running.
func (v DiskCleanRolloutView) CanAbandon() bool {
	return v.State != diskCleanStateFinished && v.State != diskCleanStateAbandoned && v.RunningJobs == 0
}

// DiskCleanBoard reads the board.
func (s *Store) DiskCleanBoard() (DiskCleanBoard, error) {
	tx, err := s.rdb.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return DiskCleanBoard{}, fmt.Errorf("store: begin disk-clean board: %w", err)
	}
	defer tx.Rollback()
	revisions, err := diskCleanBoardRevisions(tx)
	if err != nil {
		return DiskCleanBoard{}, err
	}
	rollouts, err := diskCleanBoardRollouts(tx)
	if err != nil {
		return DiskCleanBoard{}, err
	}
	return DiskCleanBoard{Revisions: revisions, Rollouts: rollouts}, nil
}

func diskCleanBoardRevisions(tx *sql.Tx) ([]DiskCleanRevisionView, error) {
	rows, err := tx.Query(`
SELECT d.desired_id, d.scope_type, d.scope_id, d.revision, d.spec, d.created_by, d.created_at
  FROM desired_state d
 WHERE d.resource_kind=? AND d.resource_id=?
   AND d.revision=(SELECT MAX(x.revision) FROM desired_state x
                    WHERE x.resource_kind=d.resource_kind AND x.resource_id=d.resource_id
                      AND x.scope_type=d.scope_type AND x.scope_id=d.scope_id)
 ORDER BY d.scope_type, d.scope_id`, maintenance.ResourceKind, maintenance.ResourceID)
	if err != nil {
		return nil, fmt.Errorf("store: list disk-clean revisions: %w", err)
	}
	type revisionRow struct {
		view      DiskCleanRevisionView
		desiredID string
	}
	var found []revisionRow
	for rows.Next() {
		var row revisionRow
		var raw, at string
		if err := rows.Scan(&row.desiredID, &row.view.ScopeType, &row.view.ScopeID, &row.view.Revision,
			&raw, &row.view.PublishedBy, &at); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: scan disk-clean revision: %w", err)
		}
		spec, err := maintenance.ParseSpec([]byte(raw))
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: stored disk-clean spec is unreadable: %w", err)
		}
		row.view.ConfigDigest, row.view.Profile, row.view.PublishedAt = spec.ConfigDigest, spec.Profile, parseTime(at)
		found = append(found, row)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	out := make([]DiskCleanRevisionView, 0, len(found))
	for _, row := range found {
		view := row.view
		targets, err := diskCleanBoardTargets(tx, view.ScopeType, view.ScopeID)
		if err != nil {
			return nil, err
		}
		for i := range targets {
			err := dryRunEvidenceTx(tx, targets[i].MachineID, row.desiredID, view.ConfigDigest)
			if _, refused := asOperator(err); err != nil && !refused {
				return nil, err
			}
			targets[i].DryRunPassed = err == nil
		}
		view.Targets = targets
		if view.OpenRolloutID, err = openDiskCleanRolloutTx(tx, row.desiredID); err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

func diskCleanBoardTargets(tx *sql.Tx, scopeType, scopeID string) ([]DiskCleanTargetView, error) {
	column := "channel"
	if scopeType == "machine" {
		column = "machine_id"
	}
	rows, err := tx.Query(`SELECT machine_id, display_name FROM machine_registry
	 WHERE `+column+`=? AND retired_at IS NULL ORDER BY display_name, machine_id`, scopeID)
	if err != nil {
		return nil, fmt.Errorf("store: list disk-clean targets: %w", err)
	}
	defer rows.Close()
	out := []DiskCleanTargetView{}
	for rows.Next() {
		var target DiskCleanTargetView
		if err := rows.Scan(&target.MachineID, &target.DisplayName); err != nil {
			return nil, fmt.Errorf("store: scan disk-clean target: %w", err)
		}
		out = append(out, target)
	}
	return out, rows.Err()
}

func diskCleanBoardRollouts(tx *sql.Tx) ([]DiskCleanRolloutView, error) {
	rows, err := tx.Query(`
SELECT r.rollout_id, r.scope_type, r.scope_id, r.revision, r.state, r.opened_batch, r.canary_machine_id, r.updated_at,
       (SELECT COUNT(*) FROM maintenance_rollout_targets t WHERE t.rollout_id=r.rollout_id)
  FROM maintenance_rollouts r
 ORDER BY r.updated_at DESC, r.rollout_id
 LIMIT ?`, diskCleanBoardLimit)
	if err != nil {
		return nil, fmt.Errorf("store: list disk-clean rollouts: %w", err)
	}
	var out []DiskCleanRolloutView
	for rows.Next() {
		var view DiskCleanRolloutView
		var at string
		if err := rows.Scan(&view.RolloutID, &view.ScopeType, &view.ScopeID, &view.Revision, &view.State,
			&view.OpenedBatch, &view.CanaryMachineID, &at, &view.Targets); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: scan disk-clean rollout: %w", err)
		}
		view.UpdatedAt = parseTime(at)
		out = append(out, view)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range out {
		next := ""
		switch out[i].State {
		case diskCleanStateCanary:
			next, err = diskCleanBatchVerdict(tx, out[i].RolloutID, 1)
		case diskCleanStateExpanding:
			next, err = diskCleanExpandingVerdict(tx, out[i].RolloutID)
		}
		if err != nil {
			return nil, err
		}
		if next != "" {
			out[i].State = next
		}
		if out[i].RunningJobs, err = diskCleanNonterminalCount(tx, out[i].RolloutID); err != nil {
			return nil, err
		}
	}
	return out, nil
}
