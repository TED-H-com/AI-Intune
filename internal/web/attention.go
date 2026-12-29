package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type attentionRow struct {
	store.FindingItem
	Group, Checked     bool
	ActionsUnavailable bool
	What               displayText
	Links              []attentionLink
	Job                displayText
}
type attentionCells struct {
	attentionRow
	Locale navigationLocaleView
}

func (row attentionRow) Cells(locale navigationLocaleView) attentionCells {
	return attentionCells{row, locale}
}

type attentionLink struct{ Href, Label string }
type attentionPage struct {
	Write                      bool
	EmptyFleet                 bool
	Needs, Quiet, Resolved     []attentionRow
	More                       store.FindingCounts
	Confirming                 displayText
	Disk, Loops, Checks, Joins int
	Preview                    *store.FindingReceipt
	Stale                      []attentionRow
	Choice                     *attentionChoice
	Request                    store.FindingRequest
	Key, Machine               string
	Scope                      displayText
	Saved                      *attentionReceipt
	sharedNames                map[string]bool
	Refusal                    *attentionControls
}

type attentionControls struct {
	Locale                      navigationLocaleView
	Machine, Choice, Reason     string
	Visible, Quiet, FocusReason bool
	ShowList                    bool
	Alert                       displayText
}

func (p *attentionPage) Controls(locale navigationLocaleView, quiet bool) attentionControls {
	c := attentionControls{Quiet: quiet}
	if p.Refusal != nil && p.Refusal.Quiet == quiet {
		c = *p.Refusal
	}
	c.Machine, c.Locale = p.Machine, locale
	c.Visible = quiet && len(p.Quiet) > 0 || !quiet && len(p.Needs) > 0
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

func (c attentionControls) Limit() int { return store.AttentionLimit }

func (c attentionControls) Choices() []attentionChoice { return attentionChoices }

func (c attentionControls) UnknownChoice() bool {
	return c.Choice != "" && !slices.ContainsFunc(attentionChoices, func(choice attentionChoice) bool { return choice.Value == c.Choice })
}

func attentionURL(machine, key, section string) string {
	u := url.URL{Path: "/attention", Fragment: section}
	q := url.Values{}
	if machine != "" {
		q.Set("machine", machine)
	}
	if key != "" {
		q.Set("receipt", key)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (p *attentionPage) Back() string { return attentionURL(p.Machine, "", "") }

func attentionTarget(what displayText, subject string) displayText {
	if subject == "" {
		return what
	}
	return localized("attention.target", what, strings.ReplaceAll(subject, "\x1f", " / "))
}

func aiFindingTarget(code, subject string) (label displayText, ok bool) {
	switch code {
	case "config.ai-file-unsafe", "config.ai-file-unreadable", "config.ai-file-takeover", "config.ai-file-drifted", "config.ai-file-secret":
		id, _, _ := strings.Cut(subject, "@")
		if file, known := aiFileLabel(id); known {
			return file, true
		}
	case "config.ai-policy-rejected":
		switch subject {
		case "envelope":
			return localized("attention.ai_side.envelope"), true
		case "helper":
			return localized("attention.ai_side.helper"), true
		}
	default:
		return nil, false
	}
	return nil, true
}

func aiFindingTitle(title, label displayText) displayText {
	if label == nil {
		return title
	}
	return localized("attention.target", title, label)
}

func attentionFinding(item store.FindingItem) displayText {
	title := attentionTitle(item.Code)
	if label, ok := aiFindingTarget(item.Code, item.Subject); ok {
		if parts, parsed := state.ParseSentence(item.Message); parsed {
			return judgeParts(parts)
		}
		return aiFindingTitle(title, label)
	}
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

// FindingNameEnglish renders a finding as it appears on Attention.
func FindingNameEnglish(item store.FindingItem) string {
	text, _ := attentionFinding(item).render(navigationLocaleEnglish)
	return text
}

// FindingTargetItem provides the same code and subject for reviews and receipts.
func FindingTargetItem(target store.FindingTarget) store.FindingItem {
	_, rest, _ := strings.Cut(target.FindingKey, "|")
	code, subject, _ := strings.Cut(rest, "|")
	return store.FindingItem{Code: code, Subject: subject}
}

// FindingActionPath links to the device action shown on Attention.
func FindingActionPath(id string, kind operator.MachineActionKind) string {
	return "/machines/" + url.PathEscape(id) + "?section=actions#" + machineActionAnchors[kind]
}

// FindingSyncStateEnglish uses the job state label shown on Attention.
func FindingSyncStateEnglish(state string) string {
	text, _ := jobStateText(deploy.JobState(state)).render(navigationLocaleEnglish)
	return text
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
		if row.LastContactAt != nil {
			return localized("attention.not_reporting_since", row.LastContactAt.Format(attentionTime))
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

func attentionReceiptTarget(target store.FindingTarget) displayText {
	return attentionFinding(FindingTargetItem(target))
}

type attentionDevice struct {
	Name, ShortID string
	// Href links the name in a dashboard line; empty leaves it as text.
	Href string
}

func (v *attentionPage) Device(name, id string) attentionDevice {
	device := attentionDevice{Name: name}
	if v.sharedNames[name] {
		device.ShortID = fmt.Sprintf("%.8s", id)
	}
	return device
}

// Count distinct registrations on this page, including targets that have
// since left the visible queue. Several findings can belong to one device.
func (v *attentionPage) markSharedNames() {
	seen := map[string]string{}
	v.sharedNames = map[string]bool{}
	add := func(name, id string) {
		if prior, ok := seen[name]; ok && prior != id {
			v.sharedNames[name] = true
		}
		seen[name] = id
	}
	for _, rows := range [][]attentionRow{v.Needs, v.Quiet, v.Resolved, v.Stale} {
		for _, row := range rows {
			add(row.DisplayName, row.MachineID)
		}
	}
	if v.Preview != nil {
		for _, target := range v.Preview.Items {
			add(target.DisplayName, target.MachineID)
		}
	}
	if v.Saved != nil {
		for _, target := range v.Saved.Items {
			add(target.DisplayName, target.MachineID)
		}
		for _, change := range v.Saved.Changes {
			add(change.Target.DisplayName, change.Target.MachineID)
		}
	}
}

func attentionDecision(d store.FindingDecision) displayText {
	id := "attention.ack_until"
	if d.Decision == "deferred" {
		id = "attention.defer_until"
	}
	return localized(id, d.Until.UTC().Format(attentionTime), verbatimText(d.ActorName), d.DecidedAt.UTC().Format(attentionTime))
}

func (row attentionRow) CurrentState() displayText {
	switch {
	case row.Status == "unavailable":
		return localized("attention.unavailable", row.ItemID)
	case row.Resolution == "retired":
		return localized("attention.device_retired")
	case row.Status == "resolved":
		return localized("attention.resolved")
	case row.Decision != nil:
		return attentionDecision(*row.Decision)
	default:
		return localized("attention.needs")
	}
}

type attentionReceipt struct {
	Items           []store.FindingTarget
	Quiet           bool
	Label           string
	Effect, Applied displayText
	Changes         []attentionChange
}

type attentionChange struct {
	Target store.FindingTarget
	State  displayText
	URL    string
}

func (s *Server) attentionReceipt(r *store.FindingReceipt) (*attentionReceipt, error) {
	out := &attentionReceipt{Quiet: r.Until != nil}
	var decision, past string
	switch r.Action {
	case store.AuditFindingAcknowledge:
		decision, out.Label, past = "acknowledged", "attention.ack_receipt", "attention.ack_at"
	case store.AuditFindingDefer:
		decision, out.Label, past = "deferred", "attention.defer_receipt", "attention.defer_at"
	case store.AuditFindingReopen:
		out.Label, past = "attention.reopen_receipt", "attention.reopen_at"
	}
	ids := make([]int64, len(r.Items))
	for i, target := range r.Items {
		ids[i] = target.ItemID
	}
	states, err := s.store.FindingDecisionStates(ids)
	if err != nil {
		return nil, err
	}
	for i, item := range states {
		if r.Until == nil && item.Status == "needs-action" {
			continue
		}
		if d := item.Decision; r.Until != nil && d != nil && d.Decision == decision && d.Until.Equal(*r.Until) {
			continue
		}
		section := item.Status
		switch section {
		case "needs-action":
			section = "needs"
		case "unavailable":
			section = ""
		}
		out.Changes = append(out.Changes, attentionChange{
			Target: r.Items[i], State: attentionRow{FindingItem: item}.CurrentState(),
			URL: attentionURL(item.MachineID, "", section),
		})
	}
	if len(out.Changes) > 0 {
		out.Applied = localized(past, r.AppliedAt.UTC().Format(attentionTime))
		return out, nil
	}
	out.Items = r.Items
	if r.Until != nil {
		out.Effect = localized("attention.receipt_effect", localized("attention.effect", r.Until.UTC().Format(attentionTime)))
	} else {
		out.Effect = localized("attention.reopen_effect")
	}
	return out, nil
}

func init() {
	funcs["attentionTarget"] = attentionReceiptTarget
	funcs["attentionDecision"] = attentionDecision
}

func (s *Server) attentionRoutes(mux *http.ServeMux) []string {
	mux.HandleFunc("GET /attention", s.attention)
	mux.HandleFunc("POST /attention/decision-preview", s.previewAttention)
	mux.HandleFunc("POST /attention/reopen-preview", s.previewAttention)
	mux.HandleFunc("POST /attention/decisions", s.applyAttention)
	mux.HandleFunc("POST /attention/reopens", s.applyAttention)
	return []string{"GET /attention", "POST /attention/decision-preview", "POST /attention/reopen-preview", "POST /attention/decisions", "POST /attention/reopens"}
}

// Keep the rail and language switch on the scoped queue, including after a POST.
func (p page) AttentionHead() page {
	v := p.Attention
	if v.Preview != nil || v.Refusal != nil || v.Stale != nil {
		p.Locale.ToggleReturnTo = v.Back()
	}
	for i := range p.SubNav.Items {
		if p.SubNav.Items[i].Href == "/attention" {
			p.SubNav.Items[i].Href = v.Back()
		}
	}
	return p
}

func (s *Server) attentionScope(w http.ResponseWriter, r *http.Request, values url.Values) *attentionPage {
	// A refused page link keeps the console; a refused form names its action.
	refuse := func(status int, detail localizedText) {
		if r.Method == http.MethodGet {
			s.renderQueryRefusal(w, r, status, detail)
			return
		}
		s.renderRefusal(w, r, status, "", "/attention", localized("nav.attention"), detail)
	}
	machine := values.Get("machine")
	if values == nil || len(values["machine"]) > 1 || len(machine) > 256 || !utf8.ValidString(machine) ||
		strings.TrimSpace(machine) != machine || strings.IndexFunc(machine, unicode.IsControl) >= 0 {
		refuse(http.StatusBadRequest, localized("attention.invalid_scope"))
		return nil
	}
	v := &attentionPage{Machine: machine}
	if machine == "" {
		return v
	}
	selected, err := s.store.FindingScope(machine)
	if err != nil {
		s.fail(w, r, "Read device scope", err)
		return nil
	}
	switch len(selected) {
	case 0:
		refuse(http.StatusNotFound, localized("attention.unknown_scope"))
		return nil
	case 1:
		v.Scope = localized("attention.scope", selected[0].DisplayName)
	default:
		v.Scope = localized("attention.shared_scope", machine, len(selected))
	}
	return v
}

func (s *Server) attention(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		query = nil
	}
	v := s.attentionScope(w, r, query)
	if v == nil {
		return
	}
	if keys := query["receipt"]; len(keys) == 1 {
		p, _ := operatorauth.PrincipalFromContext(r.Context())
		receipt, err := s.store.FindingReceiptFor(keys[0], p.StableSubject())
		if err == nil && receipt != nil {
			v.Saved, err = s.attentionReceipt(receipt)
		}
		if err != nil {
			s.fail(w, r, "Read finding receipt", err)
			return
		}
	}
	s.renderAttention(w, r, http.StatusOK, v)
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
	rows, err := s.operator.FindingNextSteps(r.Context(), items, ctx)
	if err != nil {
		s.fail(w, r, "Read device actions", err)
		return
	}
	last := ""
	for _, result := range rows {
		item := result.FindingItem
		row := attentionRow{FindingItem: item, What: attentionFinding(item), ActionsUnavailable: result.ActionsUnavailable}
		for _, kind := range result.ActionKinds {
			row.Links = append(row.Links, attentionLink{FindingActionPath(item.MachineID, kind), machineActionTextIDs[kind].label})
		}
		if result.AIFileRestore != "" {
			label := "attention.ai_review_restore"
			if result.AIFileRestore == aipolicy.RestoreOperationTakeover {
				label = "attention.ai_review_takeover"
			}
			row.Links = append(row.Links, attentionLink{"/machines/" + url.PathEscape(item.MachineID) + "#ai-policy-files", label})
		}
		if item.Status != "resolved" && item.SyncJob != nil {
			row.Job = jobStateText(deploy.JobState(item.SyncJob.State))
		}
		if v.Refusal != nil && (item.Status == "quiet") == v.Refusal.Quiet {
			row.Checked = slices.Contains(v.Request.ItemIDs, item.ItemID)
		}
		switch item.Status {
		case "needs-action":
			row.Group = last != item.MachineID
			last = item.MachineID
			v.Needs = append(v.Needs, row)
		case "quiet":
			v.Quiet = append(v.Quiet, row)
		case "resolved":
			v.Resolved = append(v.Resolved, row)
		}
	}
	v.Confirming = confirmingNotice(totals)
	v.More = store.FindingCounts{NeedsAction: totals.NeedsAction - len(v.Needs), Quiet: totals.Quiet - len(v.Quiet), Resolved: totals.Resolved - len(v.Resolved)}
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
	s.showAttention(w, r, status, v)
}

func (s *Server) showAttention(w http.ResponseWriter, r *http.Request, status int, v *attentionPage) {
	var err error
	v.Loops, v.Joins, v.EmptyFleet, err = s.store.AttentionQueueCounts(s.store.Now())
	if err != nil {
		s.fail(w, r, "Read queues", err)
		return
	}
	// Count join requests as the join page does: only those an operator can
	// approve now or as soon as the installer asks again.
	if v.Joins > 0 {
		if v.Joins, err = s.operator.WaitingForApprovalCount(); err != nil {
			s.fail(w, r, "Read queues", err)
			return
		}
	}
	v.markSharedNames()
	s.renderStatus(w, r, status, "attention.html", page{Nav: "attention", TitleText: localized("nav.attention"), Attention: v})
}

func (s *Server) attentionForm(w http.ResponseWriter, r *http.Request, apply bool) *attentionPage {
	var req store.FindingRequest
	if !humanWebAdmin(r) {
		s.renderRefusal(w, r, http.StatusForbidden, "", "/attention", localized("flows.refusal.admin_required"), localized("flows.refusal.admin_session"))
		return nil
	}
	req.Reopen = r.URL.Path == "/attention/reopens" || r.URL.Path == "/attention/reopen-preview"
	fields := []string{"item_ids", "reason", "machine"}
	if apply {
		fields = append(fields, "preview_digest", "idempotency_key")
		if !req.Reopen {
			fields = append(fields, "decision", "until", "choice")
		}
	} else {
		fields = append(fields, "choice")
		if !req.Reopen {
			fields = append(fields, "table")
		}
	}
	invalid := func() *attentionPage {
		s.renderRefusal(w, r, http.StatusBadRequest, "", "/attention", localized("nav.attention"), localized("attention.invalid", store.AttentionLimit))
		return nil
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
	req.Reason = strings.TrimSpace(f.Get("reason"))
	req.PreviewDigest = f.Get("preview_digest")
	v := s.attentionScope(w, r, f)
	if v == nil {
		return nil
	}
	if !req.Reopen {
		for i := range attentionChoices {
			if f.Get("choice") == attentionChoices[i].Value {
				v.Choice = &attentionChoices[i]
				break
			}
		}
		if apply {
			req.Decision = f.Get("decision")
			until, err := time.Parse(time.RFC3339, f.Get("until"))
			if err != nil || v.Choice == nil || v.Choice.Decision != req.Decision {
				return invalid()
			}
			req.Until = &until
		} else if v.Choice != nil {
			req.Decision, req.ForSeconds = v.Choice.Decision, &v.Choice.Seconds
		}
	}
	v.Request = req
	return v
}

// A refusal includes every selection. Name only the items that block this
// preview. quiet reports whether the next step is to list the acknowledged and
// deferred items. The console links to the list; the CLI names its command and
// the API names the list to read.
func findingPreviewRefusal(code string, items []operator.FindingState) (text localizedText, quiet bool) {
	var unavailable, needs localizedList
	for _, item := range items {
		switch item.CurrentState {
		case "unavailable", "cleared", "retired":
			unavailable = append(unavailable, item.ItemID)
		case "needs-action":
			if code == "FINDING_NOT_QUIET" {
				needs = append(needs, item.ItemID)
			}
		}
	}
	var detail localizedText
	if len(unavailable) == 1 {
		detail = localized("attention.unavailable", unavailable[0])
	} else if len(unavailable) > 1 {
		detail = localized("attention.unavailable_many", unavailable)
	}
	if len(needs) > 0 {
		action := localized("attention.needs_many", needs)
		if len(needs) == 1 {
			action = localized("attention.needs_one", needs[0])
		}
		if len(unavailable) > 0 {
			action = localized("attention.preview.both", action, detail)
		}
		return localized("attention.preview.reopen", action), true
	}
	if len(unavailable) > 0 {
		return localized("attention.preview.unavailable", detail), false
	}
	// The selection can become eligible again before its current state is read.
	return localized("attention.preview.refresh"), false
}

// FindingPreviewRefusalCLI is the preview refusal the CLI prints.
func FindingPreviewRefusalCLI(code string, items []operator.FindingState) string {
	next := "Run clawctl-hub findings list to see current items."
	text, quiet := findingPreviewRefusal(code, items)
	if quiet {
		next = "Run clawctl-hub findings list --status quiet."
	}
	rendered, _ := text.render(navigationLocaleEnglish)
	return rendered + " " + next
}

// FindingPreviewRefusalAPI is the preview refusal the operator API returns.
func FindingPreviewRefusalAPI(code string, items []operator.FindingState) string {
	next := "List findings and preview again."
	text, quiet := findingPreviewRefusal(code, items)
	if quiet {
		next = "List findings with status quiet and preview again."
	}
	rendered, _ := text.render(navigationLocaleEnglish)
	return rendered + " " + next
}

func (s *Server) attentionError(w http.ResponseWriter, r *http.Request, err error, v *attentionPage, apply bool) {
	status, code, _ := operator.HTTPError(err)
	if status >= 500 {
		s.fail(w, r, "Finding decision", err)
		return
	}
	alert := localized("attention.invalid", store.AttentionLimit)
	stateError := operator.IsFindingStateError(code)
	switch {
	case apply && (stateError || code == "FINDING_UNTIL_INVALID"):
		s.staleAttention(w, r, status, v)
		return
	case stateError:
		items, err := s.store.FindingDecisionStates(v.Request.ItemIDs)
		if err != nil {
			s.fail(w, r, "Read selected findings", err)
			return
		}
		alert, _ = findingPreviewRefusal(code, operator.FindingStates(items))
	case code == store.OperatorCodeIdempotencyConflict:
		alert = localized("attention.stale")
	case code == store.OperatorCodeReasonRequired:
		alert = localized("attention.reason_error")
	}
	f := r.PostForm
	if apply {
		s.renderRefusal(w, r, status, "", v.Back(), localized("nav.attention"), alert)
		return
	}
	switch n := len(v.Request.ItemIDs); {
	case n == 0:
		alert = localized("attention.select_one")
	case n > store.AttentionLimit:
		alert = localized("attention.too_many", n, store.AttentionLimit)
	}
	v.Refusal = &attentionControls{
		Quiet: v.Request.Reopen || f.Get("table") == "quiet", Reason: v.Request.Reason, Choice: f.Get("choice"),
		Alert: alert, ShowList: stateError, FocusReason: alert.ID == "attention.reason_error",
	}
	s.renderAttention(w, r, status, v)
}

func (s *Server) staleAttention(w http.ResponseWriter, r *http.Request, status int, v *attentionPage) {
	items, err := s.store.FindingDecisionStates(v.Request.ItemIDs)
	if err != nil {
		s.fail(w, r, "Read selected findings", err)
		return
	}
	v.Request.ItemIDs = nil
	for _, item := range items {
		v.Stale = append(v.Stale, attentionRow{FindingItem: item, What: attentionFinding(item)})
		if item.Status == "quiet" || !v.Request.Reopen && item.Status == "needs-action" {
			v.Request.ItemIDs = append(v.Request.ItemIDs, item.ItemID)
		}
	}
	s.showAttention(w, r, status, v)
}

func (s *Server) previewAttention(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	v := s.attentionForm(w, r, false)
	if v == nil {
		return
	}
	p, err := s.operator.PreviewFindings(v.Request)
	if err != nil {
		s.attentionError(w, r, err, v, false)
		return
	}
	key, err := newFormKey(true, "web-findings")
	if err != nil {
		s.fail(w, r, "Prepare decision", err)
		return
	}
	v.Preview, v.Key = &p, key
	s.showAttention(w, r, http.StatusOK, v)
}

func (s *Server) applyAttention(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	v := s.attentionForm(w, r, true)
	if v == nil {
		return
	}
	key := r.PostForm.Get("idempotency_key")
	result, err := s.operator.ApplyFindings(v.Request, key, operator.ActorFromRequest(r, operator.SourceKindWeb))
	if err != nil {
		s.attentionError(w, r, err, v, true)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	section := "quiet"
	if v.Request.Reopen {
		section = "needs"
	}
	http.Redirect(w, r, attentionURL(v.Machine, key, section), http.StatusSeeOther)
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
	case "config.ai-file-unsafe":
		return localized("attention.title_ai_file_unsafe")
	case "config.ai-file-unreadable":
		return localized("attention.title_ai_file_unreadable")
	case "config.ai-file-takeover":
		return localized("attention.title_ai_file_takeover")
	case "config.ai-file-drifted":
		return localized("attention.title_ai_file_drifted")
	case "config.ai-file-secret":
		return localized("attention.title_ai_file_secret")
	case "config.ai-policy-rejected":
		return localized("attention.title_ai_policy_rejected")
	case "memory.oom":
		return localized("attention.title_memory_oom")
	}
	return localized("attention.what")
}
