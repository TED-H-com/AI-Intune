package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/signin"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type signinSessionView struct {
	store.SigninSession
	DisplayName string
	Update      model.SigninUpdate
	Active      bool
	MonitorOnly bool
	// Status replaces the state label and reason when the page has a fuller
	// sentence for this attempt; NextStep follows either.
	Status, NextStep *localizedText
}
type signinsPage struct {
	Channels            []string
	NotificationChannel string
	// NotificationKey and NotificationRevision let the notification form
	// replay safely and refuse a change made after the page was drawn.
	NotificationKey        string
	NotificationRevision   int64
	Groups, Healthy, Saved []store.SigninGroup
	// NotInstalled holds the accounts whose CLI the latest probe did not find
	// on the machine. They need no sign-in, so they are listed apart.
	NotInstalled   []store.SigninGroup
	Sessions       []signinSessionView
	Manage, Active bool
	MonitorOnly    bool
	Needs          int
	// SignedIn counts the machine rows listed under Signed in.
	SignedIn int
}

// signinRead is what the dashboard knows about sign-ins: the machines that
// need one, or the error that kept Sign-ins from being read.
type signinRead struct {
	Needs map[string]bool
	Err   error
}

// readSignins reads the machines that need a sign-in by the rule the Sign-ins
// page and clawctl-hub signins count.
func (s *Server) readSignins() signinRead {
	groups, err := s.operator.Signins()
	if err != nil {
		log.Printf("failed to read sign-ins (overview displays normally): %v", err)
		return signinRead{Err: err}
	}
	needs := make(map[string]bool)
	for _, h := range store.NeedingSignin(groups...) {
		needs[h.MachineID] = true
	}
	return signinRead{Needs: needs}
}

func (s *Server) signinRoutes(mux *http.ServeMux) []string {
	routes := []string{"GET /signins", "GET /v1/operator/signins", "POST /signins/start", "POST /signins/{session}/code", "POST /signins/{session}/cancel", "POST /signins/notifications"}
	mux.HandleFunc(routes[0], s.signinsPage)
	mux.HandleFunc(routes[1], s.signinsPage)
	guard := s.protectForm("/signins", localized("signins.refusal.same_origin"), s.signinMutation)
	for _, route := range routes[2:] {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			guard.ServeHTTP(w, r)
		})
	}
	return routes
}
func (s *Server) signinsPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !accessFromRequest(r).CanView {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/signins", localized("signins.refusal.view"))
		return
	}
	groups, e := s.operator.SigninDetails()
	if e != nil {
		localizedHTTPError(w, r, http.StatusInternalServerError, localized("signins.refusal.unavailable"))
		return
	}
	if r.URL.Path == "/v1/operator/signins" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(groups)
		return
	}
	_ = s.store.ExpireSignins()
	view := &signinsPage{Manage: humanWebAdmin(r)}
	configs, _ := s.store.Channels()
	for _, c := range configs {
		view.Channels = append(view.Channels, c.ID)
	}
	setting, err := s.store.SigninNotificationSetting()
	if err != nil {
		localizedHTTPError(w, r, http.StatusInternalServerError, localized("signins.refusal.unavailable"))
		return
	}
	view.NotificationChannel, view.NotificationRevision = setting.ChannelID, setting.Revision
	if view.NotificationKey, err = newFormKey(view.Manage, "web-signin-notifications"); err != nil {
		localizedHTTPError(w, r, http.StatusInternalServerError, localized("signins.refusal.unavailable"))
		return
	}
	for _, g := range groups {
		view.Needs += g.Needs
		if g.SavedSigninIssue != "" {
			view.Saved = append(view.Saved, g)
			continue
		}
		installed, absent := splitSigninGroup(g)
		if len(absent.Hosts) > 0 {
			view.NotInstalled = append(view.NotInstalled, absent)
		}
		if len(installed.Hosts) == 0 {
			continue
		}
		healthy := true
		for _, h := range installed.Hosts {
			if h.Status != "ok" {
				healthy = false
			}
		}
		if healthy {
			view.Healthy = append(view.Healthy, installed)
			view.SignedIn += len(installed.Hosts)
		} else {
			view.Groups = append(view.Groups, installed)
		}
	}
	sessions, e := s.store.SigninSessions()
	if e != nil {
		localizedHTTPError(w, r, http.StatusInternalServerError, localized("signins.refusal.unavailable"))
		return
	}
	now := time.Now()
	for _, v := range sessions {
		if v.CreatedAt.Before(now.Add(-15 * time.Minute)) {
			continue
		}
		monitorOnly := s.store.MachineExecutionAllowed(v.MachineID) != nil
		active := !monitorOnly && (v.State == "pending" || v.State == "started" || v.State == "waiting_for_code" || v.State == "submitted")
		view.Active = view.Active || active
		// Login URLs and device codes are only shown to a human administrator.
		u := model.SigninUpdate{}
		if view.Manage && !monitorOnly {
			u = s.store.SigninDisplay(v.ID)
		}
		name := s.store.DisplayName(v.MachineID)
		session := signinSessionView{SigninSession: v, DisplayName: name, Update: u, Active: active, MonitorOnly: monitorOnly}
		switch {
		case v.State == "pending":
			session.Status = s.signinQueued(v.MachineID, name, now)
		case v.State == "failed" && v.Reason == store.SigninExitFailedReason:
			session.Status, session.NextStep = signinExitFailed(v, name)
		}
		view.Sessions = append(view.Sessions, session)
	}
	s.render(w, r, "signins.html", page{Title: "Sign-ins", TitleText: localized("signins.title"), Nav: "signins", Signins: view})
}

