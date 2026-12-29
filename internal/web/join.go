package web

import (
	"bytes"
	"encoding/json"
	"errors"
	joinscript "github.com/TED-H-com/AI-Intune/ops/join"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agenthub"
	"github.com/TED-H-com/AI-Intune/internal/clientip"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

func (s *Server) ConfigureJoinFromEnv() error {
	keys := &tailnet.JoinKeys{ClientID: os.Getenv("CLAWCTL_TAILSCALE_OAUTH_CLIENT_ID"), ClientSecret: os.Getenv("CLAWCTL_TAILSCALE_OAUTH_CLIENT_SECRET"), Tag: os.Getenv("CLAWCTL_TAILSCALE_JOIN_TAG")}
	if base := os.Getenv("CLAWCTL_TAILSCALE_API_BASE"); base != "" {
		// Never redirect production OAuth credentials through deployment env.
		if !strings.HasSuffix(os.Args[0], ".test") {
			return errors.New("Tailscale API base override is test-only")
		}
		keys.BaseURL = base
	}
	if err := keys.Validate(); err != nil {
		return err
	}
	s.operator.ConfigureJoinKeys(keys)
	return nil
}
func (s *Server) SetJoinClientIP(resolver clientip.Resolver) { s.joinClientIP = resolver }
func (s *Server) JoinPublicRoutes(mux *http.ServeMux) []string {
	patterns := []string{"GET /join.sh", "POST /v1/join/start", "POST /v1/join/poll", "GET /v1/join/bundle/{arch}", "GET /join.ps1", "GET /v1/ai-policy/helper/{target}"}
	mux.HandleFunc(patterns[4], s.joinPowerShell)
	mux.HandleFunc(patterns[0], s.joinScript)
	mux.HandleFunc(patterns[1], s.joinStart)
	mux.HandleFunc(patterns[2], s.joinPoll)
	mux.HandleFunc(patterns[3], s.joinBundle)
	mux.HandleFunc(patterns[5], func(w http.ResponseWriter, r *http.Request) {
		s.helpers.Download(w, r, time.Now())
	})
	return patterns
}
func (s *Server) joinRoutes(mux *http.ServeMux) []string {
	patterns := []string{"GET /machines/join", "POST /machines/join/decide", "GET /v1/operator/joins"}
	mux.HandleFunc(patterns[0], s.joinPage)
	mux.HandleFunc(patterns[1], s.joinDecide)
	mux.HandleFunc(patterns[2], s.joinList)
	return patterns
}
func validJoinHub(base string) bool {
	_, err := agenthub.Parse(base)
	return err == nil && strings.HasPrefix(base, "https://")
}

func (s *Server) joinScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !validJoinHub(s.hubBase) {
		http.Error(w, "Configure a public HTTPS Hub URL first", 503)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, strings.ReplaceAll(joinscript.Script, "@@CLAWCTL_PUBLIC_URL@@", s.hubBase))
}
func (s *Server) joinPowerShell(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !validJoinHub(s.hubBase) {
		http.Error(w, "Configure a public HTTPS Hub URL first", 503)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// Quote for a PowerShell single-quoted string, including valid URL apostrophes.
	_, _ = io.WriteString(w, strings.ReplaceAll(joinscript.PowerShell, "@@CLAWCTL_PUBLIC_URL@@", strings.ReplaceAll(s.hubBase, "'", "''")))
}

func joinJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func joinDecode(w http.ResponseWriter, r *http.Request, out any) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("Content-Type") != "application/json" {
		joinJSON(w, 415, map[string]string{"error": "JSON required"})
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	raw, err := io.ReadAll(r.Body)
	if err != nil || !joinObject(raw) {
		joinJSON(w, 400, map[string]string{"error": "Invalid request"})
		return false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil {
		joinJSON(w, 400, map[string]string{"error": "Invalid request"})
		return false
	}

	return true
}

// The device contract is a single object with unique, non-null fields.
func joinObject(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return false
		}
		seen[key] = true
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return false
		}
	}
	last, err := d.Token()
	if err != nil || last != json.Delim('}') {
		return false
	}
	return d.Decode(&struct{}{}) == io.EOF
}
func (s *Server) joinStart(w http.ResponseWriter, r *http.Request) {
	var req operator.JoinStart
	if !joinDecode(w, r, &req) {
		return
	}
	if !validJoinHub(s.hubBase) || s.agentBundles == nil {
		joinJSON(w, 503, map[string]string{"error": "Joining is not configured"})
		return
	}
	result, err := s.operator.StartJoin(req, s.joinClientIP.Resolve(r))
	if err != nil {
		status := 500
		var full *store.JoinQueueFullError
		if errors.As(err, &full) {
			w.Header().Set("Retry-After", strconv.Itoa(full.RetryAfter))
			joinJSON(w, 429, map[string]string{"error": "JOIN_QUEUE_FULL"})
			return
		}
		if errors.Is(err, operator.ErrJoinRate) {
			status = 429
			w.Header().Set("Retry-After", "60")
		}
		if errors.Is(err, operator.ErrJoinInput) {
			status = 400
		}
		joinJSON(w, status, map[string]string{"error": http.StatusText(status)})
		return
	}
	joinJSON(w, 200, result)
}
func (s *Server) joinPoll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Secret string `json:"device_secret"`
	}
	if !joinDecode(w, r, &req) {
		return
	}
	payload, status, err := s.operator.PollJoin(req.Secret)
	if err != nil {
		joinJSON(w, 500, map[string]string{"error": "Join unavailable"})
		return
	}
	if status != 200 {
		joinJSON(w, status, map[string]string{"state": payload.State})
		return
	}
	joinJSON(w, status, payload)
}
func (s *Server) joinBundle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	arch := r.PathValue("arch")
	secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	spec, found := lookupAgentBundleSpec(arch)
	if !ok || !found || !s.operator.JoinBundleAuthorized(secret, spec.OS, spec.Arch) {
		http.Error(w, "Download unavailable", 404)
		return
	}
	s.downloadAgentBundle(w, r)
}

