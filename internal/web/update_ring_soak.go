package web

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// updateRingSoakView is the review page between Preview on the Stable ring's
// wait form and the change, and the receipt after it. Exactly one of Preview
// and Result is set.
type updateRingSoakView struct {
	Ring           string
	LabelID        string
	Preview        *operator.UpdateRingSoakPreviewResult
	Result         *operator.UpdateRingSoakResult
	IdempotencyKey string
}

func (s *Server) previewUpdateRingSoak(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ring := r.PathValue("ring")
	headline := localized("update_ring.soak.refusal.preview")
	values, err := parseDeploymentWebForm(w, r, map[string]bool{"business_days": true, "reason": true},
		[]string{"business_days", "reason"})
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, ring, updateRingBack(ring), headline, deploymentFormRefusalText(err))
		return
	}
	days, reason, refusal := updateRingSoakFormFields(values.Get("business_days"), values.Get("reason"))
	if refusal != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, ring, updateRingBack(ring), headline, deploymentFormRefusalText(refusal))
		return
	}
	preview, err := s.operator.PreviewUpdateRingSoak(operator.UpdateRingSoakPreviewRequest{Ring: ring, BusinessDays: days, Reason: reason})
	if err != nil {
		s.renderUpdateRingSoakError(w, r, "soak preview", ring, headline, err)
		return
	}
	key, err := operator.NewIdempotencyKey("web-ring-soak")
	if err != nil {
		log.Printf("update ring soak preview failed to generate idempotency key: %v", err)
		s.renderRefusal(w, r, http.StatusInternalServerError, ring, updateRingBack(ring),
			headline, localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "update_ring_soak_review.html", page{
		ReturnTo:  updateRingBack(ring),
		TitleText: localized("update_ring.soak.page"), Nav: "updates-ring",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		UpdateRingSoak: &updateRingSoakView{
			Ring: preview.Ring, LabelID: updateRingLabelID(preview.Ring), Preview: &preview, IdempotencyKey: key,
		},
	})
}

func (s *Server) applyUpdateRingSoak(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ring := r.PathValue("ring")
	fields := []string{"business_days", "reason", "preview_digest", "expected_revision", "idempotency_key"}
	allowed := map[string]bool{}
	for _, field := range fields {
		allowed[field] = true
	}
	values, err := parseDeploymentWebForm(w, r, allowed, fields)
	if err != nil {
		s.rejectUpdateRingSoakForm(w, r, ring, err)
		return
	}
	expectedRevision, err := parseCanonicalInt64(values.Get("expected_revision"), 1, 1<<62)
	if err != nil {
		s.rejectUpdateRingSoakForm(w, r, ring, refuseDeploymentForm("update_ring.form.revision"))
		return
	}
	days, reason, refusal := updateRingSoakFormFields(values.Get("business_days"), values.Get("reason"))
	if refusal != nil {
		s.rejectUpdateRingSoakForm(w, r, ring, refusal)
		return
	}
	result, err := s.operator.ApplyUpdateRingSoak(operator.UpdateRingSoakRequest{
		Ring: ring, BusinessDays: days, Reason: reason, ExpectedRevision: &expectedRevision,
		PreviewDigest: values.Get("preview_digest"), IdempotencyKey: values.Get("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderUpdateRingSoakError(w, r, "soak", ring, localized("update_ring.soak.refusal.apply"), err)
		return
	}
	headline := localized("update_ring.soak.done")
	if result.Replayed {
		headline = localized("update_ring.soak.done.replayed")
	}
	s.render(w, r, "update_ring_soak_done.html", page{
		ReturnTo:  updateRingBack(ring),
		TitleText: headline, Nav: "updates-ring",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		UpdateRingSoak: &updateRingSoakView{
			Ring: result.Ring, LabelID: updateRingLabelID(result.Ring), Result: &result,
		},
	})
}

// updateRingSoakFormFields reads the wait and the reason from the form, or
// the refusal for a wait outside 1 to 10 days or a missing or long reason.
func updateRingSoakFormFields(rawDays, rawReason string) (int, string, error) {
	// Atoi reads an int, so the wait never narrows from a wider integer.
	days, err := strconv.Atoi(rawDays)
	if err != nil || days < store.UpdateRingSoakMinDays || days > store.UpdateRingSoakMaxDays ||
		strconv.Itoa(days) != rawDays {
		return 0, "", refuseDeploymentForm("update_ring.soak.refusal.days",
			store.UpdateRingSoakMinDays, store.UpdateRingSoakMaxDays)
	}
	reason := strings.TrimSpace(rawReason)
	if reason == "" {
		return 0, "", refuseDeploymentForm("update_ring.soak.refusal.reason")
	}
	if len([]rune(reason)) > 500 {
		return 0, "", refuseDeploymentForm("deployment.refusal.reason_long")
	}
	return days, reason, nil
}

// rejectUpdateRingSoakForm refuses a confirm form the Hub could not read, and
// audits the refusal like the API does.
func (s *Server) rejectUpdateRingSoakForm(w http.ResponseWriter, r *http.Request, ring string, cause error) {
	if err := s.operator.RecordUpdateRingSoakTransportRejection(ring,
		operator.ActorFromRequest(r, operator.SourceKindWeb)); err != nil {
		log.Printf("failed to write update ring soak web transport rejection audit: %v", err)
	}
	s.renderRefusal(w, r, http.StatusBadRequest, ring, updateRingBack(ring),
		localized("update_ring.soak.refusal.apply"), deploymentFormRefusalText(cause))
}

func (s *Server) renderUpdateRingSoakError(w http.ResponseWriter, r *http.Request, action, ring string,
	headline localizedText, err error,
) {
	status, _, _ := operator.HTTPError(err)
	detail, back := operatorRefusal(err), updateRingBack(ring)
	switch {
	case errors.Is(err, operator.ErrUnknownUpdateRing):
		status, detail, back = http.StatusNotFound, []displayText{localized("update_rings.not_found")}, updateRingsBack
	case errors.Is(err, operator.ErrInvalidUpdateRingSoak):
		status, detail = http.StatusBadRequest, deploymentReplayed(err, localized("update_ring.soak.refusal.invalid"))
	}
	if status == http.StatusInternalServerError {
		log.Printf("update ring web %s failed ring=%s: %v", action, ring, err)
	}
	s.renderRefusal(w, r, status, ring, back, headline, detail...)
}

// updateRingSoakReasonText is one reason the promotion gate gave for the
// release the soak change would hold back, in the page's language.
func updateRingSoakReasonText(reason string) displayText {
	if readsAsPromoteReason(reason) {
		return promoteReasonsText{reason}
	}
	return sourceText(reason, localized("promote.reason.other"))
}

// updateRingWaitText is a wait of so many business days after Canary.
func updateRingWaitText(days int) displayText {
	if days == 1 {
		return localized("update_rings.wait.one_day")
	}
	return localized("update_rings.wait.days", days)
}

func init() {
	funcs["updateRingSoakReasonText"] = updateRingSoakReasonText
	funcs["updateRingWaitText"] = updateRingWaitText
}
