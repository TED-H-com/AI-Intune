package web

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Removing AI-Intune's copy of an app. The device page lists what the Agent
// last measured under AI-Intune's own install roots and offers a removal for
// each copy that is there; the review page shows what the store decided for
// each device, in the page's language, before anything changes. The store
// makes every decision, so the console, the operator API and the CLI agree.

// managedAppRow is one app AI-Intune installed on the device, as measured.
type managedAppRow struct {
	PackageID, Release, Error string
	Title                     displayText
	Present                   bool
	// Effect names what removing it does beyond deleting AI-Intune's copy
	// (store.PackageRemovalEffect): BAT Server's service, token and data go
	// with it; the Node runtime leaves a Node of the user's own alone; Hermes
	// Agent's data stays. On a Mac, OpenClaw's reads openclaw_launchd; on
	// Windows, openclaw_task.
	Effect     string
	MeasuredAt time.Time
}

// managedAppsView is the device page panel. Manage is true when this
// operator may ask for a removal; MonitorOnly and Retired say why not.
type managedAppsView struct {
	MachineID            string
	Rows                 []managedAppRow
	Manage               bool
	MonitorOnly, Retired bool
}

// osFamily is the device's OS family (scriptcatalog.OSFamily), which picks
// the OpenClaw sentence: a Mac's copy runs from a LaunchAgent and a Windows
// PC's from the installer's scheduled task, not systemd.
func managedAppsViewFrom(machineID, osFamily string, measured []store.FleetManagedPackage, manage, monitorOnly, retired bool) *managedAppsView {
	view := &managedAppsView{MachineID: machineID, Manage: manage && !monitorOnly && !retired,
		MonitorOnly: monitorOnly, Retired: retired}
	for _, m := range measured {
		at := m.ReceivedAt
		if at.IsZero() {
			at = m.MeasuredAt
		}
		effect := store.PackageRemovalEffect(m.PackageID)
		if effect == "openclaw" && osFamily == "darwin" {
			effect = "openclaw_launchd"
		}
		if effect == "openclaw" && osFamily == "windows" {
			effect = "openclaw_task"
		}
		view.Rows = append(view.Rows, managedAppRow{
			PackageID: m.PackageID, Title: packageTitleText(m.PackageID), Release: m.Current,
			Error: m.Error, Present: m.Present && m.Error == "", MeasuredAt: at,
			Effect: effect,
		})
	}
	return view
}

// packageRemovalDeviceRow is one device on the review page.
type packageRemovalDeviceRow struct {
	MachineID, DisplayName string
	OutcomeText, Sentence  localizedText
	Tone                   string
	MeasuredAt             *time.Time
}

// packageRemovalReview is the review page before a removal.
type packageRemovalReview struct {
	Preview operator.PackageRemovalPreview
	// Title is the app's name in the page's language.
	Title          displayText
	Devices        []packageRemovalDeviceRow
	ScopeText      localizedText
	Back           string
	Reason         string
	IdempotencyKey string
}

// Changes is how many devices the removal records, with or without a job.
func (v packageRemovalReview) Changes() int { return v.Preview.Removing + v.Preview.AlreadyAbsent }

var packageRemovalOutcomeIDs = map[store.PackageRemovalOutcome]struct{ label, tone string }{
	store.PackageRemovalRemove:        {"packages.removal.outcome.remove", "amber"},
	store.PackageRemovalAlreadyAbsent: {"packages.removal.outcome.already_absent", "green"},
	store.PackageRemovalRefused:       {"packages.removal.outcome.refused", "red"},
}

// packageTitleTextIDs names the packages whose name is not a product name, so
// the console says it in the page's language. The store's Title stays the
// English name the API and the CLI show.
var packageTitleTextIDs = map[string]string{
	"node-runtime": "packages.title.node_runtime",
}

// packageTitleText is the name people know a package by, in the page's
// language. A product name stays as it is.
func packageTitleText(packageID string) displayText {
	if id, ok := packageTitleTextIDs[packageID]; ok {
		return nameText{localized(id)}
	}
	return verbatimText(store.PackageTitle(packageID))
}

// packageTitleIn is packageTitleText rendered in the request's language, for
// a refusal page whose subject is plain text.
func packageTitleIn(r *http.Request, packageID string) string {
	title, err := packageTitleText(packageID).render(navigationLocaleFromRequest(r))
	if err != nil {
		return store.PackageTitle(packageID)
	}
	return title
}

