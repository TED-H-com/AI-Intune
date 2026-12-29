package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/requestbudget"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// artifactWebOperator is a narrow HTML adapter port. Production installs the
// same *operator.Service used by every other human-control adapter; the
// interface exists only so Web tests do not make requests to the public npm
// registry.
type artifactWebOperator interface {
	ListArtifacts(operator.ArtifactListRequest, time.Time) (operator.ArtifactListResult, error)
	ArtifactDetail(context.Context, string, time.Time) (operator.ArtifactDetailResult, error)
	PreviewArtifactFetch(context.Context, operator.ArtifactFetchPreviewRequest) (operator.ArtifactFetchPreviewResult, error)
	ApplyArtifactFetch(context.Context, operator.ArtifactFetchApplyRequest) (operator.ArtifactFetchApplyResult, error)
	ArtifactFetchOperation(string) (store.ArtifactFetchOperation, error)
	ArtifactFetchOperations(store.ArtifactFetchListRequest) (store.ArtifactFetchListResult, error)
}

type catalogWebOperator interface {
	ListCatalogManifests(operator.CatalogManifestListRequest, time.Time) (operator.CatalogManifestListResult, error)
	PreviewStandardCatalogManifest(context.Context, operator.StandardCatalogManifestPreviewRequest) (operator.StandardCatalogManifestPreviewResult, error)
	PublishStandardCatalogManifest(context.Context, operator.CatalogManifestPublishRequest) (operator.CatalogManifestPublishResult, error)
	PreviewMachineProfile(context.Context, operator.MachineProfilePreviewRequest) (operator.MachineProfilePreviewResult, error)
	PublishReviewedMachineProfile(context.Context, operator.MachineProfilePublishRequest) (operator.MachineProfilePublishResult, error)
	PreviewMachineProfileAssignment(context.Context, operator.MachineProfileAssignmentPreviewRequest) (operator.MachineProfileAssignmentPreviewResult, error)
	AssignMachineProfile(context.Context, operator.MachineProfileAssignmentRequest) (operator.MachineProfileAssignmentResult, error)
	PreviewDefaultProfiles(context.Context) (operator.DefaultProfilePreviewResult, error)
	ApplyDefaultProfiles(context.Context, operator.DefaultProfileApplyRequest) (operator.DefaultProfileApplyResult, error)
}

const artifactFetchWebFormMaxBytes int64 = 64 << 10

type appsSurfacePage struct {
	View              string
	NavItem           string
	Overview          *appsOverview
	OpenClaw          []appSurfaceMachine
	Artifacts         *operator.ArtifactListResult
	CatalogConfigured bool
	Operations        *artifactFetchOperationsView
	Store             *catalogStoreView
	Profiles          *catalogProfilesView
	Assignments       *catalogAssignmentsView
}

type appsOverview struct {
	ActiveMachines   int
	ObservedInstalls int
	ManagedReleases  int
	KnownVersions    int
}

// appSurfaceMachine is deliberately narrower than store.Machine and install
// facts. In particular, no executable or release-directory path reaches the
// template data graph. Version and NodeVersion are "" when the device has
// reported no usable value.
type appSurfaceMachine struct {
	MachineID   string
	DisplayName string
	Channel     string
	Version     string
	// VersionMissing is the catalog key shown when Version is empty, so a
	// machine that never reported or has no gateway does not read as an
	// unknown version.
	VersionMissing string
	NodeVersion    string
	ReleaseKnown   bool
	ManagedRelease bool
	SucceededJobID string
	SucceededJobAt *time.Time
}

type artifactDetailPage struct {
	Item        operator.ArtifactSummary
	EvaluatedAt time.Time
}

