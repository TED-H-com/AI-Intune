package main

import (
	"net/http"

	"github.com/TED-H-com/AI-Intune/docs/openapi"
)

const operatorOpenAPIPattern = "GET /v1/operator/openapi.json"

// handleOperatorOpenAPI serves the OpenAPI description of the operator API
// that was generated from, and checked against, this build's routes.
func (h *hub) handleOperatorOpenAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "the OpenAPI document takes no query parameters")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openapi.OperatorV1)
}