// packageRemovalSentence says in the page's language what the store decided
// for one device. Each sentence names the same facts as the store's English
// Detail, which the API and the CLI show.
func packageRemovalSentence(packageID string, title displayText, d operator.PackageRemovalDevice) localizedText {
	switch d.Outcome {
	case store.PackageRemovalRemove:
		switch store.PackageRemovalEffect(packageID) {
		case store.PackageRemovalEffectBATServer:
			return localized("packages.removal.sentence.remove_bat_server")
		case store.PackageRemovalEffectNodeRuntime:
			return localized("packages.removal.sentence.remove_node_runtime")
		case store.PackageRemovalEffectOpenClaw:
			if d.HandBack {
				return openClawHandBackSentence(d)
			}
			switch d.OS {
			case "darwin":
				return localized("packages.removal.sentence.remove_openclaw_launchd")
			case "windows":
				return localized("packages.removal.sentence.remove_openclaw_task")
			}
			return localized("packages.removal.sentence.remove_openclaw")
		case store.PackageRemovalEffectHermes:
			return localized("packages.removal.sentence.remove_hermes")
		}
		return localized("packages.removal.sentence.remove", title)
	case store.PackageRemovalAlreadyAbsent:
		return localized("packages.removal.sentence.already_absent", title)
	}
	switch d.Refusal {
	case store.PackageRemovalRefusedRetired:
		return localized("packages.removal.refusal.retired")
	case store.PackageRemovalRefusedMonitorOnly:
		return localized("packages.removal.refusal.monitor_only")
	case store.PackageRemovalRefusedNeededBy:
		return localized("packages.removal.refusal.needed_by", packageTitleText(d.NeededBy), title, title)
	case store.PackageRemovalRefusedUnsupportedPackage:
		var removable localizedList
		for _, id := range store.RemovablePackages() {
			removable = append(removable, packageTitleText(id))
		}
		return localized("packages.removal.refusal.unsupported_package", title, removable)
	case store.PackageRemovalRefusedUnsupportedOS:
		var supported localizedList
		for _, family := range store.RemovalOS(packageID) {
			supported = append(supported, osFamilyText(family))
		}
		if d.OS == "" {
			return localized("packages.removal.refusal.unknown_os", title, supported)
		}
		return localized("packages.removal.refusal.unsupported_os", title, supported, osFamilyText(d.OS))
	case store.PackageRemovalRefusedNoCheckin:
		return localized("packages.removal.refusal.no_checkin")
	case store.PackageRemovalRefusedJobsDisabled:
		return localized("packages.removal.refusal.jobs_disabled")
	case store.PackageRemovalRefusedAgentTooOld:
		if d.Path != "" {
			// The Agent can remove the app but not hand it back to the
			// user's own service at Path.
			return localized("packages.removal.refusal.agent_too_old_handback", title, d.Path)
		}
		return localized("packages.removal.refusal.agent_too_old", title)
	case store.PackageRemovalRefusedJobPending:
		return localized("packages.removal.refusal.job_pending", title)
	case store.PackageRemovalRefusedNotMeasured:
		if d.Path != "" {
			return localized("packages.removal.refusal.own_not_measured", title)
		}
		return localized("packages.removal.refusal.not_measured")
	case store.PackageRemovalRefusedMeasurementFailed:
		// The Agent's own error text stays as the Agent wrote it.
		return localized("packages.removal.refusal.measurement_failed", title, measurementError(d.Detail))
	case store.PackageRemovalRefusedInstalledElsewhere:
		if d.Path == "" {
			return localized("packages.removal.refusal.installed_elsewhere_unknown", title)
		}
		return localized("packages.removal.refusal.installed_elsewhere", title, d.Path)
	case store.PackageRemovalRefusedOwnService:
		// The Agent's reason stays as the Agent wrote it.
		return localized("packages.removal.refusal.own_service", title, d.Path, title, d.OwnReason, title)
	}
	return localized("packages.removal.refusal.other", d.Detail)
}

// osFamilyText names an operating system family (linux, darwin, windows) as
// people write it; a family the console does not know stays as reported.
func osFamilyText(family string) any {
	switch family {
	case "linux":
		return localized("apps.os.linux")
	case "darwin":
		return localized("apps.os.darwin")
	case "windows":
		return localized("apps.os.windows")
	}
	return family
}

// openClawHandBackSentence says what handing OpenClaw back to the user's own
// service does, with both versions and, where it applies, that the user's own
// version is older or cannot be compared.
func openClawHandBackSentence(d operator.PackageRemovalDevice) localizedText {
	sentence := localized("packages.removal.sentence.handback_openclaw_own_copy", d.OwnVersion, d.OwnNode)
	if d.Release != "" {
		sentence = localized("packages.removal.sentence.handback_openclaw", d.OwnVersion, d.OwnNode, d.Release)
	}
	switch d.HandBackCaveat {
	case store.HandBackCaveatOwnVersionOlder:
		return localized("packages.removal.sentence.with_caveat", sentence, localized("packages.removal.sentence.handback_older"))
	case store.HandBackCaveatVersionOrderUnknown:
		return localized("packages.removal.sentence.with_caveat", sentence,
			localized("packages.removal.sentence.handback_order_unknown"))
	}
	return sentence
}

// measurementError is the Agent's own error inside the store's sentence.
func measurementError(detail string) string {
	if _, after, ok := strings.Cut(detail, " on this device: "); ok {
		return after
	}
	return detail
}

