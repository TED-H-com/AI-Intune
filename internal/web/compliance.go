package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/compliance"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const complianceBack = "/machines/compliance"

// compliancePageView is the Devices > Compliance projection. Every verdict on
// it is computed from what machines reported; no machine gets to assert that
// it complies.
type compliancePageView struct {
	Policies     []store.CompliancePolicySummary
	Machines     []complianceMachineRow
	Compliant    int
	Noncompliant int
	Unmeasured   int
	Unevaluated  int
	// Blocked is how many machines a compliance action is withholding work
	// from right now. HasActions says whether any published policy carries a
	// consequence at all; without one there is no number worth showing.
	Blocked       int
	HasActions    bool
	HasSoftware   bool
	NextPolicy    string
	RuleChoices   []complianceRuleChoice
	ActionChoices []complianceActionChoice
	EvaluatedAt   time.Time
}

// complianceActionChoice is one row of the publish form's consequences. The
// form offers every action kind once, so a policy cannot carry the same
// consequence with two different grace periods.
type complianceActionChoice struct {
	Kind    compliance.ActionKind
	Max     int
	Default int
}

// complianceRuleChoice is one row of the publish form. The form offers every
// rule kind once, so a policy cannot be written with the same rule twice.
type complianceRuleChoice struct {
	Kind    compliance.RuleKind
	Field   string
	Min     int
	Max     int
	Default int
}

type complianceMachineRow struct {
	MachineID   string
	DisplayName string
	Channel     string
	SourceLabel localizedText
	PolicyID    string
	Revision    int64
	Verdict     compliance.Verdict
	Label       localizedText
	Results     []operator.ComplianceRuleResult
	Software    *operator.ComplianceRuleResult
	Actions     []operator.ComplianceActionOutcome
	ReportedAt  *time.Time
	Tone        string
}

type compliancePolicyReviewPage struct {
	Preview        operator.CompliancePolicyPreviewResult
	Reason         string
	IdempotencyKey string
}

type complianceAssignmentReviewPage struct {
	Preview        operator.ComplianceAssignmentPreviewResult
	Reason         string
	IdempotencyKey string
	ScopeLabel     localizedText
	// DeviceName names the device a machine-scope assignment targets.
	DeviceName string
}

// complianceRuleTextIDs are the catalog name and form help of every rule.
var complianceRuleTextIDs = map[compliance.RuleKind]struct{ label, help string }{
	compliance.RuleCheckinMaxAge:      {"compliance.rule.checkin_max_age", "compliance.rule.checkin_max_age.help"},
	compliance.RuleAgentVersion:       {"compliance.rule.agent_version", "compliance.rule.agent_version.help"},
	compliance.RuleSettingsApplied:    {"compliance.rule.settings_applied", "compliance.rule.settings_applied.help"},
	compliance.RuleDiskFreeMinPercent: {"compliance.rule.disk_free_min_percent", "compliance.rule.disk_free_min_percent.help"},
	compliance.RuleJobsEnabled:        {"compliance.rule.jobs_enabled", "compliance.rule.jobs_enabled.help"},
	compliance.RuleSoftwareAssignment: {"compliance.rule.software_assignment", "compliance.rule.software_assignment.help"},
	compliance.RuleAIPolicyDelivered:  {"compliance.rule.ai_policy_delivered", "compliance.rule.ai_policy_delivered.help"},
	compliance.RuleAIPolicyInEffect:   {"compliance.rule.ai_policy_in_effect", "compliance.rule.ai_policy_in_effect.help"},
}

// complianceActionTextIDs are the catalog name, effect and form help of
// every consequence.
var complianceActionTextIDs = map[compliance.ActionKind]struct{ label, effect, help string }{
	compliance.ActionBlockJobs: {"compliance.action.block_jobs", "compliance.action.block_jobs.effect", "compliance.action.block_jobs.help"},
}

var complianceActionStateTextIDs = map[compliance.ActionState]string{
	compliance.ActionStateNotTriggered: "compliance.action_state.not_triggered",
	compliance.ActionStateInGrace:      "compliance.action_state.in_grace",
	compliance.ActionStateEnforced:     "compliance.action_state.enforced",
}

