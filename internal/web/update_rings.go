package web

import (
	"errors"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// updateRingsBack is the Updates > Rings page, where every ring page and
// refusal sends the operator back.
const updateRingsBack = "/updates/rings"

// updateRingsPage is Updates > Rings: both rings in order and the active
// machines that no deployment reaches.
type updateRingsPage struct {
	Rings  []updateRingRow
	NoRing []operator.UpdateRingMember
}

// updateRingRow is one ring with the words the page shows for it.
type updateRingRow struct {
	operator.UpdateRingSummary
	// Step counts from 1: Canary is step 1 of 2.
	Step    int
	LabelID string
}

// updateRingPage is one ring with its members and deployments.
type updateRingPage struct {
	Ring              updateRingRow
	Members           []operator.UpdateRingMember
	RecentDeployments []operator.DeploymentSummary
	NoRingCount       int
}

// updateRingDeploymentsTable is what the shared deployments table renders:
// the page's locale and the deployments.
type updateRingDeploymentsTable struct {
	Locale      navigationLocaleView
	Deployments []operator.DeploymentSummary
}

// updateRingMembersTable is what the shared members table renders: the
// page's locale and the machines.
type updateRingMembersTable struct {
	EnrollmentTickets map[string]store.PendingEnrollmentTicket
	Locale            navigationLocaleView
	Members           []operator.UpdateRingMember
}

// WaitDays is how many business days the ring waits after Canary, or 0 for
// the ring that goes first.
func (r updateRingRow) WaitDays() int {
	if r.SoakBusinessDays == nil {
		return 0
	}
	return *r.SoakBusinessDays
}

func newUpdateRingRow(summary operator.UpdateRingSummary) updateRingRow {
	return updateRingRow{UpdateRingSummary: summary, Step: summary.Ordinal + 1, LabelID: updateRingLabelID(summary.Ring)}
}

func (s *Server) updateRingRoutes(mux *http.ServeMux) []string {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"GET " + updateRingsBack, s.updateRings},
		{"GET " + updateRingsBack + "/{ring}", s.updateRing},
		{"POST " + updateRingsBack + "/{ring}/pause-preview", s.previewUpdateRingPause},
		{"POST " + updateRingsBack + "/{ring}/pause", s.applyUpdateRingPause},
		{"POST " + updateRingsBack + "/{ring}/resume-preview", s.previewUpdateRingResume},
		{"POST " + updateRingsBack + "/{ring}/resume", s.applyUpdateRingResume},
		{"POST " + updateRingsBack + "/{ring}/soak-preview", s.previewUpdateRingSoak},
		{"POST " + updateRingsBack + "/{ring}/soak", s.applyUpdateRingSoak},
	}
	patterns := make([]string, 0, len(routes))
	for _, route := range routes {
		mux.HandleFunc(route.pattern, route.handler)
		patterns = append(patterns, route.pattern)
	}
	return patterns
}

func (s *Server) updateRings(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("gaps.link_invalid"))
		return
	}
	now := time.Now().UTC()
	result, err := s.operator.UpdateRings(now)
	if err != nil {
		s.fail(w, r, "failed to read update rings", err)
		return
	}
	view := &updateRingsPage{Rings: make([]updateRingRow, 0, len(result.Rings)), NoRing: result.NoRing}
	for _, ring := range result.Rings {
		view.Rings = append(view.Rings, newUpdateRingRow(ring))
	}
	tickets, err := s.store.PendingEnrollmentTickets(now)
	if err != nil {
		s.fail(w, r, "Read pending enrollment tickets", err)
		return
	}
	s.render(w, r, "update_rings.html", page{
		EnrollmentTickets: tickets,
		TitleText:         localized("update_rings.heading"), Nav: "updates-rings",
		Now:         now.Local().Format("2006-01-02 15:04"),
		UpdateRings: view,
	})
}

func (s *Server) updateRing(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("gaps.link_invalid"))
		return
	}
	now := time.Now().UTC()
	result, err := s.operator.UpdateRing(r.PathValue("ring"), now)
	if errors.Is(err, operator.ErrUnknownUpdateRing) {
		s.renderRefusal(w, r, http.StatusNotFound, "", updateRingsBack, localized("link.invalid"), localized("update_rings.not_found"))
		return
	}
	if err != nil {
		s.fail(w, r, "failed to read an update ring", err)
		return
	}
	tickets, err := s.store.PendingEnrollmentTickets(now)
	if err != nil {
		s.fail(w, r, "Read pending enrollment tickets", err)
		return
	}
	s.render(w, r, "update_ring.html", page{
		EnrollmentTickets: tickets,
		TitleText:         localized("update_ring.heading", localized(updateRingLabelID(result.Ring.Ring))), Nav: "updates-ring",
		Now: now.Local().Format("2006-01-02 15:04"),
		UpdateRing: &updateRingPage{
			Ring: newUpdateRingRow(result.Ring), Members: result.Members,
			RecentDeployments: result.RecentDeployments, NoRingCount: result.NoRingCount,
		},
	})
}

// updateRingLabelID names a ring. Only canary and stable reach a page; any
// other value would have been refused by the read.
func updateRingLabelID(ring string) string {
	if ring == "stable" {
		return "update_rings.ring.stable"
	}
	return "update_rings.ring.canary"
}

func init() {
	funcs["updateRingMembers"] = func(locale navigationLocaleView, members []operator.UpdateRingMember, tickets map[string]store.PendingEnrollmentTicket) updateRingMembersTable {
		return updateRingMembersTable{Locale: locale, Members: members, EnrollmentTickets: tickets}
	}
	funcs["updateRingDeployments"] = func(locale navigationLocaleView, deployments []operator.DeploymentSummary) updateRingDeploymentsTable {
		return updateRingDeploymentsTable{Locale: locale, Deployments: deployments}
	}
}
