package main

import (
	"log"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// handleGetOperatorFleetHealth answers with the same fleet health read as the
// dashboard: evidence that stopped arriving, devices where more than one
// Agent reports, and the Hub's own log for the last 24 hours. A section that
// cannot be read comes back with available false; only a read that cannot
// start at all is a 500.
func (h *hub) handleGetOperatorFleetHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "fleet health takes no query parameters")
		return
	}
	result, err := operator.New(h.store).FleetHealth(time.Now().UTC())
	if err != nil {
		log.Printf("failed to read operator fleet health: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read fleet health")
		return
	}
	writeJSON(w, http.StatusOK, result)
}