var complianceVerdictTextIDs = map[compliance.Verdict]string{
	compliance.VerdictCompliant:     "compliance.verdict.compliant",
	compliance.VerdictNoncompliant:  "compliance.verdict.noncompliant",
	compliance.VerdictUnmeasured:    "compliance.verdict.unmeasured",
	compliance.VerdictNeverReported: "compliance.verdict.never_reported",
	compliance.VerdictNotEvaluated:  "compliance.verdict.not_evaluated",
}

var complianceFindingTextIDs = map[compliance.Finding]string{
	compliance.FindingNeverReported:      "compliance.finding.never_reported",
	compliance.FindingCheckinFresh:       "compliance.finding.checkin_fresh",
	compliance.FindingCheckinStale:       "compliance.finding.checkin_stale",
	compliance.FindingVersionMatches:     "compliance.finding.version_matches",
	compliance.FindingVersionMissing:     "compliance.finding.version_missing",
	compliance.FindingVersionMalformed:   "compliance.finding.version_malformed",
	compliance.FindingVersionDiffers:     "compliance.finding.version_differs",
	compliance.FindingDiskMissing:        "compliance.finding.disk_missing",
	compliance.FindingDiskEnough:         "compliance.finding.disk_enough",
	compliance.FindingDiskLow:            "compliance.finding.disk_low",
	compliance.FindingSettingsMissing:    "compliance.finding.settings_missing",
	compliance.FindingSettingsMatch:      "compliance.finding.settings_match",
	compliance.FindingSettingsDiffer:     "compliance.finding.settings_differ",
	compliance.FindingJobsMissing:        "compliance.finding.jobs_missing",
	compliance.FindingJobsEnabled:        "compliance.finding.jobs_enabled",
	compliance.FindingJobsDisabled:       "compliance.finding.jobs_disabled",
	compliance.FindingSoftwareMatches:    "compliance.finding.software_matches",
	compliance.FindingSoftwareDiffers:    "compliance.finding.software_differs",
	compliance.FindingSoftwareUnassigned: "compliance.finding.software_unassigned",
	compliance.FindingSoftwareUnmeasured: "compliance.finding.software_unmeasured",
	compliance.FindingUnknownRule:        "compliance.finding.unknown_rule",

	compliance.FindingAIPolicyUnmeasured:  "compliance.finding.ai_policy_unmeasured",
	compliance.FindingAIRoleUnassigned:    "compliance.finding.ai_role_unassigned",
	compliance.FindingAIPolicyUnsupported: "compliance.finding.ai_policy_unsupported",
	compliance.FindingAIPolicyMonitorOnly: "compliance.finding.ai_policy_monitor_only",
	compliance.FindingAIPolicyUnissued:    "compliance.finding.ai_policy_unissued",
	compliance.FindingAIPolicyPending:     "compliance.finding.ai_policy_pending",
	compliance.FindingAIPolicyDelivered:   "compliance.finding.ai_policy_delivered",
	compliance.FindingAIPolicyRejected:    "compliance.finding.ai_policy_rejected",
	compliance.FindingAIPolicyInEffect:    "compliance.finding.ai_policy_in_effect",
	compliance.FindingAIHelperMissing:     "compliance.finding.ai_helper_missing",
	compliance.FindingAIPolicyNotApplied:  "compliance.finding.ai_policy_not_applied",
	compliance.FindingAIFileProblem:       "compliance.finding.ai_file_problem",
}

func init() {
	funcs["complianceRuleLabel"] = func(kind compliance.RuleKind) localizedText {
		return localized(complianceRuleTextIDs[kind].label)
	}
	funcs["complianceRuleHelp"] = func(kind compliance.RuleKind) localizedText {
		return localized(complianceRuleTextIDs[kind].help)
	}
	funcs["complianceRuleBound"] = complianceRuleBound
	funcs["complianceActionLabel"] = func(kind compliance.ActionKind) localizedText {
		return localized(complianceActionTextIDs[kind].label)
	}
	funcs["complianceActionEffect"] = func(kind compliance.ActionKind) localizedText {
		return localized(complianceActionTextIDs[kind].effect)
	}
	funcs["complianceActionHelp"] = func(kind compliance.ActionKind) localizedText {
		return localized(complianceActionTextIDs[kind].help)
	}
	funcs["complianceActionState"] = func(state compliance.ActionState) localizedText {
		return localized(complianceActionStateTextIDs[state])
	}
	funcs["complianceGrace"] = complianceGraceText
	funcs["complianceReviewGrace"] = complianceReviewGraceText
	funcs["complianceFinding"] = complianceFindingText
	funcs["complianceDevices"] = complianceDeviceCount
}

