package web

import "github.com/TED-H-com/AI-Intune/internal/operator"

// The report pages show sentences the operator package writes in Traditional
// Chinese for its JSON, terminal and CSV readers. Each one renders as written
// on a Traditional Chinese page and as its catalog stand-in elsewhere.

func init() {
	funcs["reportIndexRow"] = reportIndexRowFor
	funcs["installState"] = installStateText
	funcs["toolRuntime"] = toolRuntimeText
	funcs["installScope"] = installScopeText
	funcs["installResourceHeadline"] = installResourceHeadline
	funcs["installResourceNextStep"] = installResourceNextStep
	funcs["installReportHeadline"] = installReportHeadline
	funcs["installReportNextStep"] = installReportNextStep
	funcs["installReportCaveat"] = func(report operator.InstallReport) displayText {
		return chineseSourceText{report.Caveat, localized("reports.install.caveat")}
	}
	funcs["enrollmentStage"] = enrollmentStageText
}

// stateText is what a report page says about one state: what it is, what it
// means, and the next step. NextStep is nil for a state that asks nothing.
type stateText struct {
	Title, Meaning, NextStep displayText
}

// stateTextIDs are the catalog stand-ins for a state's title, meaning and
// next step; next is "" for a state the operator gives no next step.
type stateTextIDs struct{ title, meaning, next string }

func operatorStateText(title, meaning, next string, ids stateTextIDs) stateText {
	text := stateText{
		Title:   chineseSourceText{title, localized(ids.title)},
		Meaning: chineseSourceText{meaning, localized(ids.meaning)},
	}
	if next != "" {
		text.NextStep = chineseSourceText{next, localized(ids.next)}
	}
	return text
}

// joinedText renders its parts in one locale and concatenates them. Each part
// carries its own punctuation, the way the operator builds a headline.
type joinedText []displayText

func (j joinedText) render(locale navigationLocale) (string, error) {
	var out string
	for _, part := range j {
		value, err := part.render(locale)
		if err != nil {
			return "", err
		}
		out += value
	}
	return out, nil
}

// reportIndexRow is one entry of the Reports page in the page's language.
type reportIndexRow struct {
	Entry                                                    operator.ReportEntry
	Title, Question, Evidence, Scope, Range, Horizon, Export displayText
}

var reportKindTextIDs = map[operator.ReportKind]struct{ title, question, evidence string }{
	operator.ReportChanges:         {"reports.kind.changes", "reports.kind.changes.question", "reports.kind.changes.evidence"},
	operator.ReportTickets:         {"reports.kind.tickets", "reports.kind.tickets.question", "reports.kind.tickets.evidence"},
	operator.ReportEnrollment:      {"reports.kind.enrollment", "reports.kind.enrollment.question", "reports.kind.enrollment.evidence"},
	operator.ReportSoftware:        {"reports.kind.software", "reports.kind.software.question", "reports.kind.software.evidence"},
	operator.ReportInstall:         {"reports.kind.install", "reports.kind.install.question", "reports.kind.install.evidence"},
	operator.ReportProfile:         {"reports.kind.profile", "reports.kind.profile.question", "reports.kind.profile.evidence"},
	operator.ReportAudit:           {"reports.kind.audit", "reports.kind.audit.question", "reports.kind.audit.evidence"},
	operator.ReportMachineTimeline: {"reports.kind.machine_timeline", "reports.kind.machine_timeline.question", "reports.kind.machine_timeline.evidence"},
	operator.ReportMachineData:     {"reports.kind.machine_data", "reports.kind.machine_data.question", "reports.kind.machine_data.evidence"},
}

var reportScopeIDs = map[operator.ReportScope]string{
	operator.ReportScopeFleet:   "reports.scope.fleet",
	operator.ReportScopeMachine: "reports.scope.machine",
}

var reportHorizonIDs = map[operator.ReportHorizonKind]string{
	operator.ReportHorizonUnbounded:   "reports.horizon.unbounded",
	operator.ReportHorizonRetention:   "reports.horizon.retention",
	operator.ReportHorizonPerCategory: "reports.horizon.per_category",
	operator.ReportHorizonNewestKept:  "reports.horizon.newest_kept",
}

func reportIndexRowFor(entry operator.ReportEntry) reportIndexRow {
	ids := reportKindTextIDs[entry.Kind]
	row := reportIndexRow{
		Entry:    entry,
		Title:    chineseSourceText{entry.Title, localized(ids.title)},
		Question: chineseSourceText{entry.Question, localized(ids.question)},
		Evidence: chineseSourceText{entry.Evidence, localized(ids.evidence)},
		Scope:    chineseSourceText{entry.ScopeSentence, localized(reportScopeIDs[entry.Scope])},
		Horizon:  chineseSourceText{entry.HorizonSentence, reportHorizonText(entry.Horizon)},
	}
	switch {
	case entry.Range.Instant:
		row.Range = chineseSourceText{entry.RangeSentence, localized("reports.range.instant")}
	case entry.Range.DefaultDays == 0:
		row.Range = chineseSourceText{entry.RangeSentence, localized("reports.range.chosen")}
	default:
		row.Range = chineseSourceText{entry.RangeSentence,
			localized("reports.range.days", entry.Range.DefaultDays, entry.Range.MaxDays)}
	}
	row.Export = chineseSourceText{entry.ExportSentence, reportExportText(entry)}
	return row
}

