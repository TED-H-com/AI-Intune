package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/clientip"
	"github.com/TED-H-com/AI-Intune/internal/localauth"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

// Only the normalized code's digest survives startup; it is never persisted.
type setupCodeHash [sha256.Size]byte

func normalizeSetupCode(code string) string {
	return strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || unicode.IsSpace(r) {
			return -1
		}
		return r
	}, code))
}

func (h *setupCodeHash) matches(code string) bool {
	if h == nil {
		return false
	}
	sum := sha256.Sum256([]byte(normalizeSetupCode(code)))
	return subtle.ConstantTimeCompare(h[:], sum[:]) == 1
}

func initializeSetupCode(st *store.Store, config *cloudBoundaryConfig, printf func(string, ...any)) error {
	if config.mode != authModeLocal && config.mode != authModeBoth {
		return nil
	}
	n, err := st.CountAccounts()
	if err != nil || n != 0 {
		return err
	}
	code, provided := os.LookupEnv("CLAWCTL_SETUP_CODE")
	if provided {
		if len(normalizeSetupCode(code)) < 16 {
			return fmt.Errorf("CLAWCTL_SETUP_CODE must contain at least 16 characters excluding spaces and hyphens")
		}
	} else {
		var random [20]byte
		if _, err := rand.Read(random[:]); err != nil {
			return err
		}
		raw := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(random[:])
		var groups []string
		for i := 0; i < len(raw); i += 4 {
			groups = append(groups, raw[i:i+4])
		}
		code = strings.Join(groups, "-")
	}
	hash := setupCodeHash(sha256.Sum256([]byte(normalizeSetupCode(code))))
	config.setupCode = &hash
	config.setupCodeSupplied = provided
	if provided {
		printf("first-run setup: open %s/setup; the operator-provided setup code is required until the first admin is created", config.public.BaseURL())
	} else {
		printf("first-run setup: open %s/setup and enter setup code %s (valid until the first admin is created; restart the Hub to rotate it)", config.public.BaseURL(), code)
	}
	return nil
}

type sessionFirstAuthorizer struct {
	session  *localauth.Authorizer
	fallback operatorRequestAuthorizer
}

func (a sessionFirstAuthorizer) Authorize(r *http.Request, p operatorauth.Permission) (*http.Request, operatorauth.Decision) {
	// Never fall back after an invalid session cookie.
	if _, err := r.Cookie(localauth.CookieName(a.session.Secure)); err == nil || a.fallback == nil {
		return a.session.Authorize(r, p)
	}
	return a.fallback.Authorize(r, p)
}

func withSessionAuthorizer(st *store.Store, mode authMode, secure bool, prefix string, fallback operatorRequestAuthorizer) (operatorRequestAuthorizer, error) {
	if mode == authModeTailscale {
		return fallback, nil
	}
	a, err := localauth.New(st, secure, prefix)
	if err != nil {
		return nil, err
	}
	if mode == authModeLocal {
		fallback = nil
	}
	return sessionFirstAuthorizer{a, fallback}, nil
}

var accountRoutePatterns = []string{"GET /setup", "POST /setup", "GET /login", "POST /login", "POST /login/mfa", "POST /logout"}

func isAccountRoute(pattern string) bool {
	for _, p := range accountRoutePatterns {
		if p == pattern {
			return true
		}
	}
	return false
}

func safeLoginNext(next string) string {
	u, err := url.Parse(next)
	if err != nil || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") || u.Host != "" || u.IsAbs() {
		return "/"
	}
	return next
}

// The two rules are stated from the limits the store enforces. A password and
// a code count toward the same pause for one account and address; codes also
// count for the account across addresses.
func passwordPauseRule() string {
	return fmt.Sprintf("After %d failed attempts in a row from one address, sign-in for that account from that address pauses for %d minutes.", store.LoginFailureLimit, store.LoginLockDuration/time.Minute)
}

func factorPauseRule() string {
	hours := int(store.MFAAccountLockDuration / time.Hour)
	unit := "hours"
	if hours == 1 {
		unit = "hour"
	}
	return fmt.Sprintf("After %d failed codes in a row, authenticator codes for that account are locked for %d %s.", store.MFAAccountFailureLimit, hours, unit)
}

func confirmationFailure(factor bool) string {
	message := "Check your current password. " + passwordPauseRule()
	if factor {
		message = "Check your current password and code. " + passwordPauseRule() + " " + factorPauseRule()
	}
	return message
}

