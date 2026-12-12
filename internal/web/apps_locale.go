package web

import (
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func init() {
	funcs["profileReportCaveat"] = profileReportCaveat
	funcs["profileReportNextStep"] = profileReportNextStep
	funcs["profileRowTitle"] = profileRowTitle
	funcs["profileRowNextStep"] = profileRowNextStep
	funcs["profilePackageTitle"] = profilePackageTitle
	funcs["artifactStatusLabelID"] = artifactStatusLabelID
	funcs["artifactFetchStateLabelID"] = artifactFetchStateLabelID
	funcs["artifactFetchPhaseLabelID"] = artifactFetchPhaseLabelID
}

// profileStateTextIDs names the catalog stand-ins for the sentences the
// operator writes for each profile row state. nextStep is "" for a state
// whose row asks nothing of the admin.
var profileStateTextIDs = map[operator.ProfileState]struct{ title, nextStep string }{
	operator.ProfileInUse:       {"apps.profile_state.in_use", ""},
	operator.ProfileRetiredOnly: {"apps.profile_state.retired_only", "apps.profile_state.retired_only.next"},
	operator.ProfileReplaced:    {"apps.profile_state.replaced", ""},
	operator.ProfileUnassigned:  {"apps.profile_state.unassigned", "apps.profile_state.unassigned.next"},
}

var profilePackageStateTextIDs = map[operator.ProfilePackageState]string{
	operator.ProfilePackageAssignedAndSeen: "apps.profile_package_state.assigned_and_seen",
	operator.ProfilePackageAssignedNotSeen: "apps.profile_package_state.assigned_not_seen",
	operator.ProfilePackageSeenNotAssigned: "apps.profile_package_state.seen_not_assigned",
	operator.ProfilePackageNeither:         "apps.profile_package_state.neither",
}

func profileReportCaveat(report operator.ProfileReport) chineseSourceText {
	return chineseSourceText{report.Caveat, localized("apps.profile_report.caveat")}
}

// profileReportNextStep follows the order in which the operator picks the
// report's next step, so the stand-in names the same step.
func profileReportNextStep(report operator.ProfileReport) chineseSourceText {
	neither := false
	for _, count := range report.PackageStates {
		neither = neither || count.State == operator.ProfilePackageNeither && count.Count > 0
	}
	id := "apps.profile_report.next.unassigned"
	switch {
	case report.Published == 0:
		id = "apps.profile_report.next.publish"
	case neither:
		id = "apps.profile_report.next.neither"
	case report.SeenMisattributed > 0:
		id = "apps.profile_report.next.misattributed"
	}
	return chineseSourceText{report.NextStep, localized(id)}
}

func profileRowTitle(row operator.ProfileRow) chineseSourceText {
	return chineseSourceText{row.Title, localized(profileStateTextIDs[row.State].title)}
}

func profileRowNextStep(row operator.ProfileRow) chineseSourceText {
	return chineseSourceText{row.NextStep, localized(profileStateTextIDs[row.State].nextStep)}
}

func profilePackageTitle(pkg operator.ProfilePackage) chineseSourceText {
	return chineseSourceText{pkg.Title, localized(profilePackageStateTextIDs[pkg.State])}
}

var artifactStatusLabelIDs = map[operator.ArtifactReadStatus]string{
	operator.ArtifactAvailableUnverified: "apps.artifact_status.available_unverified",
	operator.ArtifactReady:               "apps.artifact_status.ready",
	operator.ArtifactUnavailable:         "apps.artifact_status.unavailable",
	operator.ArtifactInvalid:             "apps.artifact_status.invalid",
}

var artifactFetchStateLabelIDs = map[store.ArtifactFetchState]string{
	store.ArtifactFetchQueued:    "apps.fetch_state.queued",
	store.ArtifactFetchRunning:   "apps.fetch_state.running",
	store.ArtifactFetchSucceeded: "apps.fetch_state.succeeded",
	store.ArtifactFetchFailed:    "apps.fetch_state.failed",
}

// A queued operation's phase is queued too, so the phase reuses the state's
// label.
var artifactFetchPhaseLabelIDs = map[store.ArtifactFetchPhase]string{
	store.ArtifactFetchPhaseQueued:      "apps.fetch_state.queued",
	store.ArtifactFetchPhaseDownloading: "apps.fetch_phase.downloading",
	store.ArtifactFetchPhaseVerifying:   "apps.fetch_phase.verifying",
	store.ArtifactFetchPhasePublishing:  "apps.fetch_phase.publishing",
	store.ArtifactFetchPhaseComplete:    "apps.fetch_phase.complete",
}

// artifactStatusLabelID is "" for a status the catalog has no label for; the
// page shows that value as data. The fetch label IDs below work the same way.
func artifactStatusLabelID(status operator.ArtifactReadStatus) string {
	return artifactStatusLabelIDs[status]
}

func artifactFetchStateLabelID(state store.ArtifactFetchState) string {
	return artifactFetchStateLabelIDs[state]
}

func artifactFetchPhaseLabelID(phase store.ArtifactFetchPhase) string {
	return artifactFetchPhaseLabelIDs[phase]
}

// artifactFetchPackage is one package the fetch form offers. Label is the
// product name, the same in every language.
type artifactFetchPackage struct{ Name, Label string }

// FetchPackages lists the packages the Hub can fetch, in the order the form
// offers them.
func (appsSurfacePage) FetchPackages() []artifactFetchPackage {
	return []artifactFetchPackage{
		{"openclaw", "OpenClaw"},
		{"hermes-agent", "Hermes Agent"},
		{"node-runtime", "Node runtime"},
		{"claude-code", "Claude Code"},
		{"codex", "Codex"},
		{"grok", "Grok"},
		{"bat-server", "BAT Server"},
		{"antigravity", "Antigravity"},
	}
}
