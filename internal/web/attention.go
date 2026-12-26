package web

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type attentionRow struct {
	store.FindingItem
	Group, Checked bool
	What           displayText
	Links          []attentionLink
	Job            displayText
}
type attentionLink struct{ Href, Label string }
type attentionPage struct {
	Write                      bool
	Needs, Quiet, Resolved     []attentionRow
	More                       store.FindingCounts
	Disk, Loops, Checks, Joins int
	Preview                    *store.FindingReceipt
	Request                    store.FindingRequest
	Key, Machine               string
	Saved                      bool
	Refusal                    *attentionControls
}

type attentionControls struct {
	Locale                      navigationLocaleView
	Machine, Choice, Reason     string
	Visible, Quiet, FocusReason bool
	Alert                       displayText
}

func (p *attentionPage) Controls(locale navigationLocaleView, quiet bool) attentionControls {
	c := attentionControls{Quiet: quiet}
	if p.Refusal != nil && p.Refusal.Quiet == quiet {
		c = *p.Refusal
	}
	c.Machine, c.Locale = p.Machine, locale
	c.Visible = c.Alert != nil || quiet && len(p.Quiet) > 0 || !quiet && len(p.Needs) > 0
	return c
}

type attentionChoice struct {
	Value, Decision, Label string
	Seconds                int64
	Duration               localizedText
}

var attentionChoices = func() []attentionChoice {
	var options []attentionChoice
	for _, decision := range []string{"acknowledged", "deferred"} {
		label := "attention.ack"
		if decision == "deferred" {
			label = "attention.defer"
		}
		for _, hours := range []int64{1, 8, 24, 72, 168, 336, 720} {
			if decision == "acknowledged" && hours > 168 {
				break
			}
			duration := localized("attention.days", hours/24)
			switch hours {
			case 1:
				duration = localized("attention.hour")
			case 8:
				duration = localized("attention.hours")
			case 24:
				duration = localized("attention.day")
			}
			seconds := hours * 3600
			options = append(options, attentionChoice{decision + ":" + strconv.FormatInt(seconds, 10), decision, label, seconds, duration})
		}
	}
	return options
}()

func (c attentionControls) Choices() []attentionChoice { return attentionChoices }

func (c attentionControls) UnknownChoice() bool {
	return c.Choice != "" && !slices.ContainsFunc(attentionChoices, func(choice attentionChoice) bool { return choice.Value == c.Choice })
}

