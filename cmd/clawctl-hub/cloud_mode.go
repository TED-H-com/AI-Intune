package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/operatorendpoint"
)

type authMode string

const (
	authModeTailscale authMode = "tailscale"
	authModeLocal     authMode = "local"
	authModeBoth      authMode = "both"
)

func parseAuthMode(raw string) (authMode, error) {
	switch authMode(raw) {
	case "", authModeTailscale:
		return authModeTailscale, nil
	case authModeLocal, authModeBoth:
		return authMode(raw), nil
	default:
		return "", fmt.Errorf("CLAWCTL_AUTH_MODE/--auth-mode must be tailscale, local, or both")
	}
}

// cloudBoundaryConfig contains only startup-validated origins, never proxy headers.
type cloudBoundaryConfig struct {
	requireMFA        bool
	adminMFAWindow    time.Duration
	setupCode         *setupCodeHash
	setupCodeSupplied bool
	mode              authMode
	public            operatorendpoint.PublicURL
	tailnetAuthority  string
}

func (c cloudBoundaryConfig) matches(host string) bool {
	if c.public.MatchesAuthority(host) {
		return true
	}
	canonical, ok := canonicalLiteralAuthority(host)
	return c.tailnetAuthority != "" && ok && canonical == c.tailnetAuthority
}

type denyOperatorAuthorizer struct{}

func (denyOperatorAuthorizer) Authorize(*http.Request, operatorauth.Permission) (*http.Request, operatorauth.Decision) {
	return nil, operatorauth.Decision{HTTPStatus: http.StatusUnauthorized, Code: operatorauth.Unauthenticated, Detail: "Operator authentication required"}
}

func configuredOperatorAuthorizer(mode authMode, listen, prefix string) (operatorRequestAuthorizer, error) {
	if mode == authModeLocal {
		return denyOperatorAuthorizer{}, nil
	}
	endpoint, err := operatorendpoint.ParseListen(listen)
	if err != nil {
		if mode == authModeBoth {
			return denyOperatorAuthorizer{}, nil
		}
		return nil, err
	}
	return operatorauth.New(operatorauth.Config{Destination: endpoint.Destination(), CapabilityPrefix: prefix})
}

func cloudConfiguration(mode authMode, listen string) (cloudBoundaryConfig, error) {
	endpoint, err := operatorendpoint.ParseCloudListen(listen)
	if err != nil {
		return cloudBoundaryConfig{}, err
	}
	port := endpoint.Port()
	nextStep := fmt.Sprintf("Set CLAWCTL_PUBLIC_URL=https://<hostname> when agents run on other machines, or CLAWCTL_PUBLIC_URL=http://127.0.0.1:%d with CLAWCTL_LISTEN=127.0.0.1:%d to try the Hub on this machine", port, port)
	raw := os.Getenv("CLAWCTL_PUBLIC_URL")
	if raw == "" {
		return cloudBoundaryConfig{}, fmt.Errorf("CLAWCTL_PUBLIC_URL is not set. %s", nextStep)
	}
	public, err := operatorendpoint.ParsePublicURL(raw)
	if err != nil {
		return cloudBoundaryConfig{}, fmt.Errorf("CLAWCTL_PUBLIC_URL must be an https:// origin, or http:// on a loopback address, with no path, query, or fragment. %s", nextStep)
	}
	if public.Scheme() == "http" && !endpoint.Destination().IsLoopback() {
		return cloudBoundaryConfig{}, fmt.Errorf("HTTP CLAWCTL_PUBLIC_URL requires a loopback CLAWCTL_LISTEN/--listen IP (127.0.0.0/8 or ::1); use HTTPS for non-loopback listeners")
	}
	required, err := mfaEnforcement(mode, nil)
	if err != nil {
		return cloudBoundaryConfig{}, err
	}
	window := operatorauth.DefaultAdminMFAWindow
	if raw, set := os.LookupEnv("CLAWCTL_ADMIN_MFA_WINDOW"); set {
		window, err = time.ParseDuration(raw)
		if err != nil || window <= 0 {
			return cloudBoundaryConfig{}, fmt.Errorf("CLAWCTL_ADMIN_MFA_WINDOW must be a positive duration (for example 12h)")
		}
	}
	config := cloudBoundaryConfig{public: public, mode: mode, requireMFA: required, adminMFAWindow: window}
	if mode == authModeBoth {
		if endpoint, err := operatorendpoint.ParseListen(listen); err == nil {
			config.tailnetAuthority = endpoint.Authority()
		}
	}
	return config, nil
}

const mfaDisabledWarning = "MFA enforcement disabled by CLAWCTL_REQUIRE_MFA=0; local admin accounts can sign in with a password only"

func mfaEnforcement(mode authMode, printf func(string, ...any)) (bool, error) {
	if mode == authModeTailscale {
		return false, nil
	}
	raw, set := os.LookupEnv("CLAWCTL_REQUIRE_MFA")
	if !set {
		return true, nil
	}
	switch strings.ToLower(raw) {
	case "1", "true", "on":
		return true, nil
	case "0", "false", "off":
		if printf != nil {
			printf("WARNING: %s", mfaDisabledWarning)
		}
		return false, nil
	default:
		return false, fmt.Errorf("CLAWCTL_REQUIRE_MFA must be 0/false/off or 1/true/on")
	}
}