func reportHorizonText(horizon operator.ReportHorizon) localizedText {
	if horizon.Kind == operator.ReportHorizonRetention {
		return localized(reportHorizonIDs[horizon.Kind], horizon.Days)
	}
	return localized(reportHorizonIDs[horizon.Kind])
}

// reportExportText follows operator.ReportExportSentence: what an export holds
// depends on whether the report is a period and on how many devices it covers.
func reportExportText(entry operator.ReportEntry) localizedText {
	if entry.Export != operator.ReportExportWholeWindow {
		return localized("reports.export.paged")
	}
	machine := entry.Scope == operator.ReportScopeMachine
	switch {
	case entry.Range.Instant && machine:
		return localized("reports.export.instant_machine")
	case entry.Range.Instant:
		return localized("reports.export.instant")
	case machine:
		return localized("reports.export.range_machine")
	}
	return localized("reports.export.range")
}

var installStateTextIDs = map[operator.InstallState]stateTextIDs{
	operator.InstallMatches:           {"reports.install.state.matches", "reports.install.state.matches.meaning", ""},
	operator.InstallAssignedNewer:     {"reports.install.state.assigned_newer", "reports.install.state.assigned_newer.meaning", "reports.install.state.assigned_newer.next"},
	operator.InstallAssignedOlder:     {"reports.install.state.assigned_older", "reports.install.state.assigned_older.meaning", "reports.install.state.assigned_older.next"},
	operator.InstallIncomparable:      {"reports.install.state.incomparable", "reports.install.state.incomparable.meaning", "reports.install.state.incomparable.next"},
	operator.InstallAssignedNoVersion: {"reports.install.state.assigned_no_version", "reports.install.state.assigned_no_version.meaning", "reports.install.state.assigned_no_version.next"},
	operator.InstallObservedNoVersion: {"reports.install.state.observed_no_version", "reports.install.state.observed_no_version.meaning", "reports.install.state.observed_no_version.next"},
	operator.InstallAbsent:            {"reports.install.state.absent", "reports.install.state.absent.meaning", "reports.install.state.absent.next"},
	operator.InstallUnobserved:        {"reports.install.state.unobserved", "reports.install.state.unobserved.meaning", "reports.install.state.unobserved.next"},
	operator.InstallUnreported:        {"reports.install.state.unreported", "reports.install.state.unreported.meaning", "reports.install.state.unreported.next"},
	operator.InstallUnassigned:        {"reports.install.state.unassigned", "reports.install.state.unassigned.meaning", "reports.install.state.unassigned.next"},
}

func installStateText(state operator.InstallState) stateText {
	return operatorStateText(operator.InstallStateTitle(state), operator.InstallStateMeaning(state),
		operator.InstallStateNextStep(state), installStateTextIDs[state])
}

var toolRuntimeTextIDs = map[operator.ToolRuntime]stateTextIDs{
	operator.ToolRuntimeSameFile:     {"reports.runtime.same_file", "reports.runtime.same_file.meaning", ""},
	operator.ToolRuntimeOtherFile:    {"reports.runtime.other_file", "reports.runtime.other_file.meaning", "reports.runtime.other_file.next"},
	operator.ToolRuntimeGoneFile:     {"reports.runtime.gone_file", "reports.runtime.gone_file.meaning", "reports.runtime.gone_file.next"},
	operator.ToolRuntimeUnattributed: {"reports.runtime.unattributed", "reports.runtime.unattributed.meaning", "reports.runtime.unattributed.next"},
	operator.ToolRuntimeUnscanned:    {"reports.runtime.unscanned", "reports.runtime.unscanned.meaning", "reports.runtime.unscanned.next"},
	operator.ToolRuntimeIdle:         {"reports.runtime.idle", "reports.runtime.idle.meaning", "reports.runtime.idle.next"},
	operator.ToolRuntimeUnstated:     {"reports.runtime.unstated", "reports.runtime.unstated.meaning", "reports.runtime.unstated.next"},
}

func toolRuntimeText(state operator.ToolRuntime) stateText {
	return operatorStateText(operator.ToolRuntimeTitle(state), operator.ToolRuntimeMeaning(state),
		operator.ToolRuntimeNextStep(state), toolRuntimeTextIDs[state])
}

// installScopeText says whom an assignment went to: a channel by name, or the
// device itself.
func installScopeText(row operator.InstallRow) displayText {
	if row.Scope == "channel" {
		return chineseSourceText{row.ScopeLabel, localized("reports.install.scope.channel", row.ScopeID)}
	}
	return chineseSourceText{row.ScopeLabel, localized("reports.install.scope.machine")}
}

