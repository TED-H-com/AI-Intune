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
	funcs["softwareState"] = softwareStateText
	funcs["softwareToolHeadline"] = softwareToolHeadline
	funcs["softwareToolNextStep"] = softwareToolNextStep
	funcs["softwareReportHeadline"] = softwareReportHeadline
	funcs["softwareReportNextStep"] = softwareReportNextStep
	funcs["softwareReportCaveat"] = func(report operator.SoftwareReport) displayText {
		return chineseSourceText{report.Caveat, localized("reports.software.caveat")}
	}
	funcs["profileState"] = profileStateText
	funcs["profilePackageState"] = profilePackageStateText
	funcs["profilePackageNextStep"] = profilePackageNextStep
	funcs["profileRowHeadline"] = profileRowHeadline
	funcs["profileReportHeadline"] = profileReportHeadline
	funcs["deviceCount"] = deviceCount
	funcs["cellCount"] = cellCount
	funcs["resourceCount"] = resourceCount
	funcs["toolCount"] = toolCount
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

// countText is a count and its noun in the page's language, singular for one.
// Both ids are spelled out so the catalog can find them.
type countText struct {
	one, other string
	n          int
}

func (c countText) render(locale navigationLocale) (string, error) {
	if c.n == 1 {
		return locale.text(c.one)
	}
	return locale.text(c.other, c.n)
}

func dayCount(n int) countText { return countText{"reports.count.days.one", "reports.count.days", n} }

func deviceCount(n int) countText {
	return countText{"reports.count.devices.one", "reports.count.devices", n}
}

func cellCount(n int) countText {
	return countText{"reports.count.cells.one", "reports.count.cells", n}
}

func resourceCount(n int) countText {
	return countText{"reports.count.resources.one", "reports.count.resources", n}
}

func toolCount(n int) countText {
	return countText{"reports.count.tools.one", "reports.count.tools", n}
}

func packageVersionCount(n int) countText {
	return countText{"reports.count.package_versions.one", "reports.count.package_versions", n}
}

func profileRevisionCount(n int) countText {
	return countText{"reports.count.profile_revisions.one", "reports.count.profile_revisions", n}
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
			localized("reports.range.days", dayCount(entry.Range.DefaultDays), dayCount(entry.Range.MaxDays))}
	}
	row.Export = chineseSourceText{entry.ExportSentence, reportExportText(entry)}
	return row
}