// artifactFetchOperationView is an explicit browser allowlist. The Store DTO
// is already safe for operator JSON, but HTML has an even smaller need: origin,
// upstream integrity, preview/identity digests, and free-form worker error
// detail never enter the template.
type artifactFetchOperationView struct {
	OperationID     string
	Name            string
	Version         string
	State           store.ArtifactFetchState
	Phase           store.ArtifactFetchPhase
	ProgressBytes   int64
	MaxBytes        int64
	Attempt         int64
	ResultSHA256    *string
	ResultSizeBytes *int64
	ErrorCode       *string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	StartedAt       *time.Time
	FinishedAt      *time.Time
}

type artifactFetchOperationsView struct {
	Items       []artifactFetchOperationView
	Total       int
	EvaluatedAt time.Time
}

type artifactFetchOperationPage struct {
	Item artifactFetchOperationView
}

// artifactFetchReviewPage carries only what the confirmation form needs. The
// two opaque replay-binding values are hidden form state and are never printed
// as operator-facing evidence.
type artifactFetchReviewPage struct {
	Name                        string
	Version                     string
	SourceKind                  string
	PolicyVersion               string
	EnginesNode                 *string
	MaxBytes                    int64
	AlreadyAvailableAndVerified bool
	ExistingArtifactSHA256      *string
	EnqueueAllowed              bool
	Blockers                    []string
	Reason                      string
	PreviewDigest               string
	IdempotencyKey              string
	CapabilityAllowed           bool
}

func (s *Server) appsSurface(w http.ResponseWriter, r *http.Request) {
	view, err := parseAppsSurfaceView(r)
	if err != nil {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, queryFilterText("link.views.apps"))
		return
	}
	now := time.Now().UTC()
	data := &appsSurfacePage{View: view, NavItem: appsSurfaceNavItem(view)}
	switch view {
	case "overview", "openclaw":
		rows, err := s.openClawSurfaceRows()
		if err != nil {
			s.fail(w, r, "讀取 OpenClaw 應用事實失敗", err)
			return
		}
		if view == "openclaw" {
			data.OpenClaw = rows
			break
		}
		overview := &appsOverview{ActiveMachines: len(rows)}
		versions := make(map[string]struct{})
		for _, row := range rows {
			if row.Version != "" {
				overview.ObservedInstalls++
				versions[row.Version] = struct{}{}
			}
			if row.ReleaseKnown && row.ManagedRelease {
				overview.ManagedReleases++
			}
		}
		overview.KnownVersions = len(versions)
		data.Overview = overview
	case "artifacts":
		data.CatalogConfigured = strings.TrimSpace(s.artifactsDir) != ""
		if data.CatalogConfigured {
			result, err := s.artifactOperator.ListArtifacts(operator.ArtifactListRequest{
				Limit: operator.MaxArtifactReadLimit,
			}, now)
			if err != nil {
				s.fail(w, r, "讀取產出物目錄失敗", err)
				return
			}
			data.Artifacts = &result
		}
	case "fetch":
	case "operations":
		result, err := s.artifactOperator.ArtifactFetchOperations(store.ArtifactFetchListRequest{
			Limit: store.MaxArtifactFetchReadLimit,
		})
		if err != nil {
			s.fail(w, r, "讀取產出物取得作業失敗", err)
			return
		}
		data.Operations = projectArtifactFetchOperations(result)
	case "store":
		storeView, err := s.catalogStoreSurface(now)
		if err != nil {
			s.fail(w, r, "讀取 Standard Store 失敗", err)
			return
		}
		data.Store = storeView
	case "profiles":
		profilesView, err := s.catalogProfilesSurface(now)
		if err != nil {
			s.fail(w, r, "讀取 Profiles 失敗", err)
			return
		}
		data.Profiles = profilesView
	case "assignments":
		assignmentsView, err := s.catalogAssignmentsSurface(now)
		if err != nil {
			s.fail(w, r, "讀取 Assignments 失敗", err)
			return
		}
		data.Assignments = assignmentsView
	}
	s.render(w, r, "apps.html", page{
		TitleText: appsSurfaceTitle(view), Nav: "apps", Now: now.Local().Format("2006-01-02 15:04"),
		Apps: data,
	})
}

