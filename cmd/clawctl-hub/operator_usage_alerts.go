package main

import (
	"net/http"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (h *hub) handleUsageAlertSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor := operatorActor(r)
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeErr(w, 400, "BAD_REQUEST", "query parameters not supported")
		return
	}
	svc := h.operatorReportService()
	if r.Method == http.MethodGet {
		out, err := svc.UsageAlertSettings()
		if err != nil {
			writeSettingErr(w, "usage alerts", err)
			return
		}
		writeJSON(w, 200, out)
		return
	}
	if !h.requireAuditedJSON(w, r, actor, store.AuditUsageAlertSettings) {
		return
	}
	apply := !strings.HasSuffix(r.URL.Path, "/preview")
	var req store.UsageAlertSettingsRequest
	if apply {
		if rejection := decodeOperatorBody(w, r, &req); rejection != nil {
			h.rejectOperatorPolicyTransport(w, r, actor, store.AuditUsageAlertSettings, rejection.Status, rejection.Code, rejection.Detail)
			return
		}
		out, err := svc.ApplyUsageAlertSettings(req, r.Header.Get("Idempotency-Key"), actor)
		if err != nil {
			writeSettingErr(w, "usage alerts", err)
			return
		}
		if out.Replayed {
			w.Header().Set("Idempotency-Replayed", "true")
		}
		writeJSON(w, 200, out)
	} else {
		var body store.UsageAlertValues
		if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
			writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
			return
		}
		out, err := svc.PreviewUsageAlertSettings(body)
		if err != nil {
			writeSettingErr(w, "usage alerts", err)
			return
		}
		writeJSON(w, 200, out)
	}
}
