package web

// The update report page answers, for every active device, which OpenClaw
// version it was asked for, which one it runs, where its newest deployment
// stands and what holds it back.
//
// It renders operator.UpdateReport as read. The view only puts each hold into
// the page's language and builds the filter links; it never decides on its own
// whether a device is held, so the page, the API, the CLI and the CSV cannot
// disagree about one device.

import (
	"errors"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type updateReportView struct {
	Report     operator.UpdateReport
	ExportHref string
	// Filtered is true when the rows are a subset of the fleet, so the page
	// says how many it shows of how many.
	Filtered bool
	Rings    []updateReportLink
	// HeldOnly toggles the held filter and keeps the ring filter.
	HeldOnly updateReportLink
	Rows     []updateReportRowView
}

// updateReportLink is one filter choice. Filters are links, not a form: a
// form's "all rings" option would send ring= with no value, which the report
// refuses rather than reading as the whole fleet.
type updateReportLink struct {
	Label   localizedText
	Href    string
	Current bool
}

type updateReportRowView struct {
	Row  operator.UpdateReportRow
	Ring localizedText
	// DesiredVersion is the version asked for; when there is none,
	// DesiredNote says why.
	DesiredVersion string
	DesiredNote    displayText
	DesiredScope   displayText
	RunningVersion string
	RunningNote    displayText
	Deployment     *updateReportDeploymentView
	Holds          []updateReportHoldView
}

// updateReportHoldView is one hold in the page's language. Reason is a
// person's own words, shown as written under the sentence and never inside it:
// it reads in whatever language that person typed.
type updateReportHoldView struct {
	Text   displayText
	Reason string
}

type updateReportDeploymentView struct {
	ID    string
	State displayText
	// Place is where this device stands in it: its batch and job, or that the
	// deployment left it out.
	Place displayText
	// Expedited shows the badge the deployment page shows for a Stable
	// deployment that skipped the wait after Canary.
	Expedited bool
}

func (s *Server) updateReportRoutes(mux *http.ServeMux) []string {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"GET /reports/updates", s.updateReport},
		{"GET /reports/updates.csv", s.updateReportCSV},
	}
	patterns := make([]string, 0, len(routes))
	for _, route := range routes {
		mux.HandleFunc(route.pattern, route.handler)
		patterns = append(patterns, route.pattern)
	}
	return patterns
}

// updateReport shows what holds each device back from the next OpenClaw
// update, held devices first.
func (s *Server) updateReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	req, report, ok := s.readUpdateReport(w, r)
	if !ok {
		return
	}
	s.render(w, r, "update_report.html", page{
		TitleText: localized("reports.updates.heading"), Nav: "update-report",
		Now:          time.Now().Local().Format("2006-01-02 15:04"),
		UpdateReport: buildUpdateReportView(req, report),
	})
}

// updateReportCSV exports the rows the page shows with the same filters.
func (s *Server) updateReportCSV(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	_, report, ok := s.readUpdateReport(w, r)
	if !ok {
		return
	}
	s.writeReportCSV(w, r, operator.UpdateReportCSV(report), "failed to export the update report")
}

func (s *Server) readUpdateReport(w http.ResponseWriter, r *http.Request) (operator.UpdateReportRequest, operator.UpdateReport, bool) {
	// ⚠ A bare "?" or an unknown or repeated parameter is refused: read as the
	// whole fleet, a mistyped filter would look like an answer.
	if r.URL != nil && r.URL.ForceQuery && r.URL.RawQuery == "" {
		s.reportQueryError(w, r, http.StatusBadRequest, localized("gaps.link_invalid"))
		return operator.UpdateReportRequest{}, operator.UpdateReport{}, false
	}
	rawQuery := ""
	if r.URL != nil {
		rawQuery = r.URL.RawQuery
	}
	req, err := operator.ParseUpdateReportQuery(rawQuery)
	if err != nil {
		s.reportQueryError(w, r, http.StatusBadRequest, localized("gaps.link_invalid"))
		return operator.UpdateReportRequest{}, operator.UpdateReport{}, false
	}
	report, err := s.operator.UpdateReport(req, time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrInvalidUpdateReport) {
			s.reportReadError(w, r, http.StatusBadRequest, "/reports", localized("gaps.report_unavailable"))
			return operator.UpdateReportRequest{}, operator.UpdateReport{}, false
		}
		s.fail(w, r, "failed to read the update report", err)
		return operator.UpdateReportRequest{}, operator.UpdateReport{}, false
	}
	return req, report, true
}

