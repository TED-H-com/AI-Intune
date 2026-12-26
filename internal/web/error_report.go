package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const errorRecordsPath = "/reports/errors/records"

type errorReportView struct {
	Since, Machine, Component string
	Summary                   operator.ErrorSummary
	Devices                   operator.ErrorDevices
	Limits                    operator.ErrorLimits
	Records                   *operator.ErrorRecords
	BackHref, NextHref        string
}

type deviceErrorView struct {
	Count       int64
	Href        string
	Unavailable bool
}

func (s *Server) deviceErrors(ctx context.Context, id string) *deviceErrorView {
	if !s.operator.ErrorIngestEnabled() {
		return nil
	}
	n, err := s.operator.DeviceErrorCount(ctx, id)
	return deviceErrorResult(id, n, err)
}

func deviceErrorResult(id string, n int64, err error) *deviceErrorView {
	if err != nil {
		return &deviceErrorView{Unavailable: true}
	}
	if n == 0 {
		return nil
	}
	return &deviceErrorView{Count: n, Href: "/reports/errors?machine=" + url.QueryEscape(id)}
}

func (s *Server) errorReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.operator.ErrorIngestEnabled() {
		http.NotFound(w, r)
		return
	}
	detail := r.URL.Path == errorRecordsPath
	q, err := operator.ParseErrorReportQuery(r.URL.RawQuery, detail)
	if err != nil {
		localizedHTTPError(w, r, http.StatusBadRequest, localized("gaps.link_invalid"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), store.ErrorReadTimeout)
	defer cancel()
	v := &errorReportView{Since: q.Since}
	v.Machine, _, _ = boundedtext.Scrub(q.Machine, operator.ErrorLabelBytes)
	v.Component, _, _ = boundedtext.Scrub(q.Component, operator.ErrorLabelBytes)
	if detail {
		var records operator.ErrorRecords
		records, err = s.operator.ErrorRecords(ctx, q)
		v.Records = &records
		if records.NextCursor != "" {
			q.Cursor = records.NextCursor
			v.NextHref = errorRecordsPath + "?" + q.Query()
		}
		q.Fingerprint, q.Cursor = "", ""
		v.BackHref = "/reports/errors"
		if raw := q.Query(); raw != "" {
			v.BackHref += "?" + raw
		}
	} else {
		v.Summary, err = s.operator.ErrorSummary(ctx, q)
		if err == nil {
			v.Devices, err = s.operator.ErrorDevices(ctx, q)
		}
		if err == nil {
			// Refusals are counted per device across all components.
			q.Component = ""
			v.Limits, err = s.operator.ErrorLimits(ctx, q)
		}
	}
	if errors.Is(err, operator.ErrInvalidErrorReport) {
		localizedHTTPError(w, r, http.StatusBadRequest, localized("gaps.link_invalid"))
		return
	}
	if err != nil {
		localizedHTTPError(w, r, http.StatusServiceUnavailable, localized("reports.errors.unavailable"))
		return
	}
	s.render(w, r, "error_report.html", page{
		TitleText: localized("reports.kind.errors"), Nav: "error-report",
		Now: time.Now().Local().Format("2006-01-02 15:04"), ErrorReport: v,
	})
}
