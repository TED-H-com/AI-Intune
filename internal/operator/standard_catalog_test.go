package operator

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/artifact/standardfixture"
	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func writeHermesArtifact(t *testing.T, dir, version string) artifact.Sidecar {
	t.Helper()
	body := []byte("Hermes OCI bundle " + version)
	sum := sha256.Sum256(body)
	source := sha512.Sum512([]byte("Hermes OCI source " + version))
	digest := hex.EncodeToString(sum[:])
	record := artifact.Sidecar{
		Name: "hermes-agent", Version: version,
		TarballURL: artifact.ProductionHermesRegistryOrigin + "/v2/" + artifact.HermesImageRepository +
			"/manifests/sha256:" + strings.Repeat("b", 64),
		SHA512Integrity: "sha512-" + base64.StdEncoding.EncodeToString(source[:]),
		SHA256:          digest, Size: int64(len(body)), FetchedAt: time.Now().UTC(), FetchedBy: "operator:test",
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, digest+".json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, digest+".tgz"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestStandardCatalogPublishesCodexWithoutNodeDependency(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	record := standardfixture.Codex(t, dir, "0.155.1")
	preview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256,
	})
	if err != nil || preview.Manifest.ID != "codex" || preview.Manifest.Title != "Codex" ||
		preview.Manifest.Kind != appcatalog.KindApp || preview.Manifest.Source.Catalog != "releases.openai.com" ||
		preview.Manifest.Source.Revision != "rust-v0.155.1" || preview.Manifest.Source.License != "Apache-2.0" ||
		preview.Manifest.Source.UpstreamURL != "https://releases.openai.com/codex/releases/0.155.1/release.json" ||
		len(preview.Manifest.Platforms) != 6 || len(preview.Manifest.Dependencies) != 0 ||
		preview.AlreadyPublished || preview.EnginesNode != nil || !slices.Equal(preview.Manifest.Provides, []string{"cli.codex"}) {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	result, err := service.PublishStandardCatalogManifest(t.Context(), standardCatalogPublishRequest(preview, "standard-codex"))
	if err != nil || result.Record.Manifest.ID != "codex" || result.Record.Digest != preview.ManifestDigest {
		t.Fatalf("result=%+v err=%v", result, err)
	}
}

