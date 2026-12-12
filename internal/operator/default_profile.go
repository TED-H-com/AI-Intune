package operator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// DefaultProfileSetID names the Default AI CLIs profile set. Each operating
// system gets its own machine profile, DefaultProfileSetID + "-" + OS.
const (
	DefaultProfileSetID                = "default-ai-clis"
	DefaultProfilePreviewSchemaVersion = 1
)

var ErrInvalidDefaultProfileRequest = errors.New("operator: invalid default profile request")

// defaultProfilePackageIDs is the Default AI CLIs set, in the order missing
// packages are named. None of these standard manifests depends on another
// package, so the profile pins exactly these packages.
var defaultProfilePackageIDs = []string{"claude-code", "codex", "grok", "antigravity", "bat-server"}

var defaultProfileOSes = []string{"linux", "darwin", "windows"}

type DefaultProfilePackage struct {
	Manifest         appcatalog.Manifest `json:"manifest"`
	ManifestDigest   string              `json:"manifest_digest"`
	AlreadyPublished bool                `json:"already_published"`
}

type DefaultProfile struct {
	OS               string                    `json:"os"`
	Profile          appcatalog.MachineProfile `json:"profile"`
	ProfileDigest    string                    `json:"profile_digest"`
	AlreadyPublished bool                      `json:"already_published"`
}

type DefaultProfilePreviewResult struct {
	SchemaVersion   int                     `json:"schema_version"`
	ProfileSet      string                  `json:"profile_set"`
	Packages        []DefaultProfilePackage `json:"packages"`
	MissingPackages []string                `json:"missing_packages"`
	Profiles        []DefaultProfile        `json:"profiles"`
	PreviewedAt     time.Time               `json:"previewed_at"`
	PreviewDigest   string                  `json:"preview_digest"`
}

type DefaultProfileApplyRequest struct {
	ConfirmProfileSet string `json:"-"`
	PreviewDigest     string `json:"-"`
	Reason            string `json:"reason"`
	IdempotencyKey    string `json:"-"`
	Actor             Actor  `json:"-"`
}

type DefaultProfileApplyResult struct {
	ProfileSet string                         `json:"profile_set"`
	Packages   []CatalogManifestPublishResult `json:"packages"`
	Profiles   []MachineProfilePublishResult  `json:"profiles"`
	Replayed   bool                           `json:"replayed"`
}

// PreviewDefaultProfiles builds the Default AI CLIs profiles from the newest
// Store artifact of each package. Every artifact is fully verified, exactly as
// the single-package standard preview does.
func (s *Service) PreviewDefaultProfiles(ctx context.Context) (DefaultProfilePreviewResult, error) {
	if s == nil || s.store == nil || ctx == nil {
		return DefaultProfilePreviewResult{}, ErrInvalidDefaultProfileRequest
	}
	return s.defaultProfilePlan(ctx, true)
}

// ApplyDefaultProfiles publishes the reviewed preview. Each package manifest
// and each profile goes through its own reviewed publish with an idempotency
// key derived from the request key, so a retry converges and a replay writes
// no new audit rows.
func (s *Service) ApplyDefaultProfiles(ctx context.Context,
	request DefaultProfileApplyRequest,
) (DefaultProfileApplyResult, error) {
	if s == nil || s.store == nil || ctx == nil {
		return DefaultProfileApplyResult{}, ErrInvalidDefaultProfileRequest
	}
	if strings.TrimSpace(request.IdempotencyKey) == "" || len(request.IdempotencyKey) > 200 {
		return DefaultProfileApplyResult{}, s.rejectDefaultProfiles(request, store.OperatorCodeIdempotencyKeyRequired)
	}
	reason, err := boundedtext.Reason(request.Reason)
	if err != nil {
		return DefaultProfileApplyResult{}, s.rejectDefaultProfiles(request, store.OperatorCodeReasonRequired)
	}
	request.Reason = reason
	if request.ConfirmProfileSet != DefaultProfileSetID {
		return DefaultProfileApplyResult{}, s.rejectDefaultProfiles(request, store.OperatorCodeMachineProfileConfirmationMismatch)
	}
	// Each publish below hashes and checks its artifact again, so the stale
	// check only needs the cheap catalog scan.
	plan, err := s.defaultProfilePlan(ctx, false)
	if err != nil {
		var rejection *store.OperatorRequestError
		if errors.As(err, &rejection) {
			return DefaultProfileApplyResult{}, s.rejectDefaultProfiles(request, rejection.Code)
		}
		return DefaultProfileApplyResult{}, err
	}
	if len(plan.MissingPackages) != 0 {
		return DefaultProfileApplyResult{}, s.rejectDefaultProfiles(request, store.OperatorCodeCatalogArtifactUnavailable)
	}
	if request.PreviewDigest != plan.PreviewDigest {
		return DefaultProfileApplyResult{}, s.rejectDefaultProfiles(request, store.OperatorCodeMachineProfilePreviewStale)
	}

	result := DefaultProfileApplyResult{ProfileSet: DefaultProfileSetID, Replayed: true}
	for _, item := range plan.Packages {
		manifest := item.Manifest
		published, err := s.PublishStandardCatalogManifest(ctx, CatalogManifestPublishRequest{
			Manifest: manifest, ConfirmPackageID: manifest.ID, ConfirmVersion: manifest.Version,
			PreviewDigest: standardCatalogPreviewDigest(manifest), Reason: request.Reason,
			IdempotencyKey: defaultProfileStepKey(request.IdempotencyKey, "manifest:"+manifest.ID+"@"+manifest.Version),
			Actor:          request.Actor,
		})
		if err != nil {
			return DefaultProfileApplyResult{}, err
		}
		result.Packages = append(result.Packages, published)
		result.Replayed = result.Replayed && published.Replayed
	}
	for _, item := range plan.Profiles {
		profile := item.Profile
		published, err := s.PublishReviewedMachineProfile(ctx, MachineProfilePublishRequest{
			Profile: profile, ConfirmProfileID: profile.ID, ConfirmRevision: profile.Revision,
			PreviewDigest: machineProfilePreviewDigest(profile), Reason: request.Reason,
			IdempotencyKey: defaultProfileStepKey(request.IdempotencyKey, "profile:"+machineProfileSubject(profile)),
			Actor:          request.Actor,
		})
		if err != nil {
			return DefaultProfileApplyResult{}, err
		}
		result.Profiles = append(result.Profiles, published)
		result.Replayed = result.Replayed && published.Replayed
	}
	return result, nil
}

