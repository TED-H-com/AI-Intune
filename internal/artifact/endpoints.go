package artifact

import (
	"net/url"
	"sort"
)

// HermesBlobRedirectHost is the one host a Docker Hub blob request may
// redirect a Hermes image fetch to.
const HermesBlobRedirectHost = "production.cloudfront.docker.com"

// What a Hub fetch reads from an endpoint.
const (
	EndpointMetadata            = "metadata"
	EndpointDownload            = "download"
	EndpointMetadataAndDownload = "metadata-download"
	EndpointToken               = "token"
)

// FetchEndpoint is one host the Hub contacts over HTTPS (port 443) when it
// fetches a package. A fetch refuses any other host, and refuses redirects
// except the two named here (Hermes blobs and BAT Server release assets).
type FetchEndpoint struct {
	// PackageID is the catalog name of the package the fetch is for.
	PackageID string
	// Host is the host name the Hub connects to.
	Host string
	// Reads says what the Hub reads there: one of the Endpoint constants.
	Reads string
}

// FetchEndpoints lists every host a production package fetch can contact, by
// package and then host. It is built from the same constants the fetchers pin,
// so a firewall allowlist taken from it matches what the Hub does.
func FetchEndpoints() []FetchEndpoint {
	endpoints := []FetchEndpoint{
		{"openclaw", originHost(ProductionRegistryOrigin), EndpointMetadataAndDownload},
		{"node-runtime", originHost(ProductionNodeDistributionOrigin), EndpointMetadataAndDownload},
		{"hermes-agent", originHost(ProductionHermesTokenOrigin), EndpointToken},
		{"hermes-agent", originHost(ProductionHermesRegistryOrigin), EndpointMetadataAndDownload},
		{"hermes-agent", HermesBlobRedirectHost, EndpointDownload},
		{"claude-code", originHost(ProductionClaudeCodeOrigin), EndpointMetadataAndDownload},
		{"codex", originHost(ProductionCodexOrigin), EndpointMetadataAndDownload},
		{"grok", originHost(ProductionRegistryOrigin), EndpointMetadataAndDownload},
		{"bat-server", originHost(ProductionBATServerOrigin), EndpointMetadata},
		{"bat-server", batServerReleaseDownloadHost, EndpointDownload},
		{"antigravity", originHost(ProductionAntigravityManifestOrigin), EndpointMetadata},
		{"antigravity", originHost(ProductionAntigravityDownloadOrigin), EndpointDownload},
	}
	assetHosts := make([]string, 0, len(batServerProductionAssetHosts))
	for host := range batServerProductionAssetHosts {
		assetHosts = append(assetHosts, host)
	}
	sort.Strings(assetHosts)
	for _, host := range assetHosts {
		endpoints = append(endpoints, FetchEndpoint{"bat-server", host, EndpointDownload})
	}
	sort.SliceStable(endpoints, func(i, j int) bool {
		if endpoints[i].PackageID != endpoints[j].PackageID {
			return endpoints[i].PackageID < endpoints[j].PackageID
		}
		return endpoints[i].Host < endpoints[j].Host
	})
	return endpoints
}

// FetchHosts lists each host in FetchEndpoints once, sorted.
func FetchHosts() []string {
	seen := map[string]bool{}
	var hosts []string
	for _, e := range FetchEndpoints() {
		if !seen[e.Host] {
			seen[e.Host] = true
			hosts = append(hosts, e.Host)
		}
	}
	sort.Strings(hosts)
	return hosts
}

func originHost(origin string) string {
	u, err := url.Parse(origin)
	if err != nil {
		panic("artifact: production origin does not parse: " + origin)
	}
	return u.Hostname()
}