func buildUpdateReportView(req operator.UpdateReportRequest, report operator.UpdateReport) *updateReportView {
	view := &updateReportView{
		Report:     report,
		ExportHref: operator.UpdateReportExportPath(req),
		Filtered:   req.Ring != "" || req.HeldOnly,
		Rows:       make([]updateReportRowView, 0, len(report.Rows)),
	}
	for _, choice := range []struct {
		ring    string
		labelID string
	}{
		{"", "reports.updates.filter.all_rings"},
		{"canary", "update_rings.ring.canary"},
		{"stable", "update_rings.ring.stable"},
		{operator.UpdateReportRingNone, "reports.updates.ring.none"},
	} {
		view.Rings = append(view.Rings, updateReportLink{
			Label:   localized(choice.labelID),
			Href:    updateReportPagePath(operator.UpdateReportRequest{Ring: choice.ring, HeldOnly: req.HeldOnly}),
			Current: req.Ring == choice.ring,
		})
	}
	view.HeldOnly = updateReportLink{
		Label:   localized("reports.updates.filter.held_only"),
		Href:    updateReportPagePath(operator.UpdateReportRequest{Ring: req.Ring, HeldOnly: !req.HeldOnly}),
		Current: req.HeldOnly,
	}
	for _, row := range report.Rows {
		view.Rows = append(view.Rows, buildUpdateReportRow(row))
	}
	return view
}

// updateReportPagePath is the page with req's filters. It shares its query
// with the export path, so a filter the page shows is the filter it exports.
func updateReportPagePath(req operator.UpdateReportRequest) string {
	exportPath := operator.UpdateReportExportPath(req)
	return "/reports/updates" + exportPath[len("/reports/updates.csv"):]
}

func buildUpdateReportRow(row operator.UpdateReportRow) updateReportRowView {
	out := updateReportRowView{Row: row, Ring: localized("reports.updates.ring.none")}
	if row.Ring != nil {
		out.Ring = localized(updateRingLabelID(*row.Ring))
	}
	switch {
	case row.DesiredRemoval:
		out.DesiredNote = localized("reports.updates.desired.removal")
	case row.DesiredVersion != nil:
		out.DesiredVersion = *row.DesiredVersion
	case row.DesiredScope != nil:
		out.DesiredNote = localized("reports.updates.desired.no_version")
	default:
		out.DesiredNote = localized("reports.updates.desired.none")
	}
	if row.DesiredScope != nil {
		if *row.DesiredScope == "ring" {
			out.DesiredScope = localized("reports.updates.scope.ring")
		} else {
			out.DesiredScope = localized("reports.updates.scope.machine")
		}
	}
	switch {
	case row.RunningVersion != nil:
		out.RunningVersion = *row.RunningVersion
	case row.RunningReportedAt != nil:
		out.RunningNote = localized("update_rings.openclaw.not_running")
	default:
		out.RunningNote = localized("update_rings.openclaw.not_reported")
	}
	if last := row.LastDeployment; last != nil {
		deployment := &updateReportDeploymentView{ID: last.DeploymentID, State: deploymentStateText(last.State), Expedited: last.Expedited}
		switch {
		case last.BatchNo == 0:
			deployment.Place = localized("reports.updates.deployment.left_out")
		case last.JobState != nil:
			deployment.Place = localized("reports.updates.deployment.job", last.BatchNo, jobStateText(deploy.JobState(*last.JobState)))
		default:
			deployment.Place = localized("reports.updates.deployment.batch_not_open", last.BatchNo)
		}
		out.Deployment = deployment
	}
	for _, hold := range row.Holds {
		view := updateReportHoldView{Text: updateHoldText(hold)}
		if hold.Reason != nil {
			view.Reason = *hold.Reason
		}
		out.Holds = append(out.Holds, view)
	}
	return out
}

// updateHoldText puts one hold into the page's language from its typed
// fields. The English sentence the Hub carries is for the API and the CSV.
func updateHoldText(hold operator.UpdateHold) displayText {
	id := ""
	if hold.DeploymentID != nil {
		id = *hold.DeploymentID
	}
	code := ""
	if hold.Code != nil {
		code = *hold.Code
	}
	switch hold.Kind {
	case operator.UpdateHoldNoRing:
		return localized("reports.updates.hold.no_ring")
	case operator.UpdateHoldMonitorOnly:
		return localized("reports.updates.hold.monitor_only")
	case operator.UpdateHoldNoncompliant:
		return localized("reports.updates.hold.noncompliant")
	case operator.UpdateHoldRingPaused:
		return localized("reports.updates.hold.ring_paused")
	case operator.UpdateHoldExcluded:
		return localized("reports.updates.hold.excluded", id, exclusionReason(code))
	case operator.UpdateHoldDeploymentPaused:
		switch code {
		case store.DeploymentPauseOperator:
			return localized("reports.updates.hold.paused.operator", id)
		case store.DeploymentPauseRing:
			return localized("reports.updates.hold.paused.ring", id)
		case operator.UpdateDeploymentPauseFailedBatch:
			return localized("reports.updates.hold.paused.failed_batch", id)
		case operator.UpdateDeploymentPauseCanaryHold:
			return localized("reports.updates.hold.paused.canary_hold", id)
		default:
			return localized("reports.updates.hold.paused.other", id, code)
		}
	case operator.UpdateHoldJobFailed:
		return localized("reports.updates.hold.job_failed", id, jobStateText(deploy.JobState(code)))
	}
	return verbatimText(hold.Sentence)
}
