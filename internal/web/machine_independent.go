package web

import (
	"log"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// machineIndependentRow is one of the device's recent jobs that a verifier in
// another failure domain has reported on or been asked to check. It is read
// from the job evidence contract, the same one GET
// /v1/operator/jobs/{id}/evidence and `clawctl-hub job evidence` use, so the
// machine page states nothing the job page would not.
type machineIndependentRow struct {
	JobID         string
	Verdict       string
	Total         int
	LiveProducers int
	Assignments   []operator.JobIndependentAssignment
	// Unreadable means the Hub could not read this job's evidence, for
	// example a verification row an older Hub wrote without provenance. The
	// row says so and the log names the reason, instead of one job taking the
	// whole device page down.
	Unreadable bool
}

// machineIndependentRows reads the independent section of each job the
// machine page already lists. A job nobody reported on and nobody was asked
// to check is left out, so an empty result with jobs listed means no verifier
// is involved with any of them.
func (s *Server) machineIndependentRows(jobs []operator.JobSummary, now time.Time) []machineIndependentRow {
	rows := make([]machineIndependentRow, 0, len(jobs))
	for _, job := range jobs {
		// Limit 1 keeps the per-job pages small; the verdict, row count, live
		// producers and assignments cover every row whatever the limit.
		evidence, err := s.operator.JobEvidence(operator.JobEvidenceRequest{JobID: job.JobID, Limit: 1}, now)
		if err != nil {
			log.Printf("machine page: could not read the evidence of job %s: %v", job.JobID, err)
			rows = append(rows, machineIndependentRow{JobID: job.JobID, Unreadable: true})
			continue
		}
		independent := evidence.Independent
		if independent == nil || (independent.Total == 0 && len(independent.Assignments) == 0) {
			continue
		}
		rows = append(rows, machineIndependentRow{
			JobID: job.JobID, Verdict: independent.Verdict, Total: independent.Total,
			LiveProducers: independent.LiveProducers, Assignments: independent.Assignments,
		})
	}
	return rows
}
