package web

import (
	"github.com/TED-H-com/AI-Intune/internal/maintenance"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// The machine disk page reads every word from the catalog. Scopes, ownership
// states, handoff blockers and category results are stored codes or store
// sentences; this file names the ones the Hub writes, and anything else shows
// as stored.

var diskScopeIDs = map[string]string{
	"user": "disk.scope.user",
	"root": "disk.scope.root",
}

var diskOwnershipStateIDs = map[string]string{
	"local-owned":      "disk.ownership.state.local_owned",
	"handoff-pending":  "disk.ownership.state.handoff_pending",
	"hub-owned":        "disk.ownership.state.hub_owned",
	"rollback-pending": "disk.ownership.state.rollback_pending",
	"rolled-back":      "disk.ownership.state.rolled_back",
}

// diskHandoffBlockerIDs names the sentences store.DiskOwnershipGet writes into
// HandoffBlockers. The operator API keeps the store's English sentence.
var diskHandoffBlockerIDs = map[string]string{
	"Prepare a disabled Hub apply schedule with the current policy and script.":  "disk.ownership.blocker.schedule",
	"Admin-installed reviewed root helper unavailable; scope stays local-owned.": "disk.ownership.blocker.root_helper",
	"A fresh known local timer observation is required.":                         "disk.ownership.blocker.observation",
	store.DiskCanaryIncomplete:                                                   "disk.ownership.blocker.canary",
}

var diskCategoryStatusIDs = map[string]string{
	"ok":      "disk.categories.status.ok",
	"skipped": "disk.categories.status.skipped",
	"error":   "disk.categories.status.error",
	"busy":    "disk.categories.status.busy",
}

func diskScopeText(scope string) displayText { return codeText(diskScopeIDs, scope) }
func diskOwnershipStateText(state string) displayText {
	return codeText(diskOwnershipStateIDs, state)
}
func diskHandoffBlockerText(blocker string) displayText {
	// The page states once, for all scopes, that disk changes are off.
	if blocker == "Enable disk writes in Hub configuration before handoff." {
		return nil
	}
	return codeText(diskHandoffBlockerIDs, blocker)
}
func diskCategoryStatusText(status string) displayText {
	return codeText(diskCategoryStatusIDs, status)
}

// diskIgnoredMountsText counts the undeclared mounts whose readings the Hub
// ignored, and is nil when it ignored none. The store stops counting at
// store.DiskIgnoredMountsCap, so that count reads as that many or more.
func diskIgnoredMountsText(count int) displayText {
	switch {
	case count <= 0:
		return nil
	case count >= store.DiskIgnoredMountsCap:
		return localized("disk.alerts.ignored_cap", store.DiskIgnoredMountsCap)
	case count == 1:
		return localized("disk.alerts.ignored_one", count)
	}
	return localized("disk.alerts.ignored", count)
}

// diskCategoryResultsView is one cleanup or preview result and the locale its
// table renders in.
type diskCategoryResultsView struct {
	Locale  navigationLocaleView
	Summary maintenance.Summary
}

func diskCategoryResults(locale navigationLocaleView, envelope *store.DiskSafeEnvelope) diskCategoryResultsView {
	view := diskCategoryResultsView{Locale: locale}
	if envelope != nil {
		view.Summary = envelope.Summary
	}
	return view
}

// diskTimerStateView is a systemd timer's installed, enabled and active state.
type diskTimerStateView struct {
	Locale                     navigationLocaleView
	Installed, Enabled, Active bool
}

func diskTimerState(locale navigationLocaleView, installed, enabled, active bool) diskTimerStateView {
	return diskTimerStateView{Locale: locale, Installed: installed, Enabled: enabled, Active: active}
}

// diskGrowthView is the disk growth panel: one line per measured mount.
type diskGrowthView struct {
	Locale navigationLocaleView
	Rows   []displayText
}

// diskGrowthPanel builds the growth panel in locale. Without a locale the
// panel renders in English.
func diskGrowthPanel(items []store.DiskGrowth, locale ...navigationLocaleView) diskGrowthView {
	view := diskGrowthView{}
	if len(locale) > 0 {
		view.Locale = locale[0]
	}
	for _, g := range items {
		switch {
		case !g.Known:
			view.Rows = append(view.Rows, localized("disk.growth.rate_unknown", g.Mount))
		case g.TimeToFullHours != nil:
			view.Rows = append(view.Rows, localized("disk.growth.rate_to_full", g.Mount, g.GBPerHour, g.WindowMinutes, g.CoverageMinutes, g.Samples, *g.TimeToFullHours))
		default:
			view.Rows = append(view.Rows, localized("disk.growth.rate_no_full", g.Mount, g.GBPerHour, g.WindowMinutes, g.CoverageMinutes, g.Samples))
		}
	}
	return view
}

func init() {
	funcs["diskScopeText"] = diskScopeText
	funcs["diskOwnershipStateText"] = diskOwnershipStateText
	funcs["diskHandoffBlockerText"] = diskHandoffBlockerText
	funcs["diskCategoryStatusText"] = diskCategoryStatusText
	funcs["diskIgnoredMountsText"] = diskIgnoredMountsText
	funcs["diskCategoryResults"] = diskCategoryResults
	funcs["diskGrowthPanel"] = diskGrowthPanel
	funcs["diskTimerState"] = diskTimerState
}
