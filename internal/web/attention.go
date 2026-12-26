package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type attentionRow struct {
	store.FindingItem
	Group bool
	What  displayText
	Links []attentionLink
	Job   displayText
}
type attentionLink struct{ Href, Label string }
type attentionPage struct {
	Write                      bool
	Needs, Quiet, Resolved     []attentionRow
	More                       store.FindingCounts
	Disk, Loops, Checks, Joins int
	Preview                    *store.FindingReceipt
	Request                    store.FindingRequest
	Key                        string
}

func attentionTarget(what displayText, subject string) displayText {
	if subject == "" {
		return what
	}
	return localized("attention.target", what, strings.ReplaceAll(subject, "\x1f", " / "))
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
		return localized(id, d.Until.Format(time.RFC3339), verbatimText(d.Actor))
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
	now := s.store.Now()
	items, totals, err := s.store.AttentionItems(now, r.URL.Query().Get("machine"))
	if err != nil {
		s.fail(w, r, "Read attention", err)
		return
	}
	p, _ := operatorauth.PrincipalFromContext(r.Context())
	grant := operator.MachineActionGrant{Operate: p.Has(operatorauth.Operate), Admin: p.Has(operatorauth.Admin)}
	v := &attentionPage{Write: humanWebAdmin(r)}
	last := ""
	for _, item := range items {
		row := attentionRow{FindingItem: item, What: attentionTitle(item.Code)}
		if item.Message != "" {
			row.What = judgeText{item.Message, attentionTitle(item.Code)}
		}
		row.What = attentionTarget(row.What, item.Subject)
		switch item.Status {
		case "needs-action":
			row.Group = last != item.MachineID
			last = item.MachineID
			for _, kind := range operator.FindingActions(item.Code, grant) {
				row.Links = append(row.Links, attentionLink{"/machines/" + item.MachineID + "#" + machineActionAnchors[kind], machineActionTextIDs[kind].label})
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
	s.render(w, r, "attention.html", page{Nav: "attention", TitleText: localized("nav.attention"), Attention: v})
}

func attentionForm(w http.ResponseWriter, r *http.Request, apply bool) (store.FindingRequest, bool) {
	var req store.FindingRequest
	if !humanWebAdmin(r) {
		localizedHTTPError(w, r, 403, localized("flows.refusal.admin_session"))
		return req, false
	}
	req.Reopen = r.URL.Path == "/attention/reopens" || r.URL.Path == "/attention/reopen-preview"
	fields := []string{"item_ids", "reason"}
	if apply {
		fields = append(fields, "preview_digest", "idempotency_key")
	}
	if !req.Reopen {
		if apply {
			fields = append(fields, "decision", "until")
		} else {
			fields = append(fields, "choice")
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
			for _, decision := range []string{"acknowledged", "deferred"} {
				for _, seconds := range []int64{3600, 28800, 86400, 259200, 604800, 1209600, 2592000} {
					if decision == "acknowledged" && seconds > 604800 {
						continue
					}
					if f.Get("choice") == decision+":"+strconv.FormatInt(seconds, 10) {
						req.Decision = decision
						req.ForSeconds = &seconds
					}
				}
			}
			if req.ForSeconds == nil {
				return invalid()
			}
		}
	}
	return req, true
}

func (s *Server) attentionError(w http.ResponseWriter, r *http.Request, err error) {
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
	s.renderRefusal(w, r, status, "", "/attention", localized("nav.attention"), localized(msg))
}

func (s *Server) previewAttention(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	req, ok := attentionForm(w, r, false)
	if !ok {
		return
	}
	p, err := s.operator.PreviewFindings(req)
	if err != nil {
		s.attentionError(w, r, err)
		return
	}
	key, err := newFormKey(true, "web-findings")
	if err != nil {
		s.fail(w, r, "Prepare decision", err)
		return
	}
	s.render(w, r, "attention.html", page{Nav: "attention", TitleText: localized("nav.attention"), Attention: &attentionPage{Preview: &p, Key: key, Request: req}})
}

func (s *Server) applyAttention(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	req, ok := attentionForm(w, r, true)
	if !ok {
		return
	}
	result, err := s.operator.ApplyFindings(req, r.PostForm.Get("idempotency_key"), operator.ActorFromRequest(r, operator.SourceKindWeb))
	if err != nil {
		s.attentionError(w, r, err)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, "/attention", http.StatusSeeOther)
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
