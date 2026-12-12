package artifact

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// previewTargets lists every package the Hub can fetch with a version its
// validator accepts.
var previewTargets = map[string]string{
	"openclaw": fetchTestVersion, "node-runtime": "22.11.0", "hermes-agent": "1.2.3",
	"claude-code": "2.0.0", "codex": "0.50.0", "grok": "1.0.0", "bat-server": "1.0.0",
	"antigravity": "1.2.14",
}

func newReachTestFetcher(t *testing.T, originURL string, client *http.Client) *Fetcher {
	t.Helper()
	fetcher, err := newFetcher(fetcherConfig{
		artifactsDir: filepath.Join(t.TempDir(), "artifacts"), registryURL: originURL, client: client,
		nodeOriginURL: originURL, claudeOriginURL: originURL, codexOriginURL: originURL,
		hermesRegistryURL: originURL, hermesTokenOriginURL: originURL, batServerOriginURL: originURL,
		antigravityManifestOriginURL: originURL, antigravityDownloadOriginURL: originURL,
		metadataMax: 1 << 20, artifactMax: 1 << 20, metadataTimeout: 5 * time.Second,
		downloadTimeout: 5 * time.Second, allowHTTP: true, now: func() time.Time { return fetchTestNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	return fetcher
}

func TestPreviewPlanReportsUnreachableSource(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	originURL, client := server.URL, server.Client()
	server.Close()
	fetcher := newReachTestFetcher(t, originURL, client)
	for name, version := range previewTargets {
		_, err := fetcher.PreviewPlan(t.Context(), name, version)
		if !errors.Is(err, ErrRegistryUnreachable) || errors.Is(err, ErrMetadataInvalid) {
			t.Errorf("%s@%s: err=%v, want ErrRegistryUnreachable", name, version, err)
		}
	}
}

func TestPreviewPlanReportsMissingVersion(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	fetcher := newReachTestFetcher(t, server.URL, server.Client())
	for name, version := range previewTargets {
		_, err := fetcher.PreviewPlan(t.Context(), name, version)
		if name == "antigravity" {
			// Antigravity manifests carry no version in their address, so a 404
			// there is a broken source, and a version mismatch has its own error.
			if !errors.Is(err, ErrMetadataInvalid) || errors.Is(err, ErrVersionNotFound) {
				t.Errorf("%s@%s: err=%v, want ErrMetadataInvalid", name, version, err)
			}
			continue
		}
		if !errors.Is(err, ErrVersionNotFound) || errors.Is(err, ErrMetadataInvalid) {
			t.Errorf("%s@%s: err=%v, want ErrVersionNotFound", name, version, err)
		}
	}
}

func TestPreviewPlanKeepsOtherStatusesAsInvalidMetadata(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	fetcher := newReachTestFetcher(t, server.URL, server.Client())
	for name, version := range previewTargets {
		_, err := fetcher.PreviewPlan(t.Context(), name, version)
		if !errors.Is(err, ErrMetadataInvalid) || errors.Is(err, ErrVersionNotFound) || errors.Is(err, ErrRegistryUnreachable) {
			t.Errorf("%s@%s: err=%v, want ErrMetadataInvalid", name, version, err)
		}
	}
}