// installResourceHeadline follows operator.InstallResourceHeadline clause by
// clause, so both languages report the same counts in the same order.
func installResourceHeadline(resource operator.InstallResource) displayText {
	total := resource.AssignedOn + resource.UnassignedOn
	if resource.AssignedOn == 0 {
		return chineseSourceText{resource.Headline, localized("reports.install.resource.none", resource.Name, total)}
	}
	parts := joinedText{localized("reports.install.resource.assigned", resource.Name, resource.AssignedOn, total)}
	switch {
	case resource.DifferingOn > 0:
		parts = append(parts, localized("reports.install.resource.differing", resource.DifferingOn))
	case resource.MatchingOn == resource.AssignedOn:
		parts = append(parts, localized("reports.install.resource.matching"))
	}
	if resource.MisattributedOn > 0 {
		parts = append(parts, localized("reports.install.resource.misattributed", resource.MisattributedOn))
	}
	if unknown := resource.AssignedOn - resource.MatchingOn - resource.DifferingOn; unknown > 0 {
		parts = append(parts, localized("reports.install.resource.unknown", unknown))
	}
	if resource.UnassignedOn > 0 {
		parts = append(parts, localized("reports.install.resource.unassigned", resource.UnassignedOn))
	}
	return chineseSourceText{resource.Headline, localized("reports.sentence_end", parts)}
}

// installResourceNextStep is nil when the operator gives the resource no next
// step. It picks the step in the operator's order; a step it cannot name fails
// to render instead of disappearing.
func installResourceNextStep(resource operator.InstallResource) displayText {
	id := ""
	switch {
	case resource.MisattributedOn > 0:
		id = "reports.install.resource.next.misattributed"
	case resource.DifferingOn > 0:
		id = "reports.install.resource.next.differing"
	case resource.UnassignedOn > 0:
		id = "reports.install.resource.next.unassigned"
	}
	if resource.NextStep == "" {
		return nil
	}
	return chineseSourceText{resource.NextStep, localized(id)}
}

// installReportHeadline follows operator.InstallReportHeadline.
func installReportHeadline(report operator.InstallReport) displayText {
	if report.Machines == 0 {
		return chineseSourceText{report.Headline, localized("reports.install.headline.no_machines")}
	}
	if len(report.Resources) == 0 {
		return chineseSourceText{report.Headline, localized("reports.install.headline.no_resources", report.Machines)}
	}
	parts := joinedText{localized("reports.install.headline.assigned", report.Machines, len(report.Resources), report.Assigned)}
	if report.Differing > 0 {
		parts = append(parts, localized("reports.install.headline.differing", report.Differing))
	}
	if report.Misattributed > 0 {
		parts = append(parts, localized("reports.install.headline.misattributed", report.Misattributed))
	}
	if unassigned := report.Machines - report.Assigned; unassigned > 0 {
		parts = append(parts, localized("reports.install.headline.unassigned", unassigned))
	}
	return chineseSourceText{report.Headline, localized("reports.sentence_end", parts)}
}

// installReportNextStep is nil when the operator gives the report no next step.
func installReportNextStep(report operator.InstallReport) displayText {
	id := ""
	switch {
	case report.Misattributed > 0:
		id = "reports.install.next.misattributed"
	case report.Differing > 0:
		id = "reports.install.next.differing"
	case report.Machines > report.Assigned:
		id = "reports.install.next.unassigned"
	}
	if report.NextStep == "" {
		return nil
	}
	return chineseSourceText{report.NextStep, localized(id)}
}

var enrollmentStageTextIDs = map[operator.EnrollmentStage]stateTextIDs{
	operator.EnrollmentArrived:      {"reports.enrollment.stage.arrived", "reports.enrollment.stage.arrived.meaning", "reports.enrollment.stage.arrived.next"},
	operator.EnrollmentCredentialed: {"reports.enrollment.stage.credentialed", "reports.enrollment.stage.credentialed.meaning", "reports.enrollment.stage.credentialed.next"},
	operator.EnrollmentWaiting:      {"reports.enrollment.stage.waiting", "reports.enrollment.stage.waiting.meaning", "reports.enrollment.stage.waiting.next"},
	operator.EnrollmentExpired:      {"reports.enrollment.stage.expired", "reports.enrollment.stage.expired.meaning", "reports.enrollment.stage.expired.next"},
	operator.EnrollmentNoTicket:     {"reports.enrollment.stage.no_ticket", "reports.enrollment.stage.no_ticket.meaning", "reports.enrollment.stage.no_ticket.next"},
	operator.EnrollmentRetired:      {"reports.enrollment.stage.retired", "reports.enrollment.stage.retired.meaning", "reports.enrollment.stage.retired.next"},
}

func enrollmentStageText(stage operator.EnrollmentStage) stateText {
	return operatorStateText(operator.EnrollmentStageTitle(stage), operator.EnrollmentStageMeaning(stage),
		operator.EnrollmentStageNextStep(stage), enrollmentStageTextIDs[stage])
}