func parseAppsSurfaceView(r *http.Request) (string, error) {
	if r == nil || r.URL == nil {
		return "", errPageQuery
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return "", errPageQuery
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", errPageQuery
	}
	for key := range values {
		if key != "view" {
			return "", errPageQuery
		}
	}
	view := "overview"
	if raw, present := values["view"]; present {
		if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) {
			return "", errPageQuery
		}
		view = raw[0]
	}
	switch view {
	case "overview", "openclaw", "store", "profiles", "assignments", "artifacts", "fetch", "operations":
		return view, nil
	default:
		return "", errPageQuery
	}
}

// appsSurfaceTitle is the catalog title of an Apps view.
func appsSurfaceTitle(view string) localizedText {
	switch view {
	case "openclaw":
		return localized("apps.openclaw.heading")
	case "artifacts":
		return localized("apps.artifacts.heading")
	case "store":
		return localized("apps.store.heading")
	case "profiles":
		return localized("apps.profiles.heading")
	case "assignments":
		return localized("apps.assignments.heading")
	case "fetch":
		return localized("apps.fetch.heading")
	case "operations":
		return localized("apps.operations.heading")
	default:
		return localized("apps.overview.title")
	}
}

func appsSurfaceNavItem(view string) string {
	switch view {
	case "openclaw":
		return "nav.openclaw"
	case "artifacts":
		return "nav.installation_packages"
	case "store":
		return "nav.app_catalog"
	case "profiles":
		return "nav.profiles"
	case "assignments":
		return "nav.assignments"
	case "fetch":
		return "nav.package_fetches"
	case "operations":
		return "nav.operations"
	default:
		return "nav.overview"
	}
}