type joinRow struct {
	store.JoinRequest
	DisplayName string
	Expires     localizedText
	// Key is the one-time key of this machine's own form. Only an
	// administrator's page draws keys.
	Key string
}

// joinExpires states the time left in whole minutes, never rounded up, and
// "in under a minute" in the last minute, so the operator knows whether there
// is time to compare the code and approve.
func joinExpires(left time.Duration) localizedText {
	if left < time.Minute {
		return localized("flows.join.expires_under_minute")
	}
	return localized("flows.join.expires_minutes", int(left/time.Minute))
}

// CanApprove reports whether the row can be approved: its installer is
// waiting and the request is not approved yet. Only such a row asks for a
// display name; every other row can only be rejected.
func (r joinRow) CanApprove() bool {
	return r.InstallerWaiting && r.State != "approved"
}

// Name is the device a decision on the row names: the approved name once
// approved, otherwise the suggested name.
func (r joinRow) Name() string {
	if r.ApprovedName != "" {
		return r.ApprovedName
	}
	return r.DisplayName
}

func (r joinRow) InstallerStatus() localizedText {
	status := localized("flows.join.unseen")
	if r.LastContactAt != nil {
		at := r.LastContactAt.Local().Format(time.DateTime)
		if r.InstallerWaiting {
			switch r.State {
			case "approved":
				return localized("flows.join.approved", r.ApprovedName, at)
			case "approval_expired":
				return localized("flows.join.approval_expired", at)
			default:
				return localized("flows.join.waiting", at)
			}
		}
		switch r.State {
		case "approved":
			status = localized("flows.join.approved_stale", r.ApprovedName, at)
		case "approval_expired":
			status = localized("flows.join.expired_stale", at)
		default:
			status = localized("flows.join.pending_stale", at)
		}
	}
	switch r.State {
	case "approved":
		return localized("flows.join.registration", status)
	case "approval_expired":
		return localized("flows.join.first_registration", status)
	}
	return status
}

type joinView struct {
	Rows        []joinRow
	FullNotice  displayText
	Command     string
	RootCommand string
	Tailnet     bool
	// Approvable counts the machines that can still be approved. Approve all
	// is drawn only when there are two or more.
	Approvable int
	// AllKey is the one-time key of the Approve all form.
	AllKey string
	// Rejected confirms the requests a reject just stopped.
	Rejected []localizedText
}

const joinExampleAccount = "sample-agent"

func (joinView) RootInstruction() localizedText {
	return localized("flows.join.root", joinExampleAccount, "agent")
}