// signinQueued says whose check-in a queued sign-in waits for: when that
// check-in is due, or since when the device has been silent once it is
// unreachable, by the schedule the device page shows.
func (s *Server) signinQueued(machine, name string, now time.Time) *localizedText {
	text := localized("signins.queued", name)
	schedule, ok, err := s.store.NextCheckin(machine, now)
	switch {
	case err != nil || !ok:
	case !now.After(schedule.DueBy):
		text = localized("signins.queued.due", name, schedule.DueBy.Local().Format("15:04:05"))
	case now.After(schedule.Deadline):
		text = localized("signins.queued.silent", name, schedule.Last.Local().Format("2006-01-02 15:04"))
	}
	return &text
}

// signinExitFailed names the command whose exit failed a sign-in, its exit
// status when the agent reported one, and where to run it to read why.
func signinExitFailed(v store.SigninSession, name string) (status, next *localizedText) {
	command := signin.Command(v.CLI)
	if command == "" {
		return nil, nil
	}
	if v.ExitStatus != nil {
		text := localized("signins.failed.exit_status", command, *v.ExitStatus, command, name)
		return &text, nil
	}
	text := localized("signins.failed.next_step", command, name)
	return nil, &text
}

// signinNotificationRefusalTexts names the refusals only the notification
// form can get.
var signinNotificationRefusalTexts = map[string]localizedText{
	store.OperatorCodeChannelNotFound: localized("signins.refusal.channel"),
}

func (s *Server) signinMutation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !humanWebAdmin(r) {
		s.renderRefusal(w, r, http.StatusForbidden, "", "/signins", localized("flows.refusal.admin_required"), localized("flows.refusal.admin_session"))
		return
	}
	p, _ := operatorauth.PrincipalFromContext(r.Context())
	if p.AuthMethod == operatorauth.AuthMethodLocalAccountSession && !p.ActionMFAAuthorized && !operatorauth.MFAWithin(p.MFAVerifiedAt, time.Now(), operatorauth.DangerousMFAWindow) {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/signins", localized("signins.refusal.mfa"))
		return
	}
	if r.Header.Get("Origin") == "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/signins", localized("signins.refusal.same_origin"))
		return
	}
	if !operatorWebForm(w, r, map[string]bool{"target": true}, "target", "session", "signin_code", "channel", "idempotency_key", "expected_revision") {
		s.renderRequestRefusal(w, r, http.StatusBadRequest, "/signins", localized("signins.refusal.form"))
		return
	}
	a := store.AuditEntry{}
	operator.ApplyActor(&a, operator.ActorFromRequest(r, operator.SourceKindWeb))
	if r.URL.Path == "/signins/notifications" {
		out, e := s.store.SetSigninNotificationChannel(r.Context(), store.SigninNotificationWrite{
			ChannelID: r.PostForm.Get("channel"), ExpectedRevision: formRevision(r),
			IdempotencyKey: r.PostForm.Get("idempotency_key"), Audit: a,
		})
		if e != nil {
			s.renderSettingsWriteRefusal(w, r, e, "/signins", localized("signins.notify.failed"), signinNotificationRefusalTexts)
			return
		}
		if out.Replayed {
			w.Header().Set("Idempotency-Replayed", "true")
		}
	} else if r.URL.Path == "/signins/start" {
		// Targets are opaque row references resolved against the canonical summary,
		// never arbitrary commands, paths, CLI names or account-home directories.
		targets := r.PostForm["target"]
		if len(targets) == 0 || len(targets) > 50 {
			s.renderRequestRefusal(w, r, http.StatusBadRequest, "/signins", localized("signins.refusal.target"))
			return
		}
		groups, e := s.operator.Signins()
		if e != nil {
			localizedHTTPError(w, r, http.StatusInternalServerError, localized("signins.refusal.unavailable"))
			return
		}
		for _, target := range targets {
			found := false
			for _, g := range groups {
				for _, h := range g.Hosts {
					if target == signinTarget(h) {
						v, e := s.store.StartSignin(r.Context(), h.MachineID, h.CLI, h.Slot, a)
						if errors.Is(e, store.ErrSigninVersionUnread) {
							s.renderRequestRefusal(w, r, http.StatusConflict, "/signins", localized("signins.refusal.version_unread"))
							return
						}
						if e != nil {
							s.renderRequestRefusal(w, r, http.StatusConflict, "/signins", localized("signins.refusal.active"))
							return
						}
						found = true
						s.store.DispatchSignins(v.MachineID)
					}
				}
			}
			if !found {
				s.renderRequestRefusal(w, r, http.StatusBadRequest, "/signins", localized("signins.refusal.target_missing"))
				return
			}
		}
	} else {
		id := r.PathValue("session")
		op := "cancel"
		if r.URL.Path == "/signins/"+id+"/code" {
			op = "code"
		}
		code := r.PostForm.Get("signin_code")
		r.PostForm.Del("signin_code")
		r.Form.Del("signin_code")
		if e := s.store.SigninAction(r.Context(), id, op, code, a); e != nil {
			s.renderRequestRefusal(w, r, http.StatusConflict, "/signins", localized("signins.refusal.ended"))
			return
		}
		sessions, _ := s.store.SigninSessions()
		for _, v := range sessions {
			if v.ID == id {
				s.store.DispatchSignins(v.MachineID)
				break
			}
		}
	}
	http.Redirect(w, r, "/signins", http.StatusSeeOther)
}
func signinTarget(h store.SigninHost) string {
	return h.MachineID + ":" + h.CLI + ":" + string(rune('0'+h.Slot))
}