func attentionURL(machine, section string) string {
	u := url.URL{Path: "/attention", Fragment: section}
	q := url.Values{}
	if machine != "" {
		q.Set("machine", machine)
	}
	if section != "" {
		q.Set("saved", "1")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (p *attentionPage) Back() string { return attentionURL(p.Machine, "") }

func attentionTarget(what displayText, subject string) displayText {
	if subject == "" {
		return what
	}
	return localized("attention.target", what, strings.ReplaceAll(subject, "\x1f", " / "))
}

func attentionFinding(item store.FindingItem) displayText {
	title := attentionTitle(item.Code)
	if item.Message == "" {
		return attentionTarget(title, item.Subject)
	}
	parts, ok := state.ParseSentence(item.Message)
	if !ok {
		return attentionTarget(sourceText(item.Message, title), item.Subject)
	}
	subject := strings.Split(item.Subject, "\x1f")
	subject = slices.DeleteFunc(subject, func(s string) bool {
		if s == "" {
			return true
		}
		for _, part := range parts {
			if slices.Contains(part.Args, any(s)) {
				return true
			}
		}
		return false
	})
	return attentionTarget(judgeParts(parts), strings.Join(subject, "\x1f"))
}

const attentionTime = "2006-01-02 15:04 MST"

func (row attentionRow) Evidence() displayText {
	switch row.EvidenceState {
	case "clearing":
		if row.AbsentSince != nil && row.ClearsAfter != nil {
			return localized("attention.clearing_since", row.AbsentSince.Format(attentionTime), row.ClearsAfter.Format(attentionTime))
		}
		return localized("attention.clearing")
	case "not-reporting":
		if row.EvidenceAt != nil {
			return localized("attention.not_reporting_since", row.EvidenceAt.Format(attentionTime))
		}
		return localized("attention.not_reporting")
	case "not-evaluated":
		return localized("attention.not_evaluated")
	}
	return nil
}

func (row attentionRow) Outcome() displayText {
	at := row.ResolvedAt.Format(attentionTime)
	if row.Resolution == "retired" {
		return localized("attention.retired", at)
	}
	if row.ChangedAt.After(*row.ResolvedAt) {
		return localized("attention.cleared_at", row.ChangedAt.Format(attentionTime), at)
	}
	return localized("attention.cleared", at)
}

func init() {
	funcs["attentionTarget"] = func(target store.FindingTarget) displayText {
		_, rest, _ := strings.Cut(target.FindingKey, "|")
		code, subject, _ := strings.Cut(rest, "|")
		return attentionTarget(attentionTitle(code), subject)
	}
	funcs["attentionDecision"] = func(d store.FindingDecision) displayText {
		id := "attention.ack_until"
		if d.Decision == "deferred" {
			id = "attention.defer_until"
		}
		return localized(id, d.Until.UTC().Format("2006-01-02 15:04 MST"), verbatimText(d.ActorName), d.DecidedAt.UTC().Format("2006-01-02 15:04 MST"))
	}
}

func (s *Server) attentionRoutes(mux *http.ServeMux) []string {
	mux.HandleFunc("GET /attention", s.attention)
	mux.HandleFunc("POST /attention/decision-preview", s.previewAttention)
	mux.HandleFunc("POST /attention/reopen-preview", s.previewAttention)
	mux.HandleFunc("POST /attention/decisions", s.applyAttention)
	mux.HandleFunc("POST /attention/reopens", s.applyAttention)
	return []string{"GET /attention", "POST /attention/decision-preview", "POST /attention/reopen-preview", "POST /attention/decisions", "POST /attention/reopens"}
}

func (s *Server) attention(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	s.renderAttention(w, r, http.StatusOK, &attentionPage{Machine: query.Get("machine"), Saved: slices.Equal(query["saved"], []string{"1"})})
}

func (s *Server) renderAttention(w http.ResponseWriter, r *http.Request, status int, v *attentionPage) {
	now := s.store.Now()
	items, totals, err := s.store.AttentionItems(now, v.Machine)
	if err != nil {
		s.fail(w, r, "Read attention", err)
		return
	}
	p, _ := operatorauth.PrincipalFromContext(r.Context())
	grant := operator.MachineActionGrant{Operate: p.Has(operatorauth.Operate), Admin: p.Has(operatorauth.Admin)}
	ctx := operator.FindingActionContext{Now: now, Granted: grant, OperatorTailnetUserID: p.TailnetUserID, Links: s.terminalLinks}
	v.Write = humanWebAdmin(r)
	var forms []operator.MachineAction
	last := ""
	for _, item := range items {
		row := attentionRow{FindingItem: item, What: attentionFinding(item)}
		if v.Refusal != nil && (item.Status == "quiet") == v.Refusal.Quiet {
			row.Checked = slices.Contains(v.Request.ItemIDs, item.ItemID)
		}
		switch item.Status {
		case "needs-action":
			row.Group = last != item.MachineID
			if row.Group {
				last = item.MachineID
				catalogue, err := s.operator.FindingCatalogue(last, ctx)
				if err != nil {
					s.fail(w, r, "Read device actions", err)
					return
				}
				policy, err := s.operator.MachineExecutionPolicy(last)
				if err != nil {
					s.fail(w, r, "Read machine profile", err)
					return
				}
				forms, _ = machineActionForms(catalogue, policy.Mode != "managed")
			}
			for _, kind := range operator.FindingActions(item, forms) {
				row.Links = append(row.Links, attentionLink{"/machines/" + item.MachineID + "?section=actions#" + machineActionAnchors[kind], machineActionTextIDs[kind].label})
			}
			if item.SyncJob != nil {
				row.Job = jobStateText(deploy.JobState(item.SyncJob.State))
			}
			v.Needs = append(v.Needs, row)
		case "quiet":
			v.Quiet = append(v.Quiet, row)
		case "resolved":
			v.Resolved = append(v.Resolved, row)
		}
	}
	v.More = store.FindingCounts{NeedsAction: totals.NeedsAction - len(v.Needs), Quiet: totals.Quiet - len(v.Quiet), Resolved: totals.Resolved - len(v.Resolved)}
	v.Loops, v.Joins, err = s.store.AttentionQueueCounts(now)
	if err != nil {
		s.fail(w, r, "Read queues", err)
		return
	}
	disk, err := s.operator.DiskAlertBannerCounts()
	if err != nil {
		s.fail(w, r, "Read alerts", err)
		return
	}
	v.Disk = disk.OpenWarn + disk.OpenCritical
	checks, err := s.operator.ScheduledCheckReports(now)
	if err != nil {
		s.fail(w, r, "Read checks", err)
		return
	}
	for _, reports := range checks {
		for _, report := range reports {
			if report.Status == "failed" {
				v.Checks++
			}
		}
	}
	s.renderStatus(w, r, status, "attention.html", page{Nav: "attention", TitleText: localized("nav.attention"), Attention: v})
}

func attentionForm(w http.ResponseWriter, r *http.Request, apply bool) (store.FindingRequest, bool) {
	var req store.FindingRequest
	if !humanWebAdmin(r) {
		localizedHTTPError(w, r, 403, localized("flows.refusal.admin_session"))
		return req, false
	}
	req.Reopen = r.URL.Path == "/attention/reopens" || r.URL.Path == "/attention/reopen-preview"
	fields := []string{"item_ids", "reason", "machine"}
	if apply {
		fields = append(fields, "preview_digest", "idempotency_key")
		if !req.Reopen {
			fields = append(fields, "decision", "until")
		}
	} else {
		fields = append(fields, "choice")
		if !req.Reopen {
			fields = append(fields, "table")
		}
	}
	invalid := func() (store.FindingRequest, bool) {
		localizedHTTPError(w, r, 400, localized("attention.invalid"))
		return req, false
	}
	if !operatorWebForm(w, r, map[string]bool{"item_ids": true}, fields...) {
		return invalid()
	}
	f := r.PostForm
	for _, raw := range f["item_ids"] {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return invalid()
		}
		req.ItemIDs = append(req.ItemIDs, id)
	}
	req.Reason = f.Get("reason")
	req.PreviewDigest = f.Get("preview_digest")
	if !req.Reopen {
		if apply {
			req.Decision = f.Get("decision")
			until, err := time.Parse(time.RFC3339, f.Get("until"))
			if err != nil {
				return invalid()
			}
			req.Until = &until
		} else {
			for _, choice := range attentionChoices {
				if f.Get("choice") == choice.Value {
					req.Decision, req.ForSeconds = choice.Decision, &choice.Seconds
					break
				}
			}
		}
	}
	return req, true
}

func (s *Server) attentionError(w http.ResponseWriter, r *http.Request, err error, preview *store.FindingRequest) {
	status, code, _ := operator.HTTPError(err)
	if status >= 500 {
		s.fail(w, r, "Finding decision", err)
		return
	}
	msg := "attention.invalid"
	switch code {
	case store.OperatorCodeIdempotencyConflict, store.OperatorCodePreconditionFailed, "FINDING_NOT_OPEN", "FINDING_NOT_QUIET", "FINDING_UNTIL_INVALID":
		msg = "attention.stale"
	case store.OperatorCodeReasonRequired:
		msg = "attention.reason_error"
	}
	f := r.PostForm
	machine := f.Get("machine")
	if preview == nil {
		s.renderRefusal(w, r, status, "", attentionURL(machine, ""), localized("nav.attention"), localized(msg))
		return
	}
	alert := localized(msg)
	switch n := len(preview.ItemIDs); {
	case n == 0:
		alert = localized("attention.select_one")
	case n > 50:
		alert = localized("attention.too_many", n)
	}
	controls := &attentionControls{
		Quiet: preview.Reopen || f.Get("table") == "quiet", Reason: preview.Reason, Choice: f.Get("choice"),
		Alert: alert, FocusReason: alert.ID == "attention.reason_error",
	}
	s.renderAttention(w, r, status, &attentionPage{Machine: machine, Request: *preview, Refusal: controls})
}

func (s *Server) previewAttention(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	req, ok := attentionForm(w, r, false)
	if !ok {
		return
	}
	p, err := s.operator.PreviewFindings(req)
	if err != nil {
		s.attentionError(w, r, err, &req)
		return
	}
	key, err := newFormKey(true, "web-findings")
	if err != nil {
		s.fail(w, r, "Prepare decision", err)
		return
	}
	s.render(w, r, "attention.html", page{Nav: "attention", TitleText: localized("nav.attention"), Attention: &attentionPage{Preview: &p, Key: key, Request: req, Machine: r.PostForm.Get("machine")}})
}

func (s *Server) applyAttention(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	req, ok := attentionForm(w, r, true)
	if !ok {
		return
	}
	result, err := s.operator.ApplyFindings(req, r.PostForm.Get("idempotency_key"), operator.ActorFromRequest(r, operator.SourceKindWeb))
	if err != nil {
		s.attentionError(w, r, err, nil)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	section := "quiet"
	if req.Reopen {
		section = "needs"
	}
	http.Redirect(w, r, attentionURL(r.PostForm.Get("machine"), section), http.StatusSeeOther)
}

func attentionTitle(code string) localizedText {
	switch code {
	case "identity.conflict":
		return localized("attention.title_identity_conflict")
	case "reachability.never-reported":
		return localized("attention.title_reachability_never_reported")
	case "reachability.unreachable":
		return localized("attention.title_reachability_unreachable")
	case "agent.restart-loop":
		return localized("attention.title_agent_restart_loop")
	case "machine.reboot-loop":
		return localized("attention.title_machine_reboot_loop")
	case "agent.observation-stale":
		return localized("attention.title_agent_observation_stale")
	case operator.DiskSpaceFinding:
		return localized("attention.title_disk_space")
	case "workload.openclaw":
		return localized("attention.title_workload_openclaw")
	case "workload.task-signal":
		return localized("attention.title_workload_task_signal")
	case "workload.artifact":
		return localized("attention.title_workload_artifact")
	case "workload.events":
		return localized("attention.title_workload_events")
	case "credential.health":
		return localized("attention.title_credential_health")
	case "memory.oom":
		return localized("attention.title_memory_oom")
	}
	return localized("attention.what")
}
