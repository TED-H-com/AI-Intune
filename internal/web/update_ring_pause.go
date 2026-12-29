package web

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// updateRingPauseView is the review page between Pause (or Resume) on a ring
// page and the change, and the receipt after it. Exactly one of Preview and
// Result is set.
type updateRingPauseView struct {
	Ring           string
	LabelID        string
	Action         string
	Preview        *operator.UpdateRingPausePreviewResult
	Result         *operator.UpdateRingPauseResult
	IdempotencyKey string
}

// updateRingPauseDeploymentsTable is what the shared table of a pause or
// resume's deployments renders.
type updateRingPauseDeploymentsTable struct {
	Locale      navigationLocaleView
	Deployments []store.UpdateRingDeployment
}

func (s *Server) previewUpdateRingPause(w http.ResponseWriter, r *http.Request) {
	s.previewUpdateRingAction(w, r, store.UpdateRingActionPause)
}

func (s *Server) previewUpdateRingResume(w http.ResponseWriter, r *http.Request) {
	s.previewUpdateRingAction(w, r, store.UpdateRingActionResume)
}

func (s *Server) applyUpdateRingPause(w http.ResponseWriter, r *http.Request) {
	s.applyUpdateRingAction(w, r, store.UpdateRingActionPause)
}

func (s *Server) applyUpdateRingResume(w http.ResponseWriter, r *http.Request) {
	s.applyUpdateRingAction(w, r, store.UpdateRingActionResume)
}

func (s *Server) previewUpdateRingAction(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("Cache-Control", "no-store")
	ring := r.PathValue("ring")
	headline := updateRingActionTexts[action].preview
	allowed := map[string]bool{}
	if action == store.UpdateRingActionPause {
		allowed["reason"] = true
	}
	values, err := parseDeploymentWebForm(w, r, allowed, nil)
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, ring, updateRingBack(ring), headline, deploymentFormRefusalText(err))
		return
	}
	reason := strings.TrimSpace(values.Get("reason"))
	if refusal := updateRingReasonRefusal(action, reason); refusal != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, ring, updateRingBack(ring), headline, deploymentFormRefusalText(refusal))
		return
	}
	preview, err := s.operator.PreviewUpdateRingPause(operator.UpdateRingPausePreviewRequest{Ring: ring, Action: action, Reason: reason})
	if err != nil {
		s.renderUpdateRingPauseError(w, r, action+" preview", ring, headline, err)
		return
	}
	key, err := operator.NewIdempotencyKey("web-ring-" + action)
	if err != nil {
		log.Printf("update ring %s preview failed to generate idempotency key: %v", action, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, ring, updateRingBack(ring),
			headline, localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "update_ring_pause_review.html", page{
		ReturnTo:  updateRingBack(ring),
		TitleText: updateRingActionTexts[action].page, Nav: "updates-ring",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		UpdateRingPause: &updateRingPauseView{
			Ring: preview.Ring, LabelID: updateRingLabelID(preview.Ring), Action: action,
			Preview: &preview, IdempotencyKey: key,
		},
	})
}