// signinLabelIDs name the catalog label of each sign-in session state and
// account status.
var signinLabelIDs = map[string]string{
	"saved_signin_invalid": "machine.credential.saved_invalid",
	"pending":              "signins.state.pending", "started": "signins.state.started",
	"waiting_for_code": "signins.state.waiting_for_code", "submitted": "signins.state.submitted",
	"done": "signins.state.done", "failed": "signins.state.failed", "expired": "signins.state.expired",
	"cancelled": "signins.state.cancelled", "ok": "signins.state.ok", "expiring": "signins.state.expiring",
	"logged_out": "signins.state.logged_out", "failing": "signins.state.failing", "unknown": "signins.state.unknown",
}

func signinLabelID(state string) string {
	if id, ok := signinLabelIDs[state]; ok {
		return id
	}
	return "signins.state.unknown"
}

// signinReasonTexts translate the closed set of sentences the store records
// as a sign-in session's reason.
var signinReasonTexts = map[string]localizedText{
	"Sign-in completed":                               localized("signins.reason.success"),
	store.SigninExitFailedReason:                      localized("signins.reason.exit_failed"),
	"Sign-in timed out":                               localized("signins.reason.timeout"),
	"Sign-in cancelled":                               localized("signins.reason.cancelled"),
	"Agent connection interrupted":                    localized("signins.reason.delivery_failed"),
	"Four sign-ins are already running":               localized("signins.reason.limit"),
	"The CLI could not be started":                    localized("signins.reason.start_failed"),
	"Finish in a browser on that machine is required": localized("signins.reason.browser_required"),
	"You are not logged into Antigravity":             localized("signins.reason.logged_out"),
	"The CLI exited but no saved sign-in was found":   localized("signins.reason.not_configured"),
}

// signinReasonText is a session reason in the page's language. A sentence
// outside the closed set shows as written on English pages.
func signinReasonText(reason string) displayText {
	if text, ok := signinReasonTexts[reason]; ok {
		return text
	}
	return englishSourceText{reason, localized("signins.reason.other")}
}

// splitSigninGroup parts an account's machines into those that have the CLI
// and those whose latest probe did not find it.
func splitSigninGroup(g store.SigninGroup) (installed, absent store.SigninGroup) {
	installed, absent = g, g
	installed.Hosts, absent.Hosts = nil, nil
	absent.Needs = 0
	for _, h := range g.Hosts {
		if h.NotInstalled {
			absent.Hosts = append(absent.Hosts, h)
		} else {
			installed.Hosts = append(installed.Hosts, h)
		}
	}
	return installed, absent
}

func signinNeeds(status string) bool {
	return status == "logged_out" || status == "failing" || status == "expiring"
}

// SigninRefreshScript pauses reloads while a pasted code is being entered.
const SigninRefreshScript = `setInterval(function () {
  const inputs = document.querySelectorAll('input[name="signin_code"]');
  for (const input of inputs) {
    if (input === document.activeElement || input.value.length > 0) return;
  }
  window.location.reload();
}, 5000);`

func SigninRefreshScriptHash() string {
	sum := sha256.Sum256([]byte(SigninRefreshScript))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

func init() {
	funcs["signinRefreshScript"] = func() template.JS { return template.JS(SigninRefreshScript) }
}