// openClawSurfaceRows reads the same operator service as
// GET /v1/operator/openclaw-installs, so the page and the API agree.
func (s *Server) openClawSurfaceRows() ([]appSurfaceMachine, error) {
	result, err := s.operator.OpenClawInstalls(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	rows := make([]appSurfaceMachine, 0, len(result.Items))
	for _, item := range result.Items {
		row := appSurfaceMachine{
			MachineID: item.MachineID, DisplayName: item.DisplayName,
			Version: pointerString(item.Version), NodeVersion: pointerString(item.NodeVersion),
			Channel:        pointerString(item.Channel),
			ReleaseKnown:   item.Release != operator.OpenClawReleaseUnknown,
			ManagedRelease: item.Release == operator.OpenClawReleaseAIIntune,
		}
		switch {
		case item.State == operator.OpenClawInstallNoReport:
			row.VersionMissing = "apps.openclaw.never_reported"
		case item.State == operator.OpenClawInstallNotMeasured:
			row.VersionMissing = "apps.openclaw.not_measured"
		case item.GatewayUnitFound != nil && !*item.GatewayUnitFound:
			row.VersionMissing = "apps.openclaw.no_gateway"
		default:
			row.VersionMissing = "apps.unknown"
		}
		if job := item.LastSucceededJob; job != nil {
			row.SucceededJobID = job.JobID
			row.SucceededJobAt = job.FinishedAt
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (s *Server) artifactDetail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requestHasNoQuery(r) {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("gaps.link_invalid"))
		return
	}
	if strings.TrimSpace(s.artifactsDir) == "" {
		s.renderAppsRefusal(w, r, http.StatusServiceUnavailable, r.PathValue("id"), "/apps?view=artifacts", localized("flows.apps.artifact_unverified"), localized("apps.artifacts.unavailable"))
		return
	}
	now := time.Now().UTC()
	// Artifact detail hashes the entire stored file.
	requestbudget.Allow(w, requestbudget.ArtifactVerification)
	result, err := s.artifactOperator.ArtifactDetail(r.Context(), r.PathValue("id"), now)
	if err != nil {
		status, detail := http.StatusInternalServerError, localized("flows.apps.refusal.artifact_read")
		if errors.Is(err, operator.ErrArtifactNotFound) {
			status, detail = http.StatusNotFound, localized("flows.apps.refusal.artifact_not_found")
		} else if errors.Is(err, operator.ErrInvalidArtifactRead) {
			status, detail = http.StatusBadRequest, localized("flows.apps.refusal.artifact_not_found")
		}
		s.renderAppsRefusal(w, r, status, r.PathValue("id"), "/apps?view=artifacts", localized("flows.apps.artifact_unverified"), detail)
		return
	}
	s.render(w, r, "artifact_detail.html", page{
		TitleText: localized("apps.artifact.heading", short(result.Item.ArtifactID, 12)), Nav: "apps",
		Now:            now.Local().Format("2006-01-02 15:04"),
		ArtifactDetail: &artifactDetailPage{Item: result.Item, EvaluatedAt: result.EvaluatedAt},
	})
}

func (s *Server) artifactFetchOperationDetail(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !requestHasNoQuery(r) {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("gaps.link_invalid"))
		return
	}
	operation, err := s.artifactOperator.ArtifactFetchOperation(r.PathValue("id"))
	if err != nil {
		status, detail := http.StatusInternalServerError, localized("flows.apps.refusal.operation_read")
		if errors.Is(err, store.ErrArtifactFetchNotFound) {
			status, detail = http.StatusNotFound, localized("flows.apps.refusal.operation_not_found")
		}
		s.renderAppsRefusal(w, r, status, r.PathValue("id"), "/apps?view=operations", localized("flows.apps.operation_unavailable"), detail)
		return
	}
	now := time.Now().UTC()
	s.render(w, r, "artifact_fetch_operation.html", page{
		TitleText: localized("apps.operation.heading", short(operation.OperationID, 12)), Nav: "apps",
		Now:                    now.Local().Format("2006-01-02 15:04"),
		ArtifactFetchOperation: &artifactFetchOperationPage{Item: projectArtifactFetchOperation(operation)},
	})
}

func projectArtifactFetchOperations(result store.ArtifactFetchListResult) *artifactFetchOperationsView {
	view := &artifactFetchOperationsView{
		Items: make([]artifactFetchOperationView, 0, len(result.Items)),
		Total: result.Total, EvaluatedAt: result.EvaluatedAt,
	}
	for _, operation := range result.Items {
		view.Items = append(view.Items, projectArtifactFetchOperation(operation))
	}
	return view
}

func projectArtifactFetchOperation(operation store.ArtifactFetchOperation) artifactFetchOperationView {
	return artifactFetchOperationView{
		OperationID: operation.OperationID, Name: operation.Name, Version: operation.Version,
		State: operation.State, Phase: operation.Phase, ProgressBytes: operation.ProgressBytes,
		MaxBytes: operation.MaxBytes, Attempt: operation.Attempt,
		ResultSHA256: operation.ResultSHA256, ResultSizeBytes: operation.ResultSizeBytes,
		ErrorCode: operation.ErrorCode, CreatedAt: operation.CreatedAt, UpdatedAt: operation.UpdatedAt,
		StartedAt: operation.StartedAt, FinishedAt: operation.FinishedAt,
	}
}

// Apps confirmations enforce a byte limit in addition to the audit reason rule.
func validAppsPreviewReason(reason string) bool {
	_, err := boundedtext.Reason(reason)
	return err == nil && validWebBoundedText(reason, 500)
}

func (s *Server) previewArtifactFetch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireArtifactFetchAdmin(w, r) {
		return
	}
	values, err := parseArtifactFetchWebForm(w, r,
		map[string]bool{"name": true, "version": true, "reason": true},
		[]string{"name", "version"})
	if err != nil {
		s.renderAppsRefusal(w, r, http.StatusBadRequest, "artifact", "/apps?view=fetch", localized("flows.apps.fetch_preview_failed"), localized("flows.apps.refusal.fetch_form"))
		return
	}
	name, version, reason := values.Get("name"), values.Get("version"), strings.TrimSpace(values.Get("reason"))
	if !validAppsPreviewReason(reason) {
		s.renderAppsRefusal(w, r, http.StatusBadRequest, "artifact", "/apps?view=fetch", localized("flows.apps.fetch_preview_failed"), localized("flows.refusal.reason_bounded"))
		return
	}
	if !validArtifactFetchWebTarget(name, version) {
		s.renderAppsRefusal(w, r, http.StatusBadRequest, "artifact", "/apps?view=fetch", localized("flows.apps.fetch_preview_failed"), localized("flows.apps.refusal.fetch_form"))
		return
	}
	// Preview verifies any matching artifact already in the store.
	requestbudget.Allow(w, requestbudget.ArtifactVerification)
	preview, err := s.artifactOperator.PreviewArtifactFetch(r.Context(), operator.ArtifactFetchPreviewRequest{
		Name: name, Version: version,
	})
	if err != nil {
		status, detail := artifactFetchWebError(err, true)
		s.renderAppsRefusal(w, r, status, name+"@"+version, "/apps?view=fetch", localized("flows.apps.fetch_preview_failed"), detail)
		return
	}
	if err := validateArtifactFetchPreviewForWeb(preview, name, version); err != nil {
		s.renderAppsRefusal(w, r, http.StatusInternalServerError, name+"@"+version, "/apps?view=fetch", localized("flows.apps.fetch_preview_failed"), localized("flows.refusal.preview_invalid"))
		return
	}
	key, err := operator.NewIdempotencyKey("web-artifact-fetch")
	if err != nil {
		s.renderAppsRefusal(w, r, http.StatusInternalServerError, name+"@"+version, "/apps?view=fetch", localized("flows.apps.fetch_preview_failed"), localized("flows.refusal.request_key"))
		return
	}
	now := time.Now().UTC()
	s.render(w, r, "artifact_fetch_review.html", page{
		ReturnTo:  "/apps?view=fetch",
		TitleText: localized("apps.fetch_review.heading", name, version), Nav: "apps", Now: now.Local().Format("2006-01-02 15:04"),
		ArtifactFetchReview: &artifactFetchReviewPage{
			Name: preview.Name, Version: preview.Version, SourceKind: preview.SourceKind,
			PolicyVersion: preview.PolicyVersion,
			EnginesNode:   preview.EnginesNode, MaxBytes: preview.MaxBytes,
			AlreadyAvailableAndVerified: preview.AlreadyAvailableAndVerified,
			ExistingArtifactSHA256:      preview.ExistingArtifactSHA256,
			EnqueueAllowed:              preview.EnqueueAllowed, Blockers: append([]string(nil), preview.Blockers...),
			Reason: reason, PreviewDigest: preview.PreviewDigest, IdempotencyKey: key,
			CapabilityAllowed: accessFromRequest(r).CanAdmin,
		},
	})
}