// Codex manifests name the license Apache-2.0. A version published while they
// said "proprietary" keeps that manifest: preview shows it as already
// published and publishing it again replays, while today's manifest for that
// same version is a conflict.
func TestStandardCatalogCodexKeepsPublishedManifest(t *testing.T) {
	service, st, dir, _ := catalogManifestService(t)
	record := standardfixture.Codex(t, dir, "0.155.1")
	request := StandardCatalogManifestPreviewRequest{ArtifactSHA256: record.SHA256}
	preview, err := service.PreviewStandardCatalogManifest(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	earlier := preview.Manifest
	earlier.Source.License = "proprietary"
	published, err := st.PublishCatalogManifest(earlier, "operator:test")
	if err != nil {
		t.Fatal(err)
	}

	again, err := service.PreviewStandardCatalogManifest(t.Context(), request)
	if err != nil || !again.AlreadyPublished || again.Manifest.Source.License != "proprietary" ||
		again.ManifestDigest != published.Digest || standardManifestDigest(again.Manifest) != published.Digest ||
		again.PreviewDigest != standardCatalogPreviewDigest(earlier) {
		t.Fatalf("Codex re-preview=%+v err=%v", again, err)
	}
	republish := standardCatalogPublishRequest(again, "standard-codex-published")
	for attempt := 0; attempt < 2; attempt++ {
		result, err := service.PublishStandardCatalogManifest(t.Context(), republish)
		if err != nil || !result.AlreadyPublished || result.Replayed != (attempt == 1) ||
			result.Record.Digest != published.Digest || result.Record.PublishedAt != published.PublishedAt {
			t.Fatalf("Codex re-publish attempt=%d result=%+v err=%v", attempt, result, err)
		}
	}
	var rejection *store.OperatorRequestError
	withApache := standardCatalogPublishRequest(preview, "standard-codex-apache")
	if _, err := service.PublishStandardCatalogManifest(t.Context(), withApache); !errors.As(err, &rejection) ||
		rejection.Code != store.OperatorCodeCatalogManifestConflict {
		t.Fatalf("second Codex manifest err=%v, want %s", err, store.OperatorCodeCatalogManifestConflict)
	}
}

// The earlier form is not a second way to publish. A Codex version that was
// never published with it is stale; once that version is published in
// today's form, the earlier form is a conflict and the published manifest
// stays.
func TestStandardCatalogCodexRejectsUnpublishedProprietaryManifest(t *testing.T) {
	service, st, dir, _ := catalogManifestService(t)
	record := standardfixture.Codex(t, dir, "0.155.1")
	preview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	refuse := func(key, want string) {
		t.Helper()
		earlier := standardCatalogPublishRequest(preview, key)
		earlier.Manifest.Source.License = "proprietary"
		earlier.PreviewDigest = standardCatalogPreviewDigest(earlier.Manifest)
		var rejection *store.OperatorRequestError
		if _, err := service.PublishStandardCatalogManifest(t.Context(), earlier); !errors.As(err, &rejection) ||
			rejection.Code != want {
			t.Fatalf("Codex manifest in the earlier form err=%v, want %s", err, want)
		}
	}
	refuse("standard-codex-proprietary", store.OperatorCodeCatalogPreviewStale)
	if _, err := service.PublishStandardCatalogManifest(t.Context(),
		standardCatalogPublishRequest(preview, "standard-codex")); err != nil {
		t.Fatal(err)
	}
	refuse("standard-codex-proprietary-again", store.OperatorCodeCatalogManifestConflict)
	if stored, err := st.CatalogManifest("codex", "0.155.1"); err != nil || stored.Digest != preview.ManifestDigest ||
		stored.Manifest.Source.License != "Apache-2.0" {
		t.Fatalf("published Codex manifest=%+v err=%v", stored, err)
	}
}

func TestStandardCatalogPublishesGrokWithoutNodeDependency(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	record := standardfixture.Grok(t, dir, "1.0.40")
	preview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256,
	})
	if err != nil || preview.Manifest.ID != "grok" || preview.Manifest.Title != "Grok" ||
		preview.Manifest.Kind != appcatalog.KindApp || preview.Manifest.Source.Catalog != "registry.npmjs.org" ||
		preview.Manifest.Source.Revision != "1.0.40" || preview.Manifest.Source.License != "Apache-2.0" ||
		preview.Manifest.Source.UpstreamURL != "https://registry.npmjs.org/@xai-official/grok/1.0.40" ||
		len(preview.Manifest.Dependencies) != 0 || preview.EnginesNode != nil ||
		!slices.Equal(preview.Manifest.Provides, []string{"cli.grok"}) ||
		!slices.Equal(preview.Manifest.Platforms, []appcatalog.Platform{
			{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
			{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
			{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		}) {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	result, err := service.PublishStandardCatalogManifest(t.Context(), standardCatalogPublishRequest(preview, "standard-grok"))
	if err != nil || result.Record.Manifest.ID != "grok" || result.Record.Digest != preview.ManifestDigest {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if _, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256, NodeRuntimeVersion: "24.21.0",
	}); !errors.Is(err, ErrInvalidStandardCatalogPreview) {
		t.Fatalf("Grok accepted Node dependency: %v", err)
	}
}

func TestStandardCatalogPublishesBATServerWithoutNodeDependency(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	record := standardfixture.BATServer(t, dir, "3.2.10")
	preview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256,
	})
	if err != nil || preview.Manifest.ID != "bat-server" || preview.Manifest.Title != "BAT Server" ||
		preview.Manifest.Kind != appcatalog.KindApp ||
		preview.Manifest.Source.Catalog != "github.com/tony1223/better-agent-terminal" ||
		preview.Manifest.Source.Revision != "3.2.10" || preview.Manifest.Source.License != "MIT" ||
		preview.Manifest.Source.UpstreamURL != "https://github.com/tony1223/better-agent-terminal/releases/tag/v3.2.10" ||
		len(preview.Manifest.Dependencies) != 0 || preview.EnginesNode != nil ||
		!slices.Equal(preview.Manifest.Provides, []string{"service.bat-server"}) ||
		!slices.Equal(preview.Manifest.Platforms, []appcatalog.Platform{
			{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		}) {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	result, err := service.PublishStandardCatalogManifest(t.Context(), standardCatalogPublishRequest(preview, "standard-bat-server"))
	if err != nil || result.Record.Manifest.ID != "bat-server" || result.Record.Digest != preview.ManifestDigest {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if _, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256, NodeRuntimeVersion: "24.21.0",
	}); !errors.Is(err, ErrInvalidStandardCatalogPreview) {
		t.Fatalf("BAT Server accepted Node dependency: %v", err)
	}
}

func TestStandardCatalogPublishesAntigravityWithoutNodeDependency(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	record := standardfixture.Antigravity(t, dir, "1.2.14")
	preview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256,
	})
	if err != nil || preview.Manifest.ID != "antigravity" || preview.Manifest.Title != "Antigravity" ||
		preview.Manifest.Kind != appcatalog.KindApp || preview.Manifest.Source.Catalog != "storage.googleapis.com" ||
		preview.Manifest.Source.Revision != "1.2.14" || preview.Manifest.Source.License != "proprietary" ||
		preview.Manifest.Source.UpstreamURL != record.TarballURL ||
		len(preview.Manifest.Dependencies) != 0 || preview.EnginesNode != nil ||
		!slices.Equal(preview.Manifest.Provides, []string{"cli.agy"}) ||
		!slices.Equal(preview.Manifest.Platforms, []appcatalog.Platform{
			{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
			{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
			{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		}) {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	result, err := service.PublishStandardCatalogManifest(t.Context(), standardCatalogPublishRequest(preview, "standard-antigravity"))
	if err != nil || result.Record.Manifest.ID != "antigravity" || result.Record.Digest != preview.ManifestDigest {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if _, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256, NodeRuntimeVersion: "24.21.0",
	}); !errors.Is(err, ErrInvalidStandardCatalogPreview) {
		t.Fatalf("Antigravity accepted Node dependency: %v", err)
	}
}

func TestStandardCatalogRefusesTamperedAntigravityBundle(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	record := standardfixture.AntigravityRecord(t, dir, "1.2.14",
		"https://storage.googleapis.com/antigravity-public/antigravity-cli/1.2.14-4571742832820224/",
		standardfixture.AntigravityBundle(t, "1.2.14", "cli_linux_x64.tar.gz"))
	var rejection *store.OperatorRequestError
	if _, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256,
	}); !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeCatalogArtifactMismatch {
		t.Fatalf("preview err=%v", err)
	}
	manifest, err := service.standardManifestFromRecord(record, "")
	if err != nil {
		t.Fatal(err)
	}
	request := CatalogManifestPublishRequest{
		Manifest: manifest, ConfirmPackageID: manifest.ID, ConfirmVersion: manifest.Version,
		PreviewDigest: standardCatalogPreviewDigest(manifest), Reason: "add package to standard store",
		IdempotencyKey: "standard-antigravity-tampered", Actor: verifiedDeploymentActor(),
	}
	if _, err := service.PublishStandardCatalogManifest(t.Context(), request); !errors.As(err, &rejection) ||
		rejection.Code != store.OperatorCodeCatalogArtifactMismatch {
		t.Fatalf("publish err=%v", err)
	}
}