func (s *Server) applyUpdateRingAction(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("Cache-Control", "no-store")
	ring := r.PathValue("ring")
	allowed := map[string]bool{"preview_digest": true, "expected_revision": true, "idempotency_key": true}
	required := []string{"preview_digest", "expected_revision", "idempotency_key"}
	if action == store.UpdateRingActionPause {
		allowed["reason"] = true
		required = append(required, "reason")
	}
	values, err := parseDeploymentWebForm(w, r, allowed, required)
	if err != nil {
		s.rejectUpdateRingPauseForm(w, r, action, ring, err)
		return
	}
	expectedRevision, err := parseCanonicalInt64(values.Get("expected_revision"), 1, 1<<62)
	if err != nil {
		s.rejectUpdateRingPauseForm(w, r, action, ring, refuseDeploymentForm("update_ring.form.revision"))
		return
	}
	reason := strings.TrimSpace(values.Get("reason"))
	if refusal := updateRingReasonRefusal(action, reason); refusal != nil {
		s.rejectUpdateRingPauseForm(w, r, action, ring, refusal)
		return
	}
	result, err := s.operator.ApplyUpdateRingPause(operator.UpdateRingPauseRequest{
		Ring: ring, Action: action, Reason: reason, ExpectedRevision: &expectedRevision,
		PreviewDigest: values.Get("preview_digest"), IdempotencyKey: values.Get("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderUpdateRingPauseError(w, r, action, ring, updateRingActionTexts[action].failed, err)
		return
	}
	headline := updateRingActionTexts[action].done
	if result.Replayed {
		headline = updateRingActionTexts[action].replayed
	}
	s.render(w, r, "update_ring_pause_done.html", page{
		ReturnTo:  updateRingBack(ring),
		TitleText: headline, Nav: "updates-ring",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		UpdateRingPause: &updateRingPauseView{
			Ring: result.Ring, LabelID: updateRingLabelID(result.Ring), Action: action, Result: &result,
		},
	})
}

// updateRingReasonRefusal is the form refusal for a pause with no reason or a
// reason over the limit. A resume has no reason.
func updateRingReasonRefusal(action, reason string) error {
	if action != store.UpdateRingActionPause {
		return nil
	}
	if reason == "" {
		return refuseDeploymentForm("update_ring.refusal.reason")
	}
	if len([]rune(reason)) > 500 {
		return refuseDeploymentForm("deployment.refusal.reason_long")
	}
	return nil
}

// updateRingActionTexts say, for a pause and a resume, what the review page
// is called and what the result page reads when the change was refused, ran,
// or was a replay.
var updateRingActionTexts = map[string]struct{ page, preview, failed, done, replayed localizedText }{
	store.UpdateRingActionPause: {
		localized("update_ring.pause.page"), localized("update_ring.refusal.pause_preview"),
		localized("update_ring.refusal.pause"), localized("update_ring.done.pause"), localized("update_ring.done.pause.replayed"),
	},
	store.UpdateRingActionResume: {
		localized("update_ring.resume.page"), localized("update_ring.refusal.resume_preview"),
		localized("update_ring.refusal.resume"), localized("update_ring.done.resume"), localized("update_ring.done.resume.replayed"),
	},
}

// rejectUpdateRingPauseForm refuses a confirm form the Hub could not read,
// and audits the refusal like the API does.
func (s *Server) rejectUpdateRingPauseForm(w http.ResponseWriter, r *http.Request, action, ring string, cause error) {
	if err := s.operator.RecordUpdateRingPauseTransportRejection(action, ring,
		operator.ActorFromRequest(r, operator.SourceKindWeb)); err != nil {
		log.Printf("failed to write update ring %s web transport rejection audit: %v", action, err)
	}
	s.renderRefusal(w, r, http.StatusBadRequest, ring, updateRingBack(ring),
		updateRingActionTexts[action].failed, deploymentFormRefusalText(cause))
}

func (s *Server) renderUpdateRingPauseError(w http.ResponseWriter, r *http.Request, action, ring string,
	headline localizedText, err error,
) {
	status, _, _ := operator.HTTPError(err)
	detail, back := operatorRefusal(err), updateRingBack(ring)
	switch {
	case errors.Is(err, operator.ErrUnknownUpdateRing):
		status, detail, back = http.StatusNotFound, []displayText{localized("update_rings.not_found")}, updateRingsBack
	case errors.Is(err, operator.ErrInvalidUpdateRingPause):
		status, detail = http.StatusBadRequest, deploymentReplayed(err, localized("update_ring.refusal.invalid"))
	}
	if status == http.StatusInternalServerError {
		log.Printf("update ring web %s failed ring=%s: %v", action, ring, err)
	}
	s.renderRefusal(w, r, status, ring, back, headline, detail...)
}

// updateRingBack is the ring page a form came from, or the rings list when
// the path names no ring.
func updateRingBack(ring string) string {
	if ring != "canary" && ring != "stable" {
		return updateRingsBack
	}
	return updateRingsBack + "/" + ring
}

// updateRingBlockerID is the catalog sentence for a pause or resume blocker.
func updateRingBlockerID(blocker string) string {
	switch blocker {
	case "ring_already_paused":
		return "update_ring.blocker.ring_already_paused"
	case "ring_not_paused":
		return "update_ring.blocker.ring_not_paused"
	case "soak_unchanged":
		return "update_ring.blocker.soak_unchanged"
	default:
		return "update_ring.blocker.other"
	}
}

func init() {
	funcs["updateRingPauseDeployments"] = func(locale navigationLocaleView, deployments []store.UpdateRingDeployment) updateRingPauseDeploymentsTable {
		return updateRingPauseDeploymentsTable{Locale: locale, Deployments: deployments}
	}
	funcs["updateRingBlockerID"] = updateRingBlockerID
	funcs["updateRingLabelID"] = updateRingLabelID
}
