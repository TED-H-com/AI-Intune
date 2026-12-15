package main

import (
	"errors"
	"log"
	"mime"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Operator API for removing AI-Intune's copy of an app from one device or one
// channel: preview what would change, then confirm with the preview digest.

type packageRemovalPreviewOperatorRequest struct {
	ScopeType string `json:"scope_type"`
	ScopeID   string `json:"scope_id"`
}

type packageRemovalOperatorRequest struct {
	ScopeType     string `json:"scope_type"`
	ScopeID       string `json:"scope_id"`
	PreviewDigest string `json:"preview_digest"`
	Reason        string `json:"reason"`
}

// packageRemovalOperatorRoutes mounts the two routes and returns their
// patterns for the route table.
func (h *hub) packageRemovalOperatorRoutes(mux *http.ServeMux) []string {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"POST /v1/operator/packages/{id}/removal-preview", h.handlePreviewOperatorPackageRemoval},
		{"POST /v1/operator/packages/{id}/removals", h.handleApplyOperatorPackageRemoval},
	}
	patterns := make([]string, 0, len(routes))
	for _, route := range routes {
		mux.HandleFunc(route.pattern, route.handler)
		patterns = append(patterns, route.pattern)
	}
	return patterns
}

func (h *hub) handlePreviewOperatorPackageRemoval(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "package removal preview takes no query parameters")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
		return
	}
	var body packageRemovalPreviewOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).PreviewPackageRemoval(r.PathValue("id"), body.ScopeType, body.ScopeID)
	if err != nil {
		writeOperatorPackageRemovalError(w, err, "preview", r.PathValue("id"))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleApplyOperatorPackageRemoval(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor := operatorActor(r)
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		h.rejectOperatorPackageRemovalTransport(w, r, actor, http.StatusBadRequest, "BAD_REQUEST",
			"package removal takes no query parameters")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		h.rejectOperatorPackageRemovalTransport(w, r, actor, http.StatusUnsupportedMediaType,
			"UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
		return
	}
	var body packageRemovalOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		h.rejectOperatorPackageRemovalTransport(w, r, actor, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).RemovePackage(operator.PackageRemovalRequest{
		PackageID: r.PathValue("id"), ScopeType: body.ScopeType, ScopeID: body.ScopeID,
		PreviewDigest: body.PreviewDigest, Reason: body.Reason,
		IdempotencyKey: r.Header.Get("Idempotency-Key"), Actor: actor,
	})
	if err != nil {
		writeOperatorPackageRemovalError(w, err, "apply", r.PathValue("id"))
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
		writeJSON(w, http.StatusOK, result)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func writeOperatorPackageRemovalError(w http.ResponseWriter, err error, operation, packageID string) {
	status, code, detail := operator.HTTPError(err)
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) && rejection.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	if status == http.StatusInternalServerError {
		log.Printf("operator package removal %s failed package=%q: %v", operation, packageID, err)
	}
	writeErr(w, status, code, detail)
}

func (h *hub) rejectOperatorPackageRemovalTransport(w http.ResponseWriter, r *http.Request,
	actor operator.Actor, status int, code, detail string,
) {
	h.recordOperatorTransportRejection(r, actor, store.AuditEntry{
		Action: store.AuditPackageRemoval, Subject: r.PathValue("id"),
	}, code, detail)
	writeErr(w, status, code, detail)
}
