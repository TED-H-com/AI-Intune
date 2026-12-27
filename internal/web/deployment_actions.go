package web

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// deploymentCreateReview is the review page for a new deployment. Expedite
// marks the review for skipping the Stable wait, whose confirm form posts to
// /deployments/expedite and asks for a reason. CanSkipWait marks a plain
// Stable review that is held only by the wait after its canary and offers an
// admin the way to skip it; WaitEndsAt is when that wait ends.
type deploymentCreateReview struct {
	Preview           operator.DeploymentCreatePreviewResult
	Reason            string
	IdempotencyKey    string
	CapabilityAllowed bool
	Expedite          bool
	CanSkipWait       bool
	WaitEndsAt        time.Time
}

type deploymentActionReview struct {
	Preview           operator.DeploymentActionPreviewResult
	ActionView        deploymentActionEligibility
	Reason            string
	IdempotencyKey    string
	ApplyPath         string
	Title             localizedText
	Button            localizedText
	CapabilityAllowed bool
}

const deploymentWebFormMaxBytes int64 = 64 << 10

func deploymentActionsURL(id string) string {
	return "/deployments/" + url.PathEscape(id) + "?section=deployment-actions"
}

func (s *Server) previewDeploymentCreate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, reason, err := parseDeploymentCreateForm(w, r, false)
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/deployments?view=new",
			localized("deployment.refusal.create_preview"), deploymentFormRefusalText(err))
		return
	}
	preview, err := s.operator.PreviewDeploymentCreateContext(r.Context(), request, time.Now().UTC())
	if err != nil {
		s.renderDeploymentWebError(w, r, "create preview", "deployment create",
			localized("deployment.refusal.create_preview"), "/deployments?view=new", err)
		return
	}
	key, err := operator.NewIdempotencyKey("web-deployment-create")
	if err != nil {
		log.Printf("deployment create preview failed to generate idempotency key: %v", err)
		s.renderRefusal(w, r, http.StatusInternalServerError, "", "/deployments?view=new",
			localized("deployment.refusal.create_preview"), localized("flows.refusal.request_key"))
		return
	}
	back := "/deployments?view=new"
	if id := r.PostForm.Get("from_deployment"); id != "" && id != "." && id != ".." {
		back = deploymentActionsURL(id)
	}
	review := &deploymentCreateReview{
		Preview: preview, Reason: reason, IdempotencyKey: key,
		CapabilityAllowed: accessFromRequest(r).CanAdmin,
	}
	if until, ok := stableWaitRunning(preview); ok && review.CapabilityAllowed {
		review.CanSkipWait, review.WaitEndsAt = true, until
	}
	s.render(w, r, "deployment_create_review.html", page{
		ReturnTo: back,
		Title:    "確認建立部署", TitleText: localized("deployment.create.page"), Nav: "deployments",
		Now:                    time.Now().Local().Format("2006-01-02 15:04"),
		DeploymentCreateReview: review,
	})
}

// stableWaitRunning reports whether a plain Stable create preview is still
// inside the business-day wait after its canary, and when that wait ends.
// Only then is there a wait for an admin to skip.
func stableWaitRunning(preview operator.DeploymentCreatePreviewResult) (time.Time, bool) {
	if preview.Channel != "stable" || preview.Expedite != nil || preview.Promotion == nil ||
		preview.Promotion.EarliestAt == nil || !preview.Promotion.EarliestAt.After(preview.PreviewedAt) {
		return time.Time{}, false
	}
	return *preview.Promotion.EarliestAt, true
}