// complianceRuleBound is a rule's threshold in the words next to its name,
// or nil for a rule that takes none.
func complianceRuleBound(rule compliance.Rule) displayText {
	switch rule.Kind {
	case compliance.RuleCheckinMaxAge:
		return localized("compliance.rule.checkin_max_age.bound", rule.MaxAgeSeconds)
	case compliance.RuleAgentVersion:
		return localized("compliance.rule.agent_version.bound", rule.AgentVersion)
	case compliance.RuleDiskFreeMinPercent:
		return localized("compliance.rule.disk_free_min_percent.bound", rule.MinFreePercent)
	}
	return nil
}

// complianceFindingText words what one rule found, from the finding and the
// values it compared.
func complianceFindingText(result operator.ComplianceRuleResult) localizedText {
	id, rule := complianceFindingTextIDs[result.Finding], result.Rule
	switch result.Finding {
	case compliance.FindingCheckinFresh, compliance.FindingCheckinStale:
		return localized(id, result.Observed, rule.MaxAgeSeconds)
	case compliance.FindingDiskEnough, compliance.FindingDiskLow:
		return localized(id, result.Observed, rule.MinFreePercent)
	case compliance.FindingVersionMatches, compliance.FindingVersionMissing, compliance.FindingVersionMalformed:
		return localized(id, rule.AgentVersion)
	case compliance.FindingVersionDiffers:
		return localized(id, result.ReportedVersion, rule.AgentVersion)
	case compliance.FindingAIPolicyPending:
		if result.Outcome == compliance.OutcomeFail {
			return localized("compliance.finding.ai_policy_pending.late")
		}
	case compliance.FindingSoftwareDiffers:
		if result.SoftwareTotal == 1 {
			return localized("compliance.finding.software_differs.one")
		}
		if result.Observed == 1 {
			return localized("compliance.finding.software_differs.part", result.SoftwareTotal)
		}
		return localized(id, result.Observed, result.SoftwareTotal)
	case compliance.FindingSoftwareMatches:
		if result.Observed == 1 {
			return localized("compliance.finding.software_matches.one")
		}
		return localized(id, result.Observed)
	case compliance.FindingSoftwareUnmeasured:
		switch result.Observed {
		case 0:
			return localized("compliance.finding.software_unmeasured.none")
		case 1:
			return localized("compliance.finding.software_unmeasured.one")
		}
		return localized(id, result.Observed)
	}
	return localized(id)
}

// complianceDeviceCount is a number of devices in the review headings.
func complianceDeviceCount(n int) localizedText {
	if n == 1 {
		return localized("compliance.devices.one")
	}
	return localized("compliance.devices.other", n)
}

func complianceScopeText(scope compliance.Scope) localizedText {
	if scope == compliance.ScopeChannel {
		return localized("compliance.scope.channel")
	}
	return localized("compliance.scope.machine")
}

// complianceRuleChoices is the publish form's vocabulary. It is derived from
// the domain's rule list, so a rule kind added to the core shows up here
// instead of being quietly unreachable from the console.
func complianceRuleChoices() []complianceRuleChoice {
	out := make([]complianceRuleChoice, 0, len(compliance.RuleKinds()))
	for _, kind := range compliance.RuleKinds() {
		choice := complianceRuleChoice{Kind: kind}
		switch kind {
		case compliance.RuleCheckinMaxAge:
			choice.Field = "max_age_seconds"
			choice.Min, choice.Max = compliance.MinCheckinMaxAgeSeconds, compliance.MaxCheckinMaxAgeSeconds
			choice.Default = 900
		case compliance.RuleAgentVersion:
			choice.Field = "agent_version"
		case compliance.RuleDiskFreeMinPercent:
			choice.Field = "min_free_percent"
			choice.Min, choice.Max = compliance.MinFreePercent, compliance.MaxFreePercent
			choice.Default = 10
		}
		out = append(out, choice)
	}
	return out
}

