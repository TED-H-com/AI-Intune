package main

import (
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

func (h *hub) handleListOperatorStaleMachines(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	principal, ok := operatorauth.PrincipalFromContext(r.Context())
	if !ok || !principal.Has(operatorauth.View) {
		writeErr(w, http.StatusForbidden, "CAPABILITY_REQUIRED", "registry read permission required")
		return
	}
	cursor, err := operator.ParseStaleMachineReviewQuery(r.URL.RawQuery, r.URL.ForceQuery)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "registry cleanup query is invalid; open the first page again")
		return
	}
	// Current operator view grants cover the whole Hub, including machine reads.
	result, err := h.controlPlaneService().ListStaleMachineCandidates(time.Now().UTC(), cursor, func(string) bool { return principal.Has(operatorauth.View) })
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read registry cleanup")
		return
	}
	writeJSON(w, http.StatusOK, result)
}