func TestStandardCatalogRefusesAntigravitySourceOutsideReleaseDirectory(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	for _, tarballURL := range []string{
		"https://storage.googleapis.com/antigravity-public/antigravity-cli/1.2.14-4571742832820224/linux-x64/cli_linux_x64.tar.gz",
		"https://storage.googleapis.com/antigravity-public/antigravity-cli/1.2.13-4571742832820224/",
	} {
		record := standardfixture.AntigravityRecord(t, dir, "1.2.14", tarballURL, standardfixture.AntigravityBundle(t, "1.2.14", ""))
		if _, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
			ArtifactSHA256: record.SHA256,
		}); !errors.Is(err, ErrInvalidStandardCatalogPreview) {
			t.Fatalf("%s: err=%v", tarballURL, err)
		}
	}
}

func TestStandardCatalogPublishesHermesWithoutNodeDependency(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	record := writeHermesArtifact(t, dir, "2026.9.7")
	preview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256,
	})
	if err != nil || preview.Manifest.ID != "hermes-agent" || preview.Manifest.Title != "Hermes Agent" ||
		preview.Manifest.Kind != appcatalog.KindApp || preview.Manifest.Source.Catalog != "github.com" ||
		preview.Manifest.Source.Revision != "v2026.9.7" || len(preview.Manifest.Dependencies) != 0 ||
		preview.EnginesNode != nil || !slices.Equal(preview.Manifest.Provides, []string{appcatalog.CapabilityAgentRuntime}) ||
		!slices.Equal(preview.Manifest.Conflicts, []string{"openclaw"}) ||
		!slices.Equal(preview.Manifest.ExclusiveGroups, []string{appcatalog.ExclusiveGroupPrimaryAgentRuntime}) {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	result, err := service.PublishStandardCatalogManifest(t.Context(), standardCatalogPublishRequest(preview, "standard-hermes"))
	if err != nil || result.Record.Manifest.ID != "hermes-agent" || result.Record.Digest != preview.ManifestDigest {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	if _, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: record.SHA256, NodeRuntimeVersion: "24.21.0",
	}); !errors.Is(err, ErrInvalidStandardCatalogPreview) {
		t.Fatalf("Hermes accepted Node dependency: %v", err)
	}
}