func validateArtifactFetchPreviewForWeb(result operator.ArtifactFetchPreviewResult, name, version string) error {
	if result.SchemaVersion != operator.ArtifactFetchPreviewSchemaVersion || result.Name != name ||
		result.Version != version || result.PolicyVersion == "" || result.PreviewedAt.IsZero() ||
		result.MaxBytes <= 0 || !strings.HasPrefix(result.PreviewDigest, "sha256:") ||
		!artifact.ValidSHA256Hex(strings.TrimPrefix(result.PreviewDigest, "sha256:")) || result.Blockers == nil {
		return errors.New("incoherent artifact fetch preview")
	}
	switch result.SourceKind {
	case artifact.ArtifactSourceNPM:
		if name != "openclaw" || result.RegistryOrigin != artifact.ProductionRegistryOrigin ||
			result.PolicyVersion != artifact.FetchPolicyVersion || result.MaxBytes != artifact.DefaultArtifactMaxBytes {
			return errors.New("incoherent npm artifact fetch source")
		}
	case artifact.ArtifactSourceNode:
		if name != "node-runtime" || result.RegistryOrigin != artifact.ProductionNodeDistributionOrigin ||
			result.PolicyVersion != artifact.NodeRuntimeFetchPolicyVersion || result.EnginesNode != nil ||
			result.MaxBytes != artifact.DefaultNodeRuntimeBundleMaxBytes {
			return errors.New("incoherent node artifact fetch source")
		}
	case artifact.ArtifactSourceHermesImage:
		if name != "hermes-agent" || result.RegistryOrigin != artifact.ProductionHermesRegistryOrigin ||
			result.PolicyVersion != artifact.HermesImageFetchPolicyVersion || result.EnginesNode != nil ||
			result.MaxBytes != artifact.DefaultHermesImageBundleMaxBytes {
			return errors.New("incoherent Hermes artifact fetch source")
		}
	case artifact.ArtifactSourceClaudeCode:
		if name != "claude-code" || result.RegistryOrigin != artifact.ProductionClaudeCodeOrigin ||
			result.PolicyVersion != artifact.ClaudeCodeFetchPolicyVersion || result.EnginesNode != nil ||
			result.MaxBytes != artifact.DefaultClaudeCodeBundleMaxBytes {
			return errors.New("incoherent Claude Code artifact fetch source")
		}
	case artifact.ArtifactSourceCodex:
		if name != "codex" || result.RegistryOrigin != artifact.ProductionCodexOrigin ||
			result.PolicyVersion != artifact.CodexFetchPolicyVersion || result.EnginesNode != nil ||
			result.MaxBytes != artifact.DefaultCodexBundleMaxBytes {
			return errors.New("incoherent Codex artifact fetch source")
		}
	case artifact.ArtifactSourceGrok:
		if name != "grok" || result.RegistryOrigin != artifact.ProductionRegistryOrigin ||
			result.PolicyVersion != artifact.GrokFetchPolicyVersion || result.EnginesNode != nil ||
			result.MaxBytes != artifact.DefaultGrokBundleMaxBytes {
			return errors.New("incoherent Grok artifact fetch source")
		}
	case artifact.ArtifactSourceBATServer:
		if name != "bat-server" || result.RegistryOrigin != artifact.ProductionBATServerOrigin ||
			result.PolicyVersion != artifact.BATServerFetchPolicyVersion || result.EnginesNode != nil ||
			result.MaxBytes != artifact.DefaultBATServerBundleMaxBytes {
			return errors.New("incoherent bat-server artifact fetch source")
		}
	case artifact.ArtifactSourceAntigravity:
		if name != "antigravity" || result.RegistryOrigin != artifact.ProductionAntigravityManifestOrigin ||
			result.PolicyVersion != artifact.AntigravityFetchPolicyVersion || result.EnginesNode != nil ||
			result.MaxBytes != artifact.DefaultAntigravityBundleMaxBytes {
			return errors.New("incoherent Antigravity artifact fetch source")
		}
	default:
		return errors.New("unknown artifact fetch source")
	}
	if result.AlreadyAvailableAndVerified && (result.ExistingArtifactSHA256 == nil ||
		!artifact.ValidSHA256Hex(*result.ExistingArtifactSHA256)) {
		return errors.New("verified cache result lacks a canonical digest")
	}
	return nil
}

