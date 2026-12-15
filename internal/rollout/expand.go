package rollout

import (
	"fmt"
	"sort"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
)

// Canary phases are the shared reading of one deployment. UI, CLI, and MCP
// switch on these strings. They do not open jobs.
const (
	CanaryNoTargets     = "no_included_targets"
	CanaryNotSingular   = "not_a_single_canary"
	CanaryPending       = "canary_pending"
	CanaryStopped       = "canary_stopped"
	CanaryReadyToExpand = "ready_to_expand"
	CanaryExpanding     = "expanding"
	CanaryExpandStopped = "expand_stopped"
	CanaryFinished      = "finished"
	CanaryPromotionGate = "stable_promotion_uses_existing_gate"
)

// RollbackSentences is the honest rollback contract for a canary rollout.
// Nothing in this package rolls a fleet back. Callers show this text as-is.
var RollbackSentences = []string{
	"Previous release deploys the version this channel ran before as a new deployment, with the same preview, canary, and verification.",
	"Abandon stops opening further jobs. Devices whose jobs already succeeded keep that result.",
	"Failed means the Hub closed a reversible job as returned to the previous version. Needs manual intervention means there is no rollback evidence. Rejected means the device did not apply the job. Lease expired means the agent stopped reporting, so what is on the device is unknown.",
	"A new deployment pauses after its canary batch succeeds. Expanding it is an explicit Continue from the console, the CLI, or the MCP expand tool. Deployments created before that hold still let the Hub open the next batch on its own. Plain Continue refuses a failed batch. Skipping a failed batch is a separate, labelled action with its own preview digest and a recorded reason. MCP tools do not send that skip.",
	"Stable promotion uses the existing promotion gate: a finished canary, one full business day, and cross-failure-domain evidence. Opening the next canary batch is not that gate.",
	"A job counts as succeeded only after the Hub stores its verification evidence. When the agent reports that it finished the work, the job only moves to Verifying.",
}

// CanaryMachine is one deployment target, included or excluded.
// Opened is false until Hub has a job id for it. JobState empty means no Hub verdict yet.
// IndependentVerdict is the second producer's verdict when Hub has one. It does
// not by itself move the phase.
type CanaryMachine struct {
	MachineID          string
	DisplayName        string
	BatchNo            int
	Excluded           bool
	Opened             bool
	JobState           deploy.JobState
	IndependentVerdict string
}

// CanaryInput is the deployment facts AssessCanary needs. State is the
// deployment state (running, paused, finished) or "preview" before create.
type CanaryInput struct {
	State            string
	OpenedBatch      int
	TotalBatches     int
	BatchSize        int
	PauseAfterCanary bool
	Targets          []CanaryMachine
}

// CanaryAssessment is the operator-visible canary position.
// ExpandAllowed is true only for a one-machine first batch whose Hub job
// state is succeeded, with a later included machine still unopened, and no
// failure terminal on an opened machine. It does not mean a write was sent.
type CanaryAssessment struct {
	Phase              string   `json:"phase"`
	DeploymentState    string   `json:"deployment_state"`
	OpenedBatch        int      `json:"opened_batch"`
	TotalBatches       int      `json:"total_batches"`
	BatchSize          int      `json:"batch_size"`
	CanaryMachineID    string   `json:"canary_machine_id,omitempty"`
	CanaryDisplayName  string   `json:"canary_display_name,omitempty"`
	CanaryBatch        int      `json:"canary_batch,omitempty"`
	CanaryJobState     string   `json:"canary_job_state,omitempty"`
	CanaryIndependent  string   `json:"canary_independent,omitempty"`
	FirstBatchMachines int      `json:"first_batch_machines"`
	SingularCanary     bool     `json:"singular_canary"`
	ExpandAllowed      bool     `json:"expand_allowed"`
	Stopped            bool     `json:"stopped"`
	PromotionGate      string   `json:"promotion_gate"`
	Reason             string   `json:"reason"`
	Rollback           []string `json:"rollback"`
}

