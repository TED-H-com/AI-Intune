package main

import (
	"errors"
	"log"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// updateRingSoakPreviewOperatorRequest asks what changing how long Stable
// waits after Canary would do. The reason is required and kept in the audit.
type updateRingSoakPreviewOperatorRequest struct {
	BusinessDays int    `json:"business_days"`
	Reason       string `json:"reason"`
}

// updateRingSoakOperatorRequest applies a soak change that a preview showed.
// The preview digest and revision tie it to that preview.
type updateRingSoakOperatorRequest struct {
	BusinessDays     int    `json:"business_days"`
	Reason           string `json:"reason"`
	ExpectedRevision *int64 `json:"expected_revision"`
	PreviewDigest    string `json:"preview_digest"`
}

func (h *hub) handlePreviewOperatorUpdateRingSoak(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !updateRingSoakTransportOK(w, r, func(status int, code, detail string) { writeErr(w, status, code, detail) }) {
		return
	}
	var body updateRingSoakPreviewOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).PreviewUpdateRingSoak(operator.UpdateRingSoakPreviewRequest{
		Ring: r.PathValue("ring"), BusinessDays: body.BusinessDays, Reason: body.Reason,
	})
	if err != nil {
		writeOperatorUpdateRingSoakError(w, err, "preview")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleOperatorUpdateRingSoak(w http.ResponseWriter, r *http.Request) {
	actor := operatorActor(r)
	w.Header().Set("Cache-Control", "no-store")
	reject := func(status int, code, detail string) {
		h.rejectOperatorUpdateRingPauseTransport(w, r, actor, store.AuditRingSoak, status, code, detail)
	}
	if !updateRingSoakTransportOK(w, r, reject) {
		return
	}
	var body updateRingSoakOperatorRequest
	if rejection := decodeOperatorBody(w, r, &body); rejection != nil {
		reject(rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).ApplyUpdateRingSoak(operator.UpdateRingSoakRequest{
		Ring: r.PathValue("ring"), BusinessDays: body.BusinessDays, Reason: body.Reason,
		ExpectedRevision: body.ExpectedRevision, PreviewDigest: body.PreviewDigest,
		IdempotencyKey: r.Header.Get("Idempotency-Key"), Actor: actor,
	})
	if err != nil {
		writeOperatorUpdateRingSoakError(w, err, "apply")
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusOK, result)
}

// updateRingSoakTransportOK refuses a query string and any body that is not
// JSON before the request reaches the Store.
func updateRingSoakTransportOK(w http.ResponseWriter, r *http.Request, reject func(status int, code, detail string)) bool {
	if r.URL.ForceQuery || r.URL.RawQuery != "" {
		reject(http.StatusBadRequest, "BAD_REQUEST", "update ring soak takes no query parameters")
		return false
	}
	return operatorDeploymentJSONMediaType(w, r, reject)
}

func writeOperatorUpdateRingSoakError(w http.ResponseWriter, err error, step string) {
	status, code, detail := operator.HTTPError(err)
	switch {
	case errors.Is(err, operator.ErrUnknownUpdateRing):
		status, code, detail = http.StatusNotFound, "UPDATE_RING_NOT_FOUND", "update ring not found; the rings are canary and stable"
	case errors.Is(err, operator.ErrInvalidUpdateRingSoak):
		status, code, detail = http.StatusBadRequest, "BAD_UPDATE_RING_SOAK",
			"only the stable ring has a soak, and business_days must be 1 to 10"
	}
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) && rejection.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	if status == http.StatusInternalServerError {
		log.Printf("operator update ring soak %s failed: %v", step, err)
	}
	writeErr(w, status, code, detail)
}