func (s *Server) applyArtifactFetch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireArtifactFetchAdmin(w, r) {
		return
	}
	values, err := parseArtifactFetchWebForm(w, r, map[string]bool{
		"name": true, "version": true, "preview_digest": true, "confirm_name": true,
		"confirm_version": true, "reason": true, "idempotency_key": true,
	}, []string{"name", "version", "preview_digest", "confirm_name", "confirm_version", "reason", "idempotency_key"})
	if err != nil {
		s.renderAppsRefusal(w, r, http.StatusBadRequest, "artifact", "/apps?view=fetch", localized("flows.apps.fetch_failed"), localized("action.refusal.incomplete"))
		return
	}
	name, version := values.Get("name"), values.Get("version")
	confirmName, confirmVersion := values.Get("confirm_name"), values.Get("confirm_version")
	reason, previewDigest, key := strings.TrimSpace(values.Get("reason")), values.Get("preview_digest"), values.Get("idempotency_key")
	if !validArtifactFetchWebTarget(name, version) ||
		len(confirmName) > 128 || confirmName != strings.TrimSpace(confirmName) ||
		len(confirmVersion) > 128 || confirmVersion != strings.TrimSpace(confirmVersion) ||
		!validWebBoundedText(reason, 500) || len(key) > 200 || key != strings.TrimSpace(key) ||
		!strings.HasPrefix(previewDigest, "sha256:") || !artifact.ValidSHA256Hex(strings.TrimPrefix(previewDigest, "sha256:")) {
		s.renderAppsRefusal(w, r, http.StatusBadRequest, name+"@"+version, "/apps?view=fetch", localized("flows.apps.fetch_failed"), localized("action.refusal.incomplete"))
		return
	}
	result, err := s.artifactOperator.ApplyArtifactFetch(r.Context(), operator.ArtifactFetchApplyRequest{
		Name: name, Version: version, PreviewDigest: previewDigest,
		ConfirmName: confirmName, ConfirmVersion: confirmVersion, Reason: reason,
		IdempotencyKey: key, Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		status, detail := artifactFetchWebError(err, false)
		s.renderAppsRefusal(w, r, status, name+"@"+version, "/apps?view=fetch", localized("flows.apps.fetch_failed"), detail)
		return
	}
	if result.Operation.OperationID == "" {
		s.renderAppsRefusal(w, r, http.StatusInternalServerError, name+"@"+version, "/apps?view=operations", localized("flows.apps.operation_not_shown"), localized("flows.refusal.receipt"))
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, "/apps/artifact-fetches/"+url.PathEscape(result.Operation.OperationID), http.StatusSeeOther)
}

