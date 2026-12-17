package store

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
)

// A deployment the driver paused writes no boundary row both when its canary
// batch succeeded and it waits for Continue, and when a job in the opened
// batch failed. The update report tells a person which of the two holds the
// next device, so the read has to carry what separates them.
func TestLatestMachineDeploymentsSeparatesCanaryHoldFromFailedBatch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		canaryJob  deploy.JobState
		wantStuck  int
		consequent string
	}{
		{"canary batch succeeded", deploy.Succeeded, 0,
			"the report would tell a person a job failed when the deployment only waits for Continue"},
		{"canary batch failed", deploy.Failed, 1,
			"the report would tell a person to press Continue on a deployment whose canary job failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := rolloutStore(t)
			digest := strings.Repeat("6", 64)
			targets := make([]NewDeploymentTarget, 0, 2)
			for batch := 1; batch <= 2; batch++ {
				id := fmt.Sprintf("machine-%d", batch)
				addRolloutMachine(t, s, id, id, true)
				targets = append(targets, NewDeploymentTarget{MachineID: id, BatchNo: batch})
			}
			d, jobs, err := s.CreateDeployment(NewDeployment{
				Channel: "canary", ResourceKind: "openclaw", ResourceID: "openclaw",
				Spec:      `{"kind":"openclaw","version":"2026.9.2","artifact":{"sha256":"` + digest + `"}}`,
				BatchSize: 1, PauseAfterCanary: true, CreatedBy: "update-report", Targets: targets,
				Job: NewJob{ArtifactDigest: "sha256:" + digest, ExecutionTimeout: 600},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs) != 1 {
				t.Fatalf("the fixture opened %d jobs, want only the canary batch's one", len(jobs))
			}
			setRolloutJobTerminal(t, s, jobs[0], tc.canaryJob)
			if changed, err := s.SetDeploymentState(d.DeploymentID, DeploymentRunning, DeploymentPaused, time.Now().UTC()); err != nil || !changed {
				t.Fatalf("the fixture did not pause the deployment: changed=%v err=%v", changed, err)
			}

			rows, err := s.LatestMachineDeployments("openclaw", "openclaw")
			if err != nil {
				t.Fatal(err)
			}
			waiting, ok := rows["machine-2"]
			if !ok {
				t.Fatalf("machine-2 is missing from %+v", rows)
			}
			if waiting.JobID != "" || waiting.PauseKind != "" || waiting.State != DeploymentPaused {
				t.Fatalf("machine-2 should wait in a paused deployment with no job and no boundary row, got %+v", waiting)
			}
			if waiting.OpenedBatch != 1 || !waiting.PauseAfterCanary || waiting.StuckJobs != tc.wantStuck {
				t.Errorf("machine-2 reads opened batch %d, pause after canary %v, stuck jobs %d; want 1, true, %d: %s",
					waiting.OpenedBatch, waiting.PauseAfterCanary, waiting.StuckJobs, tc.wantStuck, tc.consequent)
			}
		})
	}
}

// A Stable deployment that skipped the Canary wait reads as expedited on
// every device it planned, and the canary it skipped from does not. Without
// it the update report could not show the badge the deployment page shows.
func TestLatestMachineDeploymentsMarksAnExpeditedDeployment(t *testing.T) {
	s := rolloutStore(t)
	n, now := expediteFixture(t, s, true)
	canary, err := s.LatestMachineDeployments("openclaw", "openclaw")
	if err != nil {
		t.Fatal(err)
	}
	if got := canary["cnode"]; got.DeploymentID == "" || got.Channel != "canary" || got.Expedited {
		t.Fatalf("before the expedite cnode reads %+v; want its canary deployment, not expedited, "+
			"or the report badges a deployment that waited", got)
	}
	req := expediteRequest("update-report-expedite", "Security fix the vendor asked us to ship today")
	result, err := s.ApplyOperatorDeploymentExpedite(req, preparedExpedite(n))
	if err != nil {
		t.Fatal(err)
	}
	s.nowFn = func() time.Time { return now }

	rows, err := s.LatestMachineDeployments("openclaw", "openclaw")
	if err != nil {
		t.Fatal(err)
	}
	if got := rows["cnode"]; got.DeploymentID != result.Deployment.DeploymentID || got.Channel != "stable" || !got.Expedited {
		t.Errorf("after the expedite cnode reads %+v; want Stable deployment %s marked expedited, "+
			"or the report hides that the wait was skipped", got, result.Deployment.DeploymentID)
	}
}
