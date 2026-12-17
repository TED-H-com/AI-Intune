package operator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/artifact"
	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

var ErrInvalidMachineProfileAssignment = errors.New("operator: invalid machine profile assignment")

type MachineProfileAssignmentPreviewRequest struct {
	MachineID       string `json:"machine_id"`
	ProfileID       string `json:"profile_id"`
	ProfileRevision int64  `json:"profile_revision"`
}

type MachineProfileAssignmentPreviewResult = store.OperatorMachineProfileAssignmentPreviewResult

type MachineProfileAssignmentRequest struct {
	MachineID          string `json:"machine_id"`
	ProfileID          string `json:"profile_id"`
	ProfileRevision    int64  `json:"profile_revision"`
	ConfirmDisplayName string `json:"confirm_display_name"`
	PreviewDigest      string `json:"preview_digest"`
	Reason             string `json:"reason"`
	IdempotencyKey     string `json:"-"`
	Actor              Actor  `json:"-"`
}

type MachineProfileAssignmentResult = store.OperatorMachineProfileAssignmentResult

func (s *Service) PreviewMachineProfileAssignment(ctx context.Context,
	request MachineProfileAssignmentPreviewRequest,
) (MachineProfileAssignmentPreviewResult, error) {
	if s == nil || s.store == nil || ctx == nil {
		return MachineProfileAssignmentPreviewResult{}, ErrInvalidMachineProfileAssignment
	}
	prepared, err := s.prepareMachineProfileAssignment(ctx, request.MachineID,
		request.ProfileID, request.ProfileRevision)
	if err != nil {
		return MachineProfileAssignmentPreviewResult{}, err
	}
	return s.store.PreviewOperatorMachineProfileAssignment(request.MachineID,
		request.ProfileID, request.ProfileRevision, prepared)
}

func (s *Service) AssignMachineProfile(ctx context.Context,
	request MachineProfileAssignmentRequest,
) (MachineProfileAssignmentResult, error) {
	if s == nil || s.store == nil || ctx == nil {
		return MachineProfileAssignmentResult{}, ErrInvalidMachineProfileAssignment
	}
	digest := MachineProfileAssignmentSemanticDigest(request)
	assignedBy, _ := deploymentCreatedBy(request.Actor)
	audit := auditFromActor(request.Actor)
	audit.Reason, audit.IdempotencyKey, audit.RequestDigest = request.Reason, request.IdempotencyKey, digest
	result, err := s.store.ApplyOperatorMachineProfileAssignment(store.OperatorMachineProfileAssignmentRequest{
		MachineID: request.MachineID, ProfileID: request.ProfileID, ProfileRevision: request.ProfileRevision,
		ConfirmDisplayName: request.ConfirmDisplayName, PreviewDigest: request.PreviewDigest,
		Reason: request.Reason, IdempotencyKey: request.IdempotencyKey, RequestDigest: digest,
		AssignedBy: assignedBy, Audit: audit,
	}, func() (store.OperatorMachineProfileAssignmentPrepared, error) {
		return s.prepareMachineProfileAssignment(ctx, request.MachineID, request.ProfileID, request.ProfileRevision)
	})
	if err != nil {
		s.recordMachineProfileAssignmentFallback(request, digest, result.Audited, err)
	}
	return result, err
}