func TestStandardCatalogPublishesNodeThenCompatibleOpenClaw(t *testing.T) {
	service, st, dir, openClawRecord := catalogManifestService(t)
	nodeRecord := writeNodeRuntimeArtifact(t, dir, "24.21.0")

	nodePreview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: nodeRecord.SHA256, NodeRuntimeVersion: "",
	})
	if err != nil || nodePreview.SchemaVersion != StandardCatalogPreviewSchemaVersion ||
		nodePreview.Manifest.ID != "node-runtime" || nodePreview.Manifest.Kind != appcatalog.KindRuntime ||
		nodePreview.Manifest.Source.Catalog != "nodejs.org" || nodePreview.Manifest.Source.Revision != "v24.21.0" ||
		!slices.Equal(nodePreview.Manifest.Platforms, []appcatalog.Platform{
			{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
			{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
			{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		}) ||
		nodePreview.ManifestDigest == "" || nodePreview.PreviewDigest == "" || nodePreview.EnginesNode != nil ||
		nodePreview.AlreadyPublished {
		t.Fatalf("node preview=%+v err=%v", nodePreview, err)
	}
	nodeRequest := standardCatalogPublishRequest(nodePreview, "standard-node")
	nodePublished, err := service.PublishStandardCatalogManifest(t.Context(), nodeRequest)
	if err != nil || nodePublished.Record.Digest != nodePreview.ManifestDigest || nodePublished.Replayed {
		t.Fatalf("node publish=%+v err=%v", nodePublished, err)
	}

	openClawPreview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: openClawRecord.SHA256, NodeRuntimeVersion: nodeRecord.Version,
	})
	if err != nil || openClawPreview.Manifest.ID != "openclaw" || openClawPreview.Manifest.Kind != appcatalog.KindApp ||
		openClawPreview.Manifest.Source.Catalog != "npmjs.com" || openClawPreview.EnginesNode == nil ||
		len(openClawPreview.Manifest.Dependencies) != 1 || openClawPreview.Manifest.Dependencies[0] != (appcatalog.PackageRef{
		PackageID: "node-runtime", Version: nodeRecord.Version,
	}) {
		t.Fatalf("openclaw preview=%+v err=%v", openClawPreview, err)
	}
	openClawRequest := standardCatalogPublishRequest(openClawPreview, "standard-openclaw")
	openClawPublished, err := service.PublishStandardCatalogManifest(t.Context(), openClawRequest)
	if err != nil || openClawPublished.Record.Digest != openClawPreview.ManifestDigest {
		t.Fatalf("openclaw publish=%+v err=%v", openClawPublished, err)
	}

	again, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: openClawRecord.SHA256, NodeRuntimeVersion: nodeRecord.Version,
	})
	if err != nil || !again.AlreadyPublished || again.ManifestDigest != openClawPublished.Record.Digest {
		t.Fatalf("published preview=%+v err=%v", again, err)
	}
	if _, err := st.ResolveMachineProfile("missing", 1, appcatalog.Platform{OS: "linux", Arch: "amd64"}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unexpected profile side effect: %v", err)
	}
}