// AssessCanary reads a frozen target list. It does not sort the caller's slice.
func AssessCanary(in CanaryInput) CanaryAssessment {
	out := CanaryAssessment{
		DeploymentState: in.State,
		OpenedBatch:     in.OpenedBatch,
		TotalBatches:    in.TotalBatches,
		BatchSize:       in.BatchSize,
		PromotionGate:   CanaryPromotionGate,
		Rollback:        append([]string(nil), RollbackSentences...),
	}
	included := make([]CanaryMachine, 0, len(in.Targets))
	for _, target := range in.Targets {
		if !target.Excluded {
			included = append(included, target)
		}
	}
	if len(included) == 0 {
		out.Phase = CanaryNoTargets
		out.Reason = "No included machine. Nothing to open."
		return out
	}
	sort.Slice(included, func(i, j int) bool {
		if included[i].BatchNo != included[j].BatchNo {
			return included[i].BatchNo < included[j].BatchNo
		}
		if included[i].DisplayName != included[j].DisplayName {
			return included[i].DisplayName < included[j].DisplayName
		}
		return included[i].MachineID < included[j].MachineID
	})
	firstBatch := included[0].BatchNo
	var first []CanaryMachine
	var later []CanaryMachine
	for _, target := range included {
		if target.BatchNo == firstBatch {
			first = append(first, target)
		} else {
			later = append(later, target)
		}
	}
	out.FirstBatchMachines = len(first)
	out.CanaryBatch = firstBatch
	out.SingularCanary = len(first) == 1
	if out.SingularCanary {
		out.CanaryMachineID = first[0].MachineID
		out.CanaryDisplayName = first[0].DisplayName
		if first[0].JobState != "" {
			out.CanaryJobState = string(first[0].JobState)
		}
		out.CanaryIndependent = first[0].IndependentVerdict
	}
	if !out.SingularCanary {
		out.Phase = CanaryNotSingular
		out.Stopped = anyFailure(first)
		out.Reason = fmt.Sprintf("First included batch has %d machines. The canary rollout accepts a first batch of exactly one machine.", len(first))
		return out
	}

	canary := first[0]
	switch {
	case jobFailed(canary.JobState):
		out.Phase = CanaryStopped
		out.Stopped = true
		out.Reason = stoppedReason(canary)
	case !jobSucceeded(canary.JobState):
		out.Phase = CanaryPending
		out.Reason = pendingReason(canary)
	case anyFailure(later):
		out.Phase = CanaryExpandStopped
		out.Stopped = true
		out.Reason = "A machine after the canary has a failure terminal. Hub pauses the deployment and does not open another batch."
	case anyUnopened(later):
		out.Phase = CanaryReadyToExpand
		out.ExpandAllowed = true
		out.Reason = readyReason(in.State, in.PauseAfterCanary)
	case anyOpenNonTerminal(later):
		out.Phase = CanaryExpanding
		out.Reason = "A later batch is open. Those jobs are waiting for a Hub terminal state."
	default:
		out.Phase = CanaryFinished
		out.Reason = "Every included device succeeded. No batch is waiting."
	}
	return out
}

func jobSucceeded(state deploy.JobState) bool {
	return state == deploy.Succeeded
}

func jobFailed(state deploy.JobState) bool {
	switch state {
	case deploy.Failed, deploy.Rejected, deploy.LeaseExpired, deploy.ManualIntervention:
		return true
	default:
		return false
	}
}

func anyFailure(targets []CanaryMachine) bool {
	for _, target := range targets {
		if target.Opened && jobFailed(target.JobState) {
			return true
		}
	}
	return false
}

func anyUnopened(targets []CanaryMachine) bool {
	for _, target := range targets {
		if !target.Opened {
			return true
		}
	}
	return false
}

func anyOpenNonTerminal(targets []CanaryMachine) bool {
	for _, target := range targets {
		if target.Opened && !jobSucceeded(target.JobState) && !jobFailed(target.JobState) {
			return true
		}
	}
	return false
}

// JobStateWords is how a rollout sentence names a job state: the console's
// English label for it, so the API and the console read the same. A state
// with no label is named by its code.
func JobStateWords(state deploy.JobState) string {
	if words, ok := jobStateWords[state]; ok {
		return words
	}
	return string(state)
}

var jobStateWords = map[deploy.JobState]string{
	deploy.NotStarted:         "Not started",
	deploy.Claimed:            "Claimed",
	deploy.Running:            "Running",
	deploy.Verifying:          "Verifying",
	deploy.Succeeded:          "Succeeded",
	deploy.Failed:             "Failed",
	deploy.Rejected:           "Rejected",
	deploy.LeaseExpired:       "Lease expired",
	deploy.ManualIntervention: "Needs manual intervention",
}

func pendingReason(canary CanaryMachine) string {
	if !canary.Opened || canary.JobState == "" {
		return "The canary job is not open yet. Hub has not written a verdict."
	}
	return fmt.Sprintf("The canary job is still in progress (%s). The Hub has not marked it succeeded.", JobStateWords(canary.JobState))
}

func stoppedReason(canary CanaryMachine) string {
	switch canary.JobState {
	case deploy.Failed:
		return "The canary job failed. The Hub closed that reversible job as returned to the previous version. The next batch stays closed."
	case deploy.ManualIntervention:
		return "The canary job needs manual intervention. There is no rollback evidence for that device. The next batch stays closed."
	case deploy.Rejected:
		return "The device rejected the canary job and did not apply it. The next batch stays closed."
	case deploy.LeaseExpired:
		return "The canary job's lease expired: the agent stopped reporting, so what is on the device is unknown. The next batch stays closed."
	default:
		return fmt.Sprintf("The canary job stopped (%s). The next batch stays closed.", JobStateWords(canary.JobState))
	}
}

func readyReason(state string, pauseAfterCanary bool) string {
	switch state {
	case "running":
		if pauseAfterCanary {
			return "The canary job succeeded. A later device is still waiting. The Hub pauses the deployment after that result, and expanding it waits for an explicit Continue."
		}
		return "The canary job succeeded. A later device is still waiting. This deployment was created before the canary hold existed, so the Hub still opens the next batch on its own."
	case "paused":
		return "The canary job succeeded and the deployment is paused. A later device is still waiting. To go on, preview Continue, then run Continue from the console, the CLI, or the MCP expand tool."
	default:
		return "The canary job succeeded. A later device is still waiting."
	}
}
