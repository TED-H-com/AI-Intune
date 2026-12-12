package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func TestArtifactFetchWebAntigravityPreviewNamesPublishedVersion(t *testing.T) {
	s, _ := newServer(t)
	const published = "1.2.15"
	fake := &fakeArtifactWebOperator{previewErr: &artifact.UpstreamVersionError{
		Name: "antigravity", Requested: "1.2.13", Published: published,
	}}
	s.artifactOperator = fake
	form := url.Values{"name": {"antigravity"}, "version": {"1.2.13"}, "reason": {"fetch the published CLI"}}
	for _, tc := range []struct{ tag, headline, sentence string }{
		{"en", "Fetch preview not created", "The registry only offers Antigravity " + published + ". Preview again with this version."},
		{"zh-Hant", "沒有建立 fetch preview", "上游目前只提供 Antigravity " + published + "；請用這個版本重新預覽。"},
	} {
		before := fake.previewCalls
		preview := postFormInLanguage(t, s, "/apps/artifact-fetches/preview", form, tc.tag)
		body := preview.Body.String()
		if preview.Code != http.StatusConflict || fake.previewCalls != before+1 || len(fake.applyCalls) != 0 ||
			!strings.Contains(body, tc.sentence) || !strings.Contains(body, tc.headline) {
			t.Fatalf("%s: status=%d calls=%d applies=%d body=%s", tc.tag, preview.Code, fake.previewCalls, len(fake.applyCalls), body)
		}
		assertOneLanguage(t, "fetch preview refusal", body, tc.tag)
	}
	status, text := artifactFetchWebError(fmt.Errorf("%w: hidden-upstream-9.9.9-not-a-version", artifact.ErrMetadataInvalid), true)
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		detail, err := text.render(locale)
		if err != nil || status != http.StatusBadGateway || strings.Contains(detail, "hidden-upstream") || strings.Contains(detail, "9.9.9") {
			t.Fatalf("status=%d detail=%q err=%v", status, detail, err)
		}
	}
}

func TestArtifactFetchWebAcceptsAntigravityTarget(t *testing.T) {
	s, _ := newServer(t)
	fake := &fakeArtifactWebOperator{
		operationID: "antigravity-fetch-operation",
		preview: operator.ArtifactFetchPreviewResult{
			SchemaVersion: operator.ArtifactFetchPreviewSchemaVersion, PolicyVersion: artifact.AntigravityFetchPolicyVersion,
			SourceKind: artifact.ArtifactSourceAntigravity, PreviewedAt: time.Now().UTC(),
			Name: "antigravity", Version: "1.2.14", RegistryOrigin: artifact.ProductionAntigravityManifestOrigin,
			SHA512Integrity: "sha512-" + strings.Repeat("A", 4), MaxBytes: artifact.DefaultAntigravityBundleMaxBytes,
			PreviewDigest: "sha256:" + strings.Repeat("a", 64), EnqueueAllowed: true, Blockers: []string{},
		},
	}
	s.artifactOperator = fake
	preview := postForm(t, s, "/apps/artifact-fetches/preview", url.Values{
		"name": {"antigravity"}, "version": {"1.2.14"}, "reason": {"official antigravity bundle"},
	})
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), "antigravity@1.2.14") {
		t.Fatalf("status=%d body=%s", preview.Code, preview.Body.String())
	}
	fake.preview.RegistryOrigin = artifact.ProductionRegistryOrigin
	foreign := postForm(t, s, "/apps/artifact-fetches/preview", url.Values{
		"name": {"antigravity"}, "version": {"1.2.14"}, "reason": {"official antigravity bundle"},
	})
	if foreign.Code != http.StatusInternalServerError || len(fake.applyCalls) != 0 ||
		strings.Contains(foreign.Body.String(), artifact.ProductionRegistryOrigin) {
		t.Fatalf("foreign origin status=%d applies=%d body=%s", foreign.Code, len(fake.applyCalls), foreign.Body.String())
	}
}