func packageRemovalReviewFrom(preview operator.PackageRemovalPreview, scope localizedText, back, reason, key string) *packageRemovalReview {
	review := &packageRemovalReview{Preview: preview, Title: packageTitleText(preview.PackageID), ScopeText: scope, Back: back, Reason: reason, IdempotencyKey: key}
	for _, d := range preview.Devices {
		ids := packageRemovalOutcomeIDs[d.Outcome]
		review.Devices = append(review.Devices, packageRemovalDeviceRow{
			MachineID: d.MachineID, DisplayName: d.DisplayName, OutcomeText: localized(ids.label),
			Sentence: packageRemovalSentence(preview.PackageID, review.Title, d),
			Tone:     ids.tone, MeasuredAt: d.MeasuredAt,
		})
	}
	return review
}

func (s *Server) packageRemovalRoutes(mux *http.ServeMux) []string {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"POST /apps/packages/{id}/removal-preview", s.previewPackageRemoval},
		{"POST /apps/packages/{id}/removals", s.applyPackageRemoval},
	}
	patterns := make([]string, 0, len(routes))
	for _, route := range routes {
		mux.HandleFunc(route.pattern, route.handler)
		patterns = append(patterns, route.pattern)
	}
	return patterns
}

// packageRemovalBack is where the operator came from: the device page for one
// device, the install report for a channel.
func packageRemovalBack(scopeType, scopeID string) string {
	if scopeType == "machine" && scopeID != "" {
		return "/machines/" + scopeID + "#managed-apps"
	}
	return "/reports/install"
}

func (s *Server) previewPackageRemoval(w http.ResponseWriter, r *http.Request) {
	packageID := r.PathValue("id")
	scopeType, scopeID := r.FormValue("scope_type"), r.FormValue("scope_id")
	back := packageRemovalBack(scopeType, scopeID)
	failed := localized("packages.removal.preview_failed")
	subject := packageTitleIn(r, packageID)
	reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
	if reasonErr != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, subject, back, failed, localized("action.refusal.reason"))
		return
	}
	preview, err := s.operator.PreviewPackageRemoval(packageID, scopeType, scopeID)
	if errors.Is(err, store.ErrNotFound) {
		s.renderRefusal(w, r, http.StatusNotFound, subject, back, failed, localized("action.refusal.machine_not_found"))
		return
	}
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "app removal preview", subject, back, failed)
		return
	}
	key, err := operator.NewIdempotencyKey("web-package-removal")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, subject, back, failed, localized("flows.refusal.request_key"))
		return
	}
	scope := localized("packages.removal.scope.channel", preview.ScopeID)
	if preview.ScopeType == "machine" {
		name := preview.ScopeID
		if len(preview.Devices) == 1 && preview.Devices[0].DisplayName != "" {
			name = preview.Devices[0].DisplayName
		}
		scope = localized("packages.removal.scope.machine", name)
	}
	w.Header().Set("Cache-Control", "no-store")
	returnTo := back
	if preview.ScopeType == "machine" {
		returnTo = "/machines/" + preview.ScopeID + "?section=apps-and-credentials"
	}
	s.render(w, r, "package_removal_review.html", page{
		ReturnTo: returnTo,
		Title:    "Remove " + preview.PackageTitle, TitleText: localized("packages.removal.page", packageTitleText(packageID)),
		Nav: "machines-detail", Now: time.Now().Local().Format("2006-01-02 15:04"),
		PackageRemovalReview: packageRemovalReviewFrom(preview, scope, back, reason, key),
	})
}

func (s *Server) applyPackageRemoval(w http.ResponseWriter, r *http.Request) {
	packageID := r.PathValue("id")
	scopeType, scopeID := r.FormValue("scope_type"), r.FormValue("scope_id")
	back := packageRemovalBack(scopeType, scopeID)
	req := operator.PackageRemovalRequest{
		PackageID: packageID, ScopeType: scopeType, ScopeID: scopeID,
		PreviewDigest: r.FormValue("preview_digest"), Reason: r.FormValue("reason"),
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	}
	if _, err := s.operator.RemovePackage(req); err != nil {
		s.renderOperatorRefusal(w, r, err, "app removal", packageTitleIn(r, packageID), back,
			localized("packages.removal.failed"))
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func init() {
	operatorRefusalTexts[store.OperatorCodePackageNotFound] = localized("packages.removal.refusal.package_not_found")
	operatorRefusalTexts[store.OperatorCodePackageRemovalNoDevice] = localized("packages.removal.refusal.no_device")
}

// machineOSFamily is the device's OS family from the OS it last reported,
// or "" when it has reported none.
func machineOSFamily(detail operator.MachineDetailResult) string {
	if detail.Identity.Value == nil {
		return ""
	}
	return scriptcatalog.OSFamily(detail.Identity.Value.OS.Text)
}