func validArtifactFetchWebTarget(name, version string) bool {
	if version == "" || len(version) > 128 || version != strings.TrimSpace(version) {
		return false
	}
	switch name {
	case "openclaw":
		return artifact.ValidOpenClawVersion(version)
	case "node-runtime":
		return artifact.ValidNodeRuntimeVersion(version)
	case "hermes-agent":
		return artifact.ValidHermesVersion(version)
	case "claude-code":
		return artifact.ValidClaudeCodeVersion(version)
	case "codex":
		return artifact.ValidCodexVersion(version)
	case "grok":
		return artifact.ValidGrokVersion(version)
	case "bat-server":
		return artifact.ValidBATServerVersion(version)
	case "antigravity":
		return artifact.ValidAntigravityVersion(version)
	default:
		return false
	}
}

func (s *Server) requireArtifactFetchAdmin(w http.ResponseWriter, r *http.Request) bool {
	if accessFromRequest(r).CanAdmin {
		return true
	}
	s.renderAppsRefusal(w, r, http.StatusForbidden, "artifact fetch", "/apps?view=fetch", localized("flows.apps.fetch_not_run"), localized("flows.apps.refusal.admin_only"))
	return false
}

func parseArtifactFetchWebForm(w http.ResponseWriter, r *http.Request, allowed map[string]bool,
	required []string,
) (url.Values, error) {
	if r == nil || r.URL == nil || r.URL.ForceQuery || r.URL.RawQuery != "" {
		return nil, errors.New("產出物取得表單不接受 query parameters")
	}
	if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
		return nil, errors.New("產出物取得表單只接受 application/x-www-form-urlencoded")
	}
	if r.Body == nil {
		return nil, errors.New("產出物取得表單缺少請求 body")
	}
	r.Body = http.MaxBytesReader(w, r.Body, artifactFetchWebFormMaxBytes)
	if err := r.ParseForm(); err != nil {
		return nil, errors.New("產出物取得表單編碼不合法")
	}
	for key, values := range r.PostForm {
		if !allowed[key] || len(values) != 1 {
			return nil, fmt.Errorf("產出物取得表單欄位 %q 不合法或重複", key)
		}
	}
	for _, key := range required {
		values, ok := r.PostForm[key]
		if !ok || len(values) != 1 || values[0] == "" {
			return nil, fmt.Errorf("產出物取得表單缺少 %s", key)
		}
	}
	return r.PostForm, nil
}