func registerAccountRoutes(mux *http.ServeMux, st *store.Store, ui *web.Server, authority string, resolver clientip.Resolver, cloud ...cloudBoundaryConfig) []string {
	boundary := newOperatorBoundary(http.NewServeMux(), nil, st, nil, authority, cloud...)
	limiter := newIPLimiter(10, 5)
	csrf := http.NewCrossOriginProtection()
	pending := newPendingLogins()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if boundary.authMode() != authModeLocal && boundary.authMode() != authModeBoth {
			http.NotFound(w, r)
			return
		}
		boundary.writeSecurityHeaders(w, r, operatorSecurityLocked)
		if !boundary.cloud.public.MatchesAuthority(r.Host) {
			http.Error(w, "Sign in at "+boundary.cloud.public.BaseURL(), 421)
			return
		}
		if err := csrf.Check(r); err != nil {
			http.Error(w, "Cross-origin request rejected", 403)
			return
		}
		ip := resolver.Resolve(r)
		metadata := store.AuditEntry{SourceAddr: ip, UserAgent: r.UserAgent()}
		setup := r.URL.Path == "/setup"
		if setup {
			n, err := st.CountAccounts()
			if err != nil {
				http.Error(w, "Authentication unavailable", 503)
				return
			}
			if n != 0 {
				http.NotFound(w, r)
				return
			}
		}
		secure := boundary.cloud.public.Scheme() == "https"
		cookie := func(token string, maxAge int) {
			http.SetCookie(w, &http.Cookie{Name: localauth.CookieName(secure), Value: token, Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode, MaxAge: maxAge})
		}
		if r.URL.Path == "/logout" {
			if c, err := r.Cookie(localauth.CookieName(secure)); err == nil {
				if err = st.RevokeSession(c.Value, metadata); err != nil {
					http.Error(w, "Logout unavailable", 503)
					return
				}
			}
			cookie("", -1)
			http.Redirect(w, r, "/login", 303)
			return
		}
		next := safeLoginNext(r.URL.Query().Get("next"))
		renderForm := func(message, username string) {
			ui.RenderAccountForm(w, web.AccountForm{
				Setup: setup, SetupCodeSupplied: boundary.cloud.setupCodeSupplied,
				Next: next, Error: message, Username: username,
			})
		}
		if r.Method == http.MethodGet {
			renderForm("", "")
			return
		}
		if !limiter.allow(ip) {
			message := limiter.retryMessage(w)
			w.WriteHeader(http.StatusTooManyRequests)
			if r.URL.Path == "/login/mfa" {
				renderMFAForm(w, message)
			} else {
				username := ""
				if setup {
					r.Body = http.MaxBytesReader(w, r.Body, 4096)
					username = r.PostFormValue("username")
				}
				renderForm(message, username)
			}
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "Invalid form", 400)
			return
		}
		next = safeLoginNext(r.Form.Get("next"))
		clearPending := func() {
			http.SetCookie(w, &http.Cookie{Name: "hub_pending_mfa", Value: "", Path: "/login", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode, MaxAge: -1})
		}
		signInEnded := func() {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			renderForm("This sign-in has ended. Sign in again.", "")
		}
		var account store.HubAccount
		var err error
		username := strings.ToLower(strings.TrimSpace(r.PostForm.Get("username")))
		if r.URL.Path == "/login/mfa" {
			c, cookieErr := r.Cookie("hub_pending_mfa")
			if cookieErr != nil {
				http.Error(w, "Pending login required", 401)
				return
			}
			login, ok := pending.get(c.Value, ip)
			if !ok {
				http.Error(w, "Pending login expired", 401)
				return
			}
			account = login.account
			next = login.next
			err = st.VerifyLoginSecondFactor(account, ip, r.PostForm.Get("code"), metadata)
			if err != nil {
				if errors.Is(err, store.ErrSessionAuth) {
					pending.consume(c.Value, ip)
					clearPending()
					signInEnded()
					return
				}
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(401)
				renderMFAForm(w, "That code was not accepted. Wait for the next code, or use a recovery code. "+passwordPauseRule()+" "+factorPauseRule())
				return
			}
			if !pending.consume(c.Value, ip) {
				http.Error(w, "Pending login expired", 401)
				return
			}
			clearPending()
		} else if setup {
			if !boundary.cloud.setupCode.matches(r.PostForm.Get("setup_code")) {
				err = store.ErrAccountAuth
			} else {
				account, err = st.CreateFirstAdmin(username, r.PostForm.Get("password"), metadata)
			}
		} else {
			account, err = st.VerifyPassword(username, r.PostForm.Get("password"), ip, metadata)
		}
		if err != nil {
			if setup && errors.Is(err, store.ErrAdminExists) {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(401)
			message := "Invalid username or password. " + passwordPauseRule()
			setupUsername := ""
			if setup {
				setupUsername = r.PostForm.Get("username")
				switch {
				case errors.Is(err, store.ErrAccountAuth):
					if boundary.cloud.setupCodeSupplied {
						message = "The setup code is incorrect. Enter the CLAWCTL_SETUP_CODE value this Hub was started with."
					} else {
						message = "The setup code is incorrect. Find the current code in the Hub log."
					}
				case errors.Is(err, store.ErrAccountUsername):
					message = "Choose a username of 3–64 characters from A–Z, a–z, 0–9, dots, underscores or hyphens."
				case errors.Is(err, store.ErrAccountPassword):
					message = "Choose a password of at least 12 characters and at most 256 bytes."
				default:
					message = "Admin creation failed. Try again."
				}
			}
			renderForm(message, setupUsername)
			return
		}
		if !setup && r.URL.Path != "/login/mfa" {
			enabled, e := st.MFAEnabled(account.AccountID)
			if e != nil {
				http.Error(w, "Authentication unavailable", 503)
				return
			}
			if enabled {
				token, e := pending.add(account, ip, next)
				if e != nil {
					http.Error(w, "Authentication unavailable", 503)
					return
				}
				http.SetCookie(w, &http.Cookie{Name: "hub_pending_mfa", Value: token, Path: "/login", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode, MaxAge: 300})
				renderMFAForm(w, "")
				return
			}
		}
		token, err := st.CreateSession(account, ip, r.UserAgent(), r.URL.Path == "/login/mfa")
		if err != nil {
			if r.URL.Path == "/login/mfa" {
				signInEnded()
				return
			}
			http.Error(w, "Session unavailable", 503)
			return
		}
		cookie(token, 7*24*60*60)
		if setup {
			next = "/account/security?enroll=1"
		} else if boundary.cloud.requireMFA {
			enabled, e := st.MFAEnabled(account.AccountID)
			if e != nil {
				http.Error(w, "Authentication unavailable", 503)
				return
			}
			if !enabled {
				next = "/account/security"
			}
		}
		http.Redirect(w, r, next, 303)
	})
	for _, p := range accountRoutePatterns {
		mux.Handle(p, web.DeclareAccountLanguage(handler))
	}
	return append([]string(nil), accountRoutePatterns...)
}

