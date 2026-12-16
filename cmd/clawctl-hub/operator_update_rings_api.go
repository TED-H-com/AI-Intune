package main

import (
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// handleGetOperatorUpdateRings answers with both update rings, their active
// and latest deployments, and the machines in no ring, the same read as the
// console's Updates > Rings page.
func (h *hub) handleGetOperatorUpdateRings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "update rings takes no query parameters")
		return
	}
	result, err := operator.New(h.store).UpdateRings(time.Now().UTC())
	if err != nil {
		log.Printf("failed to read update rings: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read update rings")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// handleGetOperatorUpdateRing answers with one ring, its members and its
// recent deployments, the same read as the console's ring page.
func (h *hub) handleGetOperatorUpdateRing(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "update ring takes no query parameters")
		return
	}
	ring := r.PathValue("ring")
	result, err := operator.New(h.store).UpdateRing(ring, time.Now().UTC())
	if err != nil {
		if errors.Is(err, operator.ErrUnknownUpdateRing) {
			writeErr(w, http.StatusNotFound, "UPDATE_RING_NOT_FOUND", "update ring not found; the rings are canary and stable")
			return
		}
		log.Printf("failed to read update ring %q: %v", ring, err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read update ring")
		return
	}
	writeJSON(w, http.StatusOK, result)
}