func (s *Service) prepareMachineProfileAssignment(ctx context.Context, machineID, profileID string,
	profileRevision int64,
) (store.OperatorMachineProfileAssignmentPrepared, error) {
	osDisplay, unameArch, err := s.store.MachinePlatformIdentity(machineID)
	if errors.Is(err, store.ErrNotFound) {
		return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeMachineNotFound)
	}
	if err != nil {
		return store.OperatorMachineProfileAssignmentPrepared{}, err
	}
	target, err := catalogPlatformFromMachine(store.Machine{OS: osDisplay, Arch: unameArch})
	if err != nil {
		var resolutionErr *appcatalog.ResolutionError
		if errors.As(err, &resolutionErr) && resolutionErr.Code == appcatalog.CodeUnsupportedPlatform {
			return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeMachinePlatformUnsupported)
		}
		return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeMachinePlatformUnknown)
	}
	if !agentadapter.HasExecutorForPlatform(target) {
		return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeMachinePlatformUnsupported)
	}
	profile, err := s.store.MachineProfile(profileID, profileRevision)
	if errors.Is(err, store.ErrNotFound) {
		return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeMachineProfileNotFound)
	}
	if err != nil {
		return store.OperatorMachineProfileAssignmentPrepared{}, err
	}
	plan, err := s.store.ResolveMachineProfile(profileID, profileRevision, target)
	if err != nil {
		return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeMachineProfileUnresolvable)
	}
	if err := s.verifyMachineProfilePlan(ctx, plan, store.ProfileAssignmentRejection); err != nil {
		return store.OperatorMachineProfileAssignmentPrepared{}, err
	}
	if target.OS == "darwin" && planInstallsOpenClaw(plan.Packages) {
		// The Store holds a Mac's OpenClaw job until its Agent says it runs
		// OpenClaw as a LaunchAgent; say so now rather than create a job
		// that waits without a reason.
		ready, err := s.store.OpenClawLaunchdReady(machineID)
		if err != nil {
			return store.OperatorMachineProfileAssignmentPrepared{}, err
		}
		if !ready {
			return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeOpenClawLaunchdUnconfirmed)
		}
	}
	records, err := s.store.CatalogManifests()
	if err != nil {
		return store.OperatorMachineProfileAssignmentPrepared{}, err
	}
	manifestDigests := make(map[string]string, len(records))
	for _, record := range records {
		manifestDigests[assignmentPackageIdentity(record.Manifest.ID, record.Manifest.Version)] = record.Digest
	}
	prepared := store.OperatorMachineProfileAssignmentPrepared{
		ProfileDigest: profile.Digest,
		Target:        target,
		Packages:      make([]store.OperatorMachineProfileAssignmentPreparedPackage, 0, len(plan.Packages)),
	}
	for _, planned := range plan.Packages {
		manifest := planned.Manifest
		contract, ok := agentadapter.Lookup(manifest.Adapter)
		if !ok || !agentadapter.SupportsManifest(manifest) {
			return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogAdapterUnsupported)
		}
		candidate := store.OperatorMachineProfileAssignmentPreparedPackage{
			PackageID: manifest.ID, PackageVersion: manifest.Version,
			ManifestDigest: manifestDigests[assignmentPackageIdentity(manifest.ID, manifest.Version)],
			ResourceKind:   contract.ExecutorKind, ResourceID: manifest.ID,
			ArtifactDigest:   "sha256:" + manifest.Artifact.SHA256,
			ExecutionTimeout: store.OperatorMachineProfileAssignmentDefaultTimeout,
			Direct:           planned.Direct,
		}
		switch contract.ExecutorKind {
		case agentadapter.ExecutorKindOpenClaw:
			material, resolveErr := artifact.ResolveOpenClawMaterialContext(ctx, s.artifactsDir,
				manifest.Version, manifest.Artifact.SHA256)
			if resolveErr != nil {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactUnavailable)
			}
			if material.Artifact.Name != manifest.ID || material.Version != manifest.Version ||
				material.Artifact.Size != manifest.Artifact.Size || material.Digest != candidate.ArtifactDigest {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactMismatch)
			}
			candidate.Spec = material.Spec
		case agentadapter.ExecutorKindNodeRuntime:
			material, resolveErr := artifact.ResolveNodeRuntimeMaterialContext(ctx, s.artifactsDir,
				manifest.Version, manifest.Artifact.SHA256, target.OS, target.Arch)
			if resolveErr != nil {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactUnavailable)
			}
			if material.Artifact.Name != manifest.ID || material.Version != manifest.Version ||
				material.Artifact.Size != manifest.Artifact.Size || material.Digest != candidate.ArtifactDigest ||
				material.TargetOS != target.OS || material.TargetArch != target.Arch {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactMismatch)
			}
			candidate.Spec = material.Spec
		case agentadapter.ExecutorKindCodex:
			material, resolveErr := artifact.ResolveCodexMaterialContext(ctx, s.artifactsDir,
				manifest.Version, manifest.Artifact.SHA256, target.OS, target.Arch)
			if resolveErr != nil {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactUnavailable)
			}
			if material.Artifact.Name != manifest.ID || material.Version != manifest.Version ||
				material.Artifact.Size != manifest.Artifact.Size || material.Digest != candidate.ArtifactDigest ||
				material.TargetOS != target.OS || material.TargetArch != target.Arch {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactMismatch)
			}
			candidate.Spec = material.Spec
		case agentadapter.ExecutorKindGrok:
			material, resolveErr := artifact.ResolveGrokMaterialContext(ctx, s.artifactsDir,
				manifest.Version, manifest.Artifact.SHA256, target.OS, target.Arch)
			if resolveErr != nil {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactUnavailable)
			}
			if material.Artifact.Name != manifest.ID || material.Version != manifest.Version ||
				material.Artifact.Size != manifest.Artifact.Size || material.Digest != candidate.ArtifactDigest ||
				material.TargetOS != target.OS || material.TargetArch != target.Arch {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactMismatch)
			}
			candidate.Spec = material.Spec
		case agentadapter.ExecutorKindAntigravity:
			material, resolveErr := artifact.ResolveAntigravityMaterialContext(ctx, s.artifactsDir,
				manifest.Version, manifest.Artifact.SHA256, target.OS, target.Arch)
			if resolveErr != nil {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactUnavailable)
			}
			if material.Artifact.Name != manifest.ID || material.Version != manifest.Version ||
				material.Artifact.Size != manifest.Artifact.Size || material.Digest != candidate.ArtifactDigest ||
				material.TargetOS != target.OS || material.TargetArch != target.Arch {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactMismatch)
			}
			candidate.Spec = material.Spec
		case agentadapter.ExecutorKindBATServer:
			material, resolveErr := artifact.ResolveBATServerMaterialContext(ctx, s.artifactsDir,
				manifest.Version, manifest.Artifact.SHA256, target.OS, target.Arch)
			if resolveErr != nil {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactUnavailable)
			}
			if material.Artifact.Name != manifest.ID || material.Version != manifest.Version ||
				material.Artifact.Size != manifest.Artifact.Size || material.Digest != candidate.ArtifactDigest ||
				material.TargetOS != target.OS || material.TargetArch != target.Arch ||
				material.BinarySHA256 == "" {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactMismatch)
			}
			candidate.Spec = material.Spec
		case agentadapter.ExecutorKindClaudeCode:
			material, resolveErr := artifact.ResolveClaudeCodeMaterialContext(ctx, s.artifactsDir,
				manifest.Version, manifest.Artifact.SHA256, target.OS, target.Arch)
			if resolveErr != nil {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactUnavailable)
			}
			if material.Artifact.Name != manifest.ID || material.Version != manifest.Version ||
				material.Artifact.Size != manifest.Artifact.Size || material.Digest != candidate.ArtifactDigest ||
				material.TargetOS != target.OS || material.TargetArch != target.Arch {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactMismatch)
			}
			candidate.Spec = material.Spec
		case agentadapter.ExecutorKindHermes:
			material, resolveErr := artifact.ResolveHermesMaterialContext(ctx, s.artifactsDir,
				manifest.Version, manifest.Artifact.SHA256, target.OS, target.Arch)
			if resolveErr != nil {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactUnavailable)
			}
			if material.Artifact.Name != manifest.ID || material.Version != manifest.Version ||
				material.Artifact.Size != manifest.Artifact.Size || material.Digest != candidate.ArtifactDigest ||
				material.TargetOS != target.OS || material.TargetArch != target.Arch {
				return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogArtifactMismatch)
			}
			candidate.Spec = material.Spec
		default:
			return store.OperatorMachineProfileAssignmentPrepared{}, store.ProfileAssignmentRejection(store.OperatorCodeCatalogAdapterUnsupported)
		}
		prepared.Packages = append(prepared.Packages, candidate)
	}
	return prepared, nil
}