// Headline counts the requests waiting for approval. Every listed request
// stays under it.
func (v joinView) Headline() localizedText {
	waiting := 0
	for _, row := range v.Rows {
		if row.WaitingForApproval() {
			waiting++
		}
	}
	switch {
	case len(v.Rows) == 0:
		return localized("flows.join.empty")
	case waiting == 0:
		return localized("flows.join.none_waiting")
	case waiting == 1:
		return localized("flows.join.waiting_count.one")
	}
	return localized("flows.join.waiting_count.other", waiting)
}

// joinRefusalTexts say what happened when a decision on a waiting machine
// is refused.
var joinRefusalTexts = map[string]localizedText{
	store.OperatorCodeJoinInstallerNotWaiting: localized("flows.join.refusal.installer_not_waiting"),
	store.OperatorCodeJoinNotWaiting:          localized("flows.join.refusal.not_waiting"),
	store.OperatorCodeRevisionConflict:        localized("flows.join.refusal.changed"),
}

// joinStandingText says where a request that no longer waits stands and
// what to do next.
func joinStandingText(standing store.JoinStanding) localizedText {
	at := consoleTime(standing.At)
	switch standing.State {
	case store.JoinStandingApproved:
		if standing.InstallerWaiting {
			return localized("flows.join.standing.approved", standing.Name, at)
		}
		return localized("flows.join.standing.approved_stopped", standing.Name, at)
	case store.JoinStandingCollected:
		return localized("flows.join.standing.collected", standing.Name, at)
	case store.JoinStandingRejected:
		return localized("flows.join.standing.rejected", at)
	case store.JoinStandingExpired:
		return localized("flows.join.standing.expired", at)
	case store.JoinStandingMissing:
		return localized("flows.join.standing.missing")
	}
	return localized("flows.join.refusal.not_waiting")
}

