package main

import (
	"mime"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func decodeMachineIdentityInput(w http.ResponseWriter, r *http.Request, body any) bool {
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "Remove query parameters.")
		return false
	}
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Use application/json.")
		return false
	}
	if rejection := decodeOperatorBody(w, r, body); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return false
	}
	return true
}

func (h *hub) handlePreviewOperatorMachineIdentity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input operator.MachineIdentityPreviewInput
	if !decodeMachineIdentityInput(w, r, &input) {
		return
	}
	result, err := h.controlPlaneService().PreviewMachineIdentity(r.PathValue("id"), input)
	if err != nil {
		status, code, message := operator.HTTPError(err)
		writeErr(w, status, code, message)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handlePutOperatorMachineIdentity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input operator.MachineIdentityInput
	if !decodeMachineIdentityInput(w, r, &input) {
		return
	}
	result, err := h.controlPlaneService().AcceptMachineIdentity(r.PathValue("id"), r.Header.Get("Idempotency-Key"), input, operatorActor(r))
	if err != nil {
		status, code, message := operator.HTTPError(err)
		writeErr(w, status, code, message)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusOK, result)
}
