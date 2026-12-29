package web

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/channels"
	"github.com/TED-H-com/AI-Intune/internal/chat"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type channelRow struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
}
type channelsView struct {
	Inbound   []chat.Status          `json:"inbound"`
	Allowlist []store.ChatUser       `json:"allowlist,omitempty"`
	Approvals []store.ChatApproval   `json:"approvals"`
	Bots      []store.ChannelBot     `json:"bots"`
	Rows      []channelRow           `json:"channels"`
	Bindings  []store.ChannelBinding `json:"bindings"`
	// Revision is the channel settings revision the page was read at. Every
	// change form sends it back, so a change made from a stale page is
	// refused instead of undoing someone else's.
	Revision int64 `json:"revision"`
	// keys holds one Idempotency-Key for each change form on the page, by
	// the form's name. Only administrators see the forms, so viewers get
	// none.
	keys map[string]string
}

// channelForm is what one change form sends back besides its own fields.
type channelForm struct {
	Key      string
	Revision int64
}

// Form returns the key and revision for the change form with this name.
func (v *channelsView) Form(name string) channelForm {
	return channelForm{Key: v.keys[name], Revision: v.Revision}
}

// channelRefusalTexts say what to check when a channel settings change is
// refused, by the kind of change.
var channelRefusalTexts = map[string]map[string]localizedText{
	"channel": {
		store.OperatorCodeChannelInvalid:  localized("channels.refusal.update"),
		store.OperatorCodeChannelNotFound: localized("channels.refusal.not_found"),
	},
	"bot": {
		store.OperatorCodeChannelInvalid: localized("channels.refusal.bot"),
	},
	"allowlist": {
		store.OperatorCodeChannelInvalid: localized("channels.refusal.allowlist"),
	},
}

func (s *Server) channelRoutes(mux *http.ServeMux) []string {
	mux.HandleFunc("GET /channels", s.channelsPage)
	mux.HandleFunc("GET /v1/operator/channels", s.channelsPage)
	mux.Handle("POST /channels/test", s.protectForm("/channels", localized("channels.refusal.origin"), s.channelTest))
	mux.Handle("POST /channels/{operation}", s.protectForm("/channels", localized("channels.refusal.origin"), s.channelMutation))
	return []string{"GET /channels", "GET /v1/operator/channels", "POST /channels/test", "POST /channels/{operation}"}
}
func (s *Server) channelsPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !accessFromRequest(r).CanView {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/channels", localized("channels.refusal.access"))
		return
	}
	configs, e := s.store.Channels()
	if e != nil {
		s.fail(w, r, "channels unavailable", e)
		return
	}
	view := channelsView{Rows: []channelRow{}}
	if s.inbound != nil {
		view.Inbound = s.inbound.Status()
	}
	if accessFromRequest(r).CanAdmin {
		view.Allowlist, e = s.store.ChatUsers()
		if e != nil {
			s.fail(w, r, "allowlist unavailable", e)
			return
		}
	}
	view.Approvals, e = s.store.PendingChatApprovals(time.Now())
	if e != nil {
		s.fail(w, r, "approvals unavailable", e)
		return
	}
	for _, c := range configs {
		status, _ := channels.New(c, s.secretProvider).Health(r.Context())
		view.Rows = append(view.Rows, channelRow{c.ID, c.Kind, string(status)})
	}
	view.Bindings, e = s.store.ChannelBindings()
	if e != nil {
		s.fail(w, r, "bindings unavailable", e)
		return
	}
	view.Bots, e = s.store.ChannelBots()
	if e != nil {
		s.fail(w, r, "bots unavailable", e)
		return
	}
	if view.Revision, e = s.store.ChannelSettingsRevision(); e != nil {
		s.fail(w, r, "channel settings revision unavailable", e)
		return
	}
	if accessFromRequest(r).CanAdmin && r.URL.Path != "/v1/operator/channels" {
		if view.keys, e = channelFormKeys(&view); e != nil {
			s.fail(w, r, "form key unavailable", e)
			return
		}
	}
	if r.URL.Path == "/v1/operator/channels" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(view)
		return
	}
	s.render(w, r, "channels.html", page{Title: "Channels", TitleText: localized("channels.heading"), Nav: "channels", Channels: &view})
}

// channelFormKeys draws one Idempotency-Key for each change form the page
// shows: the four add forms and the remove button on each row.
func channelFormKeys(v *channelsView) (map[string]string, error) {
	names := []string{"save", "bind", "bot-save", "allow-save"}
	for _, c := range v.Rows {
		names = append(names, "remove/"+c.ID)
	}
	for _, b := range v.Bindings {
		names = append(names, "unbind/"+b.ChannelID+"/"+b.MachineID)
	}
	for _, b := range v.Bots {
		names = append(names, "bot-remove/"+b.Name)
	}
	for _, u := range v.Allowlist {
		names = append(names, "allow-remove/"+u.ChannelID+"/"+u.UserID)
	}
	keys := make(map[string]string, len(names))
	for _, name := range names {
		key, err := newFormKey(true, "web-channels")
		if err != nil {
			return nil, err
		}
		keys[name] = key
	}
	return keys, nil
}