// Limits use clientip.Key on resolved client IPs. Idle buckets are pruned,
// and the map has a hard cap so arbitrary source IPs cannot grow memory forever.
// Eviction admits new clients; an evicted attacker only regains a fresh burst.
type ipBucket struct {
	tokens float64
	at     time.Time
}
type ipLimiter struct {
	now              func() time.Time
	mu               sync.Mutex
	buckets          map[string]ipBucket
	perSecond, burst float64
}

func newIPLimiter(perMinute, burst int) *ipLimiter {
	return &ipLimiter{now: time.Now, buckets: make(map[string]ipBucket), perSecond: float64(perMinute) / 60, burst: float64(burst)}
}

// An empty bucket refills one attempt in at most this many whole seconds.
func (l *ipLimiter) retryMessage(w http.ResponseWriter) string {
	seconds := int(math.Ceil(1 / l.perSecond))
	w.Header().Set("Retry-After", fmt.Sprint(seconds))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	return fmt.Sprintf("Too many attempts. Try again in %d seconds.", seconds)
}

func (l *ipLimiter) allow(remote string) bool { return l.allowWithCost(remote, true) }

func (l *ipLimiter) allowWithCost(remote string, consume bool) bool {
	ip := clientip.Key(remote)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b, ok := l.buckets[ip]
	if !ok {
		if len(l.buckets) >= 4096 {
			for k, v := range l.buckets {
				if now.Sub(v.at) > 10*time.Minute {
					delete(l.buckets, k)
				}
			}
			if len(l.buckets) >= 4096 {
				var oldest string
				var at time.Time
				for k, v := range l.buckets {
					if oldest == "" || v.at.Before(at) {
						oldest, at = k, v.at
					}
				}
				delete(l.buckets, oldest)
			}
		}
		b = ipBucket{l.burst, now}
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.perSecond)
	b.at = now
	allowed := b.tokens >= 1
	if allowed && consume {
		b.tokens--
	}
	l.buckets[ip] = b
	return allowed
}
func (l *ipLimiter) wrap(next http.HandlerFunc, resolver clientip.Resolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !l.allow(resolver.Resolve(r)) {
			w.Header().Set("Retry-After", "2")
			http.Error(w, "Too many attempts", 429)
			return
		}
		next(w, r)
	}
}

func runResetAdminPassword(args []string, in io.Reader) error {
	return runAdminPasswordCommand("reset-admin-password", args, in)
}

func runBootstrapAdmin(args []string, in io.Reader) error {
	return runAdminPasswordCommand("bootstrap-admin", args, in)
}

