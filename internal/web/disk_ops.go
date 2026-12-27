package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const diskPoliciesBack = "/tenant/disk-policies"
const diskApprovalsBack = "/tenant/approvals"

type diskPoliciesPage struct {
	Items            []store.OpsPolicy
	Selected         *store.OpsPolicy
	Canonical        string
	Edit             store.DiskPolicy
	ID               string
	ExpectedRevision int64
	ProtectPaths     string
	WritesEnabled    bool
}
type diskPolicyReviewPage struct {
	Preview                      store.DiskPolicyResult
	Changes                      []operator.DiskPolicyChange
	Body, Reason, IdempotencyKey string
	WritesEnabled                bool
}
type diskApprovalsPage struct {
	MonitorOnly               map[string]bool
	Items                     []store.OpsApproval
	State, Machine, Operation string
	WritesEnabled             bool
}

// approvalStateLabelIDs name the approval states the ledger filters by, in
// the order the filter lists them.
var approvalStateLabelIDs = []struct{ state, id string }{
	{"pending", "approvals.state.pending"},
	{"approved", "approvals.state.approved"},
	{"rejected", "approvals.state.rejected"},
	{"expired", "approvals.state.expired"},
	{"consumed", "approvals.state.consumed"},
}

// approvalOperationIDs name the operations an approval can bind. The ledger
// filters by the first four, the disk operations a person approves.
var approvalOperationIDs = []struct{ operation, id string }{
	{"quarantine", "approvals.operation.quarantine"},
	{"delete", "approvals.operation.delete"},
	{"restore", "approvals.operation.restore"},
	{"safe-clean", "approvals.operation.safe_clean"},
	{"usage-recommendation-v1", "approvals.operation.usage_advice"},
}

func approvalStates() []string {
	out := make([]string, 0, len(approvalStateLabelIDs))
	for _, s := range approvalStateLabelIDs {
		out = append(out, s.state)
	}
	return out
}

func approvalOperations() []string {
	out := make([]string, 0, 4)
	for _, o := range approvalOperationIDs[:4] {
		out = append(out, o.operation)
	}
	return out
}

func approvalStateLabelID(state string) string {
	for _, s := range approvalStateLabelIDs {
		if s.state == state {
			return s.id
		}
	}
	return "approvals.state.unknown"
}

// approvalOperationText is the operation's name; an operation this Hub has
// no name for shows its stored code.
func approvalOperationText(operation string) displayText {
	for _, o := range approvalOperationIDs {
		if o.operation == operation {
			return localized(o.id)
		}
	}
	return verbatimText(operation)
}

type diskApprovalReviewPage struct {
	Preview        store.OpsApprovalDecisionResult
	IdempotencyKey string
	WritesEnabled  bool
}

