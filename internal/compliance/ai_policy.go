package compliance

import (
	"fmt"
	"time"
)

// AIPolicyFact is one device's AI policy receipts.
type AIPolicyFact struct {
	Role                                 string // effective role; empty when none is assigned
	Delivered, DeliveredError            string
	Applied, AppliedError                string
	Checked                              string
	InEffect                             bool
	Issued                               bool          // an envelope for the current role and execution mode was issued to this device
	IssueAge                             time.Duration // Hub clock, since that issue; zero when not issued
	CheckinInterval, ObservationInterval time.Duration // the intervals the Hub judges this device by
}

const (
	FindingAIPolicyUnmeasured  Finding = "ai_policy_unmeasured"
	FindingAIRoleUnassigned    Finding = "ai_role_unassigned"
	FindingAIPolicyUnsupported Finding = "ai_policy_unsupported"
	FindingAIPolicyMonitorOnly Finding = "ai_policy_monitor_only"
	FindingAIPolicyUnissued    Finding = "ai_policy_unissued"
	FindingAIPolicyPending     Finding = "ai_policy_pending"
	FindingAIPolicyDelivered   Finding = "ai_policy_delivered"
	FindingAIPolicyRejected    Finding = "ai_policy_rejected"
	FindingAIPolicyInEffect    Finding = "ai_policy_in_effect"
	FindingAIHelperMissing     Finding = "ai_helper_missing"
	FindingAIPolicyNotApplied  Finding = "ai_policy_not_applied"
	FindingAIFileProblem       Finding = "ai_file_problem"
)

func (r Rule) evaluateAIPolicy(f Facts) RuleResult {
	result := func(outcome Outcome, finding Finding, detail string) RuleResult {
		return RuleResult{Rule: r, Outcome: outcome, Finding: finding, Detail: detail}
	}
	p := f.AIPolicy
	effect := r.Kind == RuleAIPolicyInEffect
	switch {
	case !f.AIPolicyLoaded:
		return result(OutcomeUnmeasured, FindingAIPolicyUnmeasured, "The AI policy is not measured")
	case effect && p.Role == "", !effect && p.Delivered == "none":
		return result(OutcomeUnmeasured, FindingAIRoleUnassigned, "No AI role is assigned")
	case p.Delivered == "agent_update_required":
		return result(OutcomeUnmeasured, FindingAIPolicyUnsupported, "The agent on this device needs an update to receive AI policies")
	case p.Delivered == "monitor_only", effect && p.Applied == "monitor_only":
		return result(OutcomeUnmeasured, FindingAIPolicyMonitorOnly, "The device is monitor-only")
	case !effect && p.Delivered == "delivered":
		return result(OutcomePass, FindingAIPolicyDelivered, "The device holds the assigned AI policy")
	case effect && p.InEffect:
		return result(OutcomePass, FindingAIPolicyInEffect, "The AI policy is in effect")
	case p.Delivered == "rejected":
		return result(OutcomeFail, FindingAIPolicyRejected, "The device rejected the AI policy: "+p.DeliveredError)
	}
	if !effect {
		return r.pendingAIPolicy(p, 2*p.CheckinInterval)
	}

	switch p.Applied {
	case "helper_not_installed":
		return result(OutcomeFail, FindingAIHelperMissing, "The policy helper is not installed")
	case "rejected", "disabled", "expired", "problem":
		detail := "The policy helper reports " + p.Applied
		if p.AppliedError != "" {
			detail += " (" + p.AppliedError + ")"
		}
		return result(OutcomeFail, FindingAIPolicyNotApplied, detail)
	}
	if p.Checked == "problem" {
		return result(OutcomeFail, FindingAIFileProblem, "A managed file does not match the AI policy")
	}
	var grace time.Duration
	if p.CheckinInterval > 0 && p.ObservationInterval > 0 {
		grace = 2*p.CheckinInterval + 2*p.ObservationInterval + time.Minute
	}
	return r.pendingAIPolicy(p, grace)
}

func (r Rule) pendingAIPolicy(p AIPolicyFact, grace time.Duration) RuleResult {
	out := RuleResult{Rule: r, Outcome: OutcomeUnmeasured}
	if !p.Issued {
		out.Finding = FindingAIPolicyUnissued
		out.Detail = "The AI policy is not issued"
		return out
	}
	out.Finding = FindingAIPolicyPending
	out.Observed = int64(p.IssueAge / time.Second)
	if grace <= 0 || p.IssueAge < grace {
		out.Detail = fmt.Sprintf("Issued %d sec ago; waiting for the device to report", out.Observed)
	} else {
		out.Outcome = OutcomeFail
		out.Detail = fmt.Sprintf("Issued %d sec ago; the device has not reported it within %d sec", out.Observed, grace/time.Second)
	}
	return out
}
