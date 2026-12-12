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

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Agent credential reads and writes for one machine. No response carries a
// credential or a hash, and nothing here prints one.

type AgentCredentialStatus = store.AgentCredentialStatus

type AgentCredentialPreview = store.OperatorAgentCredentialPreview

type AgentCredentialResult = store.OperatorAgentCredentialResult

type AgentCredentialRotationRequest struct {
	PreviewDigest string `json:"preview_digest"`
	Reason        string `json:"reason"`
}

type AgentCredentialRevocationRequest struct {
	ConfirmDisplayName string `json:"confirm_display_name"`
	PreviewDigest      string `json:"preview_digest"`
	Reason             string `json:"reason"`
}

func init() {
	for _, blocker := range []operator.MachineActionBlocker{
		operator.MachineActionBlockerCredentialUnavailable,
		operator.MachineActionBlockerCredentialRotationPending,
		operator.MachineActionBlockerCredentialRotationNeedsAgent,
	} {
		machineActionBlockers[blocker] = true
	}
}

var agentCredentialStates = map[string]bool{
	store.AgentCredentialNone: true, store.AgentCredentialActive: true,
	store.AgentCredentialRotationRequested: true, store.AgentCredentialRotationIssued: true,
	store.AgentCredentialRotationWaitingAgent: true, store.AgentCredentialRevoked: true,
}

func validateAgentCredentialStatus(status AgentCredentialStatus, machineID string) error {
	if status.MachineID != machineID || strings.TrimSpace(status.DisplayName) == "" || !agentCredentialStates[status.State] {
		return errors.New("operator client: agent credential status does not name this machine or a known state")
	}
	return validateMachineClientText("agent credential display_name", status.DisplayName, 256)
}

// AgentCredential reads one machine's credential status.
func (c *Client) AgentCredential(ctx context.Context, machineID string) (AgentCredentialStatus, error) {
	var out AgentCredentialStatus
	req, err := c.newMachineOperatorRequest(ctx, http.MethodGet, machineID, "/credential", nil)
	if err != nil {
		return out, err
	}
	response, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if response.status != http.StatusOK {
		return out, fmt.Errorf("operator client: agent credential read returned unexpected success status HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "agent credential", &out); err != nil {
		return out, err
	}
	if err := validateAgentCredentialStatus(out, machineID); err != nil {
		return AgentCredentialStatus{}, err
	}
	return out, nil
}

func (c *Client) PreviewAgentCredentialRotation(ctx context.Context, machineID string) (AgentCredentialPreview, error) {
	return c.previewAgentCredential(ctx, machineID, "/credential-rotation-preview")
}

func (c *Client) PreviewAgentCredentialRevocation(ctx context.Context, machineID string) (AgentCredentialPreview, error) {
	return c.previewAgentCredential(ctx, machineID, "/credential-revocation-preview")
}

func (c *Client) previewAgentCredential(ctx context.Context, machineID, suffix string) (AgentCredentialPreview, error) {
	var out AgentCredentialPreview
	req, err := c.newMachineOperatorRequest(ctx, http.MethodPost, machineID, suffix, bytes.NewReader([]byte("{}")))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if response.status != http.StatusOK {
		return out, fmt.Errorf("operator client: agent credential preview returned unexpected success status HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "agent credential preview", &out); err != nil {
		return out, err
	}
	if err := validateAgentCredentialStatus(out.Credential, machineID); err != nil {
		return AgentCredentialPreview{}, err
	}
	if out.PreviewedAt.IsZero() || out.PreviewedAt.Location() != time.UTC || !validSHA256Digest(out.PreviewDigest) {
		return AgentCredentialPreview{}, errors.New("operator client: agent credential preview has no time or digest")
	}
	return out, nil
}

// RotateAgentCredential asks the machine's Agent to rotate its credential.
func (c *Client) RotateAgentCredential(ctx context.Context, machineID, idempotencyKey string,
	body AgentCredentialRotationRequest,
) (AgentCredentialResult, error) {
	if !validSHA256Digest(body.PreviewDigest) || !validAgentCredentialReason(body.Reason) {
		return AgentCredentialResult{}, errors.New("operator client: agent credential rotation request is incomplete or invalid")
	}
	return c.applyAgentCredential(ctx, machineID, idempotencyKey, "/credential-rotations",
		operator.AgentCredentialActionRotate, body.PreviewDigest, body)
}

// RevokeAgentCredential stops every credential of the machine now.
func (c *Client) RevokeAgentCredential(ctx context.Context, machineID, idempotencyKey string,
	body AgentCredentialRevocationRequest,
) (AgentCredentialResult, error) {
	if !validSHA256Digest(body.PreviewDigest) || !validAgentCredentialReason(body.Reason) ||
		strings.TrimSpace(body.ConfirmDisplayName) == "" {
		return AgentCredentialResult{}, errors.New("operator client: agent credential revocation request is incomplete or invalid")
	}
	return c.applyAgentCredential(ctx, machineID, idempotencyKey, "/credential-revocations",
		operator.AgentCredentialActionRevoke, body.PreviewDigest, body)
}

func validAgentCredentialReason(reason string) bool {
	return strings.TrimSpace(reason) != "" && reason == strings.TrimSpace(reason) && len(reason) <= 500
}

func (c *Client) applyAgentCredential(ctx context.Context, machineID, idempotencyKey, suffix, action,
	previewDigest string, body any,
) (AgentCredentialResult, error) {
	var out AgentCredentialResult
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 200 {
		return out, errors.New("operator client: Idempotency-Key is required and must be at most 200 bytes")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return out, fmt.Errorf("operator client: encode agent credential %s: %w", action, err)
	}
	req, err := c.newMachineOperatorRequest(ctx, http.MethodPost, machineID, suffix, bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if response.status != http.StatusCreated && response.status != http.StatusOK {
		return out, fmt.Errorf("operator client: agent credential %s returned unexpected success status HTTP %d", action, response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return out, err
	}
	replayed, err := responseReplayEvidenceFromHeader(response.header)
	if err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "agent credential "+action, &out); err != nil {
		return out, err
	}
	wantState := map[string]bool{store.AgentCredentialRevoked: action == operator.AgentCredentialActionRevoke,
		store.AgentCredentialRotationRequested:    action == operator.AgentCredentialActionRotate,
		store.AgentCredentialRotationWaitingAgent: action == operator.AgentCredentialActionRotate}
	if out.MachineID != machineID || out.Action != action || !wantState[out.State] ||
		out.AppliedAt.IsZero() || out.AppliedAt.Location() != time.UTC || out.PreviewDigest != previewDigest ||
		out.Replayed != replayed || (response.status == http.StatusCreated) == replayed {
		return AgentCredentialResult{}, fmt.Errorf("operator client: agent credential %s result does not match the request", action)
	}
	return out, nil
}
