package main

import (
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (h *hub) handleOperatorFindings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || r.URL.ForceQuery {
		writeErr(w, 400, "BAD_REQUEST", "Use a valid findings query.")
		return
	}
	for key, v := range query {
		if len(v) != 1 || key != "status" && key != "machine" && key != "code" && key != "cursor" && key != "limit" {
			writeErr(w, 400, "BAD_REQUEST", "Use status, machine, code, limit or cursor once each.")
			return
		}
	}
	q := operator.FindingQuery{Status: query.Get("status"), Machine: query.Get("machine"), Code: query.Get("code"), Cursor: query.Get("cursor")}
	if query.Has("limit") {
		q.Limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil || q.Limit < 1 || q.Limit > 100 {
			writeErr(w, 400, "BAD_REQUEST", "Set limit to 1 through 100.")
			return
		}
	}
	principal, _ := operatorauth.PrincipalFromContext(r.Context())
	grant := operator.MachineActionGrant{Operate: principal.Has(operatorauth.Operate), Admin: principal.Has(operatorauth.Admin)}
	page, err := operator.New(h.store).Findings(r.Context(), q, operator.FindingActionContext{
		Now: time.Now().UTC(), Granted: grant, OperatorTailnetUserID: principal.TailnetUserID, Links: h.agentLinks,
	})
	if err != nil {
		h.writeFindingError(w, nil, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func findingBody(w http.ResponseWriter, r *http.Request, apply bool) (store.FindingRequest, bool) {
	var body store.FindingRequest
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeErr(w, 400, "BAD_REQUEST", "Remove query parameters.")
		return body, false
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeErr(w, 415, "UNSUPPORTED_MEDIA_TYPE", "Set Content-Type to application/json.")
		return body, false
	}
	// Track presence separately so an empty value cannot introduce a field
	// from a different operation into a preview or a reopen.
	var fields struct {
		ForSeconds    *int64  `json:"for_seconds"`
		ItemIDs       []int64 `json:"item_ids"`
		Reason        string  `json:"reason"`
		Decision      *string `json:"decision"`
		Until         *string `json:"until"`
		PreviewDigest *string `json:"preview_digest"`
	}
	if rejection := decodeOperatorBody(w, r, &fields); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return body, false
	}
	body.ForSeconds = fields.ForSeconds
	body.ItemIDs, body.Reason = fields.ItemIDs, fields.Reason
	body.Reopen = strings.HasPrefix(r.URL.Path, "/v1/operator/findings/reopen")
	if body.Reopen && (fields.Decision != nil || fields.Until != nil) {
		writeErr(w, 400, "BAD_REQUEST", "Omit decision and until when reopening items.")
		return body, false
	}
	if fields.PreviewDigest != nil {
		if !apply {
			writeErr(w, 400, "BAD_REQUEST", "Omit preview_digest when requesting a preview.")
			return body, false
		}
		body.PreviewDigest = *fields.PreviewDigest
	}
	if fields.Decision != nil {
		body.Decision = *fields.Decision
	}
	if fields.Until != nil {
		until, err := time.Parse(time.RFC3339, *fields.Until)
		if err != nil {
			writeErr(w, 400, "BAD_REQUEST", "Set until to an RFC3339 deadline.")
			return body, false
		}
		body.Until = &until
	}
	return body, true
}

func (h *hub) handlePreviewOperatorFindings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	body, ok := findingBody(w, r, false)
	if !ok {
		return
	}
	result, err := operator.New(h.store).PreviewFindings(body)
	if err != nil {
		h.writeFindingError(w, body.ItemIDs, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) handleApplyOperatorFindings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	body, ok := findingBody(w, r, true)
	if !ok {
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if len(r.Header.Values("Idempotency-Key")) != 1 {
		key = ""
	}
	result, err := operator.New(h.store).ApplyFindings(body, key, operatorActor(r))
	if err != nil {
		h.writeFindingError(w, body.ItemIDs, err)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) writeFindingError(w http.ResponseWriter, ids []int64, err error) {
	status, code, detail := operator.HTTPError(err)
	if !operator.IsFindingStateError(code) {
		writeErr(w, status, code, detail)
		return
	}
	const message = "Nothing changed. Some selected items changed since the preview. List findings and preview again."
	states, err := h.store.FindingDecisionStates(ids)
	if err != nil {
		states = make([]store.FindingItem, len(ids))
		for i, id := range ids {
			states[i] = store.FindingItem{ItemID: id, Status: "unavailable"}
		}
	}
	result := operator.FindingStateError{APIError: model.APIError{Code: code, Message: message}}
	for _, item := range states {
		state := operator.FindingState{
			ItemID: item.ItemID, MachineID: item.MachineID, DisplayName: item.DisplayName,
			Code: item.Code, CurrentState: item.Status,
		}
		switch {
		case item.Resolution == "retired":
			state.CurrentState = "retired"
		case item.Status == "resolved":
			state.CurrentState = "cleared"
		case item.Decision != nil:
			state.CurrentState, state.Until = item.Decision.Decision, &item.Decision.Until
		}
		result.Items = append(result.Items, state)
	}
	writeJSON(w, status, result)
}