// DefaultProfileApplySemanticDigest gives non-HTTP adapters the same
// body-conflict semantics as the JSON route.
func DefaultProfileApplySemanticDigest(request DefaultProfileApplyRequest) string {
	raw, _ := json.Marshal(struct {
		ConfirmProfileSet string `json:"confirm_profile_set"`
		PreviewDigest     string `json:"preview_digest"`
		Reason            string `json:"reason"`
	}{request.ConfirmProfileSet, request.PreviewDigest, request.Reason})
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *Service) defaultProfilePlan(ctx context.Context, verify bool) (DefaultProfilePreviewResult, error) {
	result := DefaultProfilePreviewResult{
		SchemaVersion: DefaultProfilePreviewSchemaVersion, ProfileSet: DefaultProfileSetID,
		Packages: []DefaultProfilePackage{}, MissingPackages: []string{}, Profiles: []DefaultProfile{},
		PreviewedAt: time.Now().UTC().Truncate(time.Second),
	}
	selected, err := s.newestDefaultProfileArtifacts()
	if err != nil {
		return DefaultProfilePreviewResult{}, err
	}
	for _, id := range defaultProfilePackageIDs {
		record, ok := selected[id]
		if !ok {
			result.MissingPackages = append(result.MissingPackages, id)
			continue
		}
		item, err := s.defaultProfilePackage(ctx, record, verify)
		if err != nil {
			return DefaultProfilePreviewResult{}, err
		}
		result.Packages = append(result.Packages, item)
	}
	if len(result.MissingPackages) == 0 {
		result.Profiles, err = s.defaultProfilesFor(result.Packages)
		if err != nil {
			return DefaultProfilePreviewResult{}, err
		}
	}
	result.PreviewDigest = defaultProfilePreviewDigest(result)
	return result, nil
}

// newestDefaultProfileArtifacts picks, per package, the Store artifact with
// the highest numeric version. Two artifacts of one version prefer the one a
// published manifest already names, then the newest fetch.
func (s *Service) newestDefaultProfileArtifacts() (map[string]artifact.Sidecar, error) {
	selected := make(map[string]artifact.Sidecar, len(defaultProfilePackageIDs))
	if strings.TrimSpace(s.artifactsDir) == "" {
		return selected, nil
	}
	entries, err := artifact.ScanCatalog(s.artifactsDir)
	if err != nil {
		return nil, err
	}
	publishedSHA := func(record artifact.Sidecar) bool {
		existing, err := s.store.CatalogManifest(record.Name, record.Version)
		return err == nil && existing.Manifest.Artifact.SHA256 == record.SHA256
	}
	for _, entry := range entries {
		if entry.Status != artifact.CatalogAvailableUnverified || entry.Record == nil ||
			!slices.Contains(defaultProfilePackageIDs, entry.Record.Name) {
			continue
		}
		record := *entry.Record
		if _, ok := softwareVersionParts(record.Version); !ok {
			continue
		}
		current, ok := selected[record.Name]
		if !ok {
			selected[record.Name] = record
			continue
		}
		order, _ := compareSoftwareVersions(record.Version, current.Version)
		if order < 0 {
			continue
		}
		if order == 0 {
			recordPublished, currentPublished := publishedSHA(record), publishedSHA(current)
			switch {
			case recordPublished != currentPublished:
				if !recordPublished {
					continue
				}
			case !record.FetchedAt.Equal(current.FetchedAt):
				if record.FetchedAt.Before(current.FetchedAt) {
					continue
				}
			case record.SHA256 > current.SHA256:
				continue
			}
		}
		selected[record.Name] = record
	}
	return selected, nil
}

