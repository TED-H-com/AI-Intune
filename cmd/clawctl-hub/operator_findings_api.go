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
	"github.com/TED-H-com/AI-Intune/internal/web"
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
		h.writeFindingError(w, store.FindingRequest{}, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// The fields each finding route accepts, in the order a rejection lists them.
type findingDecisionPreviewFields struct {
	ItemIDs    []int64 `json:"item_ids"`
	Decision   *string `json:"decision"`
	ForSeconds *int64  `json:"for_seconds"`
	Until      *string `json:"until"`
	Reason     string  `json:"reason"`
}

type findingDecisionFields struct {
	ItemIDs       []int64 `json:"item_ids"`
	Decision      *string `json:"decision"`
	ForSeconds    *int64  `json:"for_seconds"`
	Until         *string `json:"until"`
	Reason        string  `json:"reason"`
	PreviewDigest *string `json:"preview_digest"`
}

type findingReopenPreviewFields struct {
	ItemIDs []int64 `json:"item_ids"`
	Reason  string  `json:"reason"`
}

type findingReopenFields struct {
	ItemIDs       []int64 `json:"item_ids"`
	Reason        string  `json:"reason"`
	PreviewDigest *string `json:"preview_digest"`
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
	// Each route accepts only its own fields, so an empty value cannot
	// introduce a field from a different operation into a preview or a reopen.
	var fields findingDecisionFields
	var rejection *operatorTransportRejection
	body.Reopen = strings.HasPrefix(r.URL.Path, "/v1/operator/findings/reopen")
	switch {
	case body.Reopen && apply:
		var reopen findingReopenFields
		rejection = decodeOperatorBody(w, r, &reopen)
		fields.ItemIDs, fields.Reason, fields.PreviewDigest = reopen.ItemIDs, reopen.Reason, reopen.PreviewDigest
	case body.Reopen:
		var reopen findingReopenPreviewFields
		rejection = decodeOperatorBody(w, r, &reopen)
		fields.ItemIDs, fields.Reason = reopen.ItemIDs, reopen.Reason
	case apply:
		rejection = decodeOperatorBody(w, r, &fields)
	default:
		var preview findingDecisionPreviewFields
		rejection = decodeOperatorBody(w, r, &preview)
		fields = findingDecisionFields{ItemIDs: preview.ItemIDs, Decision: preview.Decision,
			ForSeconds: preview.ForSeconds, Until: preview.Until, Reason: preview.Reason}
	}
	if rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return body, false
	}
	body.ForSeconds = fields.ForSeconds
	body.ItemIDs, body.Reason = fields.ItemIDs, fields.Reason
	if fields.PreviewDigest != nil {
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
		h.writeFindingError(w, body, err)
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
		h.writeFindingError(w, body, err)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *hub) writeFindingError(w http.ResponseWriter, req store.FindingRequest, err error) {
	status, code, detail := operator.HTTPError(err)
	if !operator.IsFindingStateError(code) {
		writeErr(w, status, code, detail)
		return
	}
	ids := req.ItemIDs
	states, err := h.store.FindingDecisionStates(ids)
	if err != nil {
		states = make([]store.FindingItem, len(ids))
		for i, id := range ids {
			states[i] = store.FindingItem{ItemID: id, Status: "unavailable"}
		}
	}
	items := operator.FindingStates(states)
	message := "Nothing changed. Some selected items changed since the preview. List findings and preview again."
	if req.PreviewDigest == "" {
		message = web.FindingPreviewRefusalEnglish(code, items)
	}
	writeJSON(w, status, operator.FindingStateError{APIError: model.APIError{Code: code, Message: message}, Items: items})
}
