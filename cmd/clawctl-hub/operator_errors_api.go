package main

import (
	"errors"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func (h *hub) handleOperatorErrorRecords(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s := h.operatorReportService()
	if !s.ErrorIngestEnabled() {
		writeErr(w, http.StatusNotFound, operator.ErrorRecordsOffCode, operator.ErrErrorRecordsOff.Error())
		return
	}
	q, err := operator.ParseErrorReportQuery(r.URL.RawQuery, r.URL.Path == "/v1/operator/error-records/records")
	var result any
	if err == nil {
		switch r.URL.Path {
		case "/v1/operator/error-records/summary":
			result, err = s.ErrorSummary(r.Context(), q)
		case "/v1/operator/error-records/devices":
			result, err = s.ErrorDevices(r.Context(), q)
		case "/v1/operator/error-records/limits":
			result, err = s.ErrorLimits(r.Context(), q)
		case "/v1/operator/error-records/records":
			result, err = s.ErrorRecords(r.Context(), q)
		}
	}
	writeOperatorErrorReport(w, result, err)
}

func writeOperatorErrorReport(w http.ResponseWriter, result any, err error) {
	switch {
	case errors.Is(err, operator.ErrInvalidErrorReport), errors.Is(err, operator.ErrErrorReportPeriod),
		errors.Is(err, operator.ErrErrorReportFingerprint), errors.Is(err, operator.ErrErrorReportFingerprintLength),
		errors.Is(err, operator.ErrErrorReportCursor):
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
	case err != nil:
		writeErr(w, http.StatusServiceUnavailable, "error_records_unavailable", "Error records are unavailable. Try again.")
	default:
		writeJSON(w, http.StatusOK, result)
	}
}
