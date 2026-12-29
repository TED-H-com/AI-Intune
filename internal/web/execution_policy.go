package web

import (
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type executionPolicyPage struct {
	MachineID, Mode, Reason, Digest, Key string
	Revision                             int64
	Manage, MonitorOnly, Pending, Review bool
}

func (s *Server) executionPolicyRoutes(mux *http.ServeMux) []string {
	routes := []string{"POST /machines/{id}/execution-policy/preview", "POST /machines/{id}/execution-policy/apply"}
	for _, route := range routes {
		mux.HandleFunc(route, s.executionPolicyChange)
	}
	return routes
}
func (s *Server) executionPolicyChange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	back := "/machines/" + r.PathValue("id")
	subject := r.PathValue("id")
	failed := localized("flows.policy.failed")
	if !humanWebAdmin(r) {
		s.renderRefusal(w, r, http.StatusForbidden, subject, back, localized("flows.refusal.admin_required"), localized("flows.refusal.admin_session"))
		return
	}
	principal, _ := operatorauth.PrincipalFromContext(r.Context())
	if principal.AuthMethod == operatorauth.AuthMethodLocalAccountSession && !principal.ActionMFAAuthorized && !operatorauth.MFAWithin(principal.MFAVerifiedAt, time.Now(), operatorauth.DangerousMFAWindow) {
		s.renderRefusal(w, r, http.StatusForbidden, subject, back, localized("flows.policy.mfa"), localized("flows.policy.mfa.detail"))
		return
	}
	if !operatorWebForm(w, r, nil, "mode", "reason", "revision", "preview_digest", "idempotency_key", "confirm") {
		s.renderRefusal(w, r, http.StatusBadRequest, subject, back, failed, localized("action.refusal.incomplete"))
		return
	}
	revision, err := strconv.ParseInt(r.PostForm.Get("revision"), 10, 64)
	if err != nil || revision < 1 {
		s.renderRefusal(w, r, http.StatusBadRequest, subject, back, failed, localized("action.refusal.incomplete"))
		return
	}
	apply := r.URL.Path == back+"/execution-policy/apply"
	if apply && r.PostForm.Get("confirm") != "yes" {
		s.renderRefusal(w, r, http.StatusBadRequest, subject, back, failed, localized("flows.policy.refusal.confirm"))
		return
	}
	req := store.ExecutionPolicyRequest{MachineID: r.PathValue("id"), Mode: r.PostForm.Get("mode"), Reason: r.PostForm.Get("reason"), ExpectedRevision: revision, PreviewDigest: r.PostForm.Get("preview_digest"), IdempotencyKey: r.PostForm.Get("idempotency_key")}
	out, err := s.operator.ManageExecutionPolicy(req, operator.ActorFromRequest(r, operator.SourceKindWeb), apply)
	if err != nil {
		// The policy check records refused attempts before returning BAD_REQUEST.
		status, _, _ := operator.HTTPError(err)
		if !apply && status == http.StatusBadRequest {
			if _, ok := s.previewReason(w, r, req.Reason, subject, back, failed); !ok {
				return
			}
		}
		s.renderOperatorRefusal(w, r, err, "execution policy", subject, back, failed)
		return
	}
	if apply {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	key, err := operator.NewIdempotencyKey("machine-profile")
	if err != nil {
		log.Printf("execution policy preview failed to generate idempotency key machine=%s: %v", subject, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, subject, back, failed, localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "execution_policy.html", page{ReturnTo: back, Title: "Review machine profile", TitleText: localized("flows.policy.page"), Nav: "machines-detail", ExecutionPolicy: &executionPolicyPage{MachineID: out.MachineID, Mode: out.Mode, Revision: out.Revision, Reason: req.Reason, Digest: out.PreviewDigest, Key: key, Review: true, MonitorOnly: out.Mode == "monitor_only"}})
}