func reportHorizonText(horizon operator.ReportHorizon) localizedText {
	if horizon.Kind == operator.ReportHorizonRetention {
		return localized(reportHorizonIDs[horizon.Kind], dayCount(horizon.Days))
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
		return chineseSourceText{resource.Headline, localized("reports.install.resource.none", resource.Name, deviceCount(total))}
	}
	parts := joinedText{localized("reports.install.resource.assigned", resource.Name, resource.AssignedOn, deviceCount(total))}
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
		return chineseSourceText{report.Headline, localized("reports.install.headline.no_resources", deviceCount(report.Machines))}
	}
	parts := joinedText{localized("reports.install.headline.assigned",
		deviceCount(report.Machines), resourceCount(len(report.Resources)), deviceCount(report.Assigned))}
	if report.Differing > 0 {
		parts = append(parts, localized("reports.install.headline.differing", resourceCount(report.Differing)))
	}
	if report.Misattributed > 0 {
		parts = append(parts, localized("reports.install.headline.misattributed", cellCount(report.Misattributed)))
	}
	if unassigned := report.Machines - report.Assigned; unassigned > 0 {
		parts = append(parts, localized("reports.install.headline.unassigned", deviceCount(unassigned)))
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

var softwareStateTextIDs = map[operator.SoftwareState]stateTextIDs{
	operator.SoftwareNewest:       {"reports.software.state.newest", "reports.software.state.newest.meaning", ""},
	operator.SoftwareBehind:       {"reports.software.state.behind", "reports.software.state.behind.meaning", "reports.software.state.behind.next"},
	operator.SoftwareIncomparable: {"reports.software.state.incomparable", "reports.software.state.incomparable.meaning", "reports.software.state.incomparable.next"},
	operator.SoftwareNoVersion:    {"reports.software.state.no_version", "reports.software.state.no_version.meaning", "reports.software.state.no_version.next"},
	operator.SoftwareAbsent:       {"reports.software.state.absent", "reports.software.state.absent.meaning", "reports.software.state.absent.next"},
	operator.SoftwareUnreported:   {"reports.software.state.unreported", "reports.software.state.unreported.meaning", "reports.software.state.unreported.next"},
}

func softwareStateText(state operator.SoftwareState) stateText {
	return operatorStateText(operator.SoftwareStateTitle(state), operator.SoftwareStateMeaning(state),
		operator.SoftwareStateNextStep(state), softwareStateTextIDs[state])
}

// softwareToolHeadline follows operator.SoftwareToolHeadline clause by clause.
func softwareToolHeadline(tool operator.SoftwareTool) displayText {
	total := tool.InstalledOn + tool.AbsentOn + tool.UnreportedOn
	if tool.InstalledOn == 0 {
		switch {
		case tool.UnreportedOn == total:
			return chineseSourceText{tool.Headline, localized("reports.software.tool.unreported_all", tool.Name, deviceCount(total))}
		case tool.UnreportedOn > 0:
			return chineseSourceText{tool.Headline,
				localized("reports.software.tool.absent_some", tool.Name, deviceCount(tool.AbsentOn), deviceCount(tool.UnreportedOn))}
		}
		return chineseSourceText{tool.Headline, localized("reports.software.tool.absent_all", tool.Name, deviceCount(total))}
	}
	parts := joinedText{localized("reports.software.tool.installed", tool.Name, tool.InstalledOn, deviceCount(total))}
	switch {
	case tool.Spread > 1:
		parts = append(parts, localized("reports.software.tool.spread", tool.Spread))
	case tool.Newest != "":
		parts = append(parts, localized("reports.software.tool.same", tool.Newest))
	}
	if tool.UnreportedOn > 0 {
		parts = append(parts, localized("reports.software.tool.unreported", deviceCount(tool.UnreportedOn)))
	}
	return chineseSourceText{tool.Headline, localized("reports.sentence_end", parts)}
}

// softwareToolNextStep is nil when the operator gives the tool no next step.
func softwareToolNextStep(tool operator.SoftwareTool) displayText {
	if tool.NextStep == "" {
		return nil
	}
	var standIn localizedText
	switch {
	case tool.Spread > 1 && tool.Newest != "":
		standIn = localized("reports.software.tool.next.upgrade", tool.Newest)
	case tool.UnreportedOn > 0:
		standIn = localized("reports.software.tool.next.unreported")
	}
	return chineseSourceText{tool.NextStep, standIn}
}

// softwareReportHeadline follows operator.SoftwareReportHeadline.
func softwareReportHeadline(report operator.SoftwareReport) displayText {
	if report.Machines == 0 {
		return chineseSourceText{report.Headline, localized("reports.software.headline.no_machines")}
	}
	if len(report.Tools) == 0 {
		return chineseSourceText{report.Headline, localized("reports.software.headline.no_tools", deviceCount(report.Machines))}
	}
	parts := joinedText{localized("reports.software.headline.reporting",
		deviceCount(report.Machines), deviceCount(report.Reporting), toolCount(len(report.Tools)))}
	if report.Drifted == 0 {
		parts = append(parts, localized("reports.software.headline.consistent"))
	} else {
		parts = append(parts, localized("reports.software.headline.drifted", report.Drifted))
	}
	if report.Misattributed > 0 {
		parts = append(parts, localized("reports.software.headline.misattributed", cellCount(report.Misattributed)))
	}
	return chineseSourceText{report.Headline, localized("reports.sentence_end", parts)}
}

// softwareReportNextStep is nil when the operator gives the report no next
// step.
func softwareReportNextStep(report operator.SoftwareReport) displayText {
	if report.NextStep == "" {
		return nil
	}
	var standIn localizedText
	switch {
	case report.Machines > 0 && report.Reporting < report.Machines:
		standIn = localized("reports.software.next.unreported", deviceCount(report.Machines-report.Reporting))
	case report.Misattributed > 0:
		standIn = localized("reports.software.next.misattributed")
	case report.Drifted > 0:
		standIn = localized("reports.software.next.drifted")
	}
	return chineseSourceText{report.NextStep, standIn}
}

// Profile titles and next steps reuse the stand-ins the Apps page shows for
// the same operator sentences.
var reportProfileStateIDs = map[operator.ProfileState]stateTextIDs{
	operator.ProfileInUse:       {"apps.profile_state.in_use", "reports.profile.state.in_use.meaning", ""},
	operator.ProfileRetiredOnly: {"apps.profile_state.retired_only", "reports.profile.state.retired_only.meaning", "apps.profile_state.retired_only.next"},
	operator.ProfileReplaced:    {"apps.profile_state.replaced", "reports.profile.state.replaced.meaning", ""},
	operator.ProfileUnassigned:  {"apps.profile_state.unassigned", "reports.profile.state.unassigned.meaning", "apps.profile_state.unassigned.next"},
}

func profileStateText(state operator.ProfileState) stateText {
	return operatorStateText(operator.ProfileStateTitle(state), operator.ProfileStateMeaning(state),
		operator.ProfileStateNextStep(state), reportProfileStateIDs[state])
}

var reportProfilePackageStateIDs = map[operator.ProfilePackageState]stateTextIDs{
	operator.ProfilePackageAssignedAndSeen: {"apps.profile_package_state.assigned_and_seen", "reports.profile.package.assigned_and_seen.meaning", ""},
	operator.ProfilePackageAssignedNotSeen: {"apps.profile_package_state.assigned_not_seen", "reports.profile.package.assigned_not_seen.meaning", "reports.profile.package.assigned_not_seen.next"},
	operator.ProfilePackageSeenNotAssigned: {"apps.profile_package_state.seen_not_assigned", "reports.profile.package.seen_not_assigned.meaning", "reports.profile.package.seen_not_assigned.next"},
	operator.ProfilePackageNeither:         {"apps.profile_package_state.neither", "reports.profile.package.neither.meaning", "reports.profile.package.neither.next"},
}

func profilePackageStateText(state operator.ProfilePackageState) stateText {
	return operatorStateText(operator.ProfilePackageStateTitle(state), operator.ProfilePackageStateMeaning(state),
		operator.ProfilePackageStateNextStep(state), reportProfilePackageStateIDs[state])
}

// profilePackageNextStep follows operator.ProfilePackageNextStep: a version
// measured on a copy that is not running is checked before anything else.
func profilePackageNextStep(pkg operator.ProfilePackage) displayText {
	if pkg.NextStep == "" {
		return nil
	}
	if pkg.SeenMisattributedOn > 0 {
		return chineseSourceText{pkg.NextStep, localized("reports.profile.package.next.misattributed")}
	}
	return chineseSourceText{pkg.NextStep, localized(reportProfilePackageStateIDs[pkg.State].next)}
}

// profileRowHeadline follows the operator's line for one profile revision.
func profileRowHeadline(row operator.ProfileRow) displayText {
	parts := joinedText{localized("reports.profile.row.name", row.ProfileID, row.Revision)}
	switch {
	case row.AssignedOn > 0 && row.RetiredOn > 0:
		parts = append(parts, localized("reports.profile.row.worn_and_retired", deviceCount(row.AssignedOn), deviceCount(row.RetiredOn)))
	case row.AssignedOn > 0:
		parts = append(parts, localized("reports.profile.row.worn", deviceCount(row.AssignedOn)))
	case row.RetiredOn > 0:
		parts = append(parts, localized("reports.profile.row.retired_only", row.RetiredOn))
	default:
		parts = append(parts, localized("reports.profile.row.unworn"))
	}
	if len(row.Packages) == 0 {
		parts = append(parts, localized("reports.profile.row.no_packages"))
		return chineseSourceText{row.Headline, localized("reports.sentence_end", parts)}
	}
	unknown, misattributed := 0, 0
	for _, pkg := range row.Packages {
		if pkg.State == operator.ProfilePackageNeither {
			unknown++
		}
		if pkg.SeenMisattributedOn > 0 {
			misattributed++
		}
	}
	parts = append(parts, localized("reports.profile.row.packages", packageVersionCount(len(row.Packages))))
	if unknown > 0 {
		parts = append(parts, localized("reports.profile.row.unknown", unknown))
	}
	if misattributed > 0 {
		parts = append(parts, localized("reports.profile.row.misattributed", misattributed))
	}
	return chineseSourceText{row.Headline, localized("reports.sentence_end", parts)}
}

// profileReportHeadline follows operator.ProfileReportHeadline.
func profileReportHeadline(report operator.ProfileReport) displayText {
	if report.Published == 0 {
		return chineseSourceText{report.Headline, localized("reports.profile.headline.none")}
	}
	parts := joinedText{localized("reports.profile.headline.published",
		profileRevisionCount(report.Published), deviceCount(report.Machines), deviceCount(report.Wearing))}
	if report.Bare > 0 {
		parts = append(parts, localized("reports.profile.headline.bare", deviceCount(report.Bare)))
	}
	if report.Unassigned > 0 {
		parts = append(parts, localized("reports.profile.headline.unassigned", report.Unassigned))
	}
	if report.SeenMisattributed > 0 {
		parts = append(parts, localized("reports.profile.headline.misattributed", cellCount(report.SeenMisattributed)))
	}
	return chineseSourceText{report.Headline, localized("reports.sentence_end", parts)}
}
