package web

import (
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// verifierAssignmentPreviewView adds the operator's own words to the Hub's
// preview. Reason travels through the confirmation page so the audit records
// what the operator typed, not what the form defaulted to.
type verifierAssignmentPreviewView struct {
	store.OperatorVerificationAssignmentPreviewResult
	KindText localizedText
	Reason   string
}

func (s *Server) previewVerifierAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	jobID := r.PathValue("id")
	back := "/jobs/" + jobID
	verifierID := strings.TrimSpace(r.FormValue("verifier_id"))
	reason := strings.TrimSpace(r.FormValue("reason"))
	failed := localized("flows.verifier_assignment.preview_failed")
	if verifierID == "" {
		s.renderRefusal(w, r, http.StatusBadRequest, jobID, back, failed, localized("flows.verifier_assignment.refusal.choose"))
		return
	}
	reason, reasonErr := boundedtext.Reason(reason)
	if reasonErr != nil {
		http.Error(w, reasonErr.Error(), http.StatusBadRequest)
		return
	}
	preview, err := s.operator.PreviewVerificationAssignment(operator.VerificationAssignmentPreviewRequest{
		VerifierID: verifierID, JobID: jobID,
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "verification assignment preview", jobID, back, failed)
		return
	}
	key, err := operator.NewIdempotencyKey("web-verifier-assign")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, jobID, back, failed, localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "verifier_assignment_review.html", page{
		Title: "確認派工", TitleText: localized("flows.verifier_assignment.page"), Nav: "jobs-detail",
		Now:                       time.Now().Local().Format("2006-01-02 15:04"),
		VerifierAssignmentPreview: &verifierAssignmentPreviewView{preview, verifierKind(preview.VerifierKind), reason},
		IdempotencyKey:            key,
	})
}

func (s *Server) applyVerifierAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	jobID := r.PathValue("id")
	back := "/jobs/" + jobID
	verifierID := strings.TrimSpace(r.FormValue("verifier_id"))
	reason := strings.TrimSpace(r.FormValue("reason"))
	confirm := strings.TrimSpace(r.FormValue("confirm_verifier_name"))
	digest := strings.TrimSpace(r.FormValue("preview_digest"))
	key := strings.TrimSpace(r.FormValue("idempotency_key"))
	failed := localized("flows.verifier_assignment.failed")
	if verifierID == "" || reason == "" || digest == "" || key == "" {
		s.renderRefusal(w, r, http.StatusBadRequest, jobID, back, failed, localized("action.refusal.incomplete"))
		return
	}
	// The typed name travels down to the writer, which compares it with the
	// registry inside the same transaction. Checking it here instead would be a
	// second, weaker copy of the rule that can drift from the one that decides.
	result, err := s.operator.AssignVerification(operator.VerificationAssignmentRequest{
		VerifierID: verifierID, JobID: jobID, ConfirmVerifierName: confirm,
		PreviewDigest: digest, Reason: reason, IdempotencyKey: key,
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "verification assignment", jobID, back, failed)
		return
	}
	if result.JobID != jobID || result.VerifierID != verifierID || result.AssignmentID == "" {
		log.Printf("operator verification assignment receipt inconsistent job=%s", jobID)
		s.renderRefusal(w, r, http.StatusInternalServerError, jobID, back,
			localized("flows.verifier_assignment.unconfirmed"), localized("flows.refusal.receipt"))
		return
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
