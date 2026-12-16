package main

import (
	"net/http"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/clientip"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

var userPatterns = []string{"GET /account/users", "POST /account/users/create", "POST /account/users/disable", "POST /account/users/enable", "POST /account/users/email", "POST /account/users/rename"}
var userActions = map[string]string{"create": "created", "disable": "disabled", "enable": "enabled", "email": "email-changed", "rename": "renamed"}

// userNotices are the only sentences a redirect after a form can show; the
// query names a fixed key and never carries text of its own.
var userNotices = map[string]string{
	"updated=create":    "Admin created.",
	"updated=disable":   "Admin disabled and signed out.",
	"updated=enable":    "Admin enabled.",
	"updated=email":     "Email updated.",
	"updated=rename":    "Username changed.",
	"unchanged=disable": "No change: that admin was already disabled.",
	"unchanged=enable":  "No change: that admin was already enabled.",
	"unchanged=email":   "No change: that admin already has this email.",
	"unchanged=rename":  "No change: the new username is the same as the old one.",
}

var usersForm = web.NewAccountTemplate("users", `{{template "account-head" "Admin users"}}<a href="/account/security">Account security</a><h1>Admin users</h1>{{if .Error}}<p role="alert">{{.Error}}</p>{{end}}{{if .Notice}}<p role="status">{{.Notice}}</p>{{end}}<div class="table-scroll"><table><tr><th>Username</th><th>Email</th><th>Role</th><th>Status</th><th>MFA enrolled</th><th>Created</th></tr>{{range .Users}}<tr><td>{{.Username}}</td><td>{{.Email}}</td><td>{{.Role}}</td><td>{{if .Disabled}}disabled{{else}}active{{end}}</td><td>{{if .MFAEnrolled}}yes{{else}}no{{end}}</td><td>{{.CreatedAt}}</td></tr>{{end}}</table></div>{{range .Actions}}<h2>{{if eq . "create"}}Create admin{{else if eq . "disable"}}Disable user{{else if eq . "enable"}}Enable user{{else if eq . "email"}}Update email{{else if eq . "rename"}}Rename user{{end}}</h2><form method="post" action="/account/users/{{.}}"><label>Username <input name="username" required maxlength="64"></label>{{if eq . "create"}}<label>Email (optional) <input name="email" maxlength="254"></label><label>Initial password <input type="password" name="initial_password" required minlength="12" maxlength="256"></label>{{end}}{{if eq . "email"}}<label>Email (empty clears) <input name="email" maxlength="254"></label>{{end}}{{if eq . "rename"}}<label>New username <input name="new_username" required maxlength="64"></label>{{end}}<p>Fresh MFA is needed for this sensitive account action.</p><label>Your current password <input type="password" name="password" required maxlength="256"></label><label>Your authenticator code <input name="code" maxlength="6" autocomplete="one-time-code"></label><button {{if eq . "disable"}}class="danger"{{end}}>{{if eq . "create"}}Create admin{{else if eq . "disable"}}Disable user{{else if eq . "enable"}}Enable user{{else if eq . "email"}}Update email{{else if eq . "rename"}}Rename user{{end}}</button></form>{{end}}{{template "account-foot" .}}`)

func registerUserRoutes(mux *http.ServeMux, st *store.Store, resolver clientip.Resolver, cloud ...cloudBoundaryConfig) []string {
	limiter := newIPLimiter(10, 5)
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		p, ok := operatorauth.PrincipalFromContext(r.Context())
		if !ok || p.AuthMethod != operatorauth.AuthMethodLocalAccountSession {
			http.NotFound(w, r)
			return
		}
		id := strings.TrimPrefix(p.StableSubject(), "local-user:")
		users, err := st.ListHubUsers()
		if err != nil {
			http.Error(w, "Account unavailable", 503)
			return
		}
		var actor store.HubAccount
		for _, a := range users {
			if a.AccountID == id {
				actor = a
			}
		}
		if actor.AccountID == "" || actor.Disabled || actor.Role != "admin" {
			http.NotFound(w, r)
			return
		}
		message, notice := "", ""
		if r.Method == "POST" {
			key := strings.TrimPrefix(r.URL.Path, "/account/users/")
			action := userActions[key]
			var change store.HubUserChange
			ip := resolver.Resolve(r)
			meta := store.AuditEntry{SourceAddr: ip, UserAgent: r.UserAgent()}
			auditFailure := func(detail string, resolvers ...clientip.Resolver) {
				_ = st.RecordAudit(store.AuditEntry{Action: store.AuditAction("hub-user-" + action), AuthSubject: p.StableSubject(), AuthMethod: p.AuthMethod, Subject: r.PostForm.Get("username"), Detail: detail, OK: false, SourceAddr: ip, UserAgent: r.UserAgent()})
			}
			if !limiter.allow(ip) {
				auditFailure("rate limited")
				http.Error(w, "Too many attempts", 429)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			err = r.ParseForm()
			if err == nil {
				var verified store.HubAccount
				verified, err = st.VerifyPassword(actor.Username, r.PostForm.Get("password"), ip, meta)
				if err == nil && verified.AccountID != id {
					err = store.ErrAccountAuth
				}
			}
			enabled := false
			if err == nil {
				enabled, err = st.MFAEnabled(id)
			}
			if err == nil && enabled {
				err = st.VerifyAdminTOTP(id, ip, r.PostForm.Get("code"), meta)
			}
			if err == nil && !enabled && len(cloud) > 0 && cloud[0].requireMFA {
				err = store.ErrAccountAuth
			}
			if err != nil {
				auditFailure("reauthentication or form rejected")
			} else {
				value := r.PostForm.Get("email")
				if action == "renamed" {
					value = r.PostForm.Get("new_username")
				}
				change, err = st.ChangeHubUser(action, r.PostForm.Get("username"), value, r.PostForm.Get("initial_password"), id, meta)
				if err == nil && !change.Unchanged && (action == "disabled" || action == "enabled") {
					// A challenge started before disable must not complete after re-enable.
					target := strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
					for _, a := range users {
						if a.Username == target {
							purgePendingLoginsForAccount(a.AccountID)
						}
					}
				}
			}
			if err != nil {
				message = "Unable to update user; check credentials and user details"
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(400)
			} else {
				result := "updated"
				if change.Unchanged {
					result = "unchanged"
				}
				http.Redirect(w, r, "/account/users?"+result+"="+key, 303)
				return
			}
		} else {
			q := r.URL.Query()
			notice = userNotices["updated="+q.Get("updated")]
			if notice == "" {
				notice = userNotices["unchanged="+q.Get("unchanged")]
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = usersForm.Execute(w, struct {
			Users   []store.HubAccount
			Error   string
			Notice  string
			Actions []string
		}{users, message, notice, []string{"create", "disable", "enable", "email", "rename"}})
	}
	for _, pattern := range userPatterns {
		mux.Handle(pattern, web.DeclareAccountLanguage(http.HandlerFunc(handler)))
	}
	return userPatterns
}

// Boundary failures record the authenticated actor and rejected action. Service
// token targets are extracted from a bounded form and validated before auditing.
func recordUserBoundaryFailure(st *store.Store, r *http.Request, detail string, resolvers ...clientip.Resolver) {
	if st == nil || r.Method != http.MethodPost {
		return
	}
	p, ok := operatorauth.PrincipalFromContext(r.Context())
	if !ok || p.AuthMethod != operatorauth.AuthMethodLocalAccountSession {
		return
	}
	if r.URL.Path == "/account/service-tokens/create" || r.URL.Path == "/account/service-tokens/revoke" || r.URL.Path == "/account/service-tokens/routes" {
		var resolver clientip.Resolver
		if len(resolvers) > 0 {
			resolver = resolvers[0]
		}
		entry, _ := serviceTokenManagementMetadata(nil, r, p, resolver)
		entry.Detail = detail
		_ = st.RecordAudit(entry)
		return
	}
	action, ok := userActions[strings.TrimPrefix(r.URL.Path, "/account/users/")]
	if !ok {
		return
	}
	_ = st.RecordAudit(store.AuditEntry{Action: store.AuditAction("hub-user-" + action), AuthSubject: p.StableSubject(), AuthMethod: p.AuthMethod, Subject: r.URL.Path, Detail: detail, SourceAddr: p.SourceAddr, UserAgent: r.UserAgent(), OK: false})
}
