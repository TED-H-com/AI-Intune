package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func TestWriteDeploymentActionPreviewShowsTerminalFailureOutcomesOnlyInHumanOutput(t *testing.T) {
	targets := []struct {
		operator.DeploymentTerminalFailurePreview
		outcome string
	}{
		{DeploymentTerminalFailurePreview: operator.DeploymentTerminalFailurePreview{MachineID: "machine-failed", DisplayName: "failed-machine", JobID: "job-failed", JobState: deploy.Failed}, outcome: "failed"},
		{DeploymentTerminalFailurePreview: operator.DeploymentTerminalFailurePreview{MachineID: "machine-rejected", DisplayName: "rejected-machine", JobID: "job-rejected", JobState: deploy.Rejected}, outcome: "was rejected; the device was not changed"},
		{DeploymentTerminalFailurePreview: operator.DeploymentTerminalFailurePreview{MachineID: "machine-expired", DisplayName: "expired-machine", JobID: "job-expired", JobState: deploy.LeaseExpired}, outcome: "stopped reporting, so the Hub closed the job"},
		{DeploymentTerminalFailurePreview: operator.DeploymentTerminalFailurePreview{MachineID: "machine-manual", DisplayName: "manual-machine", JobID: "job-manual", JobState: deploy.ManualIntervention}, outcome: "needs manual intervention; there is no rollback evidence"},
	}
	terminalFailureTargets := make([]operator.DeploymentTerminalFailurePreview, 0, len(targets))
	for _, target := range targets {
		terminalFailureTargets = append(terminalFailureTargets, target.DeploymentTerminalFailurePreview)
	}
	preview := operator.DeploymentActionPreviewResult{
		Action: "retry",
		Deployment: operator.DeploymentSummary{
			DeploymentID: "deployment-retry", Channel: "canary",
		},
		Eligibility:            operator.DeploymentActionEligibility{Eligible: true, Outcome: "create_retry_attempt", AffectedTargets: 4},
		TerminalFailureTargets: terminalFailureTargets,
		PreviewDigest:          "digest",
	}

	var human bytes.Buffer
	if err := writeDeploymentActionPreview(&human, preview, false, "operator API"); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		for _, want := range []string{
			target.DisplayName, target.JobID, target.outcome, string(target.JobState),
		} {
			if !strings.Contains(human.String(), want) {
				t.Errorf("human preview missing %q: %s", want, human.String())
			}
		}
		if target.JobState != deploy.Failed {
			for _, line := range strings.Split(human.String(), "\n") {
				if strings.Contains(line, target.DisplayName) && strings.Contains(line, "failed") {
					t.Errorf("human preview row for %q says failed: %s", target.DisplayName, line)
				}
			}
		}
	}

	var jsonOutput bytes.Buffer
	if err := writeDeploymentActionPreview(&jsonOutput, preview, true, "operator API"); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		// The failed outcome is the job state's own word, which JSON carries.
		if target.outcome != string(target.JobState) && strings.Contains(jsonOutput.String(), target.outcome) {
			t.Errorf("JSON preview contains human outcome %q: %s", target.outcome, jsonOutput.String())
		}
	}
}

func TestWriteDeploymentActionPreviewAddsHumanImpactOnlyToHumanOutput(t *testing.T) {
	tests := []struct {
		name            string
		preview         operator.DeploymentActionPreviewResult
		wantHuman       string
		forbiddenInJSON []string
	}{
		{
			name: "eligible finish",
			preview: operator.DeploymentActionPreviewResult{
				Action:      "continue",
				Deployment:  operator.DeploymentSummary{DeploymentID: "deployment-finish", Channel: "canary"},
				Eligibility: operator.DeploymentActionEligibility{Eligible: true, Outcome: "finish"},
			},
			wantHuman:       "Action on confirmation: \"Every batch is open and the last one succeeded; confirming closes the deployment as finished.\"",
			forbiddenInJSON: []string{"Action on confirmation", "所有批次都已開完"},
		},
		{
			name: "ineligible blockers",
			preview: operator.DeploymentActionPreviewResult{
				Action:     "continue",
				Deployment: operator.DeploymentSummary{DeploymentID: "deployment-blocked", Channel: "canary"},
				Eligibility: operator.DeploymentActionEligibility{
					Eligible: false,
					Blockers: []string{"material_unavailable", "nonterminal_jobs"},
				},
			},
			wantHuman:       "Currently not executable: \"The Hub cannot check the original deployment material again; Some jobs have not ended\"",
			forbiddenInJSON: []string{"Currently not executable", "The Hub cannot check the original deployment material again", "Some jobs have not ended"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var human bytes.Buffer
			if err := writeDeploymentActionPreview(&human, tt.preview, false, "operator API"); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(human.String(), tt.wantHuman) {
				t.Fatalf("human preview 缺少 %q: %s", tt.wantHuman, human.String())
			}

			var jsonOutput bytes.Buffer
			if err := writeDeploymentActionPreview(&jsonOutput, tt.preview, true, "operator API"); err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range tt.forbiddenInJSON {
				if strings.Contains(jsonOutput.String(), forbidden) {
					t.Fatalf("JSON preview 含有人話 %q: %s", forbidden, jsonOutput.String())
				}
			}
		})
	}
}