// complianceActionChoices is derived from the domain's action list for the
// same reason the rule rows are: a consequence added to the core must not be
// reachable from the API and invisible in the console.
func complianceActionChoices() []complianceActionChoice {
	out := make([]complianceActionChoice, 0, len(compliance.ActionKinds()))
	for _, kind := range compliance.ActionKinds() {
		choice := complianceActionChoice{Kind: kind, Max: compliance.MaxGraceSeconds}
		switch kind {
		case compliance.ActionBlockJobs:
			choice.Default = 3600
		}
		out = append(out, choice)
	}
	return out
}

func (s *Server) compliance(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	board, err := s.operator.ComplianceBoard()
	if err != nil {
		s.fail(w, r, "讀取合規性失敗", err)
		return
	}
	view := &compliancePageView{
		Policies:     board.Policies,
		Machines:     make([]complianceMachineRow, 0, len(board.Machines)),
		Compliant:    board.Counts[compliance.VerdictCompliant],
		Noncompliant: board.Counts[compliance.VerdictNoncompliant],
		Unmeasured: board.Counts[compliance.VerdictUnmeasured] +
			board.Counts[compliance.VerdictNeverReported],
		Unevaluated:   board.Counts[compliance.VerdictNotEvaluated],
		Blocked:       board.Blocked,
		HasActions:    compliancePoliciesCarryActions(board.Policies),
		NextPolicy:    nextCompliancePolicyID(board.Policies),
		RuleChoices:   complianceRuleChoices(),
		ActionChoices: complianceActionChoices(),
		EvaluatedAt:   board.EvaluatedAt,
	}
	for _, machine := range board.Machines {
		row := complianceRowView(machine)
		for i, result := range row.Results {
			if result.Kind == compliance.RuleSoftwareAssignment {
				view.HasSoftware = true
				row.Software = &result
				row.Results = append(row.Results[:i:i], row.Results[i+1:]...)
				break
			}
		}
		view.Machines = append(view.Machines, row)
	}
	s.render(w, r, "compliance.html", page{
		TitleText: localized("compliance.heading"), Nav: "machines-compliance",
		Now: now.Local().Format("2006-01-02 15:04"), Compliance: view,
	})
}

func complianceRowView(machine operator.ComplianceBoardMachine) complianceMachineRow {
	return complianceMachineRow{
		MachineID: machine.MachineID, DisplayName: machine.DisplayName,
		Channel: machine.Channel, SourceLabel: complianceSourceText(machine.Source),
		PolicyID: machine.PolicyID, Revision: machine.Revision,
		Verdict: machine.Verdict, Label: localized(complianceVerdictTextIDs[machine.Verdict]),
		Results: machine.Results, Actions: machine.Actions,
		ReportedAt: machine.ReportedAt,
		Tone:       complianceVerdictTone(machine.Verdict),
	}
}

func complianceSourceText(source compliance.Source) localizedText {
	switch source {
	case compliance.SourceMachine:
		return localized("compliance.source.machine")
	case compliance.SourceChannel:
		return localized("compliance.source.channel")
	default:
		return localized("compliance.not_assigned")
	}
}

// complianceVerdictTone maps the verdict onto the console's status colours.
// Everything the Hub cannot measure shares one tone, so a page that looks calm
// always means measured.
func complianceVerdictTone(verdict compliance.Verdict) string {
	switch verdict {
	case compliance.VerdictCompliant:
		return "green"
	case compliance.VerdictNoncompliant:
		return "red"
	default:
		return "grey"
	}
}

func complianceOutcomeTone(outcome compliance.Outcome) string {
	switch outcome {
	case compliance.OutcomePass:
		return "green"
	case compliance.OutcomeFail:
		return "red"
	default:
		return "grey"
	}
}

// nextCompliancePolicyID prefills the publish form with the policy an operator
// is most likely editing: the one already judging machines.
func nextCompliancePolicyID(policies []store.CompliancePolicySummary) string {
	best := ""
	var reach int64 = -1
	for _, policy := range policies {
		if policy.Assignments > reach {
			best, reach = policy.PolicyID, policy.Assignments
		}
	}
	return best
}