// OpenClaw lists Macs and Windows beside Linux. A version published before
// that keeps the manifest it was published with, Linux only or Linux and
// Macs: preview shows the stored manifest as already published and
// publishing it again replays, while a request for a new OpenClaw version
// with fewer systems stays stale.
func TestStandardCatalogOpenClawListsMacsAndWindowsAndKeepsEarlierVersions(t *testing.T) {
	for _, earlier := range []struct {
		name    string
		dropped []string
	}{
		{"Linux only", []string{"darwin", "windows"}},
		{"Linux and Macs", []string{"windows"}},
	} {
		t.Run(earlier.name, func(t *testing.T) {
			service, st, dir, openClawRecord := catalogManifestService(t)
			nodeRecord := writeNodeRuntimeArtifact(t, dir, "24.21.0")
			nodePreview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
				ArtifactSHA256: nodeRecord.SHA256,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := service.PublishStandardCatalogManifest(t.Context(), standardCatalogPublishRequest(nodePreview, "standard-node")); err != nil {
				t.Fatal(err)
			}
			request := StandardCatalogManifestPreviewRequest{ArtifactSHA256: openClawRecord.SHA256, NodeRuntimeVersion: nodeRecord.Version}
			preview, err := service.PreviewStandardCatalogManifest(t.Context(), request)
			if err != nil || preview.AlreadyPublished || !slices.Equal(preview.Manifest.Platforms, []appcatalog.Platform{
				{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
				{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
				{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
			}) {
				t.Fatalf("openclaw preview=%+v err=%v", preview, err)
			}

			// The same version as an older Hub published it.
			legacy := preview.Manifest
			legacy.Platforms = nil
			for _, platform := range preview.Manifest.Platforms {
				if !slices.Contains(earlier.dropped, platform.OS) {
					legacy.Platforms = append(legacy.Platforms, platform)
				}
			}
			if !earlierStandardManifestDigest(preview.Manifest, standardManifestDigest(legacy)) {
				t.Fatalf("%s manifest is not one an older Hub wrote: %+v", earlier.name, legacy.Platforms)
			}
			stale := standardCatalogPublishRequest(preview, "standard-openclaw-legacy-before")
			stale.Manifest, stale.PreviewDigest = legacy, standardCatalogPreviewDigest(legacy)
			var rejection *store.OperatorRequestError
			if _, err := service.PublishStandardCatalogManifest(t.Context(), stale); !errors.As(err, &rejection) ||
				rejection.Code != store.OperatorCodeCatalogPreviewStale {
				t.Fatalf("new %s OpenClaw version publish err=%v; want %s", earlier.name, err, store.OperatorCodeCatalogPreviewStale)
			}
			if _, err := st.PublishCatalogManifest(legacy, "operator:test"); err != nil {
				t.Fatal(err)
			}

			again, err := service.PreviewStandardCatalogManifest(t.Context(), request)
			if err != nil || !again.AlreadyPublished || !slices.Equal(again.Manifest.Platforms, legacy.Platforms) ||
				again.ManifestDigest != standardManifestDigest(legacy) {
				t.Fatalf("%s OpenClaw re-preview=%+v err=%v", earlier.name, again, err)
			}
			if _, err := service.PublishStandardCatalogManifest(t.Context(), standardCatalogPublishRequest(again, "standard-openclaw-legacy")); err != nil {
				t.Fatalf("%s OpenClaw re-publish err=%v", earlier.name, err)
			}
			withAll := standardCatalogPublishRequest(preview, "standard-openclaw-all")
			if _, err := service.PublishStandardCatalogManifest(t.Context(), withAll); err == nil {
				t.Fatal("a second manifest for a published OpenClaw version was accepted")
			}
		})
	}
}

// Each earlier form belongs to one package: Claude Code, whose license does
// read "proprietary", has none, and Codex has no form with fewer systems.
func TestStandardCatalogEarlierFormsArePackageSpecific(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	for _, record := range []artifact.Sidecar{
		standardfixture.ClaudeCode(t, dir, "2.0.10"),
		standardfixture.Codex(t, dir, "0.155.1"),
	} {
		manifest, err := service.standardManifestFromRecord(record, "")
		if err != nil {
			t.Fatal(err)
		}
		if manifest.ID == "claude-code" && manifest.Source.License != "proprietary" {
			t.Fatalf("Claude Code license=%q", manifest.Source.License)
		}
		proprietary := manifest
		proprietary.Source.License = "proprietary"
		if earlierStandardManifestDigest(manifest, standardManifestDigest(proprietary)) != (manifest.ID == "codex") {
			t.Fatalf("unexpected proprietary manifest match for %s", manifest.ID)
		}
		linux := manifest
		linux.Platforms = []appcatalog.Platform{{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}}
		if earlierStandardManifestDigest(manifest, standardManifestDigest(linux)) {
			t.Fatalf("%s has a Linux-only manifest form", manifest.ID)
		}
		proprietary.Platforms = linux.Platforms
		if manifest.ID == "codex" && earlierStandardManifestDigest(manifest, standardManifestDigest(proprietary)) {
			t.Fatal("Codex has a proprietary Linux-only manifest form")
		}
	}
}

func TestStandardCatalogRejectsLegacyNodeBundleWithoutDarwinTargets(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	legacy := writeNodeRuntimeArtifactTargets(t, dir, "24.20.0", "linux-amd64", "linux-arm64")

	_, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: legacy.SHA256,
	})
	var rejection *store.OperatorRequestError
	if !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeCatalogArtifactMismatch {
		t.Fatalf("legacy Linux-only bundle preview error=%v; want %s", err, store.OperatorCodeCatalogArtifactMismatch)
	}
}

func standardCatalogPublishRequest(preview StandardCatalogManifestPreviewResult,
	key string,
) CatalogManifestPublishRequest {
	return CatalogManifestPublishRequest{
		Manifest: preview.Manifest, ConfirmPackageID: preview.Manifest.ID,
		ConfirmVersion: preview.Manifest.Version, PreviewDigest: preview.PreviewDigest,
		Reason: "add package to standard store", IdempotencyKey: key, Actor: verifiedDeploymentActor(),
	}
}

func TestStandardCatalogRejectsMissingOrIncompatibleNodeDependency(t *testing.T) {
	service, _, dir, openClawRecord := catalogManifestService(t)
	for _, version := range []string{"24.21.0", "23.1.0"} {
		node := writeNodeRuntimeArtifact(t, dir, version)
		if version == "23.1.0" {
			request := catalogManifestRequest(node, "not-used")
			request.Manifest = nodeRuntimeManifest(node)
			if _, err := service.PublishCatalogManifest(t.Context(), request); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, version := range []string{"24.21.0", "23.1.0"} {
		_, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
			ArtifactSHA256: openClawRecord.SHA256, NodeRuntimeVersion: version,
		})
		var rejection *store.OperatorRequestError
		if !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeCatalogDependencyInvalid {
			t.Fatalf("node=%s err=%v", version, err)
		}
	}
}

func TestStandardCatalogDurablyRejectsConfirmationAndPreviewMismatch(t *testing.T) {
	service, st, dir, _ := catalogManifestService(t)
	node := writeNodeRuntimeArtifact(t, dir, "24.21.0")
	preview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: node.SHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		code string
		edit func(*CatalogManifestPublishRequest)
	}{
		{"confirmation", store.OperatorCodeCatalogConfirmationMismatch, func(r *CatalogManifestPublishRequest) { r.ConfirmVersion = "24.20.0" }},
		{"preview", store.OperatorCodeCatalogPreviewStale, func(r *CatalogManifestPublishRequest) { r.PreviewDigest = "sha256:" + string(make([]byte, 64)) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := standardCatalogPublishRequest(preview, "standard-reject-"+test.name)
			test.edit(&request)
			for attempt := 0; attempt < 2; attempt++ {
				_, err := service.PublishStandardCatalogManifest(t.Context(), request)
				var rejection *store.OperatorRequestError
				if !errors.As(err, &rejection) || rejection.Code != test.code || rejection.Replayed != (attempt == 1) {
					t.Fatalf("attempt=%d err=%+v", attempt, err)
				}
			}
			var count int
			if err := st.DB().QueryRow(`SELECT COUNT(*) FROM operator_idempotency WHERE idempotency_key=?`, request.IdempotencyKey).Scan(&count); err != nil || count != 1 {
				t.Fatalf("receipt count=%d err=%v", count, err)
			}
		})
	}
}

