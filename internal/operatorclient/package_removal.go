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

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Removing AI-Intune's copy of an app from one device or one channel. The
// Hub decides every device; the client checks that the answer is about the
// request it sent before anything is shown.

type PackageRemovalPreview = store.OperatorPackageRemovalPreview

type PackageRemovalResult = store.OperatorPackageRemovalResult

// PackageRemovalRequest confirms one preview.
type PackageRemovalRequest struct {
	ScopeType     string `json:"scope_type"`
	ScopeID       string `json:"scope_id"`
	PreviewDigest string `json:"preview_digest"`
	Reason        string `json:"reason"`
}

var packageRemovalOutcomes = map[store.PackageRemovalOutcome]bool{
	store.PackageRemovalRemove: true, store.PackageRemovalAlreadyAbsent: true, store.PackageRemovalRefused: true,
}

func packageRemovalPath(packageID, suffix string) (string, error) {
	if strings.TrimSpace(packageID) == "" || strings.Contains(packageID, "/") || packageID == "." || packageID == ".." {
		return "", errors.New("operator client: package ID cannot be empty, a dot segment, or contain slashes")
	}
	return "/v1/operator/packages/" + url.PathEscape(packageID) + suffix, nil
}

func validPackageRemovalScope(scopeType, scopeID string) bool {
	return (scopeType == "machine" || scopeType == "channel") && strings.TrimSpace(scopeID) != ""
}

// PreviewPackageRemoval asks the Hub what removing packageID would do on each
// device in the scope. It changes nothing.
func (c *Client) PreviewPackageRemoval(ctx context.Context, packageID, scopeType, scopeID string) (PackageRemovalPreview, error) {
	var out PackageRemovalPreview
	if !validPackageRemovalScope(scopeType, scopeID) {
		return out, errors.New("operator client: package removal scope must be a machine or a channel, with its ID")
	}
	path, err := packageRemovalPath(packageID, "/removal-preview")
	if err != nil {
		return out, err
	}
	raw, err := json.Marshal(struct {
		ScopeType string `json:"scope_type"`
		ScopeID   string `json:"scope_id"`
	}{scopeType, scopeID})
	if err != nil {
		return out, fmt.Errorf("operator client: encode package removal preview: %w", err)
	}
	req, err := c.newOperatorRequest(ctx, http.MethodPost, path, bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := c.doRaw(req)
	if err != nil {
		return out, err
	}
	if response.status != http.StatusOK {
		return out, fmt.Errorf("operator client: package removal preview returned unexpected success status HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "package removal preview", &out); err != nil {
		return out, err
	}
	if err := validatePackageRemovalPreview(out, packageID, scopeType, scopeID); err != nil {
		return PackageRemovalPreview{}, err
	}
	return out, nil
}

func validatePackageRemovalPreview(p PackageRemovalPreview, packageID, scopeType, scopeID string) error {
	if p.PackageID != packageID || p.ScopeType != scopeType || p.ScopeID != scopeID ||
		strings.TrimSpace(p.PackageTitle) == "" {
		return errors.New("operator client: package removal preview does not name this package and scope")
	}
	if p.PreviewedAt.IsZero() || p.PreviewedAt.Location() != time.UTC || !validSHA256Digest(p.PreviewDigest) {
		return errors.New("operator client: package removal preview has no time or digest")
	}
	counts := map[store.PackageRemovalOutcome]int{}
	for _, d := range p.Devices {
		if strings.TrimSpace(d.MachineID) == "" || !packageRemovalOutcomes[d.Outcome] ||
			(d.Outcome == store.PackageRemovalRefused) == (d.Refusal == "") || strings.TrimSpace(d.Detail) == "" {
			return errors.New("operator client: package removal preview has a device with no outcome or reason")
		}
		if err := validateMachineClientText("package removal display_name", d.DisplayName, 256); err != nil {
			return err
		}
		counts[d.Outcome]++
	}
	if counts[store.PackageRemovalRemove] != p.Removing || counts[store.PackageRemovalAlreadyAbsent] != p.AlreadyAbsent ||
		counts[store.PackageRemovalRefused] != p.Refused {
		return errors.New("operator client: package removal preview counts do not match its devices")
	}
	return nil
}

// RemovePackage confirms a preview. Each device that has AI-Intune's copy
// gets a removal job; the result lists the devices the Hub changed.
func (c *Client) RemovePackage(ctx context.Context, packageID, idempotencyKey string, body PackageRemovalRequest) (PackageRemovalResult, error) {
	var out PackageRemovalResult
	if !validPackageRemovalScope(body.ScopeType, body.ScopeID) || !validSHA256Digest(body.PreviewDigest) ||
		!validAgentCredentialReason(body.Reason) {
		return out, errors.New("operator client: package removal request is incomplete or invalid")
	}
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 200 {
		return out, errors.New("operator client: Idempotency-Key is required and must be at most 200 bytes")
	}
	path, err := packageRemovalPath(packageID, "/removals")
	if err != nil {
		return out, err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return out, fmt.Errorf("operator client: encode package removal: %w", err)
	}
	req, err := c.newOperatorRequest(ctx, http.MethodPost, path, bytes.NewReader(raw))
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
		return out, fmt.Errorf("operator client: package removal returned unexpected success status HTTP %d", response.status)
	}
	if err := validateJSONNoStoreResponse(response.header); err != nil {
		return out, err
	}
	replayed, err := responseReplayEvidenceFromHeader(response.header)
	if err != nil {
		return out, err
	}
	if err := decodeStrictJSONDocument(response.body, "package removal", &out); err != nil {
		return out, err
	}
	if out.PackageID != packageID || out.ScopeType != body.ScopeType || out.ScopeID != body.ScopeID ||
		out.PreviewDigest != body.PreviewDigest || out.AppliedAt.IsZero() || out.AppliedAt.Location() != time.UTC ||
		out.Replayed != replayed || (response.status == http.StatusCreated) == replayed || len(out.Devices) == 0 {
		return PackageRemovalResult{}, errors.New("operator client: package removal result does not match the request")
	}
	for _, d := range out.Devices {
		if strings.TrimSpace(d.MachineID) == "" || (d.Outcome != store.PackageRemovalRemove && d.Outcome != store.PackageRemovalAlreadyAbsent) ||
			(d.Outcome == store.PackageRemovalRemove) == (d.JobID == "") {
			return PackageRemovalResult{}, errors.New("operator client: package removal result has a device with no job or outcome")
		}
	}
	return out, nil
}
