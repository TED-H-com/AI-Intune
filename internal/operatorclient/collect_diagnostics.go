package operatorclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type CollectDiagnosticsPreviewRequest struct {
	ExecutionTimeoutSeconds int `json:"execution_timeout_seconds"`
}

// CollectDiagnosticsPreviewResponse is the Hub's answer to a collect diagnostics preview. It
// has the Store's shape, so a field the Hub adds fails the strict decode.
type CollectDiagnosticsPreviewResponse = store.OperatorCollectDiagnosticsPreviewResult

type CollectDiagnosticsRequest struct {
	ExecutionTimeoutSeconds int    `json:"execution_timeout_seconds"`
	ConfirmDisplayName      string `json:"confirm_display_name"`
	PreviewDigest           string `json:"preview_digest"`
	Reason                  string `json:"reason"`
}

type CollectDiagnosticsResponse struct {
	store.OperatorCollectDiagnosticsResult
	Meta ResponseMetadata `json:"-"`
}

func validCollectDiagnosticsTimeout(seconds int) bool {
	return seconds >= model.CollectDiagnosticsMinTimeoutSeconds && seconds <= model.CollectDiagnosticsMaxTimeoutSeconds
}

func (c *Client) PreviewCollectDiagnostics(ctx context.Context, machineID string,
	body CollectDiagnosticsPreviewRequest,
) (CollectDiagnosticsPreviewResponse, error) {
	if !validCollectDiagnosticsTimeout(body.ExecutionTimeoutSeconds) {
		return CollectDiagnosticsPreviewResponse{}, errors.New("operator client: collect diagnostics timeout is outside policy")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return CollectDiagnosticsPreviewResponse{}, fmt.Errorf("operator client: encode collect diagnostics preview: %w", err)
	}
	req, err := c.newMachineOperatorRequest(ctx, http.MethodPost, machineID, "/collect-diagnostics-preview", bytes.NewReader(raw))
	if err != nil {
		return CollectDiagnosticsPreviewResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := c.doRaw(req)
	if err != nil {
		return CollectDiagnosticsPreviewResponse{}, err
	}
	if response.status != http.StatusOK {
		return CollectDiagnosticsPreviewResponse{}, fmt.Errorf("operator client: collect diagnostics preview returned HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return CollectDiagnosticsPreviewResponse{}, err
	}
	if replayed, err := responseReplayEvidenceFromHeader(response.header); err != nil {
		return CollectDiagnosticsPreviewResponse{}, err
	} else if replayed {
		return CollectDiagnosticsPreviewResponse{}, errors.New("operator client: collect diagnostics preview cannot be an idempotency replay")
	}
	var result CollectDiagnosticsPreviewResponse
	if err := decodeStrictJSONDocument(response.body, "collect diagnostics preview", &result); err != nil {
		return CollectDiagnosticsPreviewResponse{}, err
	}
	if err := validateCollectDiagnosticsPreview(result, machineID, body.ExecutionTimeoutSeconds); err != nil {
		return CollectDiagnosticsPreviewResponse{}, err
	}
	return result, nil
}

func (c *Client) CreateCollectDiagnostics(ctx context.Context, machineID, idempotencyKey string,
	body CollectDiagnosticsRequest,
) (CollectDiagnosticsResponse, error) {
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 200 ||
		!validCollectDiagnosticsTimeout(body.ExecutionTimeoutSeconds) ||
		strings.TrimSpace(body.ConfirmDisplayName) == "" || !validSHA256Digest(body.PreviewDigest) ||
		strings.TrimSpace(body.Reason) == "" {
		return CollectDiagnosticsResponse{}, errors.New("operator client: collect diagnostics apply request is incomplete or invalid")
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return CollectDiagnosticsResponse{}, fmt.Errorf("operator client: encode collect diagnostics apply: %w", err)
	}
	req, err := c.newMachineOperatorRequest(ctx, http.MethodPost, machineID, "/collect-diagnostics-jobs", bytes.NewReader(raw))
	if err != nil {
		return CollectDiagnosticsResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := c.doRaw(req)
	if err != nil {
		return CollectDiagnosticsResponse{}, err
	}
	if response.status != http.StatusCreated && response.status != http.StatusOK {
		return CollectDiagnosticsResponse{}, fmt.Errorf("operator client: collect diagnostics create returned HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return CollectDiagnosticsResponse{}, err
	}
	var result CollectDiagnosticsResponse
	if err := decodeStrictJSONDocument(response.body, "collect diagnostics create", &result.OperatorCollectDiagnosticsResult); err != nil {
		return CollectDiagnosticsResponse{}, err
	}
	replayed, err := responseReplayEvidenceFromHeader(response.header)
	if err != nil {
		return CollectDiagnosticsResponse{}, err
	}
	if result.Replayed != replayed || (result.Replayed && response.status != http.StatusOK) ||
		(!result.Replayed && response.status != http.StatusCreated) {
		return CollectDiagnosticsResponse{}, errors.New("operator client: collect diagnostics status and replay evidence disagree")
	}
	meta, err := collectDiagnosticsResponseMetadata(response.header, result, machineID)
	if err != nil {
		return CollectDiagnosticsResponse{}, err
	}
	result.Meta = meta
	if err := validateCollectDiagnosticsResult(result, machineID, body); err != nil {
		return CollectDiagnosticsResponse{}, err
	}
	return result, nil
}

func collectDiagnosticsResponseMetadata(header http.Header, result CollectDiagnosticsResponse, machineID string) (ResponseMetadata, error) {
	locations := header.Values("Location")
	wantLocation := "/v1/operator/jobs/" + result.JobID
	if len(locations) != 1 || locations[0] != wantLocation {
		return ResponseMetadata{}, errors.New("operator client: collect diagnostics Location does not identify returned job")
	}
	etags := header.Values("ETag")
	wantETag := `"collect-diagnostics-revision-` + strconv.FormatInt(int64(result.Revision), 10) + `"`
	if len(etags) != 1 || etags[0] != wantETag {
		return ResponseMetadata{}, errors.New("operator client: collect diagnostics ETag does not match returned revision")
	}
	if result.MachineID != machineID {
		return ResponseMetadata{}, errors.New("operator client: collect diagnostics response machine identity changed")
	}
	return ResponseMetadata{ETag: wantETag, ETagRevision: int64(result.Revision), IdempotencyReplayed: result.Replayed}, nil
}

func validateCollectDiagnosticsPreview(result CollectDiagnosticsPreviewResponse, machineID string, timeout int) error {
	if result.MachineID != machineID || strings.TrimSpace(result.DisplayName) == "" || result.LifecycleRevision < 0 ||
		result.PreviewedAt.IsZero() || !result.PreviewedAt.Equal(result.PreviewedAt.UTC().Truncate(time.Second)) ||
		result.ExecutionTimeoutSeconds != timeout || !validSHA256Digest(result.PreviewDigest) {
		return errors.New("operator client: invalid collect diagnostics preview identity, clock, timeout or digest")
	}
	return validateCollectDiagnosticsImpact(result.OperatorCollectDiagnosticsImpact)
}

func validateCollectDiagnosticsResult(result CollectDiagnosticsResponse, machineID string, request CollectDiagnosticsRequest) error {
	if result.MachineID != machineID || result.DisplayName != request.ConfirmDisplayName ||
		result.DesiredID == "" || result.JobID == "" || result.Revision <= 0 ||
		result.Revision != result.PlannedRevision || result.LifecycleRevision < 0 ||
		result.CreatedAt.IsZero() || !result.CreatedAt.Equal(result.CreatedAt.UTC().Truncate(time.Second)) ||
		result.ExecutionTimeoutSeconds != request.ExecutionTimeoutSeconds || result.PreviewDigest != request.PreviewDigest ||
		result.CollectDiagnosticsV1 == nil || !*result.CollectDiagnosticsV1 || result.JobsEnabled == nil || !*result.JobsEnabled ||
		result.ActiveJobCount != 0 || len(result.Blockers) != 0 {
		return errors.New("operator client: invalid collect diagnostics creation receipt")
	}
	return validateCollectDiagnosticsImpact(result.OperatorCollectDiagnosticsImpact)
}

// validateCollectDiagnosticsImpact checks the fixed half of the protocol and that the
// blockers say exactly what the reported machine state implies.
func validateCollectDiagnosticsImpact(impact store.OperatorCollectDiagnosticsImpact) error {
	wantSpecDigest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(model.CollectDiagnosticsSpecJSON)))
	if impact.Kind != model.CollectDiagnosticsJobKind || impact.ResourceKind != model.CollectDiagnosticsResourceKind ||
		impact.ResourceID != model.CollectDiagnosticsResourceID || impact.SpecDigest != wantSpecDigest ||
		impact.ChangesMachineConfiguration || !impact.CreatesDesiredState || !impact.CreatesJob ||
		!impact.DeliveryRequiresJobsEnabled || impact.ActiveJobCount < 0 || impact.CurrentResourceRevision < 0 ||
		impact.PlannedRevision != impact.CurrentResourceRevision+1 || impact.Blockers == nil {
		return errors.New("operator client: collect diagnostics impact violates the fixed protocol contract")
	}
	seen := map[store.OperatorCollectDiagnosticsBlocker]bool{}
	for _, blocker := range impact.Blockers {
		switch blocker {
		case store.OperatorCollectDiagnosticsBlockerRetired, store.OperatorCollectDiagnosticsBlockerCapabilityUnconfirmed,
			store.OperatorCollectDiagnosticsBlockerExecutionUnknown, store.OperatorCollectDiagnosticsBlockerExecutionDisabled,
			store.OperatorCollectDiagnosticsBlockerNonterminalJob:
		default:
			return errors.New("operator client: collect diagnostics preview contains an unknown blocker")
		}
		if seen[blocker] {
			return errors.New("operator client: collect diagnostics preview contains a duplicate blocker")
		}
		seen[blocker] = true
	}
	capable := impact.CollectDiagnosticsV1 != nil && *impact.CollectDiagnosticsV1
	if seen[store.OperatorCollectDiagnosticsBlockerCapabilityUnconfirmed] == capable ||
		seen[store.OperatorCollectDiagnosticsBlockerNonterminalJob] != (impact.ActiveJobCount > 0) ||
		seen[store.OperatorCollectDiagnosticsBlockerExecutionUnknown] != (impact.JobsEnabled == nil) ||
		seen[store.OperatorCollectDiagnosticsBlockerExecutionDisabled] != (impact.JobsEnabled != nil && !*impact.JobsEnabled) {
		return errors.New("operator client: collect diagnostics blockers do not match machine state")
	}
	if (impact.LatestCheckinSentAt == nil) != (impact.LatestCheckinReceivedAt == nil) ||
		(impact.LatestCheckinSentAt == nil && (impact.JobsEnabled != nil || impact.CollectDiagnosticsV1 != nil)) {
		return errors.New("operator client: collect diagnostics check-in evidence is inconsistent")
	}
	return nil
}

// JobDiagnostics reads the redacted bundle a collect diagnostics job sent.
// Until the Agent's bundle arrives the Hub reports received=false with no
// bundle; the client refuses any answer where those disagree.
func (c *Client) JobDiagnostics(ctx context.Context, jobID string) (operator.JobDiagnosticsResult, error) {
	if err := validateJobReadIdentifier("job_id", jobID, 256); err != nil ||
		strings.Contains(jobID, "/") || jobID == "." || jobID == ".." {
		return operator.JobDiagnosticsResult{}, errors.New(
			"operator client: job_id cannot be empty, contain control characters, dot segments, or slashes")
	}
	req, err := c.newOperatorRequest(ctx, http.MethodGet, "/v1/operator/jobs/"+url.PathEscape(jobID)+"/diagnostics", nil)
	if err != nil {
		return operator.JobDiagnosticsResult{}, err
	}
	response, err := c.doRaw(req)
	if err != nil {
		return operator.JobDiagnosticsResult{}, err
	}
	if response.status != http.StatusOK {
		return operator.JobDiagnosticsResult{}, fmt.Errorf(
			"operator client: job diagnostics returned unexpected success status HTTP %d", response.status)
	}
	if err := validateJobReadHeaders(response.header); err != nil {
		return operator.JobDiagnosticsResult{}, err
	}
	var result operator.JobDiagnosticsResult
	if err := decodeStrictJSONDocument(response.body, "job diagnostics", &result); err != nil {
		return operator.JobDiagnosticsResult{}, err
	}
	if err := validateJobDiagnostics(result, jobID); err != nil {
		return operator.JobDiagnosticsResult{}, err
	}
	return result, nil
}

func validateJobDiagnostics(result operator.JobDiagnosticsResult, jobID string) error {
	if result.JobID != jobID || strings.TrimSpace(result.MachineID) == "" ||
		strings.TrimSpace(result.DisplayName) == "" || strings.TrimSpace(result.State) == "" {
		return errors.New("operator client: job diagnostics identity is inconsistent")
	}
	if result.Received != (result.Bundle != nil) || result.Received != (result.ReceivedAt != nil) {
		return errors.New("operator client: job diagnostics receipt and bundle disagree")
	}
	if result.Bundle != nil {
		if err := result.Bundle.Validate(); err != nil {
			return fmt.Errorf("operator client: job diagnostics bundle is invalid: %w", err)
		}
		if result.ReceivedAt.IsZero() || result.ReceivedAt.Location() != time.UTC {
			return errors.New("operator client: job diagnostics received_at is not a UTC time")
		}
	}
	return nil
}
