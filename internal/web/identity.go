package web

import (
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func (s *Server) previewMachineIdentity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	back := machineActionsURL(id) + "#action-identity"
	failed := localized("machine.identity.preview_failed")
	reason, err := boundedtext.Reason(r.PostFormValue("reason"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, back, failed, localized("action.refusal.reason"))
		return
	}
	p, err := s.operator.PreviewMachineIdentity(id, operator.MachineIdentityPreviewInput{KeptHint: r.PostFormValue("kept_hint")})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "identity preview", id, back, failed)
		return
	}
	key, err := operator.NewIdempotencyKey("web-machine-identity")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, id, back, failed, localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "identity_preview.html", page{
		ReturnTo:  machineActionsURL(id),
		TitleText: localized("machine.identity.preview", p.DisplayName), Nav: "machines-detail",
		Now:             p.PreviewedAt.Local().Format("2006-01-02 15:04"),
		IdentityPreview: &p, IdentityReason: reason, IdempotencyKey: key,
	})
}

func (s *Server) applyMachineIdentity(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	_, err := s.operator.AcceptMachineIdentity(id, r.PostFormValue("idempotency_key"), operator.MachineIdentityInput{
		KeptHint: r.PostFormValue("kept_hint"), PreviewDigest: r.PostFormValue("preview_digest"),
		ConfirmDisplayName: r.PostFormValue("confirm"), Reason: r.PostFormValue("reason"),
	}, operator.ActorFromRequest(r, operator.SourceKindWeb))
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "identity acceptance", id, "/machines/"+id, localized("machine.identity.failed"))
		return
	}
	http.Redirect(w, r, "/machines/"+id+"?section=properties#properties", http.StatusSeeOther)
}