// previewDeploymentExpedite reviews a Stable deployment that skips the wait
// after its canary. The plan is the create preview's; the page adds what the
// skip skips and asks for the reason the confirm records.
func (s *Server) previewDeploymentExpedite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, reason, err := parseDeploymentCreateForm(w, r, false)
	if err == nil && reason == "" {
		err = refuseDeploymentForm("deployment.expedite.reason_required")
	}
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/deployments?view=new",
			localized("deployment.refusal.expedite_preview"), deploymentFormRefusalText(err))
		return
	}
	if _, ok := s.previewReason(w, r, reason, "", "/deployments?view=new", localized("deployment.refusal.expedite_preview")); !ok {
		return
	}
	preview, err := s.operator.PreviewDeploymentExpediteContext(r.Context(), request, time.Now().UTC())
	if err != nil {
		s.renderDeploymentWebError(w, r, "expedite preview", "deployment expedite",
			localized("deployment.refusal.expedite_preview"), "/deployments?view=new", err)
		return
	}
	key, err := operator.NewIdempotencyKey("web-deployment-expedite")
	if err != nil {
		log.Printf("deployment expedite preview failed to generate idempotency key: %v", err)
		s.renderRefusal(w, r, http.StatusInternalServerError, "", "/deployments?view=new",
			localized("deployment.refusal.expedite_preview"), localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "deployment_create_review.html", page{
		ReturnTo: "/deployments?view=new",
		Title:    "略過 Stable 等候", TitleText: localized("deployment.expedite.page"), Nav: "deployments",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		DeploymentCreateReview: &deploymentCreateReview{
			Preview: preview, Reason: reason, IdempotencyKey: key,
			CapabilityAllowed: accessFromRequest(r).CanAdmin, Expedite: true,
		},
	})
}

