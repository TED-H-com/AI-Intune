package main

import (
	"errors"
	"log"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// updateRingPausePreviewOperatorRequest asks what pausing a ring would stop.
// The reason is required and shown back on the ring page.
type updateRingPausePreviewOperatorRequest struct {
	Reason string `json:"reason"`
}

// updateRingPauseOperatorRequest applies a pause that a preview showed. The
// preview digest and revision tie it to that preview.
type updateRingPauseOperatorRequest struct {
	Reason           string `json:"reason"`
	ExpectedRevision *int64 `json:"expected_revision"`
	PreviewDigest    string `json:"preview_digest"`
}

type updateRingResumePreviewOperatorRequest struct{}

// updateRingResumeOperatorRequest clears a ring's pause. Deployments that
// the pause stopped stay paused until someone continues each one.
type updateRingResumeOperatorRequest struct {
	ExpectedRevision *int64 `json:"expected_revision"`
	PreviewDigest    string `json:"preview_digest"`
}

func (h *hub) handlePreviewOperatorUpdateRingPause(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !updateRingPauseTransportOK(w, r, func(status int, code, detail string) { writeErr(w, status, code, detail) }) {
		return
	}
	var body updateRingPausePreviewOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	h.previewOperatorUpdateRingPause(w, r, store.UpdateRingActionPause, body.Reason)
}

func (h *hub) handlePreviewOperatorUpdateRingResume(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !updateRingPauseTransportOK(w, r, func(status int, code, detail string) { writeErr(w, status, code, detail) }) {
		return
	}
	var body updateRingResumePreviewOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	h.previewOperatorUpdateRingPause(w, r, store.UpdateRingActionResume, "")
}

func (h *hub) previewOperatorUpdateRingPause(w http.ResponseWriter, r *http.Request, action, reason string) {
	result, err := operator.New(h.store).PreviewUpdateRingPause(operator.UpdateRingPausePreviewRequest{
		Ring: r.PathValue("ring"), Action: action, Reason: reason,
	})
	if err != nil {
		writeOperatorUpdateRingPauseError(w, err, action+" preview")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleOperatorUpdateRingPause(w http.ResponseWriter, r *http.Request) {
	actor := operatorActor(r)
	w.Header().Set("Cache-Control", "no-store")
	reject := func(status int, code, detail string) {
		h.rejectOperatorUpdateRingPauseTransport(w, r, actor, store.AuditRingPause, status, code, detail)
	}
	if !updateRingPauseTransportOK(w, r, reject) {
		return
	}
	var body updateRingPauseOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		reject(rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).ApplyUpdateRingPause(operator.UpdateRingPauseRequest{
		Ring: r.PathValue("ring"), Action: store.UpdateRingActionPause, Reason: body.Reason,
		ExpectedRevision: body.ExpectedRevision, PreviewDigest: body.PreviewDigest,
		IdempotencyKey: r.Header.Get("Idempotency-Key"), Actor: actor,
	})
	writeOperatorUpdateRingPauseResult(w, result, err, store.UpdateRingActionPause)
}

func (h *hub) handleOperatorUpdateRingResume(w http.ResponseWriter, r *http.Request) {
	actor := operatorActor(r)
	w.Header().Set("Cache-Control", "no-store")
	reject := func(status int, code, detail string) {
		h.rejectOperatorUpdateRingPauseTransport(w, r, actor, store.AuditRingResume, status, code, detail)
	}
	if !updateRingPauseTransportOK(w, r, reject) {
		return
	}
	var body updateRingResumeOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		reject(rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).ApplyUpdateRingPause(operator.UpdateRingPauseRequest{
		Ring: r.PathValue("ring"), Action: store.UpdateRingActionResume,
		ExpectedRevision: body.ExpectedRevision, PreviewDigest: body.PreviewDigest,
		IdempotencyKey: r.Header.Get("Idempotency-Key"), Actor: actor,
	})
	writeOperatorUpdateRingPauseResult(w, result, err, store.UpdateRingActionResume)
}

// updateRingPauseTransportOK refuses a query string and any body that is not
// JSON before the request reaches the Store.
func updateRingPauseTransportOK(w http.ResponseWriter, r *http.Request, reject func(status int, code, detail string)) bool {
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		reject(http.StatusBadRequest, "BAD_REQUEST", "update ring pause takes no query parameters")
		return false
	}
	return operatorDeploymentJSONMediaType(w, r, reject)
}

// rejectOperatorUpdateRingPauseTransport records a transport rejection
// without occupying the idempotency ledger, so the same key works once the
// request is corrected.
func (h *hub) rejectOperatorUpdateRingPauseTransport(w http.ResponseWriter, r *http.Request,
	actor operator.Actor, action store.AuditAction, status int, code, detail string,
) {
	subject := r.PathValue("ring")
	if subject != "canary" && subject != "stable" {
		subject = "update ring"
	}
	h.recordOperatorTransportRejection(r, actor, store.AuditEntry{Action: action, Subject: subject}, code, detail)
	writeErr(w, status, code, detail)
}

func writeOperatorUpdateRingPauseResult(w http.ResponseWriter, result operator.UpdateRingPauseResult, err error, action string) {
	if err != nil {
		writeOperatorUpdateRingPauseError(w, err, action)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusOK, result)
}

func writeOperatorUpdateRingPauseError(w http.ResponseWriter, err error, action string) {
	status, code, detail := operator.HTTPError(err)
	switch {
	case errors.Is(err, operator.ErrUnknownUpdateRing):
		status, code, detail = http.StatusNotFound, "UPDATE_RING_NOT_FOUND", "update ring not found; the rings are canary and stable"
	case errors.Is(err, operator.ErrInvalidUpdateRingPause):
		status, code, detail = http.StatusBadRequest, "BAD_UPDATE_RING_REQUEST", "invalid update ring pause request"
	}
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) && rejection.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	if status == http.StatusInternalServerError {
		log.Printf("operator update ring %s failed: %v", action, err)
	}
	writeErr(w, status, code, detail)
}
