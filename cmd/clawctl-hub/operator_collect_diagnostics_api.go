package main

import (
	"errors"
	"log"
	"mime"
	"net/http"
	"strconv"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type collectDiagnosticsPreviewOperatorRequest struct {
	ExecutionTimeoutSeconds int `json:"execution_timeout_seconds"`
}

type collectDiagnosticsOperatorRequest struct {
	ExecutionTimeoutSeconds int    `json:"execution_timeout_seconds"`
	ConfirmDisplayName      string `json:"confirm_display_name"`
	PreviewDigest           string `json:"preview_digest"`
	Reason                  string `json:"reason"`
}

func (h *hub) handlePreviewOperatorCollectDiagnostics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "collect diagnostics preview takes no query parameters")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
		return
	}
	var body collectDiagnosticsPreviewOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).PreviewCollectDiagnostics(operator.CollectDiagnosticsPreviewRequest{
		MachineID: r.PathValue("id"), ExecutionTimeoutSeconds: body.ExecutionTimeoutSeconds,
	})
	if err != nil {
		writeOperatorCollectDiagnosticsError(w, err, "preview", r.PathValue("id"))
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleCreateOperatorCollectDiagnostics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	actor := operatorActor(r)
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		h.rejectOperatorCollectDiagnosticsTransport(w, r, actor, http.StatusBadRequest, "BAD_REQUEST",
			"collect diagnostics apply takes no query parameters")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		h.rejectOperatorCollectDiagnosticsTransport(w, r, actor, http.StatusUnsupportedMediaType,
			"UNSUPPORTED_MEDIA_TYPE", "Content-Type must be application/json")
		return
	}
	var body collectDiagnosticsOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		h.rejectOperatorCollectDiagnosticsTransport(w, r, actor, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).CreateCollectDiagnostics(operator.CollectDiagnosticsRequest{
		MachineID: r.PathValue("id"), ExecutionTimeoutSeconds: body.ExecutionTimeoutSeconds,
		ConfirmDisplayName: body.ConfirmDisplayName, PreviewDigest: body.PreviewDigest,
		Reason: body.Reason, IdempotencyKey: r.Header.Get("Idempotency-Key"), Actor: actor,
	})
	if err != nil {
		writeOperatorCollectDiagnosticsError(w, err, "apply", r.PathValue("id"))
		return
	}
	status := http.StatusCreated
	if result.Replayed {
		status = http.StatusOK
		w.Header().Set("Idempotency-Replayed", "true")
	}
	w.Header().Set("Location", "/v1/operator/jobs/"+result.JobID)
	w.Header().Set("ETag", `"collect-diagnostics-revision-`+strconv.FormatInt(int64(result.Revision), 10)+`"`)
	writeJSON(w, status, result)
}

func writeOperatorCollectDiagnosticsError(w http.ResponseWriter, err error, operation, machineID string) {
	status, code, detail := operator.HTTPError(err)
	if errors.Is(err, store.ErrNotFound) {
		status, code, detail = http.StatusNotFound, store.OperatorCodeMachineNotFound, "machine not found"
	}
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) && rejection.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	if status == http.StatusInternalServerError {
		log.Printf("operator collect diagnostics %s failed machine=%q: %v", operation, machineID, err)
	}
	writeErr(w, status, code, detail)
}

func (h *hub) rejectOperatorCollectDiagnosticsTransport(w http.ResponseWriter, r *http.Request,
	actor operator.Actor, status int, code, detail string,
) {
	machineID := r.PathValue("id")
	subject := machineID
	if machine, err := h.store.GetMachine(machineID); err == nil {
		subject = machine.DisplayName
	}
	h.recordOperatorTransportRejection(r, actor, store.AuditEntry{
		Action: store.AuditCollectDiagnostics, MachineID: machineID, Subject: subject,
	}, code, detail)
	writeErr(w, status, code, detail)
}

// handleOperatorJobDiagnostics returns the redacted bundle a collect
// diagnostics job sent. It reports received=false until the Agent's bundle
// event arrives, and 404 for a job that is missing or of another kind.
func (h *hub) handleOperatorJobDiagnostics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "job diagnostics read takes no query parameters")
		return
	}
	result, err := operator.New(h.store).JobDiagnostics(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrDiagnosticsJobNotFound) {
			writeErr(w, http.StatusNotFound, "JOB_NOT_FOUND", "collect diagnostics job not found")
			return
		}
		log.Printf("failed to read operator job diagnostics job=%q: %v", r.PathValue("id"), err)
		writeErr(w, http.StatusInternalServerError, "INTERNAL", "failed to read the diagnostics bundle")
		return
	}
	writeJSON(w, http.StatusOK, result)
}