func (s *Server) applyDeploymentExpedite(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	planning, reason, err := parseDeploymentCreateForm(w, r, true)
	if err != nil {
		s.rejectDeploymentWebForm(w, r, operator.DeploymentTransportRejectionExpedite, "deployment expedite", err)
		return
	}
	values := r.PostForm
	result, err := s.operator.ApplyDeploymentExpediteContext(r.Context(), operator.DeploymentCreateApplyRequest{
		DeploymentCreatePreviewRequest: planning,
		PreviewDigest:                  values.Get("preview_digest"), ConfirmChannel: values.Get("confirm_channel"),
		ConfirmVersion: values.Get("confirm_version"), Reason: reason,
		IdempotencyKey: values.Get("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderDeploymentWebError(w, r, "expedite", "deployment expedite", localized("deployment.refusal.expedite"),
			"/deployments?view=new", err)
		return
	}
	s.renderDeploymentMutation(w, r, result, "expedite")
}

func (s *Server) applyDeploymentCreate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	planning, reason, err := parseDeploymentCreateForm(w, r, true)
	if err != nil {
		s.rejectDeploymentWebForm(w, r, operator.DeploymentTransportRejectionCreate, "deployment create", err)
		return
	}
	values := r.PostForm
	result, err := s.operator.ApplyDeploymentCreateContext(r.Context(), operator.DeploymentCreateApplyRequest{
		DeploymentCreatePreviewRequest: planning,
		PreviewDigest:                  values.Get("preview_digest"), ConfirmChannel: values.Get("confirm_channel"),
		ConfirmVersion: values.Get("confirm_version"), Reason: reason,
		IdempotencyKey: values.Get("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderDeploymentWebError(w, r, "create", "deployment create", localized("deployment.refusal.create"),
			"/deployments?view=new", err)
		return
	}
	s.renderDeploymentMutation(w, r, result, "create")
}

func (s *Server) previewDeploymentContinue(w http.ResponseWriter, r *http.Request) {
	s.previewDeploymentControl(w, r, "continue")
}

func (s *Server) previewDeploymentRetry(w http.ResponseWriter, r *http.Request) {
	s.previewDeploymentControl(w, r, "retry")
}

func (s *Server) previewDeploymentAbandon(w http.ResponseWriter, r *http.Request) {
	s.previewDeploymentControl(w, r, "abandon")
}

func (s *Server) previewDeploymentSkipFailedBatch(w http.ResponseWriter, r *http.Request) {
	s.previewDeploymentControl(w, r, "skip_failed_batch")
}

func (s *Server) previewDeploymentPause(w http.ResponseWriter, r *http.Request) {
	s.previewDeploymentControl(w, r, "pause")
}

func (s *Server) previewDeploymentControl(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("Cache-Control", "no-store")
	values, err := parseDeploymentWebForm(w, r, map[string]bool{"reason": true}, nil)
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, r.PathValue("id"), "/deployments/"+r.PathValue("id"),
			localized("deployment.refusal.action_preview"), deploymentFormRefusalText(err))
		return
	}
	reason := strings.TrimSpace(values.Get("reason"))
	if action == "skip_failed_batch" && reason == "" {
		s.renderRefusal(w, r, http.StatusBadRequest, r.PathValue("id"), "/deployments/"+r.PathValue("id"),
			localized("deployment.refusal.skip_preview"), localized("deployment.refusal.skip_reason"))
		return
	}
	if action == "pause" && reason == "" {
		s.renderRefusal(w, r, http.StatusBadRequest, r.PathValue("id"), "/deployments/"+r.PathValue("id"),
			localized("deployment.refusal.pause_preview"), localized("deployment.refusal.pause_reason"))
		return
	}
	if reason != "" && !validWebBoundedText(reason, 500) {
		s.renderRefusal(w, r, http.StatusBadRequest, r.PathValue("id"), "/deployments/"+r.PathValue("id"),
			localized("deployment.refusal.action_preview"), localized("deployment.refusal.reason_long"))
		return
	}
	id, now := r.PathValue("id"), time.Now().UTC()
	var preview operator.DeploymentActionPreviewResult
	switch action {
	case "continue":
		preview, err = s.operator.PreviewDeploymentContinueContext(r.Context(), operator.DeploymentContinuePreviewRequest{DeploymentID: id}, now)
	case "retry":
		preview, err = s.operator.PreviewDeploymentRetryContext(r.Context(), operator.DeploymentRetryPreviewRequest{DeploymentID: id}, now)
	case "abandon":
		preview, err = s.operator.PreviewDeploymentAbandonContext(r.Context(), operator.DeploymentAbandonPreviewRequest{DeploymentID: id}, now)
	case "skip_failed_batch":
		preview, err = s.operator.PreviewDeploymentSkipFailedBatchContext(r.Context(), operator.DeploymentContinuePreviewRequest{DeploymentID: id}, now)
	case "pause":
		preview, err = s.operator.PreviewDeploymentPauseContext(r.Context(), operator.DeploymentPausePreviewRequest{DeploymentID: id}, now)
	default:
		err = errors.New("invalid deployment action")
	}
	if err != nil {
		s.renderDeploymentWebError(w, r, action+" preview", id,
			localized("deployment.refusal.action_preview"), "/deployments/"+id, err)
		return
	}
	key, err := operator.NewIdempotencyKey("web-deployment-" + action)
	if err != nil {
		log.Printf("deployment %s preview failed to generate idempotency key: %v", action, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, id, "/deployments/"+id,
			localized("deployment.refusal.action_preview"), localized("flows.refusal.request_key"))
		return
	}
	access := accessFromRequest(r)
	review := &deploymentActionReview{
		Preview: preview, ActionView: deploymentActionView(action, preview.Eligibility), Reason: reason, IdempotencyKey: key,
		ApplyPath: "/deployments/" + id + "/" + action, CapabilityAllowed: access.CanOperate,
	}
	var pageTitle localizedText
	switch action {
	case "continue":
		pageTitle = localized("deployment.action.continue.page")
		review.Title, review.Button = localized("deployment.action.continue.title"), localized("deployment.action.continue.submit")
	case "retry":
		pageTitle = localized("deployment.action.retry.page")
		review.Title, review.Button = localized("deployment.action.retry.title"), localized("deployment.action.retry.submit")
	case "abandon":
		pageTitle = localized("deployment.action.abandon.page")
		review.Title, review.Button = localized("deployment.action.abandon.title"), localized("deployment.action.abandon.submit")
		review.CapabilityAllowed = access.CanAdmin
	case "skip_failed_batch":
		pageTitle = localized("deployment.action.skip.page")
		review.ApplyPath = "/deployments/" + id + "/skip-failed-batch"
		review.Title, review.Button = localized("deployment.skip.heading"), localized("deployment.skip.heading")
	case "pause":
		pageTitle = localized("deployment.action.pause.page")
		review.Title, review.Button = localized("deployment.action.pause.title"), localized("deployment.action.pause.submit")
	}
	s.render(w, r, "deployment_action_review.html", page{
		ReturnTo: deploymentActionsURL(id),
		Title:    "確認 " + action + " deployment", TitleText: pageTitle, Nav: "deployments-detail",
		Now: time.Now().Local().Format("2006-01-02 15:04"), DeploymentActionReview: review,
	})
}

