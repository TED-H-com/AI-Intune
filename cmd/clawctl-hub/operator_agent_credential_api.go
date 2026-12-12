package main

import (
	"errors"
	"log"
	"mime"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Operator API for one machine's Agent credential: read it, ask for a
// rotation, or revoke it. No response ever carries a credential or a hash.

type agentCredentialPreviewOperatorRequest struct{}

type agentCredentialRotationOperatorRequest struct {
	PreviewDigest string `json:"preview_digest"`
	Reason        string `json:"reason"`
}

type agentCredentialRevocationOperatorRequest struct {
	ConfirmDisplayName string `json:"confirm_display_name"`
	PreviewDigest      string `json:"preview_digest"`
	Reason             string `json:"reason"`
}

// agentCredentialOperatorRoutes mounts the five routes and returns their
// patterns for the route table.
func (h *hub) agentCredentialOperatorRoutes(mux *http.ServeMux) []string {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"GET /v1/operator/machines/{id}/credential", h.handleGetOperatorAgentCredential},
		{"POST /v1/operator/machines/{id}/credential-rotation-preview", h.handlePreviewOperatorAgentCredential(operator.AgentCredentialActionRotate)},
		{"POST /v1/operator/machines/{id}/credential-rotations", h.handleApplyOperatorAgentCredential(operator.AgentCredentialActionRotate)},
		{"POST /v1/operator/machines/{id}/credential-revocation-preview", h.handlePreviewOperatorAgentCredential(operator.AgentCredentialActionRevoke)},
		{"POST /v1/operator/machines/{id}/credential-revocations", h.handleApplyOperatorAgentCredential(operator.AgentCredentialActionRevoke)},
	}
	patterns := make([]string, 0, len(routes))
	for _, route := range routes {
		mux.HandleFunc(route.pattern, route.handler)
		patterns = append(patterns, route.pattern)
	}
	return patterns
}

func (h *hub) handleGetOperatorAgentCredential(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "agent credential read takes no query parameters")
		return
	}
	result, err := operator.New(h.store).AgentCredential(r.PathValue("id"))
	if err != nil {
		writeOperatorAgentCredentialError(w, err, "read", r.PathValue("id"))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handlePreviewOperatorAgentCredential(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.ForceQuery || r.URL.RawQuery != "" {
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "agent credential preview takes no query parameters")
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeErr(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
			return
		}
		var body agentCredentialPreviewOperatorRequest
		if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
			writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
			return
		}
		service := operator.New(h.store)
		preview := service.PreviewAgentCredentialRotation
		if action == operator.AgentCredentialActionRevoke {
			preview = service.PreviewAgentCredentialRevocation
		}
		result, err := preview(r.PathValue("id"))
		if err != nil {
			writeOperatorAgentCredentialError(w, err, action+" preview", r.PathValue("id"))
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func (h *hub) handleApplyOperatorAgentCredential(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		actor := operatorActor(r)
		if r.URL.ForceQuery || r.URL.RawQuery != "" {
			h.rejectOperatorAgentCredentialTransport(w, r, actor, action, http.StatusBadRequest, "BAD_REQUEST",
				"agent credential "+action+" takes no query parameters")
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			h.rejectOperatorAgentCredentialTransport(w, r, actor, action, http.StatusUnsupportedMediaType,
				"UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
			return
		}
		req := operator.AgentCredentialRequest{
			MachineID: r.PathValue("id"), IdempotencyKey: r.Header.Get("Idempotency-Key"), Actor: actor,
		}
		service := operator.New(h.store)
		apply := service.RotateAgentCredential
		if action == operator.AgentCredentialActionRevoke {
			var body agentCredentialRevocationOperatorRequest
			if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
				h.rejectOperatorAgentCredentialTransport(w, r, actor, action, rejection.Status, rejection.Code, rejection.Detail)
				return
			}
			req.ConfirmDisplayName, req.PreviewDigest, req.Reason = body.ConfirmDisplayName, body.PreviewDigest, body.Reason
			apply = service.RevokeAgentCredential
		} else {
			var body agentCredentialRotationOperatorRequest
			if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
				h.rejectOperatorAgentCredentialTransport(w, r, actor, action, rejection.Status, rejection.Code, rejection.Detail)
				return
			}
			req.PreviewDigest, req.Reason = body.PreviewDigest, body.Reason
		}
		result, err := apply(req)
		if err != nil {
			writeOperatorAgentCredentialError(w, err, action, r.PathValue("id"))
			return
		}
		if result.Replayed {
			w.Header().Set("Idempotency-Replayed", "true")
			writeJSON(w, http.StatusOK, result)
			return
		}
		writeJSON(w, http.StatusCreated, result)
	}
}

func writeOperatorAgentCredentialError(w http.ResponseWriter, err error, operation, machineID string) {
	status, code, detail := operator.HTTPError(err)
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) && rejection.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	if status == http.StatusInternalServerError {
		log.Printf("operator agent credential %s failed machine=%q: %v", operation, machineID, err)
	}
	writeErr(w, status, code, detail)
}

func (h *hub) rejectOperatorAgentCredentialTransport(w http.ResponseWriter, r *http.Request,
	actor operator.Actor, action string, status int, code, detail string,
) {
	machineID := r.PathValue("id")
	subject := machineID
	if machine, err := h.store.GetMachine(machineID); err == nil {
		subject = machine.DisplayName
	}
	auditAction := store.AuditAgentCredentialRotate
	if action == operator.AgentCredentialActionRevoke {
		auditAction = store.AuditAgentCredentialRevoke
	}
	h.recordOperatorTransportRejection(r, actor, store.AuditEntry{
		Action: auditAction, MachineID: machineID, Subject: subject,
	}, code, detail)
	writeErr(w, status, code, detail)
}
