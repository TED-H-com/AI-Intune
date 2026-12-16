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

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// UpdateRingSoakApplyRequest is the body of a soak change.
type UpdateRingSoakApplyRequest struct {
	BusinessDays     int    `json:"business_days"`
	Reason           string `json:"reason"`
	ExpectedRevision *int64 `json:"expected_revision"`
	PreviewDigest    string `json:"preview_digest"`
}

func validUpdateRingSoakClientTarget(ring string, days int, reason string) error {
	if ring != "stable" {
		return errors.New("operator client: only the stable ring has a soak")
	}
	if days < store.UpdateRingSoakMinDays || days > store.UpdateRingSoakMaxDays {
		return fmt.Errorf("operator client: the soak must be %d to %d business days",
			store.UpdateRingSoakMinDays, store.UpdateRingSoakMaxDays)
	}
	if !validUpdateRingPauseReason(reason) {
		return errors.New("operator client: a soak change needs a reason of at most 500 bytes with no leading or trailing spaces")
	}
	return nil
}

// PreviewUpdateRingSoak asks what changing how long Stable waits after
// Canary would do.
func (c *Client) PreviewUpdateRingSoak(ctx context.Context, ring string, days int, reason string) (operator.UpdateRingSoakPreviewResult, error) {
	var out operator.UpdateRingSoakPreviewResult
	if err := validUpdateRingSoakClientTarget(ring, days, reason); err != nil {
		return out, err
	}
	raw, err := json.Marshal(struct {
		BusinessDays int    `json:"business_days"`
		Reason       string `json:"reason"`
	}{days, reason})
	if err != nil {
		return out, fmt.Errorf("operator client: encode update ring soak preview: %w", err)
	}
	req, err := c.newOperatorRequest(ctx, http.MethodPost,
		"/v1/operator/update-rings/"+url.PathEscape(ring)+"/soak-preview", bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if response.status != http.StatusOK {
		return out, fmt.Errorf("operator client: update ring soak preview returned HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "update ring soak preview", &out); err != nil {
		return out, err
	}
	if err := validateUpdateRingSoakPreview(out, ring, days, reason); err != nil {
		return operator.UpdateRingSoakPreviewResult{}, err
	}
	return out, nil
}

func validateUpdateRingSoakPreview(out operator.UpdateRingSoakPreviewResult, ring string, days int, reason string) error {
	if out.Ring != ring || out.NewBusinessDays != days || out.Reason != reason || out.Revision < 1 ||
		out.BusinessDays < store.UpdateRingSoakMinDays || out.BusinessDays > store.UpdateRingSoakMaxDays ||
		out.PreviewedAt.IsZero() || out.PreviewedAt.Location() != time.UTC ||
		!validSHA256Digest(out.PreviewDigest) || out.Blockers == nil || out.Allowed != (len(out.Blockers) == 0) {
		return errors.New("operator client: update ring soak preview does not match the ring and wait asked for")
	}
	for _, blocker := range out.Blockers {
		if blocker != "soak_unchanged" || out.BusinessDays != days {
			return fmt.Errorf("operator client: unknown update ring soak preview blocker %q", blocker)
		}
	}
	if c := out.Candidate; c != nil {
		if c.DeploymentID == "" || c.Version == "" || !artifact.ValidSHA256Hex(c.ArtifactSHA256) ||
			c.CanaryFinishedAt.IsZero() || c.EarliestNow.IsZero() || c.EarliestNew.IsZero() ||
			c.ReasonsNew == nil || c.AllowedNew != (len(c.ReasonsNew) == 0) {
			return errors.New("operator client: update ring soak preview names a version it cannot describe")
		}
	}
	return nil
}

// ApplyUpdateRingSoak changes how long Stable waits, as a preview showed.
func (c *Client) ApplyUpdateRingSoak(ctx context.Context, ring, idempotencyKey string,
	body UpdateRingSoakApplyRequest,
) (operator.UpdateRingSoakResult, error) {
	var out operator.UpdateRingSoakResult
	if err := validUpdateRingSoakClientTarget(ring, body.BusinessDays, body.Reason); err != nil {
		return out, err
	}
	if strings.TrimSpace(idempotencyKey) == "" || idempotencyKey != strings.TrimSpace(idempotencyKey) || len(idempotencyKey) > 200 ||
		body.ExpectedRevision == nil || *body.ExpectedRevision < 1 || !validSHA256Digest(body.PreviewDigest) {
		return out, errors.New("operator client: update ring soak apply request is incomplete or invalid")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return out, fmt.Errorf("operator client: encode update ring soak: %w", err)
	}
	req, err := c.newOperatorRequest(ctx, http.MethodPost,
		"/v1/operator/update-rings/"+url.PathEscape(ring)+"/soak", bytes.NewReader(raw))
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
		return out, fmt.Errorf("operator client: update ring soak returned HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "update ring soak", &out); err != nil {
		return out, err
	}
	replayed, err := responseReplayEvidenceFromHeader(response.header)
	if err != nil {
		return operator.UpdateRingSoakResult{}, err
	}
	if out.Ring != ring || out.BusinessDays != body.BusinessDays || out.Reason != body.Reason ||
		out.PreviousBusinessDays < store.UpdateRingSoakMinDays || out.PreviousBusinessDays > store.UpdateRingSoakMaxDays ||
		out.PreviousBusinessDays == out.BusinessDays || out.Revision < 2 ||
		out.AppliedAt.IsZero() || out.AppliedAt.Location() != time.UTC ||
		out.PreviewDigest != body.PreviewDigest || out.Replayed != replayed {
		return operator.UpdateRingSoakResult{}, errors.New("operator client: update ring soak result does not match the request")
	}
	return out, nil
}
