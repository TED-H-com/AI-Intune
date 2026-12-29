package main

import (
	"errors"
	"io"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func (h *hub) handleUsageBatches(w http.ResponseWriter, r *http.Request, machineID string) {
	defer r.Body.Close()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, model.UsageBatchMaxBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, model.ErrUsageBatchTooLarge, model.UsageBatchSizeMessage)
		} else {
			writeErr(w, http.StatusBadRequest, "BAD_REQUEST", jsonReadMessage)
		}
		return
	}
	var b *model.UsageBatch
	if err := aipolicy.DecodeStrict(raw, &b); err != nil || b == nil {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "Send one usage-batch/v1 JSON object.")
		return
	}
	receipt, replayed, err := h.store.RecordUsageBatch(machineID, *b, h.store.Now().UTC())
	if err != nil {
		var refusal *model.UsageBatchError
		if !errors.As(err, &refusal) {
			h.writeStoreError(w, "record usage batch", machineID, err)
			return
		}
		status := http.StatusBadRequest
		switch refusal.Code {
		case model.ErrUsageBatchTooLarge:
			status = http.StatusRequestEntityTooLarge
		case model.ErrUsageDigestConflict:
			status = http.StatusConflict
		}
		writeErr(w, status, refusal.Code, refusal.Message)
		return
	}
	status := http.StatusCreated
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
		status = http.StatusOK
	}
	writeJSON(w, status, receipt)
}