func runAdminPasswordCommand(command string, args []string, in io.Reader) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: clawctl-hub %s --db PATH --username U [action flags] (Hub stopped)\n", command)
		fs.PrintDefaults()
	}
	db := fs.String("db", "", "path to existing Hub database")
	username := fs.String("username", "", "admin username")
	var email, role string
	if command == "add-admin" || command == "add-user" {
		fs.StringVar(&email, "email", "", "optional email")
	}
	if command == "add-user" {
		fs.StringVar(&role, "role", "", "admin, operator (view and run actions) or viewer (view only)")
	}
	var disableMFA bool
	if command == "reset-admin-password" {
		fs.BoolVar(&disableMFA, "disable-mfa", false, "disable MFA during host password recovery")
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *db == "" || *username == "" || fs.NArg() != 0 {
		return fmt.Errorf("%s requires --db PATH --username U", command)
	}
	if command == "add-user" {
		if role == "" {
			return fmt.Errorf("add-user requires --role admin, operator or viewer")
		}
		var err error
		if role, err = store.NormalizeHubRole(role); err != nil {
			return err
		}
	}
	data, err := io.ReadAll(io.LimitReader(in, 259))
	if err != nil {
		return err
	}
	if len(data) > 258 {
		return fmt.Errorf("password must be at least 12 characters and at most 256 bytes")
	}
	password := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	st, err := openExisting(*db)
	if err != nil {
		return err
	}
	defer st.Close()
	if command == "add-admin" {
		return st.MutateHubUser("created", *username, email, password, "")
	}
	if command == "add-user" {
		return st.CreateHubUser(*username, email, password, role, "")
	}
	if command == "bootstrap-admin" {
		_, err := st.CreateFirstAdmin(*username, password)
		return err
	}
	if err := st.ResetAdminPassword(*username, password); err != nil {
		return err
	}
	if disableMFA {
		return st.DisableAdminMFA(strings.ToLower(strings.TrimSpace(*username)))
	}
	return nil
}

// Stop the Hub before using this host maintenance command.
func runRegenerateRecoveryCodes(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("regenerate-recovery-codes", flag.ContinueOnError)
	db := fs.String("db", "", "path to existing Hub database (stop the Hub first)")
	username := fs.String("username", "", "admin username")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *db == "" || *username == "" || fs.NArg() != 0 {
		return fmt.Errorf("regenerate-recovery-codes requires --db PATH --username U")
	}
	st, err := openExisting(*db)
	if err != nil {
		return err
	}
	defer st.Close()
	codes, err := st.RegenerateAdminRecoveryCodes(*username)
	if err != nil {
		return err
	}
	for _, code := range codes {
		if _, err := fmt.Fprintln(out, code); err != nil {
			return err
		}
	}
	return nil
}

// unchangedUserCommandText is what the host CLI prints when a command finds
// the account already in the asked state; the command still exits 0.
var unchangedUserCommandText = map[string]string{
	"disable-user": "No change: %s is already disabled.",
	"enable-user":  "No change: %s is already enabled.",
	"set-email":    "No change: %s already has this email.",
	"rename-user":  "No change: the new username is the same as %s.",
	"set-role":     "No change: %s already has this role.",
}

func runUserCommand(command string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: clawctl-hub %s --db PATH --username U [action flags] (Hub stopped)\n", command)
		fs.PrintDefaults()
	}
	db := fs.String("db", "", "existing Hub database; stop Hub first")
	username := fs.String("username", "", "username")
	email := fs.String("email", "", "email; empty clears")
	renamed := fs.String("new-username", "", "new username")
	role := fs.String("role", "", "admin, operator (view and run actions) or viewer (view only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	hasEmail := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "email" {
			hasEmail = true
		}
	})
	if *db == "" || *username == "" || fs.NArg() != 0 || (command == "set-email" && !hasEmail) || (command == "rename-user" && *renamed == "") || (command == "set-role" && *role == "") {
		return fmt.Errorf("%s requires --db PATH --username U and action flags", command)
	}
	st, err := openExisting(*db)
	if err != nil {
		return err
	}
	defer st.Close()
	action := map[string]string{"set-email": "email-changed", "rename-user": "renamed", "disable-user": "disabled", "enable-user": "enabled", "set-role": "role-changed"}[command]
	value := *email
	if command == "rename-user" {
		value = *renamed
	}
	if command == "set-role" {
		value = *role
	}
	change, err := st.ChangeHubUser(action, *username, value, "", "")
	if err != nil || !change.Unchanged {
		return err
	}
	_, err = fmt.Fprintf(out, unchangedUserCommandText[command]+"\n", strings.ToLower(strings.TrimSpace(*username)))
	return err
}