func artifactFetchWebError(err error, preview bool) (int, localizedText) {
	var upstream *artifact.UpstreamVersionError
	if preview && errors.As(err, &upstream) {
		if upstream.OperatorSentence() != "" {
			return http.StatusConflict, localized("flows.apps.refusal.upstream_version", upstream.Published)
		}
		return http.StatusBadGateway, localized("flows.apps.refusal.registry_policy")
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, localized("flows.apps.refusal.registry_timeout")
	case errors.Is(err, artifact.ErrRegistryUnreachable):
		return http.StatusBadGateway, localized("firstrun.fetch.source_unreachable")
	case errors.Is(err, artifact.ErrVersionNotFound):
		return http.StatusNotFound, localized("firstrun.fetch.version_not_found")
	case errors.Is(err, artifact.ErrRegistryPolicy), errors.Is(err, artifact.ErrMetadataInvalid),
		errors.Is(err, artifact.ErrMetadataTooLarge):
		return http.StatusBadGateway, localized("flows.apps.refusal.registry_policy")
	case errors.Is(err, store.ErrArtifactFetchPrepareFailed):
		return http.StatusBadGateway, localized("flows.apps.refusal.registry_check")
	case errors.Is(err, operator.ErrInvalidArtifactFetchPreview), errors.Is(err, artifact.ErrInvalidFetchRequest):
		return http.StatusBadRequest, localized("flows.apps.refusal.fetch_target")
	}
	status, code, _ := operator.HTTPError(err)
	if status != http.StatusInternalServerError {
		if code == store.OperatorCodeArtifactFetchPreviewStale {
			return status, localized("flows.apps.refusal.registry_changed")
		}
		return status, localized("action.refusal.other", code)
	}
	return status, localized("action.refusal.internal")
}

func requestHasNoQuery(r *http.Request) bool {
	return r != nil && r.URL != nil && !r.URL.ForceQuery && r.URL.RawQuery == ""
}

func validWebBoundedText(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes || !utf8.ValidString(value) || value != strings.TrimSpace(value) {
		return false
	}
	for _, char := range value {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) {
			return false
		}
	}
	return true
}

// renderAppsRefusal is the page for an Apps request the Hub did not carry
// out, with the Apps tab it came from selected.
func (s *Server) renderAppsRefusal(w http.ResponseWriter, r *http.Request, status int,
	subject, back string, headline localizedText, detail ...displayText,
) {
	s.renderStatus(w, r, status, "action.html", page{
		ReturnTo:  back,
		TitleText: headline, Nav: "apps", Now: time.Now().Local().Format("2006-01-02 15:04"),
		Apps: &appsSurfacePage{NavItem: appsSurfaceNavItemFromBack(back)},
		Action: &actionResult{
			Subject: subject, Back: back, Status: &actionStatus{Headline: headline, Detail: detail},
		},
	})
}

func appsSurfaceNavItemFromBack(back string) string {
	switch {
	case strings.Contains(back, "view=artifacts"):
		return "nav.installation_packages"
	case strings.Contains(back, "view=store"):
		return "nav.app_catalog"
	case strings.Contains(back, "view=profiles"):
		return "nav.profiles"
	case strings.Contains(back, "view=assignments"):
		return "nav.assignments"
	case strings.Contains(back, "view=operations"):
		return "nav.operations"
	case strings.Contains(back, "view=fetch"):
		return "nav.package_fetches"
	default:
		return "nav.overview"
	}
}
