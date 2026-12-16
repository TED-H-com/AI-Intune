package operatorclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// UpdateRingPauseApplyRequest is the body of a ring pause or resume. Resume
// sends no reason.
type UpdateRingPauseApplyRequest struct {
	Reason           string `json:"reason,omitempty"`
	ExpectedRevision *int64 `json:"expected_revision"`
	PreviewDigest    string `json:"preview_digest"`
}

func validUpdateRingPauseClientTarget(ring, action string) error {
	if ring != "canary" && ring != "stable" {
		return errors.New("operator client: update ring must be canary or stable")
	}
	if action != store.UpdateRingActionPause && action != store.UpdateRingActionResume {
		return errors.New("operator client: update ring action must be pause or resume")
	}
	return nil
}

func validUpdateRingPauseReason(reason string) bool {
	return reason != "" && reason == strings.TrimSpace(reason) && len(reason) <= 500
}

// PreviewUpdateRingPause asks what pausing (action pause, with a reason) or
// resuming (action resume) a ring would do.
func (c *Client) PreviewUpdateRingPause(ctx context.Context, ring, action, reason string) (operator.UpdateRingPausePreviewResult, error) {
	var out operator.UpdateRingPausePreviewResult
	if err := validUpdateRingPauseClientTarget(ring, action); err != nil {
		return out, err
	}
	var body any = struct{}{}
	if action == store.UpdateRingActionPause {
		if !validUpdateRingPauseReason(reason) {
			return out, errors.New("operator client: a ring pause needs a reason of at most 500 bytes with no leading or trailing spaces")
		}
		body = struct {
			Reason string `json:"reason"`
		}{reason}
	} else if reason != "" {
		return out, errors.New("operator client: a ring resume takes no reason")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return out, fmt.Errorf("operator client: encode update ring %s preview: %w", action, err)
	}
	req, err := c.newOperatorRequest(ctx, http.MethodPost,
		"/v1/operator/update-rings/"+url.PathEscape(ring)+"/"+action+"-preview", bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if response.status != http.StatusOK {
		return out, fmt.Errorf("operator client: update ring %s preview returned HTTP %d", action, response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "update ring "+action+" preview", &out); err != nil {
		return out, err
	}
	if err := validateUpdateRingPausePreview(out, ring, action, reason); err != nil {
		return operator.UpdateRingPausePreviewResult{}, err
	}
	return out, nil
}

func validateUpdateRingPausePreview(out operator.UpdateRingPausePreviewResult, ring, action, reason string) error {
	if out.Ring != ring || out.Action != action || out.Revision < 1 ||
		out.PreviewedAt.IsZero() || out.PreviewedAt.Location() != time.UTC ||
		!validSHA256Digest(out.PreviewDigest) || out.Deployments == nil || out.Blockers == nil ||
		out.Allowed != (len(out.Blockers) == 0) {
		return errors.New("operator client: update ring pause preview does not match the ring and action asked for")
	}
	if action == store.UpdateRingActionPause && out.Reason != reason {
		return errors.New("operator client: update ring pause preview does not carry the reason sent")
	}
	if action == store.UpdateRingActionResume && out.Reason != "" {
		return errors.New("operator client: update ring resume preview carries a reason")
	}
	if err := validateUpdateRingPauseState(out.Paused, out.PausedAt, out.PausedBy, out.PauseReason); err != nil {
		return err
	}
	for _, blocker := range out.Blockers {
		switch blocker {
		case "ring_already_paused":
			if action != store.UpdateRingActionPause || !out.Paused {
				return errors.New("operator client: update ring preview blocker does not match the ring's state")
			}
		case "ring_not_paused":
			if action != store.UpdateRingActionResume || out.Paused {
				return errors.New("operator client: update ring preview blocker does not match the ring's state")
			}
		default:
			return fmt.Errorf("operator client: unknown update ring preview blocker %q", blocker)
		}
	}
	return validateUpdateRingPauseDeployments(out.Deployments)
}

func validateUpdateRingPauseState(paused bool, pausedAt *time.Time, pausedBy, reason string) error {
	if paused {
		if pausedAt == nil || pausedAt.IsZero() || pausedAt.Location() != time.UTC || pausedBy == "" || reason == "" {
			return errors.New("operator client: a paused ring must say who paused it, when and why")
		}
		return nil
	}
	if pausedAt != nil || pausedBy != "" || reason != "" {
		return errors.New("operator client: a ring that is not paused carries pause details")
	}
	return nil
}

func validateUpdateRingPauseDeployments(deployments []store.UpdateRingDeployment) error {
	for _, deployment := range deployments {
		if deployment.DeploymentID == "" || deployment.State == "" || deployment.TotalBatches < 1 ||
			deployment.OpenedBatch < 0 || deployment.OpenedBatch > deployment.TotalBatches || deployment.JobsRunning < 0 {
			return errors.New("operator client: update ring pause lists a deployment it cannot describe")
		}
	}
	return nil
}

// ApplyUpdateRingPause pauses or resumes a ring that a preview showed.
func (c *Client) ApplyUpdateRingPause(ctx context.Context, ring, action, idempotencyKey string,
	body UpdateRingPauseApplyRequest,
) (operator.UpdateRingPauseResult, error) {
	var out operator.UpdateRingPauseResult
	if err := validUpdateRingPauseClientTarget(ring, action); err != nil {
		return out, err
	}
	if strings.TrimSpace(idempotencyKey) == "" || idempotencyKey != strings.TrimSpace(idempotencyKey) || len(idempotencyKey) > 200 ||
		body.ExpectedRevision == nil || *body.ExpectedRevision < 1 || !validSHA256Digest(body.PreviewDigest) {
		return out, errors.New("operator client: update ring pause apply request is incomplete or invalid")
	}
	if action == store.UpdateRingActionPause && !validUpdateRingPauseReason(body.Reason) {
		return out, errors.New("operator client: a ring pause needs a reason of at most 500 bytes with no leading or trailing spaces")
	}
	if action == store.UpdateRingActionResume && body.Reason != "" {
		return out, errors.New("operator client: a ring resume takes no reason")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return out, fmt.Errorf("operator client: encode update ring %s: %w", action, err)
	}
	req, err := c.newOperatorRequest(ctx, http.MethodPost,
		"/v1/operator/update-rings/"+url.PathEscape(ring)+"/"+action, bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if response.status != http.StatusOK {
		return out, fmt.Errorf("operator client: update ring %s returned HTTP %d", action, response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "update ring "+action, &out); err != nil {
		return out, err
	}
	replayed, err := responseReplayEvidenceFromHeader(response.header)
	if err != nil {
		return operator.UpdateRingPauseResult{}, err
	}
	wantPaused := action == store.UpdateRingActionPause
	if out.Ring != ring || out.Action != action || out.Paused != wantPaused || out.Revision < 1 ||
		out.AppliedAt.IsZero() || out.AppliedAt.Location() != time.UTC || out.Deployments == nil ||
		out.PreviewDigest != body.PreviewDigest || out.Replayed != replayed ||
		(wantPaused && out.Reason != body.Reason) {
		return operator.UpdateRingPauseResult{}, errors.New("operator client: update ring pause result does not match the request")
	}
	if err := validateUpdateRingPauseState(out.Paused, out.PausedAt, out.PausedBy, out.Reason); err != nil {
		return operator.UpdateRingPauseResult{}, err
	}
	if err := validateUpdateRingPauseDeployments(out.Deployments); err != nil {
		return operator.UpdateRingPauseResult{}, err
	}
	return out, nil
}