func (s *Server) applyDeploymentContinue(w http.ResponseWriter, r *http.Request) {
	s.applyDeploymentControl(w, r, "continue")
}

func (s *Server) applyDeploymentRetry(w http.ResponseWriter, r *http.Request) {
	s.applyDeploymentControl(w, r, "retry")
}

func (s *Server) applyDeploymentAbandon(w http.ResponseWriter, r *http.Request) {
	s.applyDeploymentControl(w, r, "abandon")
}

func (s *Server) applyDeploymentSkipFailedBatch(w http.ResponseWriter, r *http.Request) {
	s.applyDeploymentControl(w, r, "skip_failed_batch")
}

func (s *Server) applyDeploymentPause(w http.ResponseWriter, r *http.Request) {
	s.applyDeploymentControl(w, r, "pause")
}

func (s *Server) applyDeploymentControl(w http.ResponseWriter, r *http.Request, action string) {
	w.Header().Set("Cache-Control", "no-store")
	allowed := map[string]bool{
		"preview_digest": true, "expected_control_revision": true, "expected_opened_batch": true,
		"reason": true, "idempotency_key": true,
	}
	switch action {
	case "continue", "skip_failed_batch":
		allowed["confirm_channel"] = true
	case "retry":
		allowed["confirm_channel"], allowed["confirm_version"] = true, true
	case "abandon":
		allowed["confirm_deployment_id"] = true
	}
	required := []string{"preview_digest", "expected_control_revision", "expected_opened_batch", "idempotency_key"}
	if action == "continue" || action == "skip_failed_batch" {
		required = append(required, "confirm_channel")
	} else if action == "retry" {
		required = append(required, "confirm_channel", "confirm_version")
	} else if action == "pause" {
		// A pause has no typed confirmation: Continue undoes it.
		required = append(required, "reason")
	} else {
		required = append(required, "confirm_deployment_id")
	}
	values, err := parseDeploymentWebForm(w, r, allowed, required)
	if err != nil {
		s.rejectDeploymentWebForm(w, r, deploymentTransportRejectionAction(action), r.PathValue("id"), err)
		return
	}
	expectedRevision, err := parseCanonicalInt64(values.Get("expected_control_revision"), 0, 1<<62)
	if err != nil {
		s.rejectDeploymentWebForm(w, r, deploymentTransportRejectionAction(action), r.PathValue("id"),
			refuseDeploymentForm("deployment.form.revision"))
		return
	}
	expectedOpened, err := parseCanonicalInt(values.Get("expected_opened_batch"), 0, 1<<30)
	if err != nil {
		s.rejectDeploymentWebForm(w, r, deploymentTransportRejectionAction(action), r.PathValue("id"),
			refuseDeploymentForm("deployment.form.opened_batch"))
		return
	}
	reason := strings.TrimSpace(values.Get("reason"))
	if action == "skip_failed_batch" && reason == "" {
		s.rejectDeploymentWebForm(w, r, operator.DeploymentTransportRejectionSkipFailedBatch, r.PathValue("id"),
			refuseDeploymentForm("deployment.refusal.skip_reason"))
		return
	}
	if action == "pause" && reason == "" {
		s.rejectDeploymentWebForm(w, r, operator.DeploymentTransportRejectionPause, r.PathValue("id"),
			refuseDeploymentForm("deployment.refusal.pause_reason"))
		return
	}
	if len([]rune(reason)) > 500 {
		s.rejectDeploymentWebForm(w, r, deploymentTransportRejectionAction(action), r.PathValue("id"),
			refuseDeploymentForm("deployment.refusal.reason_long"))
		return
	}
	id := r.PathValue("id")
	actor := operator.ActorFromRequest(r, operator.SourceKindWeb)
	var result operator.DeploymentMutationResult
	switch action {
	case "continue":
		result, err = s.operator.ApplyDeploymentContinueContext(r.Context(), operator.DeploymentContinueApplyRequest{
			DeploymentID: id, PreviewDigest: values.Get("preview_digest"),
			ExpectedControlRevision: &expectedRevision, ExpectedOpenedBatch: &expectedOpened,
			ConfirmChannel: values.Get("confirm_channel"), Reason: reason,
			IdempotencyKey: values.Get("idempotency_key"), Actor: actor,
		})
	case "retry":
		result, err = s.operator.ApplyDeploymentRetryContext(r.Context(), operator.DeploymentRetryApplyRequest{
			DeploymentID: id, PreviewDigest: values.Get("preview_digest"),
			ExpectedControlRevision: &expectedRevision, ExpectedOpenedBatch: &expectedOpened,
			ConfirmChannel: values.Get("confirm_channel"), ConfirmVersion: values.Get("confirm_version"),
			Reason: reason, IdempotencyKey: values.Get("idempotency_key"), Actor: actor,
		})
	case "abandon":
		result, err = s.operator.ApplyDeploymentAbandonContext(r.Context(), operator.DeploymentAbandonApplyRequest{
			DeploymentID: id, PreviewDigest: values.Get("preview_digest"),
			ExpectedControlRevision: &expectedRevision, ExpectedOpenedBatch: &expectedOpened,
			ConfirmDeploymentID: values.Get("confirm_deployment_id"), Reason: reason,
			IdempotencyKey: values.Get("idempotency_key"), Actor: actor,
		})
	case "skip_failed_batch":
		result, err = s.operator.ApplyDeploymentSkipFailedBatchContext(r.Context(), operator.DeploymentContinueApplyRequest{
			DeploymentID: id, PreviewDigest: values.Get("preview_digest"),
			ExpectedControlRevision: &expectedRevision, ExpectedOpenedBatch: &expectedOpened,
			ConfirmChannel: values.Get("confirm_channel"), Reason: reason,
			IdempotencyKey: values.Get("idempotency_key"), Actor: actor,
		})
	case "pause":
		result, err = s.operator.ApplyDeploymentPauseContext(r.Context(), operator.DeploymentPauseApplyRequest{
			DeploymentID: id, PreviewDigest: values.Get("preview_digest"),
			ExpectedControlRevision: &expectedRevision, ExpectedOpenedBatch: &expectedOpened,
			Reason: reason, IdempotencyKey: values.Get("idempotency_key"), Actor: actor,
		})
	default:
		err = errors.New("invalid deployment action")
	}
	if err != nil {
		s.renderDeploymentWebError(w, r, action, id, deploymentActionTexts[action].failed, "/deployments/"+id, err)
		return
	}
	s.renderDeploymentMutation(w, r, result, action)
}

