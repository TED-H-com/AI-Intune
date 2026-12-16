package main

import (
	"log"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// handleGetOperatorOpenClawInstalls answers with the latest OpenClaw
// observation of every active machine, the same read as Apps > OpenClaw.
func (h *hub) handleGetOperatorOpenClawInstalls(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "OpenClaw installs takes no query parameters")
		return
	}
	result, err := operator.New(h.store).OpenClawInstalls(time.Now().UTC())
	if err != nil {
		log.Printf("failed to read OpenClaw installs: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read OpenClaw installs")
		return
	}
	writeJSON(w, http.StatusOK, result)
}