// catalogPlatformFromMachine converts the probe's OS display name and uname -m
// into the catalog target vocabulary. Recognized macOS identities remain
// darwin targets, and recognized Windows identities remain windows targets,
// even when a selected profile has no matching packages.
func catalogPlatformFromMachine(machine store.Machine) (appcatalog.Platform, error) {
	return appcatalog.PlatformFromProbeIdentity(machine.OS, machine.Arch)
}

func assignmentPackageIdentity(packageID, version string) string { return packageID + "@" + version }

func MachineProfileAssignmentSemanticDigest(request MachineProfileAssignmentRequest) string {
	body := struct {
		MachineID          string `json:"machine_id"`
		ProfileID          string `json:"profile_id"`
		ProfileRevision    int64  `json:"profile_revision"`
		ConfirmDisplayName string `json:"confirm_display_name"`
		PreviewDigest      string `json:"preview_digest"`
		Reason             string `json:"reason"`
	}{request.MachineID, request.ProfileID, request.ProfileRevision, request.ConfirmDisplayName,
		request.PreviewDigest, request.Reason}
	raw, _ := json.Marshal(body)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *Service) recordMachineProfileAssignmentFallback(request MachineProfileAssignmentRequest,
	digest string, audited bool, err error,
) {
	var rejection *store.OperatorRequestError
	if audited || (errors.As(err, &rejection) && rejection.Audited) {
		return
	}
	entry := auditFromActor(request.Actor)
	entry.Action = store.AuditMachineProfileAssign
	entry.MachineID, entry.Subject = request.MachineID, request.MachineID
	if validDeploymentText(request.Reason, 500, false) {
		entry.Reason = request.Reason
	}
	entry.IdempotencyKey, entry.RequestDigest, entry.OK = request.IdempotencyKey, digest, false
	entry.Detail = "machine profile assignment verification failed"
	if auditErr := s.store.RecordAudit(entry); auditErr != nil {
		log.Printf("operator machine profile assignment audit write failed subject=%s: %v", entry.Subject, auditErr)
	}
}

func planInstallsOpenClaw(packages []appcatalog.PlannedPackage) bool {
	for _, planned := range packages {
		if contract, ok := agentadapter.Lookup(planned.Manifest.Adapter); ok && contract.ExecutorKind == agentadapter.ExecutorKindOpenClaw {
			return true
		}
	}
	return false
}
