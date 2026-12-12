// Package agenthub accepts the hub_url an agent may enroll against.
//
// The agent and the Hub both read this rule: the agent before it sends an
// enrollment token, the Hub before it hands out a ticket or installer that
// carries its URL. This package does not change operator authentication.
package agenthub

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/operatorendpoint"
)

// loopbackHosts are the only plain-HTTP Hub hosts outside a tailnet. Traffic
// to them never leaves the machine, so a Hub and an agent on one machine can
// enroll without TLS.
var loopbackHosts = []string{"127.0.0.1", "[::1]"}

// Parse returns the canonical hub URL for a new enrollment.
//
// http:// is either a loopback host from loopbackHosts with an optional port,
// or the operator endpoint contract (literal Tailscale IP and an explicit
// port). https:// is a hostname, optional port, and no path. One trailing
// slash is removed. An explicit port is kept as written.
func Parse(raw string) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return "", errors.New("agent hub: URL is empty or has surrounding whitespace")
	}
	if strings.HasPrefix(raw, "http://") {
		if hub, ok := parseLoopback(raw); ok {
			return hub, nil
		}
		endpoint, err := operatorendpoint.ParseBaseURL(raw)
		if err != nil {
			return "", errors.New("agent hub: http URL must be http://127.0.0.1:<port> on the Hub's machine or http://<tailscale-ip>:<port>; use https://<hostname> for a remote Hub")
		}
		return endpoint.BaseURL(), nil
	}
	if !strings.HasPrefix(raw, "https://") {
		return "", errors.New("agent hub: URL must be https://<hostname>, http://127.0.0.1:<port>, or http://<tailscale-ip>:<port>")
	}
	return parseTunnel(raw)
}

func parseLoopback(raw string) (string, bool) {
	rest := strings.TrimSuffix(strings.TrimPrefix(raw, "http://"), "/")
	for _, host := range loopbackHosts {
		if rest == host {
			return "http://" + rest, true
		}
		if port, ok := strings.CutPrefix(rest, host+":"); ok && canonicalPort(port) {
			return "http://" + rest, true
		}
	}
	return "", false
}

// Loopback reports whether hub, a URL Parse returned, reaches only a Hub on the
// agent's own machine.
func Loopback(hub string) bool {
	_, ok := parseLoopback(hub)
	return ok
}

// CheckPublicURL reports whether agents accept base, the Hub's
// CLAWCTL_PUBLIC_URL, at enrollment. The Hub hands out tickets and installers
// only when it passes. A refusal is a *PublicURLRefusal naming the values to
// set instead.
func CheckPublicURL(base string) error {
	if _, err := Parse(base); err == nil {
		return nil
	}
	refusal := &PublicURLRefusal{PublicURL: base}
	if u, err := url.Parse(base); err == nil && u.Scheme == "http" {
		hub, listen := "http://127.0.0.1", "127.0.0.1:80"
		if port := u.Port(); port != "" {
			hub, listen = hub+":"+port, "127.0.0.1:"+port
		}
		refusal.LoopbackPublicURL, refusal.LoopbackListen = hub, listen
	}
	return refusal
}

// PublicURLRefusal is a CLAWCTL_PUBLIC_URL that agents refuse at enrollment.
// An http:// URL can only stay on the Hub's own machine, so LoopbackPublicURL
// and LoopbackListen are the loopback values to set. Every other refused URL
// needs the Hub's https:// DNS name, and both are empty.
type PublicURLRefusal struct {
	PublicURL         string
	LoopbackPublicURL string
	LoopbackListen    string
}

func (r *PublicURLRefusal) Error() string {
	if r.LoopbackPublicURL != "" {
		return fmt.Sprintf("Agents cannot enroll at CLAWCTL_PUBLIC_URL=%s. Set CLAWCTL_PUBLIC_URL=%s and CLAWCTL_LISTEN=%s, then restart the Hub.", r.PublicURL, r.LoopbackPublicURL, r.LoopbackListen)
	}
	return fmt.Sprintf("Agents cannot enroll at CLAWCTL_PUBLIC_URL=%s. Set CLAWCTL_PUBLIC_URL to the Hub's https:// DNS name, such as https://hub.example.com, then restart the Hub.", r.PublicURL)
}

func parseTunnel(raw string) (string, error) {
	if strings.ContainsAny(raw, "@?#") {
		return "", errors.New("agent hub: URL must not include userinfo, a query, or a fragment")
	}
	if strings.HasSuffix(raw, "/") {
		raw = strings.TrimSuffix(raw, "/")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", errors.New("agent hub: https URL is not a hostname")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return "", errors.New("agent hub: URL must not include a query or fragment")
	}
	if u.Path != "" && u.Path != "/" {
		return "", errors.New("agent hub: URL must not include a path")
	}
	if strings.Contains(raw, "/") {
		// A leftover slash means the caller sent more than one trailing slash
		// or a path that url.Parse folded. Either form is rejected.
		rest := strings.TrimPrefix(raw, "https://")
		if strings.Contains(rest, "/") {
			return "", errors.New("agent hub: URL must not include a path")
		}
	}
	host := u.Hostname()
	if host == "" || strings.Contains(host, ":") {
		return "", errors.New("agent hub: https URL is not a hostname")
	}
	canonicalHost, err := canonicalTunnelHost(host)
	if err != nil {
		return "", err
	}
	port := u.Port()
	if port == "" {
		return "https://" + canonicalHost, nil
	}
	if !canonicalPort(port) {
		return "", errors.New("agent hub: port is not an explicit non-zero port")
	}
	// Keep a port the caller wrote, including 443. Do not add one they omitted.
	if !strings.Contains(u.Host, ":") {
		return "", errors.New("agent hub: port is not explicit")
	}
	return "https://" + canonicalHost + ":" + port, nil
}

func canonicalTunnelHost(host string) (string, error) {
	lower := strings.ToLower(host)
	if !tunnelHostname(lower) {
		return "", errors.New("agent hub: https URL must be a DNS hostname")
	}
	return lower, nil
}

func tunnelHostname(host string) bool {
	if host == "" || len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	letter := false
	for i := 0; i < len(host); i++ {
		c := host[i]
		if c >= 'a' && c <= 'z' {
			letter = true
		}
	}
	if !letter {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "localhost" || !dnsLabel(label) {
			return false
		}
	}
	return true
}

func dnsLabel(label string) bool {
	if label == "" || len(label) > 63 {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func canonicalPort(port string) bool {
	if port == "" || len(port) > 5 {
		return false
	}
	if len(port) > 1 && port[0] == '0' {
		return false
	}
	n := 0
	for i := 0; i < len(port); i++ {
		c := port[i]
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return n >= 1 && n <= 65535
}
