package web

import (
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"net/http"
	"net/url"
	"strconv"
)

type diskReportView struct {
	Admin                bool
	Decisions            map[string]string
	Report               store.DiskReportPage
	Category, Confidence string
}

func (s *Server) diskReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		s.invalidDiskLink(w, r, localized("disk.invalid_list"))
		return
	}
	for k, v := range q {
		if len(v) != 1 || (k != "cursor" && k != "limit" && k != "category" && k != "confidence") {
			s.invalidDiskLink(w, r, localized("disk.invalid_list"))
			return
		}
	}
	limit := 100
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
	}
	if err != nil {
		s.invalidDiskLink(w, r, localized("disk.invalid_list"))
		return
	}
	actor := operator.ActorFromRequest(r, operator.SourceKindWeb)
	if p, ok := operatorauth.PrincipalFromContext(r.Context()); ok && p.Has(operatorauth.Admin) {
		actor.AuthCapability = "admin"
	}
	out, err := s.operator.DiskReportHumanFiltered(r.PathValue("id"), q.Get("cursor"), limit, q.Get("category"), q.Get("confidence"), actor)
	if err != nil {
		if status, _, _ := operator.HTTPError(err); status == http.StatusBadRequest {
			// Only a link with one filter says which filter was refused.
			detail := localized("disk.invalid_list")
			if len(q) == 1 && q.Has("category") {
				detail = queryFilterText("link.categories")
			} else if len(q) == 1 && q.Has("confidence") {
				detail = queryFilterText("link.confidence")
			}
			s.invalidDiskLink(w, r, detail)
			return
		}
		s.diskOpsError(w, r, err, "/")
		return
	}
	decisions, _ := s.operator.DiskReportDecisions(out.ID)
	s.render(w, r, "disk_report.html", page{Title: "Deep disk analysis", TitleText: localized("disk.report.heading"), Nav: "machines-detail", DiskReport: &diskReportView{Admin: humanWebAdmin(r) && s.store.MachineExecutionAllowed(out.MachineID) == nil, Decisions: decisions, Report: out, Category: q.Get("category"), Confidence: q.Get("confidence")}})
}
