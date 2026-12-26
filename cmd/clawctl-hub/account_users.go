package main

import (
	"errors"
	"net/http"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/clientip"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

var userPatterns = []string{"GET /account/users", "POST /account/users/create", "POST /account/users/role", "POST /account/users/disable", "POST /account/users/enable", "POST /account/users/email", "POST /account/users/rename"}
var userActions = map[string]string{"create": "created", "role": "role-changed", "disable": "disabled", "enable": "enabled", "email": "email-changed", "rename": "renamed"}

// userNotices are the only sentences a redirect after a form can show; the
// query names a fixed key and never carries text of its own.
var userNotices = map[string]string{
	"updated=create":    "User created.",
	"updated=role":      "Role changed. It applies to the user's next request.",
	"updated=disable":   "User disabled and signed out.",
	"updated=enable":    "User enabled.",
	"updated=email":     "Email updated.",
	"updated=rename":    "Username changed.",
	"unchanged=role":    "No change: that user already has this role.",
	"unchanged=disable": "No change: that user was already disabled.",
	"unchanged=enable":  "No change: that user was already enabled.",
	"unchanged=email":   "No change: that user already has this email.",
	"unchanged=rename":  "No change: the new username is the same as the old one.",
}

// The refusals a signed-in admin can act on are named; every other failure,
// including reauthentication, keeps a common message for both credentials.
const (
	userFormRefused  = "Unable to update user; check credentials and user details"
	userRoleRequired = "Choose a role for the user: Admin, Operator or Viewer."
	userOwnRole      = "You cannot change your own role. Another admin can change it."
	userLastAdmin    = "That is the last active admin. Make another user an admin first."
)

var usersForm = web.NewAccountTemplate("users", `{{define "role-name"}}{{if eq . "admin"}}Admin{{else if eq . "operator"}}Operator{{else if eq . "viewer"}}Viewer{{else}}{{.}}{{end}}{{end}}{{define "role-select"}}<label>Role <select name="role" required><option value="">Choose a role</option><option value="admin">Admin</option><option value="operator">Operator</option><option value="viewer">Viewer</option></select></label>{{end}}{{template "account-head" "Users"}}<a href="/account/security">Account security</a><h1>Users</h1>{{if .Error}}<p role="alert">{{.Error}}</p>{{end}}{{if .Notice}}<p role="status">{{.Notice}}</p>{{end}}<div class="table-scroll"><table><tr><th>Username</th><th>Email</th><th>Role</th><th>Status</th><th>MFA enrolled</th><th>Created</th></tr>{{range .Users}}<tr><td>{{.Username}}</td><td>{{.Email}}</td><td>{{template "role-name" .Role}}</td><td>{{if .Disabled}}disabled{{else}}active{{end}}</td><td>{{if .MFAEnrolled}}yes{{else}}no{{end}}</td><td>{{.CreatedAt}}</td></tr>{{end}}</table></div><h2>Roles</h2><dl><dt>Admin</dt><dd>Everything, including users, service tokens, secrets, enrollment, profiles and new deployments.</dd><dt>Operator</dt><dd>Sees everything and runs day-to-day actions: continue, retry or skip a deployment batch, sync a device, collect diagnostics, open a terminal, run schedules and scripts, assign verifiers.</dd><dt>Viewer</dt><dd>Sees everything and changes only their own password and authenticator.</dd></dl>{{range .Actions}}<h2>{{if eq . "create"}}Create user{{else if eq . "role"}}Change role{{else if eq . "disable"}}Disable user{{else if eq . "enable"}}Enable user{{else if eq . "email"}}Update email{{else if eq . "rename"}}Rename user{{end}}</h2><form method="post" action="/account/users/{{.}}"><label>Username <input name="username" required maxlength="64"></label>{{if eq . "create"}}<label>Email (optional) <input name="email" maxlength="254"></label><label>Initial password <input type="password" name="initial_password" required minlength="12" maxlength="256"></label>{{template "role-select"}}{{end}}{{if eq . "role"}}{{template "role-select"}}{{end}}{{if eq . "email"}}<label>Email (empty clears) <input name="email" maxlength="254"></label>{{end}}{{if eq . "rename"}}<label>New username <input name="new_username" required maxlength="64"></label>{{end}}<p>Fresh MFA is needed for this sensitive account action.</p><label>Your current password <input type="password" name="password" required maxlength="256"></label><label>Your authenticator code <input name="code" maxlength="6" autocomplete="one-time-code"></label><button {{if eq . "disable"}}class="danger"{{end}}>{{if eq . "create"}}Create user{{else if eq . "role"}}Change role{{else if eq . "disable"}}Disable user{{else if eq . "enable"}}Enable user{{else if eq . "email"}}Update email{{else if eq . "rename"}}Rename user{{end}}</button></form>{{end}}{{template "account-foot" .}}`)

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
		render := func(message, notice string) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = usersForm.Execute(w, struct {
				Users   []store.HubAccount
				Error   string
				Notice  string
				Actions []string
			}{users, message, notice, []string{"create", "role", "disable", "enable", "email", "rename"}})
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
				message = limiter.retryMessage(w)
				w.WriteHeader(http.StatusTooManyRequests)
				render(message, "")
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
				message = confirmationFailure(actor.MFAEnrolled)
			} else {
				value := r.PostForm.Get("email")
				switch action {
				case "renamed":
					value = r.PostForm.Get("new_username")
				case "role-changed":
					value = r.PostForm.Get("role")
				}
				switch {
				case action == "created":
					err = st.CreateHubUser(r.PostForm.Get("username"), value, r.PostForm.Get("initial_password"), r.PostForm.Get("role"), id, meta)
				case action == "role-changed" && strings.EqualFold(strings.TrimSpace(r.PostForm.Get("username")), actor.Username):
					auditFailure("own role")
					message = userOwnRole
					err = store.ErrUserUpdate
				default:
					change, err = st.ChangeHubUser(action, r.PostForm.Get("username"), value, r.PostForm.Get("initial_password"), id, meta)
				}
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
				switch {
				case message != "":
				case errors.Is(err, store.ErrUserRole):
					message = userRoleRequired
				case errors.Is(err, store.ErrLastAdmin):
					message = userLastAdmin
				default:
					message = userFormRefused
				}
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
		render(message, notice)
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
