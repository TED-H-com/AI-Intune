package store

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

// MachineLastDeployment is one machine's place in the newest deployment of a
// resource that planned it, included or excluded. Pause* come from the
// deployment's boundary pause row when the driver or a person wrote one.
//
// A deployment the driver paused writes no boundary row in two cases: a job
// in the opened batch failed, or the canary batch succeeded and the
// deployment waits for a person to continue it. OpenedBatch, StuckJobs and
// PauseAfterCanary tell the two apart.
type MachineLastDeployment struct {
	MachineID      string
	DeploymentID   string
	Channel        string
	State          string
	CreatedAt      time.Time
	BatchNo        int
	JobID          string
	JobState       deploy.JobState
	ExcludedReason string
	PauseKind      string
	PauseReason    string
	// OpenedBatch is the highest batch with a job; 0 before any opened.
	OpenedBatch int
	// StuckJobs counts the opened batch's jobs that ended failed, rejected,
	// lease expired or needing manual intervention: the states that make the
	// driver pause.
	StuckJobs        int
	PauseAfterCanary bool
	// Expedited is true when a person let this Stable deployment skip the
	// Canary wait.
	Expedited bool
}

// LatestMachineDeployments returns, for every machine any deployment of the
// resource planned, the newest such deployment and the machine's target row
// in it. A machine no deployment of the resource ever planned is absent.
func (s *Store) LatestMachineDeployments(resourceKind, resourceID string) (map[string]MachineLastDeployment, error) {
	rows, err := s.rdb.Query(`
WITH opened AS (
  SELECT deployment_id, MAX(batch_no) AS batch_no
    FROM deployment_targets WHERE job_id IS NOT NULL GROUP BY deployment_id),
stuck AS (
  SELECT t.deployment_id, COUNT(*) AS jobs
    FROM deployment_targets t
    JOIN opened o ON o.deployment_id = t.deployment_id AND o.batch_no = t.batch_no
    JOIN jobs j ON j.job_id = t.job_id
   WHERE j.state IN (?,?,?,?)
   GROUP BY t.deployment_id)
SELECT machine_id, deployment_id, channel, state, created_at, batch_no, job_id, excluded_reason, job_state, pause_kind, pause_reason,
       opened_batch, stuck_jobs, pause_after_canary, expedited
  FROM (
   SELECT t.machine_id, d.deployment_id, d.channel, d.state, d.created_at, t.batch_no, t.job_id, t.excluded_reason,
          j.state AS job_state, bp.kind AS pause_kind, bp.reason AS pause_reason,
          COALESCE(o.batch_no, 0) AS opened_batch, COALESCE(sj.jobs, 0) AS stuck_jobs, d.pause_after_canary,
          EXISTS (SELECT 1 FROM deployment_expedites e WHERE e.deployment_id = d.deployment_id) AS expedited,
          ROW_NUMBER() OVER (PARTITION BY t.machine_id ORDER BY d.created_at DESC, d.deployment_id DESC) AS newest
     FROM deployment_targets t
     JOIN deployments d ON d.deployment_id = t.deployment_id
     LEFT JOIN jobs j ON j.job_id = t.job_id
     LEFT JOIN deployment_boundary_pauses bp ON bp.deployment_id = d.deployment_id
     LEFT JOIN opened o ON o.deployment_id = d.deployment_id
     LEFT JOIN stuck sj ON sj.deployment_id = d.deployment_id
    WHERE d.resource_kind = ? AND d.resource_id = ?)
 WHERE newest = 1`, deploy.Failed, deploy.ManualIntervention, deploy.LeaseExpired, deploy.Rejected, resourceKind, resourceID)
	if err != nil {
		return nil, fmt.Errorf("store: latest machine deployments: %w", err)
	}
	defer rows.Close()
	out := map[string]MachineLastDeployment{}
	for rows.Next() {
		var row MachineLastDeployment
		var created string
		var jobID, excluded, jobState, pauseKind, pauseReason sql.NullString
		var pauseAfterCanary, expedited int
		if err := rows.Scan(&row.MachineID, &row.DeploymentID, &row.Channel, &row.State, &created, &row.BatchNo,
			&jobID, &excluded, &jobState, &pauseKind, &pauseReason, &row.OpenedBatch, &row.StuckJobs, &pauseAfterCanary,
			&expedited); err != nil {
			return nil, fmt.Errorf("store: scan latest machine deployment: %w", err)
		}
		row.CreatedAt = parseTime(created)
		row.JobID, row.ExcludedReason, row.JobState = jobID.String, excluded.String, deploy.JobState(jobState.String)
		row.PauseKind, row.PauseReason = pauseKind.String, pauseReason.String
		row.PauseAfterCanary = pauseAfterCanary != 0
		row.Expedited = expedited != 0
		out[row.MachineID] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: latest machine deployments: %w", err)
	}
	return out, nil
}

// MonitorOnlyMachines lists every machine whose execution policy is not
// managed: the Agent there takes no work from the Hub, so no deployment
// reaches it.
func (s *Store) MonitorOnlyMachines() (map[string]bool, error) {
	rows, err := s.rdb.Query(`SELECT machine_id FROM machine_registry WHERE execution_policy <> ?`, model.ExecutionManaged)
	if err != nil {
		return nil, fmt.Errorf("store: monitor-only machines: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: scan monitor-only machine: %w", err)
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: monitor-only machines: %w", err)
	}
	return out, nil
}
