package operator

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Removing AI-Intune's copy of an app from one device or one channel.
//
// The store decides everything: which devices can take the removal, what the
// preview digest binds, and which devices get a removal job. Every surface
// (the operator API, the console and the CLI) previews and applies through
// these two methods, so they cannot disagree about what a removal does.

// PackageRemovalPreview is what the operator confirms.
type PackageRemovalPreview = store.OperatorPackageRemovalPreview

// PackageRemovalResult is the receipt of one confirmed removal.
type PackageRemovalResult = store.OperatorPackageRemovalResult

// PackageRemovalDevice is one device in a removal preview.
type PackageRemovalDevice = store.PackageRemovalDevice

// PackageRemovalRequest is one confirmed removal. ScopeType is "machine" or
// "channel"; ScopeID is the machine ID or the channel name.
type PackageRemovalRequest struct {
	PackageID      string
	ScopeType      string
	ScopeID        string
	PreviewDigest  string
	Reason         string
	IdempotencyKey string
	Actor          Actor
}

// PreviewPackageRemoval reads what the removal would do on each device. It
// changes nothing.
func (s *Service) PreviewPackageRemoval(packageID, scopeType, scopeID string) (PackageRemovalPreview, error) {
	return s.store.PreviewPackageRemoval(packageID, scopeType, scopeID)
}

// RemovePackage records the confirmed removal and asks each device that has
// AI-Intune's copy to remove it. The removal is done only when the device's
// own later measurement no longer finds the copy.
func (s *Service) RemovePackage(req PackageRemovalRequest) (PackageRemovalResult, error) {
	digest := PackageRemovalSemanticDigest(req)
	result, err := s.store.ApplyPackageRemoval(store.OperatorPackageRemovalRequest{
		PackageID: req.PackageID, ScopeType: req.ScopeType, ScopeID: req.ScopeID,
		PreviewDigest: req.PreviewDigest, Reason: req.Reason,
		IdempotencyKey: req.IdempotencyKey, RequestDigest: digest, Audit: auditFromActor(req.Actor),
	})
	alreadyAudited := result.Audited
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) {
		alreadyAudited = rejection.Audited
	}
	if alreadyAudited {
		return result, err
	}
	// The store audits everything it decided inside its transaction. What is
	// left is a request it refused before reading anything.
	entry := auditFromActor(req.Actor)
	entry.Action = store.AuditPackageRemoval
	entry.Subject = req.PackageID + " on " + req.ScopeType + " " + req.ScopeID
	if req.ScopeType == "machine" {
		entry.MachineID = req.ScopeID
		if _, readErr := s.store.GetMachine(req.ScopeID); readErr != nil {
			entry.MachineID = ""
		}
	}
	entry.Reason, entry.IdempotencyKey, entry.RequestDigest, entry.OK = req.Reason, req.IdempotencyKey, digest, err == nil
	if err != nil {
		entry.Detail = err.Error()
	}
	if auditErr := s.store.RecordAudit(entry); auditErr != nil {
		log.Printf("operator package removal audit write failed package=%s scope=%s/%s: %v",
			req.PackageID, req.ScopeType, req.ScopeID, auditErr)
	}
	return result, err
}

// PackageRemovalSemanticDigest gives every adapter the same body-conflict
// semantics for one Idempotency-Key.
func PackageRemovalSemanticDigest(req PackageRemovalRequest) string {
	body := struct {
		PackageID     string `json:"package_id"`
		ScopeType     string `json:"scope_type"`
		ScopeID       string `json:"scope_id"`
		PreviewDigest string `json:"preview_digest"`
		Reason        string `json:"reason"`
	}{req.PackageID, req.ScopeType, req.ScopeID, req.PreviewDigest, req.Reason}
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}