// compliancePolicyFromForm builds the rule list from the checked rows. Each
// rule kind appears at most once in the form, so a duplicate is not
// expressible here.
func compliancePolicyFromForm(r *http.Request) (compliance.Policy, bool) {
	p := compliance.Policy{SchemaVersion: compliance.SchemaVersion}
	for _, kind := range compliance.RuleKinds() {
		if r.FormValue("rule_"+string(kind)) == "" {
			continue
		}
		rule := compliance.Rule{Kind: kind}
		switch kind {
		case compliance.RuleCheckinMaxAge:
			value, err := strconv.Atoi(strings.TrimSpace(r.FormValue("max_age_seconds")))
			if err != nil {
				return compliance.Policy{}, false
			}
			rule.MaxAgeSeconds = value
		case compliance.RuleDiskFreeMinPercent:
			value, err := strconv.Atoi(strings.TrimSpace(r.FormValue("min_free_percent")))
			if err != nil {
				return compliance.Policy{}, false
			}
			rule.MinFreePercent = value
		case compliance.RuleAgentVersion:
			rule.AgentVersion = strings.TrimSpace(r.FormValue("agent_version"))
		}
		p.Rules = append(p.Rules, rule)
	}
	for _, kind := range compliance.ActionKinds() {
		if r.FormValue("action_"+string(kind)) == "" {
			continue
		}
		grace, err := strconv.Atoi(strings.TrimSpace(r.FormValue("grace_" + string(kind))))
		if err != nil {
			return compliance.Policy{}, false
		}
		p.Actions = append(p.Actions, compliance.Action{Kind: kind, GraceSeconds: grace})
	}
	return p, true
}

func compliancePoliciesCarryActions(policies []store.CompliancePolicySummary) bool {
	for _, p := range policies {
		if len(p.Policy.Actions) > 0 {
			return true
		}
	}
	return false
}

// complianceGraceText is the grace period in the words next to the action on
// the board. Seconds are what the form takes; they are not what an operator
// reads.
func complianceGraceText(seconds int) localizedText {
	if seconds <= 0 {
		return localized("compliance.grace.now")
	}
	return localized("compliance.grace.after", complianceGraceLength(seconds))
}

// complianceReviewGraceText is the grace period as a review page states it.
func complianceReviewGraceText(seconds int) localizedText {
	if seconds <= 0 {
		return localized("compliance.review.grace.now")
	}
	return localized("compliance.review.grace.after", complianceGraceLength(seconds))
}

// complianceGraceLength is a grace period in the largest unit that divides
// it evenly.
func complianceGraceLength(seconds int) localizedText {
	d := time.Duration(seconds) * time.Second
	switch {
	case d == 24*time.Hour:
		return localized("compliance.length.day")
	case d%(24*time.Hour) == 0:
		return localized("time.days", int(d/(24*time.Hour)))
	case d == time.Hour:
		return localized("compliance.length.hour")
	case d%time.Hour == 0:
		return localized("time.whole_hours", int(d/time.Hour))
	case d%time.Minute == 0:
		return localized("time.minutes", int(d/time.Minute))
	default:
		return localized("time.seconds", seconds)
	}
}

// complianceActionTone keeps an action that is actually withholding work from
// looking like an ordinary row. 寬限中 is not calm either: it is a countdown.
func complianceActionTone(state compliance.ActionState) string {
	switch state {
	case compliance.ActionStateEnforced:
		return "red"
	case compliance.ActionStateInGrace:
		return "amber"
	default:
		return "grey"
	}
}

func (s *Server) previewCompliancePolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	policyID := strings.TrimSpace(r.FormValue("policy_id"))
	policy, ok := compliancePolicyFromForm(r)
	if !ok {
		s.renderRefusal(w, r, http.StatusBadRequest, policyID, complianceBack, localized("flows.compliance.policy_preview_failed"), localized("flows.compliance.refusal.thresholds"))
		return
	}
	reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
	if reasonErr != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, policyID, complianceBack, localized("flows.compliance.policy_preview_failed"), localized("flows.refusal.reason_bounded"))
		return
	}
	preview, err := s.operator.PreviewCompliancePolicy(operator.CompliancePolicyPreviewRequest{
		PolicyID: policyID, Policy: policy,
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "compliance policy preview", policyID, complianceBack, localized("flows.compliance.policy_preview_failed"))
		return
	}
	key, err := operator.NewIdempotencyKey("web-compliance-policy")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, policyID, complianceBack, localized("flows.compliance.policy_preview_failed"), localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "compliance_policy_review.html", page{
		ReturnTo:  complianceBack,
		TitleText: localized("compliance.policy_review.title"), Nav: "machines-compliance",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		CompliancePolicyReview: &compliancePolicyReviewPage{
			Preview: preview, Reason: reason, IdempotencyKey: key,
		},
	})
}

