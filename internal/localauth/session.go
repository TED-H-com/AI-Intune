// Package localauth authenticates Hub-local operator sessions, independently of Tailscale.
package localauth

import (
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type Authorizer struct {
	Store  *store.Store
	Secure bool
	Names  operatorauth.CapabilityNames
}

func CookieName(secure bool) string {
	if secure {
		return "__Host-clawctl_session"
	}
	return "clawctl_session"
}

func New(st *store.Store, secure bool, prefix string) (*Authorizer, error) {
	names := operatorauth.CapabilityNames{View: "local/cap/clawctl-view", Operate: "local/cap/clawctl-operate", Admin: "local/cap/clawctl-admin"}
	if prefix != "" {
		var err error
		names, err = operatorauth.NamesForPrefix(prefix)
		if err != nil {
			return nil, err
		}
	}
	return &Authorizer{st, secure, names}, nil
}

func (a *Authorizer) Authorize(r *http.Request, required operatorauth.Permission) (*http.Request, operatorauth.Decision) {
	deny := operatorauth.Decision{HTTPStatus: 401, Code: operatorauth.Unauthenticated, Detail: "Operator authentication required"}
	cookie, err := r.Cookie(CookieName(a.Secure))
	if err != nil {
		return nil, deny
	}
	account, err := a.Store.LookupSession(cookie.Value)
	if err != nil {
		return nil, deny
	}
	p := AccountPrincipal(account, a.Names)
	// The peer host, as Tailscale sign-ins record it. A browser or script
	// opens a new connection for a retry, so the port must not make the same
	// operator look like a new source.
	p.SourceAddr = operatorauth.SourceHost(r.RemoteAddr)
	if !p.Has(required) {
		// The session is real; its role does not cover this route. Answer
		// 403 so the page says so instead of sending the user back to sign in.
		return nil, operatorauth.Decision{HTTPStatus: 403, Code: operatorauth.CapabilityRequired,
			Detail: "Your role (" + roleLabel(account.Role) + ") does not include " + required.String() + " permission. Ask an admin to change your role.", Principal: p}
	}
	switch required {
	case operatorauth.View:
		p.AuthorizedCapability = a.Names.View
	case operatorauth.Operate:
		p.AuthorizedCapability = a.Names.Operate
	case operatorauth.Admin:
		p.AuthorizedCapability = a.Names.Admin
	default:
		return nil, deny
	}
	return operatorauth.WithPrincipal(r, p), operatorauth.Decision{Allowed: true, HTTPStatus: 200, Code: operatorauth.Authorized, Principal: p}
}

// AccountPrincipal is shared by session and allowlisted chat adapters. Roles are
// resolved from the current account record, never supplied by a chat caller.
// A viewer holds View; an operator holds View and Operate; an admin holds all
// three. A disabled account or an unknown role holds none.
func AccountPrincipal(account store.HubAccount, names operatorauth.CapabilityNames) operatorauth.Principal {
	p := operatorauth.Principal{MFAVerifiedAt: account.SessionMFAVerifiedAt, NodeStableID: "local-session", DeviceName: "browser", TailnetUserID: "local:" + account.AccountID, TailnetUserLogin: account.Username, TailnetDisplayName: account.Username, AuthMethod: operatorauth.AuthMethodLocalAccountSession}
	if account.Disabled {
		return p
	}
	switch account.Role {
	case store.RoleAdmin:
		p.GrantedCapabilities = names
	case store.RoleOperator:
		p.GrantedCapabilities = operatorauth.CapabilityNames{View: names.View, Operate: names.Operate}
	case store.RoleViewer:
		p.GrantedCapabilities = operatorauth.CapabilityNames{View: names.View}
	}
	return p
}

func roleLabel(role string) string {
	if role == "" {
		return "none"
	}
	return role
}