// channelChangeForm checks what every channel form must carry: admin
// access, browser origin evidence and a readable form.
func (s *Server) channelChangeForm(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !accessFromRequest(r).CanAdmin {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/channels", localized("channels.refusal.access"))
		return false
	}
	// Require browser origin evidence as well as CrossOriginProtection.
	// Requests without either header fail closed.
	if r.Header.Get("Origin") == "" && r.Header.Get("Sec-Fetch-Site") != "same-origin" {
		s.renderRequestRefusal(w, r, http.StatusForbidden, "/channels", localized("channels.refusal.origin"))
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if e := r.ParseForm(); e != nil {
		s.renderRequestRefusal(w, r, http.StatusBadRequest, "/channels", localized("channels.refusal.form"))
		return false
	}
	return true
}

// channelMutation changes a destination, a binding, a bot or the chat
// allowlist. The form carries an Idempotency-Key and the settings revision
// the page was read at, so a resent form replays and a stale one is refused.
func (s *Server) channelMutation(w http.ResponseWriter, r *http.Request) {
	if !s.channelChangeForm(w, r) {
		return
	}
	c := channels.Config{ID: r.PostForm.Get("id"), Kind: r.PostForm.Get("kind"), TokenRef: r.PostForm.Get("token_ref"), ChatRef: r.PostForm.Get("chat_ref"), URLRef: r.PostForm.Get("url_ref"), SecretRef: r.PostForm.Get("secret_ref")}
	a := store.AuditEntry{}
	operator.ApplyActor(&a, operator.ActorFromRequest(r, operator.SourceKindWeb))
	change := store.ChannelSettingsChange{Operation: r.PathValue("operation"), Channel: c, MachineID: r.PostForm.Get("machine_id"), IdempotencyKey: r.PostForm.Get("idempotency_key"), ExpectedRevision: formRevision(r), Audit: a}
	kind, heading := "channel", localized("channels.failed.channel")
	switch change.Operation {
	case "allow-save", "allow-remove":
		kind, heading = "allowlist", localized("channels.failed.allowlist")
		change.User = store.ChatUser{ChannelID: r.PostForm.Get("id"), UserID: r.PostForm.Get("user_id"), AccountID: r.PostForm.Get("account_id")}
	case "bot-save", "bot-remove":
		kind, heading = "bot", localized("channels.failed.bot")
		change.Bot = store.ChannelBot{Name: r.PostForm.Get("name"), Kind: c.Kind, MachineID: r.PostForm.Get("machine_id"), AgentType: r.PostForm.Get("agent_type"), TokenRef: c.TokenRef, Status: r.PostForm.Get("status"), Notes: r.PostForm.Get("notes")}
	}
	if _, e := s.store.WriteChannelSettings(r.Context(), change); e != nil {
		s.renderSettingsWriteRefusal(w, r, e, "/channels", heading, channelRefusalTexts[kind])
		return
	}
	http.Redirect(w, r, "/channels", http.StatusSeeOther)
}

// channelTest sends a test message through one configured channel. It
// changes no Hub setting; the operator records the attempt and its result
// in the audit log.
func (s *Server) channelTest(w http.ResponseWriter, r *http.Request) {
	if !s.channelChangeForm(w, r) {
		return
	}
	configs, e := s.store.Channels()
	if e != nil {
		s.fail(w, r, "channels unavailable", e)
		return
	}
	id := r.PostForm.Get("id")
	for _, config := range configs {
		if config.ID == id {
			if e = s.operator.TestChannel(r.Context(), config, s.secretProvider, operator.ActorFromRequest(r, operator.SourceKindWeb)); e != nil {
				localizedHTTPError(w, r, http.StatusBadGateway, localized("channels.refusal.test"))
				return
			}
			http.Redirect(w, r, "/channels", http.StatusSeeOther)
			return
		}
	}
	s.renderRequestRefusal(w, r, http.StatusNotFound, "/channels", localized("channels.refusal.not_found"))
}

// ConfigureInbound installs the explicitly enabled provider front ends.
func (s *Server) ConfigureInbound(path string) error {
	cs, e := chat.Load(path)
	if e != nil {
		return e
	}
	s.inbound = chat.New(cs, s.store, s.operator, s.secretProvider)
	return nil
}
func (s *Server) InboundRoutes(mux *http.ServeMux) []string {
	const pattern = "POST /v1/channels/{id}/inbound"
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if s.inbound == nil {
			http.NotFound(w, r)
			return
		}
		s.inbound.ServeHTTP(w, r)
	})
	return []string{pattern}
}
