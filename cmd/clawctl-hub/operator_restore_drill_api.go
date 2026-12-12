package main

import (
	"errors"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/restoredrill"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type restoreDrillPreviewBody struct{}

type restoreDrillApplyBody struct {
	PreviewDigest *string `json:"preview_digest"`
	Confirm       *string `json:"confirm"`
	Reason        *string `json:"reason"`
}

func (h *hub) handlePreviewOperatorRestoreDrill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "restore drill preview takes no query parameters")
		return
	}
	if !operatorJSONContentType(r) {
		writeErr(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
		return
	}
	var body restoreDrillPreviewBody
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := h.retentionOperator().PreviewRestoreDrill(r.Context(), time.Now().UTC())
	if err != nil {
		writeRestoreDrillDependencyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleCreateOperatorRestoreDrill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor := operatorActor(r)
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		h.rejectOperatorRestoreDrillTransport(w, r, actor, http.StatusBadRequest, "BAD_REQUEST", "restore drill create takes no query parameters")
		return
	}
	if !operatorJSONContentType(r) {
		h.rejectOperatorRestoreDrillTransport(w, r, actor, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
		return
	}
	var body restoreDrillApplyBody
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		h.rejectOperatorRestoreDrillTransport(w, r, actor, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	if body.PreviewDigest == nil || body.Confirm == nil || body.Reason == nil {
		h.rejectOperatorRestoreDrillTransport(w, r, actor, http.StatusBadRequest, "BAD_REQUEST", "restore drill create must list every field")
		return
	}
	result, err := h.retentionOperator().ApplyRestoreDrill(r.Context(), operator.RestoreDrillApplyRequest{
		PreviewDigest: *body.PreviewDigest, Confirm: *body.Confirm, Reason: *body.Reason,
		IdempotencyKey: r.Header.Get("Idempotency-Key"), Actor: actor,
	})
	if err != nil {
		var rejection *store.OperatorRequestError
		if errors.As(err, &rejection) && rejection.Replayed {
			w.Header().Set("Idempotency-Replayed", "true")
		}
		if errors.Is(err, restoredrill.ErrNoBackup) || errors.Is(err, restoredrill.ErrUnsafeBackup) ||
			errors.Is(err, restoredrill.ErrVerification) {
			writeRestoreDrillDependencyError(w, err)
			return
		}
		status, code, detail := operator.HTTPError(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator restore drill create failed: %v", err)
		}
		writeErr(w, status, code, detail)
		return
	}
	status := http.StatusAccepted
	if result.Replayed {
		status = http.StatusOK
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, status, result)
}

func (h *hub) handleListOperatorRestoreDrills(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	limit, err := restoreDrillListLimit(r.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "invalid restore drill operation limit")
		return
	}
	result, err := h.retentionOperator().RestoreDrillOperations(limit)
	if err != nil {
		log.Printf("operator restore drill list failed: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read restore drill operations")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleGetOperatorRestoreDrill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "restore drill operation detail takes no query parameters")
		return
	}
	result, err := h.retentionOperator().RestoreDrillOperation(r.PathValue("id"))
	if errors.Is(err, store.ErrRestoreDrillNotFound) {
		writeErr(w, http.StatusNotFound, "RESTORE_DRILL_NOT_FOUND", "restore drill operation not found")
		return
	}
	if err != nil {
		log.Printf("operator restore drill detail failed: %v", err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read restore drill operation")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func operatorJSONContentType(r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mediaType == "application/json"
}

func restoreDrillListLimit(u *url.URL) (int, error) {
	if u == nil || (u.ForceQuery && u.RawQuery == "") {
		return 0, errors.New("invalid query")
	}
	values, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return 0, err
	}
	for key := range values {
		if key != "limit" {
			return 0, errors.New("unknown query")
		}
	}
	if _, ok := values["limit"]; !ok {
		return 0, nil
	}
	if len(values["limit"]) != 1 || values["limit"][0] == "" {
		return 0, errors.New("invalid limit")
	}
	limit, err := strconv.Atoi(values["limit"][0])
	if err != nil || limit < 1 || limit > store.MaxRestoreDrillReadLimit {
		return 0, errors.New("invalid limit")
	}
	return limit, nil
}

func writeRestoreDrillDependencyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, restoredrill.ErrNoBackup):
		writeErr(w, http.StatusConflict, operator.RestoreDrillFailureNoBackup, "no backup is available to verify")
	case errors.Is(err, restoredrill.ErrUnsafeBackup):
		writeErr(w, http.StatusServiceUnavailable, operator.RestoreDrillFailureUnsafeBackup, "the latest backup cannot be opened safely right now")
	default:
		log.Printf("operator restore drill dependency failed: %v", err)
		writeErr(w, http.StatusServiceUnavailable, "RESTORE_DRILL_UNAVAILABLE", "restore drills are unavailable right now")
	}
}

func (h *hub) rejectOperatorRestoreDrillTransport(w http.ResponseWriter, r *http.Request, actor operator.Actor,
	status int, code, detail string,
) {
	h.recordOperatorTransportRejection(r, actor, store.AuditEntry{
		Action: store.AuditRestoreDrill, Subject: "restore drill",
	}, code, detail)
	writeErr(w, status, code, detail)
}
