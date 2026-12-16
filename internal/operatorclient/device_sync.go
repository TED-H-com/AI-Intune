package operatorclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type DeviceSyncPreviewRequest struct {
	ExecutionTimeoutSeconds int `json:"execution_timeout_seconds"`
}

// DeviceSyncPreviewResponse is the Hub's answer to a device sync preview. It
// has the Store's shape, so a field the Hub adds fails the strict decode.
type DeviceSyncPreviewResponse = store.OperatorDeviceSyncPreviewResult

type DeviceSyncRequest struct {
	ExecutionTimeoutSeconds int    `json:"execution_timeout_seconds"`
	ConfirmDisplayName      string `json:"confirm_display_name"`
	PreviewDigest           string `json:"preview_digest"`
	Reason                  string `json:"reason"`
}

type DeviceSyncResponse struct {
	store.OperatorDeviceSyncResult
	Meta ResponseMetadata `json:"-"`
}

func validDeviceSyncTimeout(seconds int) bool {
	return seconds >= model.DeviceSyncMinTimeoutSeconds && seconds <= model.DeviceSyncMaxTimeoutSeconds
}

func (c *Client) PreviewDeviceSync(ctx context.Context, machineID string,
	body DeviceSyncPreviewRequest,
) (DeviceSyncPreviewResponse, error) {
	if !validDeviceSyncTimeout(body.ExecutionTimeoutSeconds) {
		return DeviceSyncPreviewResponse{}, errors.New("operator client: device sync timeout is outside policy")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return DeviceSyncPreviewResponse{}, fmt.Errorf("operator client: encode device sync preview: %w", err)
	}
	req, err := c.newMachineOperatorRequest(ctx, http.MethodPost, machineID, "/device-sync-preview", bytes.NewReader(raw))
	if err != nil {
		return DeviceSyncPreviewResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := c.doRaw(req)
	if err != nil {
		return DeviceSyncPreviewResponse{}, err
	}
	if response.status != http.StatusOK {
		return DeviceSyncPreviewResponse{}, fmt.Errorf("operator client: device sync preview returned HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return DeviceSyncPreviewResponse{}, err
	}
	if replayed, err := responseReplayEvidenceFromHeader(response.header); err != nil {
		return DeviceSyncPreviewResponse{}, err
	} else if replayed {
		return DeviceSyncPreviewResponse{}, errors.New("operator client: device sync preview cannot be an idempotency replay")
	}
	var result DeviceSyncPreviewResponse
	if err := decodeStrictJSONDocument(response.body, "device sync preview", &result); err != nil {
		return DeviceSyncPreviewResponse{}, err
	}
	if err := validateDeviceSyncPreview(result, machineID, body.ExecutionTimeoutSeconds); err != nil {
		return DeviceSyncPreviewResponse{}, err
	}
	return result, nil
}

func (c *Client) CreateDeviceSync(ctx context.Context, machineID, idempotencyKey string,
	body DeviceSyncRequest,
) (DeviceSyncResponse, error) {
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 200 ||
		!validDeviceSyncTimeout(body.ExecutionTimeoutSeconds) ||
		strings.TrimSpace(body.ConfirmDisplayName) == "" || !validSHA256Digest(body.PreviewDigest) ||
		strings.TrimSpace(body.Reason) == "" {
		return DeviceSyncResponse{}, errors.New("operator client: device sync apply request is incomplete or invalid")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return DeviceSyncResponse{}, fmt.Errorf("operator client: encode device sync apply: %w", err)
	}
	req, err := c.newMachineOperatorRequest(ctx, http.MethodPost, machineID, "/device-sync-jobs", bytes.NewReader(raw))
	if err != nil {
		return DeviceSyncResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := c.doRaw(req)
	if err != nil {
		return DeviceSyncResponse{}, err
	}
	if response.status != http.StatusCreated && response.status != http.StatusOK {
		return DeviceSyncResponse{}, fmt.Errorf("operator client: device sync create returned HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return DeviceSyncResponse{}, err
	}
	var result DeviceSyncResponse
	if err := decodeStrictJSONDocument(response.body, "device sync create", &result.OperatorDeviceSyncResult); err != nil {
		return DeviceSyncResponse{}, err
	}
	replayed, err := responseReplayEvidenceFromHeader(response.header)
	if err != nil {
		return DeviceSyncResponse{}, err
	}
	if result.Replayed != replayed || (result.Replayed && response.status != http.StatusOK) ||
		(!result.Replayed && response.status != http.StatusCreated) {
		return DeviceSyncResponse{}, errors.New("operator client: device sync status and replay evidence disagree")
	}
	meta, err := deviceSyncResponseMetadata(response.header, result, machineID)
	if err != nil {
		return DeviceSyncResponse{}, err
	}
	result.Meta = meta
	if err := validateDeviceSyncResult(result, machineID, body); err != nil {
		return DeviceSyncResponse{}, err
	}
	return result, nil
}

func deviceSyncResponseMetadata(header http.Header, result DeviceSyncResponse, machineID string) (ResponseMetadata, error) {
	locations := header.Values("Location")
	wantLocation := "/v1/operator/jobs/" + result.JobID
	if len(locations) != 1 || locations[0] != wantLocation {
		return ResponseMetadata{}, errors.New("operator client: device sync Location does not identify returned job")
	}
	etags := header.Values("ETag")
	wantETag := `"device-sync-revision-` + strconv.FormatInt(int64(result.Revision), 10) + `"`
	if len(etags) != 1 || etags[0] != wantETag {
		return ResponseMetadata{}, errors.New("operator client: device sync ETag does not match returned revision")
	}
	if result.MachineID != machineID {
		return ResponseMetadata{}, errors.New("operator client: device sync response machine identity changed")
	}
	return ResponseMetadata{ETag: wantETag, ETagRevision: int64(result.Revision), IdempotencyReplayed: result.Replayed}, nil
}

func validateDeviceSyncPreview(result DeviceSyncPreviewResponse, machineID string, timeout int) error {
	if result.MachineID != machineID || strings.TrimSpace(result.DisplayName) == "" || result.LifecycleRevision < 0 ||
		result.PreviewedAt.IsZero() || !result.PreviewedAt.Equal(result.PreviewedAt.UTC().Truncate(time.Second)) ||
		result.ExecutionTimeoutSeconds != timeout || !validSHA256Digest(result.PreviewDigest) {
		return errors.New("operator client: invalid device sync preview identity, clock, timeout or digest")
	}
	return validateDeviceSyncImpact(result.OperatorDeviceSyncImpact)
}

func validateDeviceSyncResult(result DeviceSyncResponse, machineID string, request DeviceSyncRequest) error {
	if result.MachineID != machineID || result.DisplayName != request.ConfirmDisplayName ||
		result.DesiredID == "" || result.JobID == "" || result.Revision <= 0 ||
		result.Revision != result.PlannedRevision || result.LifecycleRevision < 0 ||
		result.CreatedAt.IsZero() || !result.CreatedAt.Equal(result.CreatedAt.UTC().Truncate(time.Second)) ||
		result.ExecutionTimeoutSeconds != request.ExecutionTimeoutSeconds || result.PreviewDigest != request.PreviewDigest ||
		result.DeviceSyncV1 == nil || !*result.DeviceSyncV1 || result.JobsEnabled == nil || !*result.JobsEnabled ||
		result.ActiveJobCount != 0 || len(result.Blockers) != 0 {
		return errors.New("operator client: invalid device sync creation receipt")
	}
	return validateDeviceSyncImpact(result.OperatorDeviceSyncImpact)
}

// validateDeviceSyncImpact checks the fixed half of the protocol and that the
// blockers say exactly what the reported machine state implies.
func validateDeviceSyncImpact(impact store.OperatorDeviceSyncImpact) error {
	wantSpecDigest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(model.DeviceSyncSpecJSON)))
	if impact.Kind != model.DeviceSyncJobKind || impact.ResourceKind != model.DeviceSyncResourceKind ||
		impact.ResourceID != model.DeviceSyncResourceID || impact.SpecDigest != wantSpecDigest ||
		impact.ChangesMachineConfiguration || !impact.CreatesDesiredState || !impact.CreatesJob ||
		!impact.DeliveryRequiresJobsEnabled || impact.ActiveJobCount < 0 || impact.CurrentResourceRevision < 0 ||
		impact.PlannedRevision != impact.CurrentResourceRevision+1 || impact.Blockers == nil {
		return errors.New("operator client: device sync impact violates the fixed protocol contract")
	}
	seen := map[store.OperatorDeviceSyncBlocker]bool{}
	for _, blocker := range impact.Blockers {
		switch blocker {
		case store.OperatorDeviceSyncBlockerRetired, store.OperatorDeviceSyncBlockerCapabilityUnconfirmed,
			store.OperatorDeviceSyncBlockerExecutionUnknown, store.OperatorDeviceSyncBlockerExecutionDisabled,
			store.OperatorDeviceSyncBlockerNonterminalJob:
		default:
			return errors.New("operator client: device sync preview contains an unknown blocker")
		}
		if seen[blocker] {
			return errors.New("operator client: device sync preview contains a duplicate blocker")
		}
		seen[blocker] = true
	}
	capable := impact.DeviceSyncV1 != nil && *impact.DeviceSyncV1
	if seen[store.OperatorDeviceSyncBlockerCapabilityUnconfirmed] == capable ||
		seen[store.OperatorDeviceSyncBlockerNonterminalJob] != (impact.ActiveJobCount > 0) ||
		seen[store.OperatorDeviceSyncBlockerExecutionUnknown] != (impact.JobsEnabled == nil) ||
		seen[store.OperatorDeviceSyncBlockerExecutionDisabled] != (impact.JobsEnabled != nil && !*impact.JobsEnabled) {
		return errors.New("operator client: device sync blockers do not match machine state")
	}
	if (impact.LatestCheckinSentAt == nil) != (impact.LatestCheckinReceivedAt == nil) ||
		(impact.LatestCheckinSentAt == nil && (impact.JobsEnabled != nil || impact.DeviceSyncV1 != nil)) {
		return errors.New("operator client: device sync check-in evidence is inconsistent")
	}
	return nil
}
