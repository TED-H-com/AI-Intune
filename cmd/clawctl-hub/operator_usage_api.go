package main

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (h *hub) handleUsageReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	machine, days, err := parseUsageReportRequest(r)
	var report store.UsageReport
	if err == nil {
		report, err = operator.New(h.store).UsageReport(machine, days, h.store.Now().UTC())
	}
	if errors.Is(err, store.ErrInvalidUsageReport) {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "Check the query parameters.")
		return
	}
	if err != nil {
		writeSettingErr(w, "AI usage", err)
		return
	}
	writeAIResult(w, report, err, false, false)
}

func parseUsageReportRequest(r *http.Request) (string, int, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || r.URL.ForceQuery {
		return "", 0, store.ErrInvalidUsageReport
	}
	var days int
	for key, values := range q {
		if len(values) != 1 {
			return "", 0, store.ErrInvalidUsageReport
		}
		value := values[0]
		switch key {
		case "days":
			days, err = strconv.Atoi(value)
			if !validOperatorChangeQueryText(value, 2) || err != nil || strconv.Itoa(days) != value || days < 1 || days > operator.MaxUsageReportDays {
				return "", 0, store.ErrInvalidUsageReport
			}
		case "machine":
			if !validOperatorChangeQueryText(value, 256) {
				return "", 0, store.ErrInvalidUsageReport
			}
		default:
			return "", 0, store.ErrInvalidUsageReport
		}
	}
	return q.Get("machine"), days, nil
}