func (s *Server) diskOpsRoutes(mux *http.ServeMux) []string {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"GET /disk-reports/{id}", s.diskReport},
		{"POST /disk-reports/{id}/actions", s.diskReportAction},
		{"POST /disk-actions/apply", s.diskActionApply},
		{"GET /machines/{id}/quarantine", s.diskQuarantine},
		{"POST /machines/{id}/quarantine/restore", s.diskRestoreAction},
		{"GET /machines/{id}/disk", s.diskMachine}, {"POST /machines/{id}/disk/actions", s.diskMachineAction},
		{"POST /tenant/disk-alerts/ack/preview", s.diskAlertAck}, {"POST /tenant/disk-alerts/ack", s.diskAlertAck}, {"GET /tenant/disk-alerts", s.diskAlerts}, {"POST /machines/{id}/disk/ownership", s.diskOwnershipAction},
		{"GET /tenant/disk-policies", s.diskPolicies}, {"GET /tenant/disk-policies/{id}", s.diskPolicies},
		{"POST /tenant/disk-policies/preview", s.previewDiskPolicy}, {"POST /tenant/disk-policies/apply", s.applyDiskPolicy},
		{"GET /tenant/approvals", s.diskApprovals}, {"POST /tenant/approvals/preview", s.previewDiskApproval}, {"POST /tenant/approvals/apply", s.applyDiskApproval},
	}
	out := []string{}
	for _, r := range routes {
		mux.HandleFunc(r.pattern, r.handler)
		out = append(out, r.pattern)
	}
	return out
}
func (s *Server) diskOpsError(w http.ResponseWriter, r *http.Request, err error, back string) {
	status, code, _ := operator.HTTPError(err)
	if code == store.OperatorCodeDiskWritesDisabled {
		s.renderAction(w, r, status, actionResult{Back: back, Status: &actionStatus{Headline: localized("flows.disk.failed"), DiskWritesDisabled: true}})
		return
	}
	if status == http.StatusInternalServerError {
		log.Printf("operator disk operation failed back=%q: %v", back, err)
	}
	detail := operatorRefusal(err)
	// Disk operations give their reason in English under broad codes such as
	// PRECONDITION_FAILED ("disk scope is not hub-owned"). English pages show
	// that reason; Traditional Chinese pages keep the catalog text. A missing
	// or reused key has one meaning whichever form sent it, so it keeps the
	// catalog sentence in both languages.
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) && rejection.Detail != "" &&
		rejection.Code != store.OperatorCodeIdempotencyConflict &&
		rejection.Code != store.OperatorCodeIdempotencyKeyRequired &&
		strings.IndexFunc(rejection.Detail, func(r rune) bool { return unicode.Is(unicode.Han, r) }) < 0 {
		detail[len(detail)-1] = englishSourceText{rejection.Detail, detail[len(detail)-1]}
	}
	s.renderRefusal(w, r, status, "", back, localized("flows.disk.failed"), detail...)
}
func (s *Server) diskFormError(w http.ResponseWriter, r *http.Request, back string, action store.AuditAction) {
	if err := s.operator.RecordDiskOpsTransportRejection(operator.ActorFromRequest(r, operator.SourceKindWeb), back, action); err != nil {
		s.fail(w, r, "Unable to record request rejection", err)
		return
	}
	s.renderRefusal(w, r, http.StatusBadRequest, "", back, localized("flows.disk.failed"), localized("action.refusal.incomplete"))
}

func (s *Server) invalidDiskLink(w http.ResponseWriter, r *http.Request, detail localizedText) {
	s.renderQueryRefusal(w, r, http.StatusBadRequest, detail)
}

// The common operator boundary owns CrossOriginProtection. These forms also
// reject duplicate/unknown body fields and queries before reading credentials.
func diskOpsForm(w http.ResponseWriter, r *http.Request, fields ...string) bool {
	return operatorWebForm(w, r, map[string]bool{"acknowledge_removed_paths": true, "item_ids": true}, fields...)
}

func operatorWebForm(w http.ResponseWriter, r *http.Request, multiple map[string]bool, fields ...string) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		return false
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" {
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 65536)
	if err = r.ParseForm(); err != nil {
		return false
	}
	allowed := map[string]bool{}
	for _, f := range fields {
		allowed[f] = true
	}
	for k, v := range r.PostForm {
		if !allowed[k] || (len(v) != 1 && !multiple[k]) {
			return false
		}
	}
	return true
}
func humanWebAdmin(r *http.Request) bool {
	p, ok := operatorauth.PrincipalFromContext(r.Context())
	return ok && p.Has(operatorauth.Admin) && (p.AuthMethod == operatorauth.AuthMethodLocalAPI || p.AuthMethod == operatorauth.AuthMethodLocalAccountSession)
}
func (s *Server) diskPolicies(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !humanWebAdmin(r) {
		s.renderRefusal(w, r, http.StatusForbidden, "", diskPoliciesBack, localized("flows.refusal.admin_required"), localized("flows.refusal.admin_session"))
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		s.invalidDiskLink(w, r, localized("disk.invalid_page"))
		return
	}
	for k, v := range q {
		if (k != "revision" && k != "section") || len(v) != 1 {
			s.invalidDiskLink(w, r, localized("disk.invalid_page"))
			return
		}
	}
	items, err := s.operator.DiskPolicies()
	if err != nil {
		s.diskOpsError(w, r, err, diskPoliciesBack)
		return
	}
	view := &diskPoliciesPage{Items: items, Edit: store.DefaultDiskPolicy(), ID: "disk-default", WritesEnabled: s.operator.DiskOpsWritesEnabled()}
	if id := r.PathValue("id"); id != "" {
		var p store.OpsPolicy
		if revision := q.Get("revision"); revision != "" {
			n, e := strconv.ParseInt(revision, 10, 64)
			if e != nil || n < 1 {
				s.invalidDiskLink(w, r, localized("disk.invalid_page"))
				return
			}
			p, err = s.operator.DiskPolicyRevision(id, n)
		} else {
			p, err = s.operator.DiskPolicy(id)
		}
		if err != nil {
			s.diskOpsError(w, r, err, diskPoliciesBack)
			return
		}
		view.Selected = &p
		view.Canonical = string(p.Body)
		view.ID = p.ID
		view.ExpectedRevision = p.Revision
		if err = json.Unmarshal(p.Body, &view.Edit); err != nil {
			s.fail(w, r, "Unable to read policy", err)
			return
		}
		view.ProtectPaths = strings.Join(view.Edit.ProtectPaths, "\n")
	}
	s.render(w, r, "disk_policies.html", page{Title: "Disk policies", TitleText: localized("disk.policies.heading"), Nav: "tenant-disk-policies", DiskPolicies: view})
}

