package main

import (
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// handleAgentCredential exchanges the Agent's current credential for a new
// one after an operator asked for a rotation. authed already proved the
// bearer belongs to machineID; the store also requires it to be the current
// credential, not a pending or previous one. The response carries the new
// credential once; it is never logged or stored in plaintext.
func (h *hub) handleAgentCredential(w http.ResponseWriter, r *http.Request, machineID string) {
	var req model.AgentCredentialRequest
	if !decode(w, r, &req) {
		return
	}
	if req.SchemaVersion != model.SchemaVersion {
		writeErr(w, http.StatusBadRequest, model.ErrBadSchemaVersion,
			"this Hub accepts only schema_version=1; upgrade the agent")
		return
	}
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	token, err := h.store.IssueAgentCredential(machineID, bearer, h.clientIP.Resolve(r))
	if errors.Is(err, store.ErrCredentialRotationNotRequested) {
		writeErr(w, http.StatusConflict, model.ErrCredentialRotationNotRequested,
			"no credential rotation is waiting for this machine, or this is not its current credential")
		return
	}
	if err != nil {
		h.writeStoreError(w, "issue agent credential", machineID, err)
		return
	}
	log.Printf("issued a new agent credential machine=%s; the current one works until the agent uses it", machineID)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, model.AgentCredentialResponse{
		SchemaVersion: model.SchemaVersion, MachineID: machineID, AgentToken: token,
	})
}
