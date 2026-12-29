package main

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func aiQuery(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !r.URL.ForceQuery && r.URL.RawQuery == "" {
		return "", true
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	v := q.Get(name)
	if name == "" || err != nil || len(q) != 1 || len(q[name]) != 1 || v == "" || strings.TrimSpace(v) != v {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "Check the query parameters.")
		return "", false
	}
	return v, true
}

func writeAIResult(w http.ResponseWriter, result any, err error, created, replayed bool) {
	if err != nil {
		writeSettingErr(w, "AI policy", err)
		return
	}
	status := http.StatusOK
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	} else if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, result)
}

func (h *hub) handleAIRoles(w http.ResponseWriter, r *http.Request) {
	if _, ok := aiQuery(w, r, ""); !ok {
		return
	}
	result, err := operator.New(h.store).AIRoles()
	writeAIResult(w, result, err, false, false)
}

func (h *hub) handleAIRole(w http.ResponseWriter, r *http.Request) {
	raw, ok := aiQuery(w, r, "revision")
	if !ok {
		return
	}
	var rev int64
	if raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 1 {
			writeErr(w, 400, "BAD_REQUEST", "Supply a positive revision.")
			return
		}
		rev = n
	}
	result, err := operator.New(h.store).AIRole(r.PathValue("role"), rev)
	writeAIResult(w, result, err, false, false)
}

func (h *hub) handleAIPolicyReport(w http.ResponseWriter, r *http.Request) {
	machine, ok := aiQuery(w, r, "machine")
	if !ok {
		return
	}
	result, err := operator.New(h.store).AIPolicyReport(machine)
	writeAIResult(w, result, err, false, false)
}

func (h *hub) handleAIHelperInstall(w http.ResponseWriter, r *http.Request) {
	machine, ok := aiQuery(w, r, "machine")
	if !ok {
		return
	}
	if machine == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "Check the query parameters.")
		return
	}
	result, err := operator.New(h.store).AIHelperInstall(machine, h.publicURL, h.helpers, hubNow())
	writeAIResult(w, result, err, false, false)
}

func (h *hub) handlePreviewAIRole(w http.ResponseWriter, r *http.Request) {
	if !requireJSON(w, r) {
		return
	}
	var req store.AIRoleRequest
	if rejection := decodeOperatorBody(w, r, &req); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).PreviewAIRole(req)
	writeAIResult(w, result, err, false, false)
}

func (h *hub) handlePublishAIRole(w http.ResponseWriter, r *http.Request) {
	actor := operatorActor(r)
	if !h.requireAuditedJSON(w, r, actor, store.AuditAIRolePublish) {
		return
	}
	var req store.AIRoleRequest
	if rejection := decodeOperatorBody(w, r, &req); rejection != nil {
		h.rejectOperatorPolicyTransport(w, r, actor, store.AuditAIRolePublish, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).PublishAIRole(actor, r.Header.Get("Idempotency-Key"), req)
	writeAIResult(w, result, err, !result.Unchanged, result.Replayed)
}

func (h *hub) handlePreviewAIAssignment(w http.ResponseWriter, r *http.Request) {
	if !requireJSON(w, r) {
		return
	}
	var req store.AIAssignmentRequest
	if rejection := decodeOperatorBody(w, r, &req); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).PreviewAIAssignment(req)
	writeAIResult(w, result, err, false, false)
}

func (h *hub) handleAssignAIRole(w http.ResponseWriter, r *http.Request) {
	actor := operatorActor(r)
	if !h.requireAuditedJSON(w, r, actor, store.AuditAIRoleAssign) {
		return
	}
	var req store.AIAssignmentRequest
	if rejection := decodeOperatorBody(w, r, &req); rejection != nil {
		h.rejectOperatorPolicyTransport(w, r, actor, store.AuditAIRoleAssign, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).AssignAIRole(actor, r.Header.Get("Idempotency-Key"), req)
	writeAIResult(w, result, err, true, result.Replayed)
}

func (h *hub) handlePreviewAIFileRestore(w http.ResponseWriter, r *http.Request) {
	if !requireJSON(w, r) {
		return
	}
	var req store.AIFileRestoreRequest
	if rejection := decodeOperatorBody(w, r, &req); rejection != nil {
		writeErr(w, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).PreviewAIFileRestore(req)
	writeAIResult(w, result, err, false, false)
}

func (h *hub) handleApplyAIFileRestore(w http.ResponseWriter, r *http.Request) {
	actor := operatorActor(r)
	if !h.requireAuditedJSON(w, r, actor, store.AuditAIFileRestore) {
		return
	}
	var req store.AIFileRestoreRequest
	if rejection := decodeOperatorBody(w, r, &req); rejection != nil {
		h.rejectOperatorPolicyTransport(w, r, actor, store.AuditAIFileRestore, rejection.Status, rejection.Code, rejection.Detail)
		return
	}
	result, err := operator.New(h.store).ApplyAIFileRestore(actor, r.Header.Get("Idempotency-Key"), req)
	writeAIResult(w, result, err, true, result.Replayed)
}

func (h *hub) handleAIFileRestores(w http.ResponseWriter, r *http.Request) {
	machine, ok := aiQuery(w, r, "machine")
	if !ok {
		return
	}
	if machine == "" {
		writeErr(w, http.StatusBadRequest, "BAD_REQUEST", "Supply a machine ID.")
		return
	}
	result, err := operator.New(h.store).AIFileRestores(machine)
	writeAIResult(w, result, err, false, false)
}