// deploymentActionTexts say, for each deployment action and create, what the
// result page reads when the action was refused, ran, or was a replay.
var deploymentActionTexts = map[string]struct{ failed, done, replayed localizedText }{
	"create":            {localized("deployment.refusal.create"), localized("deployment.done.create"), localized("deployment.done.create.replayed")},
	"continue":          {localized("deployment.refusal.continue"), localized("deployment.done.continue"), localized("deployment.done.continue.replayed")},
	"retry":             {localized("deployment.refusal.retry"), localized("deployment.done.retry"), localized("deployment.done.retry.replayed")},
	"abandon":           {localized("deployment.refusal.abandon"), localized("deployment.done.abandon"), localized("deployment.done.abandon.replayed")},
	"skip_failed_batch": {localized("deployment.refusal.skip"), localized("deployment.done.skip"), localized("deployment.done.skip.replayed")},
	"pause":             {localized("deployment.refusal.pause"), localized("deployment.done.pause"), localized("deployment.done.pause.replayed")},
	"expedite":          {localized("deployment.refusal.expedite"), localized("deployment.done.expedite"), localized("deployment.done.expedite.replayed")},
}

// deploymentFormRefusal is a deployment form the Hub refused before reading
// its values, with the catalog sentence that says what to fix.
type deploymentFormRefusal struct{ text localizedText }