var diskPolicyEditFields = []string{"id", "expected_revision", "user_tmp_min_days", "var_tmp_min_days", "docker_min_hours", "journald_max_mib", "cargo_min_days", "warn_percent", "critical_percent", "deep_report_above_percent", "max_items", "max_entries", "max_seconds", "protect_paths", "reason", "growth_gb_per_hour", "growth_window_minutes", "data_mounts", "canary_days"}

func diskPolicyFromForm(r *http.Request) (store.DiskPolicyRequest, error) {
	p := store.DefaultDiskPolicy()
	values := []*int{&p.SafeTier.UserTmpMinDays, &p.SafeTier.VarTmpMinDays, &p.SafeTier.DockerMinHours, &p.SafeTier.JournaldMaxMiB, &p.SafeTier.CargoMinDays, &p.Thresholds.WarnPercent, &p.Thresholds.CriticalPercent, &p.Thresholds.DeepReportAbovePercent, &p.ScanBudgets.MaxItems, &p.ScanBudgets.MaxEntries, &p.ScanBudgets.MaxSeconds}
	for i, key := range diskPolicyEditFields[2:13] {
		v, err := strconv.Atoi(r.PostForm.Get(key))
		if err != nil {
			return store.DiskPolicyRequest{}, err
		}
		*values[i] = v
	}
	if raw := strings.TrimSpace(r.PostForm.Get("data_mounts")); raw != "" {
		for _, line := range strings.Split(raw, "\n") {
			p.DataMounts = append(p.DataMounts, strings.TrimSpace(line))
		}
	}
	if raw := r.PostForm.Get("canary_days"); raw != "" {
		days, e := strconv.Atoi(raw)
		if e != nil {
			return store.DiskPolicyRequest{}, e
		}
		p.CanaryDays = days
	}
	if r.PostForm.Get("growth_gb_per_hour") == "" && r.PostForm.Get("growth_window_minutes") != "" {
		return store.DiskPolicyRequest{}, fmt.Errorf("both growth fields are required for an override")
	}
	if raw := strings.TrimSpace(r.PostForm.Get("protect_paths")); raw != "" {
		for _, line := range strings.Split(raw, "\n") {
			p.ProtectPaths = append(p.ProtectPaths, strings.TrimSpace(line))
		}
	}
	if r.PostForm.Get("growth_gb_per_hour") != "" {
		rate, e := strconv.Atoi(r.PostForm.Get("growth_gb_per_hour"))
		if e != nil {
			return store.DiskPolicyRequest{}, e
		}
		window, e := strconv.Atoi(r.PostForm.Get("growth_window_minutes"))
		if e != nil {
			return store.DiskPolicyRequest{}, e
		}
		p.Growth = &store.DiskGrowthPolicy{GBPerHour: rate, WindowMinutes: window}
	}
	rev, err := strconv.ParseInt(r.PostForm.Get("expected_revision"), 10, 64)
	if err != nil {
		return store.DiskPolicyRequest{}, err
	}
	raw, err := json.Marshal(p)
	return store.DiskPolicyRequest{ID: r.PostForm.Get("id"), ExpectedRevision: &rev, Body: raw, Reason: r.PostForm.Get("reason")}, err
}
func (s *Server) previewDiskPolicy(w http.ResponseWriter, r *http.Request) {
	if !diskOpsForm(w, r, diskPolicyEditFields...) {
		s.diskFormError(w, r, diskPoliciesBack, store.AuditDiskPolicyPreview)
		return
	}
	if _, ok := s.previewReason(w, r, r.PostForm.Get("reason"), "", diskPoliciesBack, localized("flows.disk.failed")); !ok {
		return
	}
	req, err := diskPolicyFromForm(r)
	if err != nil {
		s.diskFormError(w, r, diskPoliciesBack, store.AuditDiskPolicyPreview)
		return
	}
	preview, err := s.operator.DiskPolicyUpsert(req, false, "", operator.ActorFromRequest(r, operator.SourceKindWeb))
	if err != nil {
		s.diskOpsError(w, r, err, diskPoliciesBack)
		return
	}
	key, err := operator.NewIdempotencyKey("web-disk-policy")
	if err != nil {
		s.fail(w, r, "Unable to create request key", err)
		return
	}
	back := diskPoliciesBack
	if *req.ExpectedRevision > 0 {
		back += "/" + url.PathEscape(preview.Policy.ID)
	}
	s.render(w, r, "disk_policy_review.html", page{ReturnTo: back, Title: "Review disk policy", TitleText: localized("disk.policy_review.heading", preview.Policy.ID), Nav: "tenant-disk-policies", DiskPolicyReview: &diskPolicyReviewPage{Preview: preview, Changes: operator.DiskPolicyChanges(preview.PreviousBody, preview.Policy.Body), Body: string(preview.Policy.Body), Reason: req.Reason, IdempotencyKey: key, WritesEnabled: s.operator.DiskOpsWritesEnabled()}})
}
func (s *Server) reauthenticateDiskApply(w http.ResponseWriter, r *http.Request, back string, action store.AuditAction) bool {
	if p, ok := operatorauth.PrincipalFromContext(r.Context()); ok && p.ActionMFAAuthorized {
		return true
	}
	err := s.operator.ReauthenticateDiskAdmin(operator.ActorFromRequest(r, operator.SourceKindWeb), r.PostForm.Get("password"), r.PostForm.Get("code"), !accessFromRequest(r).MFAEnforcementDisabled)
	// Never return credentials in an error or preserve them in another form.
	r.PostForm.Del("password")
	r.PostForm.Del("code")
	r.Form.Del("password")
	r.Form.Del("code")
	if err != nil {
		if ae := s.operator.RecordDiskOpsTransportRejection(operator.ActorFromRequest(r, operator.SourceKindWeb), back, action); ae != nil {
			s.fail(w, r, "Unable to record rejection", ae)
		} else {
			s.diskOpsError(w, r, err, back)
		}
		return false
	}
	return true
}
func (s *Server) applyDiskPolicy(w http.ResponseWriter, r *http.Request) {
	if !diskOpsForm(w, r, "id", "body", "expected_revision", "expires_at", "preview_digest", "reason", "idempotency_key", "confirm_id", "password", "code", "acknowledge_removed_paths") {
		s.diskFormError(w, r, diskPoliciesBack, store.AuditDiskPolicyApply)
		return
	}
	rev, err := strconv.ParseInt(r.PostForm.Get("expected_revision"), 10, 64)
	expires, e := time.Parse(time.RFC3339, r.PostForm.Get("expires_at"))
	if err != nil || e != nil || r.PostForm.Get("confirm_id") != r.PostForm.Get("id") {
		s.diskFormError(w, r, diskPoliciesBack, store.AuditDiskPolicyApply)
		return
	}
	if !s.reauthenticateDiskApply(w, r, diskPoliciesBack, store.AuditDiskPolicyApply) {
		return
	}
	req := store.DiskPolicyRequest{ID: r.PostForm.Get("id"), Body: json.RawMessage(r.PostForm.Get("body")), ExpectedRevision: &rev, ExpiresAt: expires, PreviewDigest: r.PostForm.Get("preview_digest"), Reason: r.PostForm.Get("reason"), AcknowledgeRemovedPaths: r.PostForm["acknowledge_removed_paths"]}
	out, err := s.operator.DiskPolicyUpsert(req, true, r.PostForm.Get("idempotency_key"), operator.ActorFromRequest(r, operator.SourceKindWeb))
	if err != nil {
		s.diskOpsError(w, r, err, diskPoliciesBack)
		return
	}
	if out.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, diskPoliciesBack, 303)
}
func (s *Server) diskApprovals(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		s.invalidDiskLink(w, r, localized("disk.invalid_list"))
		return
	}
	for k, v := range q {
		if (k != "state" && k != "machine_id" && k != "operation" && k != "section") || len(v) != 1 {
			s.invalidDiskLink(w, r, localized("disk.invalid_list"))
			return
		}
	}
	items, err := s.operator.DiskOpsApprovalsFiltered(q.Get("state"), q.Get("machine_id"), q.Get("operation"), time.Now().UTC())
	if err != nil {
		if status, _, _ := operator.HTTPError(err); status == http.StatusBadRequest {
			// Only a link with one filter says which filter was refused.
			detail := localized("disk.invalid_list")
			if len(q) == 1 && q.Has("operation") {
				detail = queryFilterText("link.operations")
			} else if len(q) == 1 && q.Has("state") {
				detail = queryFilterText("link.approvals")
			}
			s.invalidDiskLink(w, r, detail)
			return
		}
		s.diskOpsError(w, r, err, diskApprovalsBack)
		return
	}
	monitor := map[string]bool{}
	for _, item := range items {
		monitor[item.MachineID] = s.store.MachineExecutionAllowed(item.MachineID) != nil
	}
	s.render(w, r, "disk_approvals.html", page{Title: "Approvals", TitleText: localized("approvals.title"), Nav: "tenant-approvals", DiskApprovals: &diskApprovalsPage{MonitorOnly: monitor, Items: items, State: q.Get("state"), Machine: q.Get("machine_id"), Operation: q.Get("operation"), WritesEnabled: s.operator.DiskOpsWritesEnabled()}})
}
func (s *Server) previewDiskApproval(w http.ResponseWriter, r *http.Request) {
	if !diskOpsForm(w, r, "id", "decision", "reason") {
		s.diskFormError(w, r, diskApprovalsBack, store.AuditOpsApproval)
		return
	}
	if _, ok := s.previewReason(w, r, r.PostForm.Get("reason"), "", diskApprovalsBack, localized("flows.disk.failed")); !ok {
		return
	}
	req := store.OpsApprovalDecisionRequest{ID: r.PostForm.Get("id"), Decision: r.PostForm.Get("decision"), Reason: r.PostForm.Get("reason")}
	out, err := s.operator.DiskOpsApprovalDecision(req, false, "", operator.ActorFromRequest(r, operator.SourceKindWeb))
	if err != nil {
		s.diskOpsError(w, r, err, diskApprovalsBack)
		return
	}
	key, err := operator.NewIdempotencyKey("web-disk-decision")
	if err != nil {
		s.fail(w, r, "Unable to create request key", err)
		return
	}
	s.render(w, r, "disk_approval_review.html", page{ReturnTo: diskApprovalsBack, Title: "Review approval decision", TitleText: localized("disk.approval_review.heading"), Nav: "tenant-approvals", DiskApprovalReview: &diskApprovalReviewPage{Preview: out, IdempotencyKey: key, WritesEnabled: s.operator.DiskOpsWritesEnabled()}})
}
func (s *Server) applyDiskApproval(w http.ResponseWriter, r *http.Request) {
	if !diskOpsForm(w, r, "id", "decision", "policy_revision", "policy_digest", "item_digest", "deadline", "reason", "preview_digest", "idempotency_key", "confirm_id", "password", "code") {
		s.diskFormError(w, r, diskApprovalsBack, store.AuditOpsApproval)
		return
	}
	revision, err := strconv.ParseInt(r.PostForm.Get("policy_revision"), 10, 64)
	deadline, e := time.Parse(time.RFC3339, r.PostForm.Get("deadline"))
	if err != nil || e != nil || r.PostForm.Get("confirm_id") != r.PostForm.Get("id") {
		s.diskFormError(w, r, diskApprovalsBack, store.AuditOpsApproval)
		return
	}
	if !s.reauthenticateDiskApply(w, r, diskApprovalsBack, store.AuditOpsApproval) {
		return
	}
	req := store.OpsApprovalDecisionRequest{ID: r.PostForm.Get("id"), Decision: r.PostForm.Get("decision"), PolicyRevision: revision, PolicyDigest: r.PostForm.Get("policy_digest"), ItemDigest: r.PostForm.Get("item_digest"), Deadline: deadline, Reason: r.PostForm.Get("reason"), PreviewDigest: r.PostForm.Get("preview_digest")}
	out, err := s.operator.DiskOpsApprovalDecision(req, true, r.PostForm.Get("idempotency_key"), operator.ActorFromRequest(r, operator.SourceKindWeb))
	if err != nil {
		s.diskOpsError(w, r, err, diskApprovalsBack)
		return
	}
	if out.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, diskApprovalsBack, 303)
}

// fmtDiskTime uses the same seconds-level binding as the canonical service.
func fmtDiskTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }
