package operatorclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func (c *Client) machineIdentityRequest(ctx context.Context, method, id, path, key string, input, out any) (bool, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return false, err
	}
	req, err := c.newMachineOperatorRequest(ctx, method, id, path, bytes.NewReader(raw))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	response, err := c.doRawWithLimit(req, maxMachineDetailResponseBytes, "4 MiB")
	if err != nil {
		return false, err
	}
	if response.status != http.StatusOK {
		return false, errors.New("operator client: unexpected identity response status")
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return false, err
	}
	if err := decodeStrictJSONDocument(response.body, "machine identity", out); err != nil {
		return false, err
	}
	return responseReplayEvidenceFromHeader(response.header)
}

func (c *Client) PreviewMachineIdentity(ctx context.Context, id string, input operator.MachineIdentityPreviewInput) (operator.MachineIdentityPreviewResult, error) {
	var p operator.MachineIdentityPreviewResult
	replay, err := c.machineIdentityRequest(ctx, http.MethodPost, id, "/identity-preview", "", input, &p)
	if err != nil {
		return operator.MachineIdentityPreviewResult{}, err
	}
	if replay || p.MachineID != id || validateRenameText(p.DisplayName) != nil || !validSHA256Digest(p.PreviewDigest) || p.PreviewedAt.IsZero() || p.PreviewedAt.Location() != time.UTC || !p.ConflictEnds || !p.OtherReportRestoresConflict || input.KeptHint != "" && p.KeptHint != input.KeptHint {
		return operator.MachineIdentityPreviewResult{}, errors.New("operator client: invalid identity preview")
	}
	seen := make(map[string]bool)
	active, declared := 0, 0
	var latest time.Time
	for _, h := range p.Hints {
		if seen[h.Hint] || validateMachineClientText("identity", h.Hint, 256) != nil || h.ReportCount < 0 ||
			h.FromRegistry && !h.Active || h.ReportCount == 0 && (!h.FromRegistry || h.FirstSeen != nil || h.LastSeen != nil) ||
			h.ReportCount > 0 && (h.FirstSeen == nil || h.LastSeen == nil || h.FirstSeen.IsZero() || h.LastSeen.Before(*h.FirstSeen) || h.FirstSeen.Location() != time.UTC || h.LastSeen.Location() != time.UTC) {
			return operator.MachineIdentityPreviewResult{}, errors.New("operator client: invalid identity evidence")
		}
		seen[h.Hint] = true
		if h.Active {
			active++
		}
		if h.FromRegistry {
			declared++
		}
		if h.LastSeen != nil && h.LastSeen.After(latest) {
			latest = *h.LastSeen
		}
	}
	if !seen[p.KeptHint] || active < 2 || declared > 1 || input.KeptHint == "" && (p.KeptHint != p.Hints[0].Hint || p.Hints[0].LastSeen == nil || !latest.Equal(*p.Hints[0].LastSeen)) {
		return operator.MachineIdentityPreviewResult{}, errors.New("operator client: inconsistent identity selection")
	}
	return p, nil
}

// ValidateMachineIdentityConfirmation checks operator input before preview or acceptance.
func ValidateMachineIdentityConfirmation(input operator.MachineIdentityInput) error {
	if _, err := boundedtext.Reason(input.Reason); err != nil {
		return fmt.Errorf("Set --reason to one line of up to %d characters without credentials or control characters.", boundedtext.MaxReasonRunes)
	}
	if validateMachineClientText("identity", input.KeptHint, 256) != nil {
		return errors.New("Set --keep to a listed identity of up to 256 bytes.")
	}
	if validateRenameText(input.ConfirmDisplayName) != nil {
		return fmt.Errorf("Set --confirm-name to the exact device name of up to %d bytes.", store.OperatorMachineDisplayNameMaxBytes)
	}
	return nil
}

func (c *Client) PutMachineIdentity(ctx context.Context, id, key string, input operator.MachineIdentityInput) (operator.MachineIdentityResult, error) {
	var r operator.MachineIdentityResult
	if err := ValidateMachineIdentityConfirmation(input); err != nil {
		return r, err
	}
	if strings.TrimSpace(key) == "" || len(key) > 200 {
		return r, errors.New("Provide an idempotency key of up to 200 bytes.")
	}
	if !validSHA256Digest(input.PreviewDigest) {
		return r, errors.New("Use the SHA-256 digest from the identity preview.")
	}
	replay, err := c.machineIdentityRequest(ctx, http.MethodPut, id, "/identity", key, input, &r)
	if err != nil {
		return operator.MachineIdentityResult{}, err
	}
	if r.MachineID != id || r.KeptHint != input.KeptHint || r.DisplayName != input.ConfirmDisplayName || r.PreviewDigest != input.PreviewDigest || r.Replayed != replay || r.DecidedAt.IsZero() || r.DecidedAt.Location() != time.UTC || validateMachineClientText("identity actor", r.Actor, 256) != nil {
		return operator.MachineIdentityResult{}, errors.New("operator client: inconsistent identity receipt")
	}
	return r, nil
}
