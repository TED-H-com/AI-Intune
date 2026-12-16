package web

import (
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func init() {
	// Job states reach templates both typed and as the plain string a rollout
	// assessment carries; both name the same stored state.
	funcs["jobStateText"] = func(state any) displayText {
		switch v := state.(type) {
		case deploy.JobState:
			return jobStateText(v)
		case string:
			return jobStateText(deploy.JobState(v))
		}
		return verbatimText("")
	}
	funcs["jobCountText"] = jobCountText
	funcs["deploymentStateText"] = deploymentStateText
	funcs["jobLeaseText"] = jobLeaseText
	funcs["jobPhaseLabelID"] = func(phase operator.JobEventPhase) string { return jobPhaseLabelIDs[phase] }
	funcs["assignmentStateText"] = assignmentStateText
	funcs["independentVerdictText"] = independentVerdictText
	funcs["jobIsDiagnosticNoop"] = jobIsDiagnosticNoop
	funcs["jobIsCollectDiagnostics"] = jobIsCollectDiagnostics
}

// diagnosticNoopDigest is the digest a diagnostic job pins. Its spec names no
// artifact, so the job carries the digest of the spec bytes themselves.
var diagnosticNoopDigest = model.SpecDigest([]byte(store.OperatorDiagnosticNoopSpec))

// jobIsDiagnosticNoop reports a diagnostic job. It is filed under the OpenClaw
// resource only to take a revision number; it installs and changes nothing.
func jobIsDiagnosticNoop(job operator.JobSummary) bool {
	return job.ResourceKind == store.OperatorDiagnosticNoopResourceKind &&
		job.ResourceID == store.OperatorDiagnosticNoopResourceID &&
		job.ArtifactDigest != nil && *job.ArtifactDigest == diagnosticNoopDigest
}

// jobIsCollectDiagnostics reports a collect diagnostics job, whose page
// links to the bundle it sent. Only that fixed action files work under this
// resource; the bundle page itself checks the spec and digest again.
func jobIsCollectDiagnostics(job operator.JobSummary) bool {
	return job.ResourceKind == model.CollectDiagnosticsResourceKind &&
		job.ResourceID == model.CollectDiagnosticsResourceID
}

// jobStateLabelIDs names the catalog label of every job state. The state
// itself is the stored and exported code; the label is for display only.
var jobStateLabelIDs = map[deploy.JobState]string{
	deploy.NotStarted:         "jobs.state.not_started",
	deploy.Claimed:            "jobs.state.claimed",
	deploy.Running:            "jobs.state.running",
	deploy.Verifying:          "jobs.state.verifying",
	deploy.Succeeded:          "jobs.state.succeeded",
	deploy.Failed:             "jobs.state.failed",
	deploy.Rejected:           "jobs.state.rejected",
	deploy.LeaseExpired:       "jobs.state.lease_expired",
	deploy.ManualIntervention: "jobs.state.manual_intervention",
}

// jobStateText is a job state's label. A state the catalog has no label for
// shows as written.
func jobStateText(state deploy.JobState) displayText {
	if id, ok := jobStateLabelIDs[state]; ok {
		return localized(id)
	}
	return verbatimText(state)
}

// jobCountIDs names the catalog phrase that counts jobs in each state, such
// as "2 succeeded". The order is the order a summary lists them in: finished
// work first, so a reader sees the outcome before what is still waiting.
var jobCountIDs = []struct {
	state deploy.JobState
	id    string
}{
	{deploy.Succeeded, "jobs.count.succeeded"},
	{deploy.Failed, "jobs.count.failed"},
	{deploy.ManualIntervention, "jobs.count.manual_intervention"},
	{deploy.Rejected, "jobs.count.rejected"},
	{deploy.LeaseExpired, "jobs.count.lease_expired"},
	{deploy.Running, "jobs.count.running"},
	{deploy.Verifying, "jobs.count.verifying"},
	{deploy.Claimed, "jobs.count.claimed"},
	{deploy.NotStarted, "jobs.count.not_started"},
}

// jobCountText is n jobs in one state, such as "1 not started". A state the
// catalog has no phrase for shows its label after the number.
func jobCountText(state deploy.JobState, n int) displayText {
	for _, c := range jobCountIDs {
		if c.state == state {
			return localized(c.id, n)
		}
	}
	return localized("jobs.count.other", n, jobStateText(state))
}

// jobCountsText lists how many jobs are in each state, finished work first,
// and says so when there are none.
func jobCountsText(counts map[deploy.JobState]int) displayText {
	var list localizedList
	for _, c := range jobCountIDs {
		if counts[c.state] > 0 {
			list = append(list, jobCountText(c.state, counts[c.state]))
		}
	}
	if len(list) == 0 {
		return localized("jobs.count.none")
	}
	return list
}

// deploymentStateLabelIDs names the label of every deployment state. The
// state is the stored code; the label is for display only.
var deploymentStateLabelIDs = map[string]string{
	store.DeploymentRunning:  "deployment.state.running",
	store.DeploymentPaused:   "deployment.state.paused",
	store.DeploymentFinished: "deployment.state.finished",
}

// deploymentStateText is a deployment state's label. A state the catalog has
// no label for shows as written.
func deploymentStateText(state string) displayText {
	if id, ok := deploymentStateLabelIDs[state]; ok {
		return localized(id)
	}
	return verbatimText(state)
}

// jobPhaseLabelIDs names the event phases the ledger read recognizes. Any
// other phase is the agent's own text and shows as written.
var jobPhaseLabelIDs = map[operator.JobEventPhase]string{
	operator.JobEventStart:    "jobs.phase.start",
	operator.JobEventFinish:   "jobs.phase.finish",
	operator.JobEventRejected: "jobs.phase.rejected",
}

// jobLeaseText says where a job's lease stands at the Hub's evaluation time.
func jobLeaseText(status operator.JobLeaseStatus, expiresAt *time.Time, evaluatedAt time.Time) localizedText {
	switch status {
	case operator.JobLeaseActive:
		if expiresAt == nil {
			return localized("jobs.lease.incomplete")
		}
		return localized("jobs.lease.remaining", durationText(max(expiresAt.Sub(evaluatedAt), 0)))
	case operator.JobLeaseExpired:
		if expiresAt == nil {
			return localized("jobs.lease.expired")
		}
		return localized("jobs.lease.expired_ago", durationText(evaluatedAt.Sub(*expiresAt)))
	case operator.JobLeaseNone:
		return localized("jobs.lease.none")
	case operator.JobLeaseUnclaimed:
		return localized("jobs.lease.unclaimed")
	default:
		return localized("jobs.lease.unknown")
	}
}

// assignmentStateLabelIDs name what is still owed. absent verdicts are the
// common case on a young fleet, and without these an operator cannot tell
// "nobody was asked" from "somebody was asked and has not answered".
var assignmentStateLabelIDs = map[string]string{
	operator.JobAssignmentReported:        "jobs.assignment.reported",
	operator.JobAssignmentProducerRevoked: "jobs.assignment.producer_revoked",
	operator.JobAssignmentWaitingForJob:   "jobs.assignment.waiting_for_job",
	operator.JobAssignmentAwaitingReport:  "jobs.assignment.awaiting_report",
}

func assignmentStateText(state string) displayText {
	if id, ok := assignmentStateLabelIDs[state]; ok {
		return localized(id)
	}
	return verbatimText(state)
}

// independentVerdictText names which of the eight the verdict is. Six of them
// are neither a pass nor a rule failure, so each gets its own sentence about
// what the second producer's rows show. Every sentence attributes the claim
// to the producer that wrote it; none of them promotes a report into a
// conclusion about the job. An unknown verdict shows as written.
func independentVerdictText(verdict string) displayText {
	if id, ok := independentVerdictLabelIDs[verdict]; ok {
		return localized(id)
	}
	return verbatimText(verdict)
}

// terminalDuration is a terminal limit in whole hours, minutes and seconds,
// without rounding, so 90m reads 1 hr 30 min rather than 2 hr.
type terminalDuration time.Duration

func (d terminalDuration) render(locale navigationLocale) (string, error) {
	whole := time.Duration(d).Truncate(time.Second)
	var parts []localizedText
	if h := int(whole / time.Hour); h > 0 {
		parts = append(parts, localized("jobs.terminal.hours", h))
	}
	if m := int(whole % time.Hour / time.Minute); m > 0 {
		parts = append(parts, localized("time.minutes", m))
	}
	if s := int(whole % time.Minute / time.Second); s > 0 || len(parts) == 0 {
		parts = append(parts, localized("time.seconds", s))
	}
	words := make([]string, len(parts))
	for i, part := range parts {
		word, err := part.render(locale)
		if err != nil {
			return "", err
		}
		words[i] = word
	}
	return strings.Join(words, " "), nil
}

// TerminalSentence is a sentence the Hub sends to, or refuses, the terminal
// page. It renders in the language of the page's request, so the terminal
// socket speaks the same language as the page it serves.
type TerminalSentence string

const (
	TerminalSessionMissing  TerminalSentence = "jobs.terminal.session_missing"
	TerminalOriginRefused   TerminalSentence = "jobs.terminal.socket.origin"
	TerminalOpenFailed      TerminalSentence = "jobs.terminal.open.internal"
	TerminalUnavailable     TerminalSentence = "jobs.terminal.socket.unavailable"
	TerminalInputInvalid    TerminalSentence = "jobs.terminal.socket.input_invalid"
	TerminalTooSlow         TerminalSentence = "jobs.terminal.socket.too_slow"
	TerminalEnded           TerminalSentence = "jobs.terminal.socket.ended"
	TerminalDisconnected    TerminalSentence = "jobs.terminal.socket.disconnected"
	TerminalAccessRevoked   TerminalSentence = "jobs.terminal.socket.revoked"
	TerminalAuthUnavailable TerminalSentence = "jobs.terminal.socket.auth_down"
	TerminalMachineError    TerminalSentence = "jobs.terminal.socket.machine_error"
	TerminalNotLinked       TerminalSentence = "jobs.terminal.socket.not_linked"
	TerminalDuplicate       TerminalSentence = "jobs.terminal.socket.duplicate"
	TerminalIdleTimeout     TerminalSentence = "jobs.terminal.socket.idle_timeout"
	TerminalLifetimeReached TerminalSentence = "jobs.terminal.socket.lifetime"
)

// For is the sentence in r's language; a nil request reads English.
func (s TerminalSentence) For(r *http.Request) string {
	text, err := navigationLocaleFromRequest(r).text(string(s))
	if err != nil {
		log.Printf("render terminal sentence %s: %v", s, err)
		return string(s)
	}
	return text
}

// Refuse answers r with the sentence as a plain-text error in r's language.
func (s TerminalSentence) Refuse(w http.ResponseWriter, r *http.Request, status int) {
	localizedHTTPError(w, r, status, localized(string(s)))
}