func (s *Service) defaultProfilePackage(ctx context.Context, record artifact.Sidecar,
	verify bool,
) (DefaultProfilePackage, error) {
	if verify {
		preview, err := s.PreviewStandardCatalogManifest(ctx, StandardCatalogManifestPreviewRequest{ArtifactSHA256: record.SHA256})
		if err != nil {
			return DefaultProfilePackage{}, err
		}
		return DefaultProfilePackage{
			Manifest: preview.Manifest, ManifestDigest: preview.ManifestDigest, AlreadyPublished: preview.AlreadyPublished,
		}, nil
	}
	manifest, err := s.standardManifestFromRecord(record, "")
	if err != nil {
		return DefaultProfilePackage{}, err
	}
	return DefaultProfilePackage{Manifest: manifest, ManifestDigest: standardManifestDigest(manifest)}, nil
}

func (s *Service) defaultProfilesFor(packages []DefaultProfilePackage) ([]DefaultProfile, error) {
	records, err := s.store.MachineProfiles()
	if err != nil {
		return nil, err
	}
	latest := make(map[string]appcatalog.MachineProfile)
	for _, record := range records {
		if current, ok := latest[record.Profile.ID]; !ok || record.Profile.Revision > current.Revision {
			latest[record.Profile.ID] = record.Profile
		}
	}
	profiles := make([]DefaultProfile, 0, len(defaultProfileOSes))
	for _, osName := range defaultProfileOSes {
		refs := make([]appcatalog.PackageRef, 0, len(packages))
		for _, item := range packages {
			if defaultProfileRunsOn(item.Manifest, osName) {
				refs = append(refs, appcatalog.PackageRef{PackageID: item.Manifest.ID, Version: item.Manifest.Version})
			}
		}
		if len(refs) == 0 {
			continue
		}
		sort.Slice(refs, func(i, j int) bool { return refs[i].PackageID < refs[j].PackageID })
		profile := appcatalog.MachineProfile{
			SchemaVersion: appcatalog.SchemaVersion, ID: DefaultProfileSetID + "-" + osName, Revision: 1, Packages: refs,
		}
		plan := DefaultProfile{OS: osName}
		if previous, ok := latest[profile.ID]; ok {
			profile.Revision = previous.Revision + 1
			if slices.Equal(previous.Packages, refs) {
				profile.Revision, plan.AlreadyPublished = previous.Revision, true
			}
		}
		raw, _ := json.Marshal(profile)
		canonical, err := appcatalog.ParseProfile(raw)
		if err != nil {
			return nil, err
		}
		plan.Profile, plan.ProfileDigest = canonical, machineProfileContentDigest(canonical)
		profiles = append(profiles, plan)
	}
	return profiles, nil
}

// defaultProfileRunsOn keeps a package in an OS profile only when both its
// standard manifest and its registered adapter support that OS.
func defaultProfileRunsOn(manifest appcatalog.Manifest, osName string) bool {
	contract, ok := agentadapter.Lookup(manifest.Adapter)
	if !ok {
		return false
	}
	supported := func(platforms []appcatalog.Platform) bool {
		return slices.ContainsFunc(platforms, func(platform appcatalog.Platform) bool { return platform.OS == osName })
	}
	return supported(contract.Platforms) && supported(manifest.Platforms)
}

// defaultProfilePreviewDigest binds content only. Published flags stay out,
// so the digest a reviewer saw still matches after a partial apply.
func defaultProfilePreviewDigest(result DefaultProfilePreviewResult) string {
	manifests := make([]string, 0, len(result.Packages))
	for _, item := range result.Packages {
		manifests = append(manifests, item.ManifestDigest)
	}
	profiles := make([]string, 0, len(result.Profiles))
	for _, item := range result.Profiles {
		profiles = append(profiles, item.ProfileDigest)
	}
	raw, _ := json.Marshal(struct {
		SchemaVersion   int      `json:"schema_version"`
		ProfileSet      string   `json:"profile_set"`
		ManifestDigests []string `json:"manifest_digests"`
		MissingPackages []string `json:"missing_packages"`
		ProfileDigests  []string `json:"profile_digests"`
	}{result.SchemaVersion, result.ProfileSet, manifests, result.MissingPackages, profiles})
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func defaultProfileStepKey(key, step string) string {
	sum := sha256.Sum256([]byte(key + "\x00" + step))
	return DefaultProfileSetID + ":" + hex.EncodeToString(sum[:])
}

func (s *Service) rejectDefaultProfiles(request DefaultProfileApplyRequest, code string) error {
	entry := auditFromActor(request.Actor)
	entry.Action, entry.Subject, entry.OK = store.AuditMachineProfile, DefaultProfileSetID, false
	if reason, err := boundedtext.Reason(request.Reason); err == nil {
		entry.Reason = reason
	}
	if len(request.IdempotencyKey) <= 200 {
		entry.IdempotencyKey = request.IdempotencyKey
	}
	entry.RequestDigest = DefaultProfileApplySemanticDigest(request)
	entry.Detail = "default profile rejected code=" + code
	if err := s.store.RecordAudit(entry); err != nil {
		log.Printf("operator default profile audit write failed: %v", err)
	}
	return &store.OperatorRequestError{Code: code, Detail: code, Audited: true}
}