func (s *Server) publishCompliancePolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	policyID := strings.TrimSpace(r.FormValue("policy_id"))
	policy, ok := compliancePolicyFromForm(r)
	expected, revisionErr := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64)
	if !ok || revisionErr != nil || expected < 0 {
		s.renderRefusal(w, r, http.StatusBadRequest, policyID, complianceBack, localized("flows.compliance.policy_failed"), localized("flows.compliance.refusal.thresholds_revision"))
		return
	}
	result, err := s.operator.PublishCompliancePolicy(operator.CompliancePolicyPublishRequest{
		PolicyID: policyID, Policy: policy, ExpectedRevision: &expected,
		PreviewDigest:   r.FormValue("preview_digest"),
		ConfirmPolicyID: r.FormValue("confirm_policy_id"), Reason: r.FormValue("reason"),
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "compliance policy publish", policyID, complianceBack, localized("flows.compliance.policy_failed"))
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, complianceBack, http.StatusSeeOther)
}

func (s *Server) previewComplianceAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeID := strings.TrimSpace(r.FormValue("scope_id"))
	revision, revisionErr := strconv.ParseInt(r.FormValue("policy_revision"), 10, 64)
	if revisionErr != nil || revision <= 0 {
		s.renderRefusal(w, r, http.StatusBadRequest, scopeID, complianceBack, localized("flows.assignment.preview_failed"), localized("action.refusal.incomplete"))
		return
	}
	reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
	if reasonErr != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, scopeID, complianceBack, localized("flows.assignment.preview_failed"), localized("flows.refusal.reason_bounded"))
		return
	}
	scope, deviceName := compliance.Scope(r.FormValue("scope")), ""
	if scope == compliance.ScopeMachine {
		var ok bool
		if scopeID, deviceName, ok = s.assignmentMachineID(w, r, scopeID, complianceBack); !ok {
			return
		}
	}
	preview, err := s.operator.PreviewComplianceAssignment(operator.ComplianceAssignmentPreviewRequest{
		Scope: scope, ScopeID: scopeID,
		PolicyID: strings.TrimSpace(r.FormValue("policy_id")), Revision: revision,
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "compliance assignment preview", scopeID, complianceBack, localized("flows.assignment.preview_failed"))
		return
	}
	key, err := operator.NewIdempotencyKey("web-compliance-assign")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, scopeID, complianceBack, localized("flows.assignment.preview_failed"), localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "compliance_assignment_review.html", page{
		ReturnTo:  complianceBack,
		TitleText: localized("compliance.assignment_review.title"), Nav: "machines-compliance",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		ComplianceAssignmentReview: &complianceAssignmentReviewPage{
			Preview: preview, Reason: reason, IdempotencyKey: key,
			ScopeLabel: complianceScopeText(preview.Scope), DeviceName: deviceName,
		},
	})
}

func (s *Server) applyComplianceAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeID := strings.TrimSpace(r.FormValue("scope_id"))
	revision, revisionErr := strconv.ParseInt(r.FormValue("policy_revision"), 10, 64)
	if revisionErr != nil || revision <= 0 {
		s.renderRefusal(w, r, http.StatusBadRequest, scopeID, complianceBack, localized("flows.compliance.assignment_failed"), localized("action.refusal.incomplete"))
		return
	}
	result, err := s.operator.AssignCompliancePolicy(operator.ComplianceAssignmentRequest{
		Scope: compliance.Scope(r.FormValue("scope")), ScopeID: scopeID,
		PolicyID: strings.TrimSpace(r.FormValue("policy_id")), Revision: revision,
		PreviewDigest: r.FormValue("preview_digest"), ConfirmScopeID: r.FormValue("confirm_scope_id"),
		Reason: r.FormValue("reason"), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "compliance assignment", scopeID, complianceBack, localized("flows.compliance.assignment_failed"))
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, complianceBack, http.StatusSeeOther)
}