func TestStandardCatalogReplayNeedsNoArtifactBytes(t *testing.T) {
	service, _, dir, _ := catalogManifestService(t)
	node := writeNodeRuntimeArtifact(t, dir, "24.21.0")
	preview, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: node.SHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := standardCatalogPublishRequest(preview, "standard-replay")
	first, err := service.PublishStandardCatalogManifest(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, node.SHA256+".tgz")); err != nil {
		t.Fatal(err)
	}
	replay, err := service.PublishStandardCatalogManifest(t.Context(), request)
	if err != nil || !replay.Replayed || replay.Record.Digest != first.Record.Digest ||
		replay.Record.PublishedAt != first.Record.PublishedAt {
		t.Fatalf("replay=%+v err=%v", replay, err)
	}
}

func TestStandardCatalogPreviewRejectsInvalidIdentity(t *testing.T) {
	service, _, _, _ := catalogManifestService(t)
	_, err := service.PreviewStandardCatalogManifest(t.Context(), StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: "bad", NodeRuntimeVersion: "24.21.0",
	})
	if !errors.Is(err, ErrInvalidStandardCatalogPreview) {
		t.Fatalf("err=%v", err)
	}
	_, err = service.PreviewStandardCatalogManifest(nil, StandardCatalogManifestPreviewRequest{
		ArtifactSHA256: string(make([]byte, 64)),
	})
	if !errors.Is(err, ErrInvalidStandardCatalogPreview) {
		t.Fatalf("nil context err=%v", err)
	}
}