func (s *Server) joinPage(w http.ResponseWriter, r *http.Request) {
	rows, err := s.operator.ListJoins()
	if err != nil {
		s.fail(w, r, "Waiting machines unavailable", err)
		return
	}
	download := "curl -fsSL " + s.hubBase + "/join.sh | "
	view := &joinView{
		Command:     download + "sudo bash",
		RootCommand: download + "bash -s -- --user " + joinExampleAccount,
		Tailnet:     s.operator.JoinKeysConfigured(),
	}
	if expiry, full := store.JoinQueueFullUntil(rows); full {
		view.FullNotice = localized("flows.join.full", store.JoinQueueCapacity, expiry.Format("15:04"))
	}
	// A reject redirects here with the codes it rejected. Only a code that
	// is rejected now is confirmed, with the host it came from.
	seen := map[string]bool{}
	for _, code := range r.URL.Query()["rejected"] {
		if len(seen) == store.JoinQueueCapacity {
			break
		}
		if seen[code] {
			continue
		}
		seen[code] = true
		j, err := s.store.RejectedJoin(code)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			s.fail(w, r, "Waiting machines unavailable", err)
			return
		}
		view.Rejected = append(view.Rejected, localized("flows.join.rejected", j.Code, j.Hostname))
	}
	admin := accessFromRequest(r).CanAdmin
	for _, j := range rows {
		key, err := newFormKey(admin, "web-join")
		if err != nil {
			s.fail(w, r, "Waiting machines unavailable", err)
			return
		}
		row := joinRow{j, operator.JoinDisplayName(j.Hostname), joinExpires(time.Until(j.ExpiresAt)), key}
		view.Rows = append(view.Rows, row)
		if row.CanApprove() {
			view.Approvable++
		}
	}
	if view.AllKey, err = newFormKey(admin && view.Approvable > 1, "web-join"); err != nil {
		s.fail(w, r, "Waiting machines unavailable", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, "join.html", page{TitleText: localized("flows.join.page"), Nav: "machines-join", Join: view})
}
func (s *Server) joinList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.operator.ListJoins()
	if err != nil {
		joinJSON(w, 500, map[string]string{"error": "Waiting machines unavailable"})
		return
	}
	joinJSON(w, 200, operator.JoinRequestsResult{Requests: rows})
}
func (s *Server) joinDecide(w http.ResponseWriter, r *http.Request) {
	if !humanWebAdmin(r) {
		s.renderRefusal(w, r, http.StatusForbidden, "", "/machines/join", localized("flows.refusal.admin_required"), localized("flows.refusal.admin_session"))
		return
	}
	if !operatorWebForm(w, r, map[string]bool{"join_id": true, "display_name": true, "preview_digest": true}, "join_id", "display_name", "preview_digest", "decision", "monitor_only", "idempotency_key") {
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/machines/join", localized("flows.join.decision_failed"), localized("flows.join.refusal.form"))
		return
	}
	ids, names, digests := r.PostForm["join_id"], r.PostForm["display_name"], r.PostForm["preview_digest"]
	decision := r.PostForm.Get("decision")
	if len(ids) == 0 || len(ids) > store.JoinQueueCapacity || len(ids) != len(names) || len(digests) > len(ids) || (decision != "approve" && decision != "reject") {
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/machines/join", localized("flows.join.decision_failed"), localized("flows.join.refusal.selection"))
		return
	}
	// Reject does not use the mode, and rows that only offer Reject have no mode selector.
	monitorOnly, ok := ticketMode(r.PostForm["monitor_only"])
	if !ok && decision == "approve" {
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/machines/join", localized("flows.join.decision_failed"), localized("flows.join.choose_mode"))
		return
	}
	// One form carries one key; each machine in it gets its own key built
	// from it, so a repeated submit replays every decision the form made.
	formKey := r.PostForm.Get("idempotency_key")
	var decided []string
	for i, id := range ids {
		var bundle operator.JoinBundle
		if s.agentBundles != nil {
			if rows, err := s.operator.ListJoins(); err == nil {
				for _, row := range rows {
					if row.Code == id {
						key := row.OS + "-" + row.Arch
						bundle = operator.JoinBundle{URL: s.hubBase + "/v1/join/bundle/" + key, SHA256: s.agentBundles.items[key].SHA256}
					}
				}
			}
		}
		req := operator.JoinDecisionRequest{Code: id, DisplayName: names[i], Approve: decision == "approve", MonitorOnly: monitorOnly,
			Hub: s.hubBase, Bundle: bundle, Actor: operator.ActorFromRequest(r, operator.SourceKindWeb)}
		if i < len(digests) {
			req.PreviewDigest = digests[i]
		}
		if formKey != "" {
			req.IdempotencyKey = formKey + "/" + id
		}
		if _, err := s.operator.DecideJoin(r.Context(), req); err != nil {
			s.renderJoinRefusal(w, r, names[i], req.Approve, decided, err)
			return
		}
		decided = append(decided, names[i])
	}
	if decision == "reject" {
		http.Redirect(w, r, "/machines/join?"+url.Values{"rejected": ids}.Encode(), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/machines/join", http.StatusSeeOther)
}

// renderJoinRefusal names the machine and says why the decision on it was
// refused, in the page language. A failure that is not a refusal, such as an
// Agent download the Hub does not have, keeps the general sentence. When
// Approve all stopped partway, it also names the machines it had already
// approved, which stay approved.
func (s *Server) renderJoinRefusal(w http.ResponseWriter, r *http.Request, name string, approve bool, decided []string, err error) {
	heading := localized("flows.join.decide_failed")
	if !approve {
		heading = localized("flows.join.reject_failed")
	}
	status := http.StatusConflict
	detail := []displayText{localized("flows.join.decide_failed.detail")}
	var rejection *store.OperatorRequestError
	if errors.As(err, &rejection) {
		var code string
		status, code, _ = operator.HTTPError(err)
		detail = operatorRefusal(err)
		var notWaiting *store.JoinNotWaitingError
		if errors.As(err, &notWaiting) {
			detail[len(detail)-1] = joinStandingText(notWaiting.Standing)
		} else if text, ok := joinRefusalTexts[code]; ok {
			detail[len(detail)-1] = text
		} else if text, ok := settingsWriteRefusalTexts[code]; ok {
			detail[len(detail)-1] = text
		}
	}
	if len(decided) > 0 {
		detail = append(detail, localized("flows.join.refusal.earlier_approved", strings.Join(decided, ", ")))
	}
	// Those earlier approvals are saved, so the page does not say that
	// nothing changed.
	s.renderAction(w, r, status, actionResult{Subject: name, Back: "/machines/join", Changed: len(decided) > 0,
		Status: &actionStatus{Headline: heading, Detail: detail}})
}
