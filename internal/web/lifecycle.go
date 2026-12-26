package web

import (
	"net/http"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// lifecyclePageView is the read-only registry cleanup review. Retirement stays
// on machine detail, which runs the canonical preview, confirmation and apply.
type lifecyclePageView struct {
	Rows      []lifecyclePageRow
	NextHref  string
	Continued bool
	Truncated bool
	Limit     int
}

type lifecyclePageRow struct {
	operator.StaleMachineReviewItem
	AgeHours int64
}

func (s *Server) lifecycle(w http.ResponseWriter, r *http.Request) {
	cursor, err := operator.ParseStaleMachineReviewQuery(r.URL.RawQuery, r.URL.ForceQuery)
	if err != nil {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("flows.registry_cleanup.query_invalid"))
		return
	}
	now := time.Now().UTC()
	access := accessFromRequest(r)
	result, err := s.operator.ListStaleMachineCandidates(now, cursor, func(string) bool { return access.CanView })
	if err != nil {
		s.fail(w, r, "讀取名冊整理失敗", err)
		return
	}
	view := &lifecyclePageView{Rows: []lifecyclePageRow{}, Continued: cursor != "", Truncated: result.Truncated, Limit: result.Limit}
	if result.NextCursor != nil {
		view.NextHref = "/machines/lifecycle?cursor=" + url.QueryEscape(*result.NextCursor)
	}
	for _, item := range result.Items {
		view.Rows = append(view.Rows, lifecyclePageRow{StaleMachineReviewItem: item, AgeHours: int64(now.Sub(item.CreatedAt) / time.Hour)})
	}
	s.render(w, r, "lifecycle.html", page{
		TitleText: localized("flows.registry_cleanup.page"), Nav: "machines-lifecycle",
		Now: now.Local().Format("2006-01-02 15:04"), Lifecycle: view,
	})
}