// A standard catalog preview that refuses for a cause publish would also
// refuse for says the sentence publish says, not the bare code.
func TestStandardCatalogPreviewAndPublishGiveTheSameSentence(t *testing.T) {
	cases := []struct {
		name  string
		code  string
		setup func(t *testing.T, service *Service, dir string, openClaw artifact.Sidecar) (
			StandardCatalogManifestPreviewRequest, appcatalog.Manifest)
	}{
		{"artifact bytes removed", store.OperatorCodeCatalogArtifactUnavailable,
			func(t *testing.T, service *Service, dir string, _ artifact.Sidecar) (StandardCatalogManifestPreviewRequest, appcatalog.Manifest) {
				node := writeNodeRuntimeArtifact(t, dir, "24.21.0")
				manifest, err := service.standardManifestFromRecord(node, "")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(filepath.Join(dir, node.SHA256+".tgz")); err != nil {
					t.Fatal(err)
				}
				return StandardCatalogManifestPreviewRequest{ArtifactSHA256: node.SHA256}, manifest
			}},
		{"bundle lacks a platform", store.OperatorCodeCatalogArtifactMismatch,
			func(t *testing.T, service *Service, dir string, _ artifact.Sidecar) (StandardCatalogManifestPreviewRequest, appcatalog.Manifest) {
				node := writeNodeRuntimeArtifactTargets(t, dir, "24.21.0", "linux-amd64", "linux-arm64")
				manifest, err := service.standardManifestFromRecord(node, "")
				if err != nil {
					t.Fatal(err)
				}
				return StandardCatalogManifestPreviewRequest{ArtifactSHA256: node.SHA256}, manifest
			}},
		{"Node runtime outside engines.node", store.OperatorCodeCatalogDependencyInvalid,
			func(t *testing.T, service *Service, dir string, openClaw artifact.Sidecar) (StandardCatalogManifestPreviewRequest, appcatalog.Manifest) {
				node := writeNodeRuntimeArtifact(t, dir, "23.1.0")
				request := catalogManifestRequest(node, "sentence-old-node")
				request.Manifest = nodeRuntimeManifest(node)
				if _, err := service.PublishCatalogManifest(t.Context(), request); err != nil {
					t.Fatal(err)
				}
				manifest := catalogManifestForArtifact(openClaw)
				manifest.Dependencies = []appcatalog.PackageRef{{PackageID: "node-runtime", Version: node.Version}}
				return StandardCatalogManifestPreviewRequest{
					ArtifactSHA256: openClaw.SHA256, NodeRuntimeVersion: node.Version,
				}, manifest
			}},
		{"version bound to another manifest", store.OperatorCodeCatalogManifestConflict,
			func(t *testing.T, service *Service, dir string, openClaw artifact.Sidecar) (StandardCatalogManifestPreviewRequest, appcatalog.Manifest) {
				node := writeNodeRuntimeArtifact(t, dir, "24.21.0")
				nodePreview, err := service.PreviewStandardCatalogManifest(t.Context(),
					StandardCatalogManifestPreviewRequest{ArtifactSHA256: node.SHA256})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := service.PublishStandardCatalogManifest(t.Context(),
					standardCatalogPublishRequest(nodePreview, "sentence-node")); err != nil {
					t.Fatal(err)
				}
				if _, err := service.PublishCatalogManifest(t.Context(),
					catalogManifestRequest(openClaw, "sentence-openclaw-without-node")); err != nil {
					t.Fatal(err)
				}
				manifest, err := service.standardManifestFromRecord(openClaw, node.Version)
				if err != nil {
					t.Fatal(err)
				}
				return StandardCatalogManifestPreviewRequest{
					ArtifactSHA256: openClaw.SHA256, NodeRuntimeVersion: node.Version,
				}, manifest
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service, _, dir, openClaw := catalogManifestService(t)
			previewRequest, manifest := tc.setup(t, service, dir, openClaw)

			_, previewErr := service.PreviewStandardCatalogManifest(t.Context(), previewRequest)
			_, publishErr := service.PublishStandardCatalogManifest(t.Context(), standardCatalogPublishRequest(
				StandardCatalogManifestPreviewResult{Manifest: manifest, PreviewDigest: standardCatalogPreviewDigest(manifest)},
				"sentence-"+tc.code))
			var preview, publish *store.OperatorRequestError
			if !errors.As(previewErr, &preview) || !errors.As(publishErr, &publish) {
				t.Fatalf("preview err=%v publish err=%v", previewErr, publishErr)
			}
			if preview.Code != tc.code || publish.Code != tc.code {
				t.Fatalf("preview code=%q publish code=%q, want %q", preview.Code, publish.Code, tc.code)
			}
			if preview.Detail == preview.Code || preview.Detail != publish.Detail {
				t.Fatalf("code=%q: preview says %q, publish says %q", tc.code, preview.Detail, publish.Detail)
			}
		})
	}
}