func (e deploymentFormRefusal) Error() string {
	text, _ := e.text.render(navigationLocaleEnglish)
	return text
}

func refuseDeploymentForm(id string, args ...any) error {
	return deploymentFormRefusal{localized(id, args...)}
}

func deploymentFormRefusalText(err error) displayText {
	var refusal deploymentFormRefusal
	if errors.As(err, &refusal) {
		return refusal.text
	}
	return localized("deployment.form.invalid")
}

func parseDeploymentCreateForm(w http.ResponseWriter, r *http.Request, apply bool) (operator.DeploymentCreatePreviewRequest, string, error) {
	allowed := map[string]bool{
		"channel": true, "version": true, "artifact_sha256": true, "batch_size": true,
		"execution_timeout_seconds": true, "irreversible": true, "reason": true,
	}
	required := []string{"channel", "version", "artifact_sha256", "batch_size", "execution_timeout_seconds", "irreversible"}
	if !apply {
		allowed["from_deployment"] = true
	}
	if apply {
		allowed["preview_digest"], allowed["confirm_channel"], allowed["confirm_version"], allowed["idempotency_key"] = true, true, true, true
		required = append(required, "preview_digest", "confirm_channel", "confirm_version", "idempotency_key")
	}
	values, err := parseDeploymentWebForm(w, r, allowed, required)
	if err != nil {
		return operator.DeploymentCreatePreviewRequest{}, "", err
	}
	batchSize, err := parseCanonicalInt(values.Get("batch_size"), 1, store.MaxDeploymentBatchSize)
	if err != nil {
		return operator.DeploymentCreatePreviewRequest{}, "", refuseDeploymentForm("deployment.form.batch_size")
	}
	timeout, err := parseCanonicalInt(values.Get("execution_timeout_seconds"), 1, 86400)
	if err != nil {
		return operator.DeploymentCreatePreviewRequest{}, "", refuseDeploymentForm("deployment.form.timeout")
	}
	irreversible, err := strconv.ParseBool(values.Get("irreversible"))
	if err != nil || (values.Get("irreversible") != "true" && values.Get("irreversible") != "false") {
		return operator.DeploymentCreatePreviewRequest{}, "", refuseDeploymentForm("deployment.form.irreversible")
	}
	reason := strings.TrimSpace(values.Get("reason"))
	if len([]rune(reason)) > 500 || (!apply && reason != "" && !validWebBoundedText(reason, 500)) {
		return operator.DeploymentCreatePreviewRequest{}, "", refuseDeploymentForm("deployment.refusal.reason_long")
	}
	return operator.DeploymentCreatePreviewRequest{
		Channel: values.Get("channel"), Version: values.Get("version"), ArtifactSHA256: values.Get("artifact_sha256"),
		BatchSize: batchSize, ExecutionTimeoutSeconds: timeout, Irreversible: irreversible,
	}, reason, nil
}

func parseDeploymentWebForm(w http.ResponseWriter, r *http.Request, allowed map[string]bool, required []string) (url.Values, error) {
	if r == nil || r.URL == nil || r.URL.ForceQuery || r.URL.RawQuery != "" {
		return nil, refuseDeploymentForm("deployment.form.query")
	}
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		return nil, refuseDeploymentForm("deployment.form.content_type")
	}
	if r.Body == nil {
		return nil, refuseDeploymentForm("deployment.form.empty")
	}
	r.Body = http.MaxBytesReader(w, r.Body, deploymentWebFormMaxBytes)
	if err := r.ParseForm(); err != nil {
		return nil, refuseDeploymentForm("deployment.form.encoding")
	}
	for key, values := range r.PostForm {
		if !allowed[key] || len(values) != 1 {
			return nil, refuseDeploymentForm("deployment.form.field", key)
		}
	}
	for _, key := range required {
		values, ok := r.PostForm[key]
		if !ok || len(values) != 1 || values[0] == "" {
			return nil, refuseDeploymentForm("deployment.form.missing", key)
		}
	}
	return r.PostForm, nil
}

