package web

import (
	"net"
	"net/http"
	"net/url"

	"github.com/TED-H-com/AI-Intune/internal/agenthub"
	"github.com/TED-H-com/AI-Intune/internal/artifact"
)

// networkRequirementsPath is the console page that says what a firewall has
// to allow for this Hub and its devices. docs/NETWORK-REQUIREMENTS.md says the
// same, and both take the package fetch hosts from artifact.FetchEndpoints.
const networkRequirementsPath = "/tenant/network"

// networkRequirementsDoc is the docs page the console links for the details
// this page leaves out.
const networkRequirementsDoc = "https://github.com/TED-H-com/AI-Intune/blob/main/docs/NETWORK-REQUIREMENTS.md"

type networkRequirementsView struct {
	// HubAddress is the host and port devices connect to, taken from the
	// Hub's public address, or empty when none is set.
	HubAddress string
	// HubURL is the Hub's public address as it is configured.
	HubURL string
	// HubLoopback says that address is on the Hub's own computer, so no
	// other device can reach it.
	HubLoopback bool
	// Fetches are the hosts a package fetch contacts, by package and host.
	Fetches []networkFetchRow
	// FetchHosts lists each fetch host once, for a firewall allowlist.
	FetchHosts []string
	// Optional are the connections that exist only when a feature is on.
	Optional []networkOptionalRow
	DocURL   string
}

// networkFetchRow is one row of the package fetch table. Reads is a catalog
// id, so the page says what is read there in its own language.
type networkFetchRow struct {
	PackageID string
	Host      string
	Reads     string
}

// networkOptionalRow is one connection that exists only when its feature is
// turned on. Host is a literal host name, or empty when HostText (a catalog
// id) describes an address the operator sets.
type networkOptionalRow struct {
	Host     string
	HostText string
	Feature  string
	Setting  string
}

var networkFetchReads = map[string]string{
	artifact.EndpointMetadata:            "network.reads.metadata",
	artifact.EndpointDownload:            "network.reads.download",
	artifact.EndpointMetadataAndDownload: "network.reads.metadata_download",
	artifact.EndpointToken:               "network.reads.token",
}

// networkOptionalRows follows the "Hub optional connections" table of
// docs/NETWORK-REQUIREMENTS.md.
var networkOptionalRows = []networkOptionalRow{
	{Host: "api.telegram.org", Feature: "network.optional.telegram", Setting: "network.setting.notify_channels"},
	{Host: "discord.com", Feature: "network.optional.discord", Setting: "network.setting.channels"},
	{HostText: "network.host.webhook", Feature: "network.optional.webhook", Setting: "network.setting.notify_channels"},
	{HostText: "network.host.ping", Feature: "network.optional.ping", Setting: "network.setting.ping"},
	{Host: "api.github.com", Feature: "network.optional.filer", Setting: "network.setting.filer"},
	{Host: "api.tailscale.com", Feature: "network.optional.tailscale", Setting: "network.setting.tailscale"},
	{HostText: "network.host.object_storage", Feature: "network.optional.object_storage", Setting: "network.setting.object_storage"},
	{HostText: "network.host.bitwarden", Feature: "network.optional.bitwarden", Setting: "network.setting.bitwarden"},
}

func buildNetworkRequirements(hubBase string) networkRequirementsView {
	view := networkRequirementsView{HubURL: hubBase, Optional: networkOptionalRows, DocURL: networkRequirementsDoc}
	if u, err := url.Parse(hubBase); err == nil && u.Host != "" {
		port := u.Port()
		if port == "" {
			port = map[string]string{"https": "443", "http": "80"}[u.Scheme]
		}
		view.HubAddress = u.Hostname()
		if port != "" {
			view.HubAddress = net.JoinHostPort(u.Hostname(), port)
		}
		view.HubLoopback = agenthub.Loopback(hubBase)
	}
	for _, e := range artifact.FetchEndpoints() {
		view.Fetches = append(view.Fetches, networkFetchRow{PackageID: e.PackageID, Host: e.Host, Reads: networkFetchReads[e.Reads]})
	}
	view.FetchHosts = artifact.FetchHosts()
	return view
}

// networkRequirements is the console page that lists what a firewall has to
// allow, with the address devices use to reach this Hub.
func (s *Server) networkRequirements(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL != nil && (r.URL.ForceQuery || r.URL.RawQuery != "") {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("network.refusal.query"))
		return
	}
	view := buildNetworkRequirements(s.hubBase)
	s.render(w, r, "network_requirements.html", page{
		TitleText: localized("network.page"), Nav: "tenant-network",
		NetworkRequirements: &view,
	})
}
