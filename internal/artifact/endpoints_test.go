package artifact

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFetchEndpointsCoverEveryPackageOnce(t *testing.T) {
	endpoints := FetchEndpoints()
	byPackage := map[string]int{}
	seen := map[string]bool{}
	for _, e := range endpoints {
		key := e.PackageID + " " + e.Host
		if seen[key] {
			t.Errorf("duplicate endpoint %s", key)
		}
		seen[key] = true
		byPackage[e.PackageID]++
		if e.Host == "" || strings.ContainsAny(e.Host, "/:") {
			t.Errorf("%s: host %q is not a bare host name", e.PackageID, e.Host)
		}
		switch e.Reads {
		case EndpointMetadata, EndpointDownload, EndpointMetadataAndDownload, EndpointToken:
		default:
			t.Errorf("%s %s: unknown reads %q", e.PackageID, e.Host, e.Reads)
		}
	}
	for name := range previewTargets {
		if byPackage[name] == 0 {
			t.Errorf("package %s has no fetch endpoint", name)
		}
	}
	for name := range byPackage {
		if _, ok := previewTargets[name]; !ok {
			t.Errorf("endpoint names %s, which the Hub cannot fetch", name)
		}
	}
	for _, host := range []string{"registry.npmjs.org", "nodejs.org", "downloads.claude.ai", "releases.openai.com",
		"auth.docker.io", "registry-1.docker.io", HermesBlobRedirectHost, "api.github.com", "github.com",
		"objects.githubusercontent.com", "release-assets.githubusercontent.com", "storage.googleapis.com"} {
		found := false
		for _, h := range FetchHosts() {
			found = found || h == host
		}
		if !found {
			t.Errorf("FetchHosts lacks %s", host)
		}
	}
}

// TestProductionFetchesDialOnlyListedHosts builds the production fetcher with
// a dialer that records each host and refuses the connection, then previews
// every package. Each host a preview tries first must be listed for it.
func TestProductionFetchesDialOnlyListedHosts(t *testing.T) {
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}
	var mu sync.Mutex
	var dialed []string
	refused := errors.New("dial refused by test")
	transport := &http.Transport{DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || port != "443" {
			t.Errorf("dial %q is not host:443", addr)
		}
		mu.Lock()
		dialed = append(dialed, host)
		mu.Unlock()
		return nil, refused
	}}
	fetcher, err := newFetcher(fetcherConfig{
		artifactsDir: filepath.Join(t.TempDir(), "artifacts"), registryURL: ProductionRegistryOrigin,
		client: &http.Client{Transport: transport}, metadataMax: 1 << 20, artifactMax: 1 << 20,
		metadataTimeout: 5 * time.Second, downloadTimeout: 5 * time.Second, now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]map[string]bool{}
	for _, e := range FetchEndpoints() {
		if listed[e.PackageID] == nil {
			listed[e.PackageID] = map[string]bool{}
		}
		listed[e.PackageID][e.Host] = true
	}
	for name, version := range previewTargets {
		mu.Lock()
		dialed = nil
		mu.Unlock()
		if _, err := fetcher.PreviewPlan(t.Context(), name, version); err == nil {
			t.Errorf("%s: preview succeeded with every dial refused", name)
		}
		mu.Lock()
		got := append([]string(nil), dialed...)
		mu.Unlock()
		if len(got) == 0 {
			t.Errorf("%s: preview dialed nothing", name)
		}
		for _, host := range got {
			if !listed[name][host] {
				t.Errorf("%s: preview dialed %s, which FetchEndpoints does not list for it", name, host)
			}
		}
	}
}