func parseCanonicalInt(raw string, min, max int) (int, error) {
	value, err := strconv.Atoi(raw)
	if err != nil || value < min || value > max || strconv.Itoa(value) != raw {
		return 0, errors.New("not a canonical bounded integer")
	}
	return value, nil
}

func parseCanonicalInt64(raw string, min, max int64) (int64, error) {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value < min || value > max || strconv.FormatInt(value, 10) != raw {
		return 0, errors.New("not a canonical bounded integer")
	}
	return value, nil
}

func deploymentTransportRejectionAction(action string) operator.DeploymentTransportRejectionAction {
	switch action {
	case "continue":
		return operator.DeploymentTransportRejectionContinue
	case "skip_failed_batch":
		return operator.DeploymentTransportRejectionSkipFailedBatch
	case "retry":
		return operator.DeploymentTransportRejectionRetry
	case "abandon":
		return operator.DeploymentTransportRejectionAbandon
	case "pause":
		return operator.DeploymentTransportRejectionPause
	default:
		return operator.DeploymentTransportRejectionAction(action)
	}
}

func (s *Server) rejectDeploymentWebForm(w http.ResponseWriter, r *http.Request,
	action operator.DeploymentTransportRejectionAction, subject string, cause error,
) {
	if err := s.operator.RecordDeploymentTransportRejection(operator.DeploymentTransportRejectionRequest{
		Action: action, DeploymentID: subject,
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	}); err != nil {
		log.Printf("failed to write deployment web transport rejection audit action=%s: %v", action, err)
	}
	s.renderRefusal(w, r, http.StatusBadRequest, deploymentRefusalSubject(subject), deploymentBack(subject),
		localized("deployment.refusal.action"), deploymentFormRefusalText(cause))
}

func (s *Server) renderDeploymentWebError(w http.ResponseWriter, r *http.Request, action, subject string,
	headline localizedText, back string, err error,
) {
	status, _, _ := operator.HTTPError(err)
	detail := operatorRefusal(err)
	if errors.Is(err, operator.ErrInvalidDeploymentPreview) || errors.Is(err, operator.ErrInvalidDeploymentAction) {
		status, detail = http.StatusBadRequest, deploymentReplayed(err, localized("deployment.refusal.invalid"))
	} else if errors.Is(err, store.ErrDeploymentNotFound) {
		status, detail = http.StatusNotFound, deploymentReplayed(err, localized("deployment.refusal.not_found"))
	}
	if status == http.StatusInternalServerError {
		log.Printf("deployment web %s failed: %v", action, err)
	}
	s.renderRefusal(w, r, status, deploymentRefusalSubject(subject), back, headline, detail...)
}

// deploymentRefusalSubject is the subject a deployment refusal page shows:
// the deployment ID, or nothing for a new deployment, whose audit subject is
// an English phrase and whose headline already says what failed in the page
// language.
func deploymentRefusalSubject(subject string) string {
	if subject == "deployment create" || subject == "deployment expedite" {
		return ""
	}
	return subject
}

// deploymentReplayed is detail, said to be the first answer when err is a
// replayed request: the Hub did not look at the artifact or deployment again.
func deploymentReplayed(err error, detail displayText) []displayText {
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) && rejection.Replayed {
		return []displayText{localized("action.refusal.replayed"), detail}
	}
	return []displayText{detail}
}

func (s *Server) renderDeploymentMutation(w http.ResponseWriter, r *http.Request,
	result operator.DeploymentMutationResult, action string,
) {
	w.Header().Set("Cache-Control", "no-store")
	headline := deploymentActionTexts[action].done
	if result.Replayed {
		headline = deploymentActionTexts[action].replayed
	}
	s.renderAction(w, r, http.StatusOK, actionResult{
		Subject: result.DeploymentID, Back: "/deployments/" + result.DeploymentID, Changed: true,
		Status: &actionStatus{Headline: headline, Detail: []displayText{localized("deployment.done.detail",
			result.State, result.DesiredRevision, result.ControlRevision, result.OpenedBatch, len(result.Jobs))}},
	})
}

func deploymentBack(subject string) string {
	if strings.HasPrefix(subject, "deployment ") || subject == "" {
		return "/deployments?view=new"
	}
	return "/deployments/" + subject
}
