package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const (
	aiPolicyBack          = "/ai-policy"
	aiPolicyKeygenCommand = "clawctl-hub ai-policy keygen --out /etc/clawctl/ai-policy.pem"
	aiPolicyServeCommand  = "clawctl-hub serve --ai-policy-signing-key /etc/clawctl/ai-policy.pem"
	aiRoleFormMaxBytes    = 1 << 20
	aiRoleSkeleton        = `{
  "schema": "ai-role/v1",
  "role": "",
  "duties": [],
  "tools": [],
  "guidance": {"allowed": [], "forbidden": [], "approval_required": []},
  "requirements": {"mcp": {"allow": null, "deny": []}, "usage": {"claude_code_metrics": false}}
}`
)

type aiReceiptCell struct {
	Tone   string
	Label  localizedText
	Detail displayText
}

func aiUnknownReceipt() aiReceiptCell {
	return aiReceiptCell{"grey", localized("ai_policy.delivered.unknown"), nil}
}

func aiDeliveredView(receipt store.AIReceipt) aiReceiptCell {
	switch receipt.State {
	case "delivered":
		return aiReceiptCell{"green", localized("ai_policy.delivered.delivered"), nil}
	case "pending":
		return aiReceiptCell{"grey", localized("ai_policy.delivered.pending"), localized("ai_policy.delivered.pending.detail")}
	case "rejected":
		cell := aiReceiptCell{"red", localized("ai_policy.delivered.rejected"), nil}
		if code := state.AIRejectionSentence(false, receipt.Error); code != "" {
			cell.Detail = judgeParts{phrase.P(code)}
		}
		return cell
	case "agent_update_required":
		return aiReceiptCell{"amber", localized("ai_policy.delivered.agent_update_required"), localized("ai_policy.delivered.agent_update_required.detail")}
	case "monitor_only":
		return aiReceiptCell{"grey", localized("ai_policy.delivered.monitor_only"), localized("ai_policy.delivered.monitor_only.detail")}
	case "none":
		return aiReceiptCell{"grey", localized("ai_policy.delivered.none"), nil}
	default:
		return aiUnknownReceipt()
	}
}

func aiAppliedView(r store.AIReceipt) aiReceiptCell {
	switch r.State {
	case "applied":
		return aiReceiptCell{"green", localized("ai_policy.applied.applied"), nil}
	case "pending":
		return aiReceiptCell{"grey", localized("ai_policy.applied.pending"), localized("ai_policy.applied.pending.detail")}
	case "monitor_only":
		return aiReceiptCell{"grey", localized("ai_policy.applied.monitor_only"), localized("ai_policy.delivered.monitor_only.detail")}
	case "helper_not_installed":
		return aiReceiptCell{"amber", localized("ai_policy.applied.helper_not_installed"), localized("ai_policy.applied.helper_not_installed.detail")}
	case "disabled":
		return aiReceiptCell{"amber", localized("ai_policy.applied.disabled"), localized("ai_policy.applied.disabled.detail")}
	case "expired":
		return aiReceiptCell{"amber", localized("ai_policy.applied.expired"), localized("ai_policy.applied.expired.detail")}
	case "rejected":
		cell := aiReceiptCell{"red", localized("ai_policy.applied.rejected"), nil}
		if code := state.AIRejectionSentence(true, r.Error); code != "" {
			cell.Detail = judgeParts{phrase.P(code)}
		}
		return cell
	case "problem":
		switch r.Error {
		case "partial":
			return aiReceiptCell{"amber", localized("ai_policy.applied.partial"), localized("ai_policy.applied.partial.detail")}
		case "status_unreadable":
			return aiReceiptCell{"amber", localized("ai_policy.applied.status_unreadable"), localized("ai_policy.applied.status_unreadable.detail")}
		}
	case "none":
		return aiReceiptCell{"grey", localized("ai_policy.applied.none"), nil}
	}
	return aiUnknownReceipt()
}

func aiCheckedView(r store.AIReceipt) aiReceiptCell {
	switch r.State {
	case "matches":
		return aiReceiptCell{"green", localized("ai_policy.checked.matches"), nil}
	case "pending":
		return aiReceiptCell{"grey", localized("ai_policy.checked.pending"), localized("ai_policy.checked.pending.detail")}
	case "problem":
		return aiReceiptCell{"amber", localized("ai_policy.checked.problem"), localized("ai_policy.checked.problem.detail")}
	case "none":
		return aiReceiptCell{"grey", localized("ai_policy.checked.none"), nil}
	default:
		return aiUnknownReceipt()
	}
}

func aiInEffectView(m store.AIMachineReport) aiReceiptCell {
	delivered, applied := m.Delivered.State, m.Applied.State
	switch {
	case m.InEffect:
		return aiReceiptCell{"green", localized("ai_policy.effect.in_effect"), nil}
	case delivered == "none":
		return aiReceiptCell{"grey", localized("ai_policy.effect.no_role"), nil}
	case delivered == "monitor_only" || applied == "monitor_only":
		return aiReceiptCell{"grey", localized("ai_policy.effect.monitor_only"), nil}
	case delivered == "rejected", delivered == "agent_update_required", applied == "rejected",
		applied == "problem", applied == "helper_not_installed", applied == "disabled", applied == "expired",
		m.Checked.State == "problem":
		return aiReceiptCell{"amber", localized("ai_policy.effect.not_in_effect"), nil}
	default:
		return aiReceiptCell{"grey", localized("ai_policy.effect.not_in_effect"), nil}
	}
}

type aiRoleCell struct {
	Role     string
	Revision int64
	Inherit  bool
	Source   localizedText
}

func aiEffectiveView(e store.EffectiveAIRole) aiRoleCell {
	cell := aiRoleCell{Role: e.Role, Revision: e.Revision}
	switch e.Source {
	case "machine":
		cell.Source = localized("ai_policy.source.machine")
	case "channel":
		cell.Source = localized("ai_policy.source.channel", e.ScopeID)
	default:
		cell.Source = localized("ai_policy.source.none")
	}
	return cell
}

// A template invocation gets its own root. Pass the page locale along with
// the cell so the same partial works inside a table row or a device page.
type aiLocalizedCell[T any] struct {
	Locale navigationLocaleView
	Cell   T
}

func (c aiReceiptCell) In(l navigationLocaleView) aiLocalizedCell[aiReceiptCell] {
	return aiLocalizedCell[aiReceiptCell]{l, c}
}

func (c aiRoleCell) In(l navigationLocaleView) aiLocalizedCell[aiRoleCell] {
	return aiLocalizedCell[aiRoleCell]{l, c}
}

type aiTimestamp struct {
	Time *time.Time
	Raw  string
}

func aiTime(value string) aiTimestamp {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return aiTimestamp{Raw: value}
	}
	return aiTimestamp{Time: &t}
}

func aiDigestShort(digest string) string {
	if !validCatalogWebDigest(digest) {
		return digest
	}
	return strings.TrimPrefix(digest, "sha256:")[:12]
}

type aiChoice struct {
	Value string
	Label localizedText
}

func aiRoleChoice(role string, revision int64) string {
	return "role:" + role + ":" + strconv.FormatInt(revision, 10)
}

func aiChoices(roles []store.AIRoleSummary) []aiChoice {
	out := make([]aiChoice, 0, len(roles)+2)
	for _, r := range roles {
		out = append(out, aiChoice{aiRoleChoice(r.Role, r.Revision), localized("ai_policy.choice.role", r.Role, r.Revision)})
	}
	return append(out, aiChoice{"inherit", localized("ai_policy.choice.inherit")}, aiChoice{"none", localized("ai_policy.choice.none")})
}

type aiPolicyMachineView struct {
	MachineID, DisplayName     string
	Effective                  aiRoleCell
	Delivered                  aiReceiptCell
	Applied, Checked, InEffect aiReceiptCell
	Helper                     aiHelperView
	Install                    *operator.AIHelperInstall
	Files                      []aiFileStatusRow
	Latest                     *aiIssueView
	Choices                    []aiChoice
}

type aiIssueView struct {
	Issued, Expires aiTimestamp
	Execution       localizedText
}

func needsHelperInstall(m store.AIMachineReport) bool {
	if m.Effective.Role == "" {
		return false
	}
	switch m.Helper.State {
	case model.AIHelperNotInstalled, model.AIHelperConfigUnusable:
		return true
	case "rejected":
		return m.Helper.Error == "machine_mismatch" || m.Helper.Error == "key_mismatch"
	}
	return false
}

func aiMachineView(m store.AIMachineReport) aiPolicyMachineView {
	v := aiPolicyMachineView{MachineID: m.MachineID, DisplayName: m.DisplayName,
		Effective: aiEffectiveView(m.Effective), Delivered: aiDeliveredView(m.Delivered),
		Applied: aiAppliedView(m.Applied), Checked: aiCheckedView(m.Checked), InEffect: aiInEffectView(m),
		Helper: aiHelperStatusView(m.Helper), Files: aiFileStatusRows(m)}
	if issue := m.Latest; issue != nil {
		mode := localized("ai_policy.delivered.unknown")
		switch issue.Execution {
		case "managed":
			mode = localized("machine.ai_policy.execution.managed")
		case "monitor_only":
			mode = localized("machine.ai_policy.execution.monitor_only")
		}
		v.Latest = &aiIssueView{aiTime(issue.IssuedAt), aiTime(issue.ExpiresAt), mode}
	}
	return v
}

type aiHelperView struct {
	Cell     aiReceiptCell
	Version  string
	Reported *aiTimestamp
}

func aiHelperStatusView(h store.AIHelperReport) aiHelperView {
	v := aiHelperView{Version: h.Version}
	if h.ObservedAt != "" {
		reported := aiTime(h.ObservedAt)
		v.Reported = &reported
	}
	switch h.State {
	case "unreported":
		v.Cell = aiReceiptCell{"grey", localized("machine.ai_policy.helper.unreported"), nil}
	case "not_installed":
		v.Cell = aiReceiptCell{"grey", localized("machine.ai_policy.helper.not_installed"), nil}
	case "config_unusable":
		v.Cell = aiReceiptCell{"red", localized("machine.ai_policy.helper.config_unusable"), nil}
	case "status_unavailable":
		v.Cell = aiReceiptCell{"amber", localized("machine.ai_policy.helper.status_unavailable"), nil}
	case "disabled":
		v.Cell = aiReceiptCell{"amber", localized("machine.ai_policy.helper.disabled"), nil}
	case "applied", "partial", "expired", "monitor_only", "rejected", "no_bundle":
		v.Cell = aiReceiptCell{"green", localized("machine.ai_policy.helper.installed"), nil}
	default:
		v.Cell = aiUnknownReceipt()
	}
	return v
}

type aiFileStatusRow struct {
	FileID        string
	Label         localizedText
	Helper        aiReceiptCell
	Check         aiReceiptCell
	Secret        aiReceiptCell
	Next          []displayText
	RestoreURL    string
	RestoreLabel  localizedText
	LatestRestore *aiRestoreLink
}

func aiFileStatusRows(m store.AIMachineReport) []aiFileStatusRow {
	managed := m.Latest != nil && m.Latest.Execution == "managed"
	var rows []aiFileStatusRow
	for _, f := range m.Files {
		label, _ := aiFileLabel(f.FileID)
		row := aiFileStatusRow{FileID: f.FileID, Label: label,
			Helper: aiFileHelperView(f), Check: aiFileCheckView(f), Secret: aiFileSecretView(f)}
		facts := state.AIFileFacts{FileID: f.FileID, PathState: f.PathState, Content: f.Content, Secret: f.Secret, Result: f.Result}
		for _, code := range state.AIFileSentences(managed, facts) {
			row.Next = append(row.Next, judgeParts{phrase.P(code, f.FileID)})
		}
		rows = append(rows, row)
	}
	return rows
}

// The helper and the agent report the same path problems.
func aiFilePathView(path string) aiReceiptCell {
	switch path {
	case "":
		return aiReceiptCell{"grey", localized("machine.ai_policy.file.not_reported"), nil}
	case "symlink":
		return aiReceiptCell{"red", localized("machine.ai_policy.file.symlink"), nil}
	case "alias":
		return aiReceiptCell{"red", localized("machine.ai_policy.file.alias"), nil}
	case "not_regular":
		return aiReceiptCell{"red", localized("machine.ai_policy.file.not_regular"), nil}
	case "too_large":
		return aiReceiptCell{"red", localized("machine.ai_policy.file.too_large"), nil}
	case "unsafe_permissions":
		return aiReceiptCell{"red", localized("machine.ai_policy.file.unsafe_permissions"), nil}
	case "unreadable":
		return aiReceiptCell{"red", localized("machine.ai_policy.file.unreadable"), nil}
	default:
		return aiUnknownReceipt()
	}
}

func aiFileHelperView(f store.AIFileReport) aiReceiptCell {
	if f.FileID == "codex/requirements" {
		return aiReceiptCell{"grey", localized("machine.ai_policy.file.not_written"), nil}
	}
	switch f.Result {
	case "applied":
		return aiReceiptCell{"green", localized("machine.ai_policy.file.applied"), nil}
	case "adopted":
		return aiReceiptCell{"green", localized("machine.ai_policy.file.adopted"), nil}
	case "out_of_date":
		return aiReceiptCell{"amber", localized("machine.ai_policy.file.out_of_date"), nil}
	case "takeover_required":
		return aiReceiptCell{"amber", localized("machine.ai_policy.file.takeover_required"), nil}
	case "drifted":
		return aiReceiptCell{"amber", localized("machine.ai_policy.file.drifted"), nil}
	case "concurrent_change":
		return aiReceiptCell{"amber", localized("machine.ai_policy.file.concurrent_change"), nil}
	case "removed":
		return aiReceiptCell{"grey", localized("machine.ai_policy.file.removed"), nil}
	case "clear":
		return aiReceiptCell{"grey", localized("machine.ai_policy.file.clear"), nil}
	case "parse_failed":
		return aiReceiptCell{"red", localized("machine.ai_policy.file.parse_failed"), nil}
	case "write_failed":
		return aiReceiptCell{"red", localized("machine.ai_policy.file.write_failed"), nil}
	default:
		return aiFilePathView(f.Result)
	}
}

var aiDriftLabels = map[string]string{
	"mcp_added":         "machine.ai_policy.drift.mcp_added",
	"mcp_removed":       "machine.ai_policy.drift.mcp_removed",
	"order_changed":     "machine.ai_policy.drift.order_changed",
	"telemetry_changed": "machine.ai_policy.drift.telemetry_changed",
	"key_missing":       "machine.ai_policy.drift.key_missing",
	"value_invalid":     "machine.ai_policy.drift.value_invalid",
}

var aiSecretLabels = map[string]string{
	"private_key":  "machine.ai_policy.secret.private_key",
	"token_prefix": "machine.ai_policy.secret.token_prefix",
	"bearer":       "machine.ai_policy.secret.bearer",
	"jwt":          "machine.ai_policy.secret.jwt",
	"aws_key":      "machine.ai_policy.secret.aws_key",
}

func aiCategoryDetail(categories []string, labels map[string]string) displayText {
	var list localizedList
	for _, category := range categories {
		if id, ok := labels[category]; ok {
			list = append(list, localized(id))
		}
	}
	if len(list) == 0 {
		return nil
	}
	return list
}

func aiFileCheckView(f store.AIFileReport) aiReceiptCell {
	switch f.PathState {
	case "regular", "absent":
		switch f.Content {
		case "matches":
			return aiReceiptCell{"green", localized("machine.ai_policy.file.matches"), nil}
		case "drifted":
			return aiReceiptCell{"amber", localized("machine.ai_policy.file.drifted"), aiCategoryDetail(f.Drift, aiDriftLabels)}
		case "format_only":
			return aiReceiptCell{"amber", localized("machine.ai_policy.file.format_only"), nil}
		case "absent":
			return aiReceiptCell{"amber", localized("machine.ai_policy.file.absent"), nil}
		case "parse_failed":
			return aiReceiptCell{"red", localized("machine.ai_policy.file.parse_failed"), nil}
		case "not_checked":
			return aiReceiptCell{"grey", localized("machine.ai_policy.file.not_checked"), nil}
		case "not_enforced":
			return aiReceiptCell{"grey", localized("machine.ai_policy.file.not_enforced"), nil}
		case "unsupported_syntax":
			return aiReceiptCell{"grey", localized("machine.ai_policy.file.unsupported_syntax"), nil}
		case "unsupported":
			return aiReceiptCell{"grey", localized("machine.ai_policy.file.unsupported"), nil}
		default:
			return aiUnknownReceipt()
		}
	default:
		return aiFilePathView(f.PathState)
	}
}

func aiFileSecretView(f store.AIFileReport) aiReceiptCell {
	switch f.Secret {
	case "":
		return aiReceiptCell{"grey", localized("machine.ai_policy.file.not_reported"), nil}
	case "none":
		return aiReceiptCell{"green", localized("machine.ai_policy.secret.none"), nil}
	case "found":
		return aiReceiptCell{"red", localized("machine.ai_policy.secret.found"), aiCategoryDetail(f.SecretCategories, aiSecretLabels)}
	case "not_checked":
		return aiReceiptCell{"grey", localized("machine.ai_policy.file.not_checked"), nil}
	case "failed":
		return aiReceiptCell{"amber", localized("machine.ai_policy.secret.failed"), nil}
	default:
		return aiUnknownReceipt()
	}
}

type aiRevisionRow struct {
	Revision          int64
	Digest, CreatedBy string
	Published         aiTimestamp
}

func aiRevisionView(r store.AIRoleRevision) aiRevisionRow {
	return aiRevisionRow{r.Revision, aiDigestShort(r.Digest), r.CreatedBy, aiTime(r.CreatedAt)}
}

type aiRoleRow struct {
	aiRevisionRow
	Role               string
	Assignments, Older int
}

type aiAssignmentRow struct {
	Scope               localizedText
	ScopeID, DeviceName string
	Assignment          aiRoleCell
	Revision            int64
	Assigned            aiTimestamp
	CreatedBy           string
}

func aiScope(scope string) localizedText {
	if scope == "machine" {
		return localized("ai_policy.scope.machine")
	}
	return localized("ai_policy.scope.channel")
}

func aiAssignments(list store.AIRoleList, report store.AIPolicyReport, role string) []aiAssignmentRow {
	names := make(map[string]string, len(report.Machines))
	for _, m := range report.Machines {
		names[m.MachineID] = m.DisplayName
	}
	var rows []aiAssignmentRow
	for _, a := range list.Assignments {
		if role != "" && (a.Mode != "role" || a.Role != role) {
			continue
		}
		row := aiAssignmentRow{
			Scope: aiScope(a.ScopeType), ScopeID: a.ScopeID,
			Assignment: aiRoleCell{Role: a.Role, Revision: a.RoleRevision, Inherit: a.Mode == "inherit"},
			Revision:   a.AssignmentRevision, Assigned: aiTime(a.CreatedAt), CreatedBy: a.CreatedBy,
		}
		if a.ScopeType == "machine" {
			row.DeviceName = names[a.ScopeID]
		}
		rows = append(rows, row)
	}
	return rows
}

type aiMetric struct {
	Status aiReceiptCell
	Count  int
	Note   localizedText
}

type aiPolicyPage struct {
	Signing                            bool
	KeyID, KeygenCommand, ServeCommand string
	Metrics                            []aiMetric
	Roles                              []aiRoleRow
	Devices                            []aiPolicyMachineView
}

// Keep the key ID in a separately escaped monospace span in either language.
func (v *aiPolicyPage) SigningParts(sentence string) [2]string {
	before, after, _ := strings.Cut(sentence, v.KeyID)
	return [2]string{before, after}
}

type aiRolePageView struct {
	Role          string
	Shown, Latest int64
	Revisions     []aiRevisionRow
}

type aiPolicyForms struct {
	Publish string
	Choices []aiChoice
	Choice  string
}

func (s *Server) aiPolicy(w http.ResponseWriter, r *http.Request) {
	list, err := s.operator.AIRoles()
	if err != nil {
		s.fail(w, r, "Read AI policy", err)
		return
	}
	report, err := s.operator.AIPolicyReport("")
	if err != nil {
		s.fail(w, r, "Read AI policy", err)
		return
	}
	v := &aiPolicyPage{
		Signing: list.Signing.State == "configured", KeyID: list.Signing.KeyID,
		KeygenCommand: aiPolicyKeygenCommand, ServeCommand: aiPolicyServeCommand,
		Roles: make([]aiRoleRow, len(list.Roles)),
	}
	byName := make(map[string]*aiRoleRow, len(list.Roles))
	for i, role := range list.Roles {
		v.Roles[i] = aiRoleRow{Role: role.Role, aiRevisionRow: aiRevisionView(role.AIRoleRevision)}
		byName[role.Role] = &v.Roles[i]
	}
	// The store's summary counts only assignments pinned to the latest revision.
	for _, a := range list.Assignments {
		if row := byName[a.Role]; a.Mode == "role" && row != nil {
			row.Assignments++
			if a.RoleRevision < row.Revision {
				row.Older++
			}
		}
	}
	counts := map[string]int{}
	inEffect := 0
	for _, m := range report.Machines {
		v.Devices = append(v.Devices, aiMachineView(m))
		counts[m.Delivered.State]++
		if m.InEffect {
			inEffect++
		}
	}
	v.Metrics = append(v.Metrics, aiMetric{aiInEffectView(store.AIMachineReport{InEffect: true}), inEffect, localized("ai_policy.metric.in_effect.note")})
	for _, metric := range []struct{ state, note string }{
		{"delivered", "ai_policy.metric.delivered.note"},
		{"pending", "ai_policy.metric.pending.note"},
		{"rejected", "ai_policy.metric.rejected.note"},
		{"agent_update_required", "ai_policy.metric.agent_update.note"},
	} {
		status := aiDeliveredView(store.AIReceipt{State: metric.state})
		v.Metrics = append(v.Metrics, aiMetric{status, counts[metric.state], localized(metric.note)})
	}
	data := page{
		TitleText: localized("ai_policy.heading"), Nav: "ai-policy", Now: time.Now().Format("2006-01-02 15:04"),
		AIPolicy: v, AIAssignments: aiAssignments(list, report, ""),
	}
	if accessFromRequest(r).CanAdmin {
		data.AIForms.Publish = aiRoleSkeleton
		if v.Signing {
			data.AIForms.Choices = aiChoices(list.Roles)
		}
	}
	s.render(w, r, "ai_policy.html", data)
}

func aiPositiveRevision(value string) (int64, bool) {
	n, err := strconv.ParseInt(value, 10, 64)
	return n, err == nil && n > 0 && strconv.FormatInt(n, 10) == value
}

func aiRolePath(role string) string {
	return aiPolicyBack + "/roles/" + url.PathEscape(role)
}

func aiRoleDraftText(doc aipolicy.Role) string {
	doc.Revision = 0
	b, _ := json.MarshalIndent(doc, "", "  ")
	return string(b)
}

func (s *Server) aiRolePage(w http.ResponseWriter, r *http.Request) {
	role := r.PathValue("role")
	var revision int64
	if raw := r.URL.RawQuery; raw != "" {
		q, err := url.ParseQuery(raw)
		var ok bool
		revision, ok = aiPositiveRevision(q.Get("revision"))
		if err != nil || len(q) != 1 || len(q["revision"]) != 1 || strings.Contains(raw, "&") || !ok {
			s.renderRefusal(w, r, http.StatusBadRequest, role, aiPolicyBack, localized("ai_role.refusal.link"), localized("ai_role.refusal.revision"))
			return
		}
	}
	detail, err := s.operator.AIRole(role, revision)
	if err != nil {
		var problem *store.OperatorRequestError
		if errors.As(err, &problem) && problem.Code == "role_not_found" {
			s.renderRefusal(w, r, http.StatusNotFound, role, aiPolicyBack, localized("ai_role.refusal.link"), localized("ai_role.refusal.not_found"))
			return
		}
		s.fail(w, r, "Read AI role", err)
		return
	}
	list, err := s.operator.AIRoles()
	if err != nil {
		s.fail(w, r, "Read AI policy", err)
		return
	}
	report, err := s.operator.AIPolicyReport("")
	if err != nil {
		s.fail(w, r, "Read AI policy", err)
		return
	}
	v := &aiRolePageView{Role: role, Shown: detail.Document.Revision, Latest: detail.Revisions[0].Revision}
	var digest string
	for _, rev := range detail.Revisions {
		v.Revisions = append(v.Revisions, aiRevisionView(rev))
		if rev.Revision == v.Shown {
			digest = rev.Digest
		}
	}
	data := page{
		TitleText: localized("ai_role.heading", role), Nav: "ai-policy", Now: time.Now().Format("2006-01-02 15:04"),
		AIRole: v, AIRoleDocument: aiDocumentView(detail.Document, digest), AIRoleFiles: aiFilesView(detail.Targets),
		AIAssignments: aiAssignments(list, report, role),
	}
	if accessFromRequest(r).CanAdmin {
		data.AIForms.Publish = aiRoleDraftText(detail.Document)
		if list.Signing.State == "configured" {
			data.AIForms.Choice = aiRoleChoice(role, v.Shown)
		}
	}
	s.render(w, r, "ai_role.html", data)
}

type aiRoleDocumentView struct {
	aipolicy.Role
	Digest  string
	Metrics localizedText
}

func aiDocumentView(doc aipolicy.Role, digest string) aiRoleDocumentView {
	metrics := localized("ai_role.metrics.off")
	if doc.Requirements.Usage.ClaudeCodeMetrics {
		metrics = localized("ai_role.metrics.on")
	}
	return aiRoleDocumentView{doc, digest, metrics}
}

type aiFileRow struct {
	store.AIRoleTarget
	Label, Handling, Enforcement localizedText
}

func aiFileLabel(id string) (localizedText, bool) {
	switch aipolicy.FileID(id) {
	case aipolicy.FileClaudeSettings:
		return localized("ai_role.file.claude_settings"), true
	case aipolicy.FileCodexRequirements:
		return localized("ai_role.file.codex_requirements"), true
	case aipolicy.FileRole:
		return localized("ai_role.file.role_file"), true
	}
	return localizedText{}, false
}

func aiFilesView(targets []store.AIRoleTarget) []aiFileRow {
	var rows []aiFileRow
	for _, target := range targets {
		row := aiFileRow{AIRoleTarget: target}
		row.Label, _ = aiFileLabel(string(target.FileID))
		switch target.Mode {
		case aipolicy.ModeOwnedKeys:
			row.Handling = localized("ai_role.mode.owned_keys")
		case aipolicy.ModeVerifyOnly:
			row.Handling = localized("ai_role.mode.verify_only")
		case aipolicy.ModeOwnedFile:
			row.Handling = localized("ai_role.mode.owned_file")
		}
		switch target.EnforcedBy {
		case "claude_code":
			row.Enforcement = localized("ai_role.enforced.claude_code")
		case "codex_if_admin_configured":
			row.Enforcement = localized("ai_role.enforced.codex")
		case "none":
			row.Enforcement = localized("ai_role.enforced.none")
		}
		rows = append(rows, row)
	}
	return rows
}

type aiDiffRow struct {
	Label localizedText
	Items aipolicy.ListDiff
	Mono  bool
	Note  displayText
}

// aiMCPTarget shows what an MCP entry matches. Command arguments that
// contain spaces, quotes or backslashes, or are empty, are quoted so the
// argument boundaries stay visible.
func aiMCPTarget(e aipolicy.MCPEntry) string {
	if e.URL != "" {
		return e.URL
	}
	if e.Name != "" {
		return e.Name
	}
	args := make([]string, len(e.Command))
	for i, arg := range e.Command {
		if arg == "" || strings.ContainsAny(arg, " \t\n\"'\\") {
			arg = strconv.Quote(arg)
		}
		args[i] = arg
	}
	return strings.Join(args, " ")
}

// aiMCPDiff shows changed MCP entries the way the role document shows them.
func aiMCPDiff(d aipolicy.ListDiff) aipolicy.ListDiff {
	show := func(items []string) []string {
		out := make([]string, len(items))
		for i, item := range items {
			var e aipolicy.MCPEntry
			if json.Unmarshal([]byte(item), &e) == nil {
				item = e.ID + " " + aiMCPTarget(e)
			}
			out[i] = item
		}
		return out
	}
	return aipolicy.ListDiff{Added: show(d.Added), Removed: show(d.Removed)}
}

func aiChanges(diff aipolicy.RoleDiff, doc aiRoleDocumentView) []aiDiffRow {
	var rows []aiDiffRow
	var allow, metrics displayText
	if diff.AllowlistChanged {
		allow = localized("ai_role.diff.allowlist_unmanaged")
		if doc.Requirements.MCP.Allow != nil {
			allow = localized("ai_role.diff.allowlist_managed")
		}
	}
	if diff.MetricsChanged {
		metrics = localized("ai_role.diff.metrics", doc.Metrics)
	}
	for _, row := range []aiDiffRow{
		{Label: localized("ai_role.field.duties"), Items: diff.Duties},
		{Label: localized("ai_role.field.tools"), Items: diff.Tools},
		{Label: localized("ai_role.field.allowed"), Items: diff.Allowed},
		{Label: localized("ai_role.field.forbidden"), Items: diff.Forbidden},
		{Label: localized("ai_role.field.approval_required"), Items: diff.ApprovalRequired},
		{Label: localized("ai_role.field.mcp_allow"), Items: aiMCPDiff(diff.MCPAllow), Mono: true, Note: allow},
		{Label: localized("ai_role.field.mcp_deny"), Items: aiMCPDiff(diff.MCPDeny), Mono: true},
		{Label: localized("ai_role.field.metrics"), Note: metrics},
	} {
		if len(row.Items.Added)+len(row.Items.Removed) > 0 || row.Note != nil {
			rows = append(rows, row)
		}
	}
	return rows
}

type aiRoleReviewPage struct {
	Preview               store.AIRolePreview
	Changes               []aiDiffRow
	Draft, IdempotencyKey string
}

func (s *Server) parseAIRoleForm(w http.ResponseWriter, r *http.Request, failed localizedText) bool {
	r.Body = http.MaxBytesReader(w, r.Body, aiRoleFormMaxBytes)
	if err := r.ParseForm(); err != nil {
		s.renderRefusal(w, r, http.StatusRequestEntityTooLarge, "", aiPolicyBack, failed, localized("ai_role.refusal.too_large"))
		return false
	}
	return true
}

func (s *Server) decodeAIRole(w http.ResponseWriter, r *http.Request, draft string, failed localizedText) (aipolicy.Role, bool) {
	doc, err := aipolicy.DecodeDraft([]byte(draft))
	if err != nil {
		detail := localized("ai_role.refusal.document")
		var problem *aipolicy.Error
		if errors.As(err, &problem) && problem.Path != "" {
			detail = localized("ai_role.refusal.field", problem.Path)
		}
		s.renderRefusal(w, r, http.StatusBadRequest, "", aiPolicyBack, failed, detail)
		return aipolicy.Role{}, false
	}
	return doc, true
}

func (s *Server) previewAIRole(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	failed := localized("flows.ai_role.preview_failed")
	if !s.parseAIRoleForm(w, r, failed) {
		return
	}
	draft := r.PostFormValue("draft")
	doc, ok := s.decodeAIRole(w, r, draft, failed)
	if !ok {
		return
	}
	preview, err := s.operator.PreviewAIRole(store.AIRoleRequest{Draft: json.RawMessage(draft)})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "AI role preview", doc.Role, aiPolicyBack, failed)
		return
	}
	key, err := operator.NewIdempotencyKey("web-ai-role")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, doc.Role, aiPolicyBack, failed, localized("flows.refusal.request_key"))
		return
	}
	title := localized("ai_role.review.heading", doc.Role, preview.Revision)
	if preview.Unchanged {
		title = localized("ai_role.review.unchanged.heading", doc.Role)
	}
	back := aiPolicyBack
	if preview.CurrentRevision > 0 {
		back = aiRolePath(doc.Role)
	}
	document := aiDocumentView(preview.Document, preview.Digest)
	s.render(w, r, "ai_role_review.html", page{
		TitleText: title, Nav: "ai-policy", ReturnTo: back, Now: time.Now().Format("2006-01-02 15:04"),
		AIRoleDocument: document, AIRoleFiles: aiFilesView(preview.Targets),
		AIRoleReview: &aiRoleReviewPage{Preview: preview, Changes: aiChanges(preview.Diff, document), Draft: draft, IdempotencyKey: key},
	})
}

func (s *Server) publishAIRole(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	failed := localized("flows.ai_role.publish_failed")
	if !s.parseAIRoleForm(w, r, failed) {
		return
	}
	expected, err := strconv.ParseInt(r.PostFormValue("expected_revision"), 10, 64)
	if err != nil || expected < 0 {
		s.renderRefusal(w, r, http.StatusBadRequest, "", aiPolicyBack, failed, localized("action.refusal.incomplete"))
		return
	}
	draft := r.PostFormValue("draft")
	doc, ok := s.decodeAIRole(w, r, draft, failed)
	if !ok {
		return
	}
	back := aiPolicyBack
	if expected > 0 {
		back = aiRolePath(doc.Role)
	}
	if r.PostFormValue("confirm_role") != doc.Role {
		s.renderRefusal(w, r, http.StatusBadRequest, doc.Role, back, failed, localized("ai_policy.refusal.confirm"))
		return
	}
	result, err := s.operator.PublishAIRole(operator.ActorFromRequest(r, operator.SourceKindWeb), r.PostFormValue("idempotency_key"), store.AIRoleRequest{
		Draft: json.RawMessage(draft), ExpectedRevision: &expected, PreviewDigest: r.PostFormValue("preview_digest"),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "AI role publish", doc.Role, back, failed)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, aiRolePath(result.Role), http.StatusSeeOther)
}

func parseAIChoice(choice string) (mode, role string, revision int64, ok bool) {
	if choice == "none" || choice == "inherit" {
		return choice, "", 0, true
	}
	mode, rest, _ := strings.Cut(choice, ":")
	role, value, _ := strings.Cut(rest, ":")
	revision, ok = aiPositiveRevision(value)
	return mode, role, revision, ok && mode == "role" && role != ""
}

type aiChangeRow struct {
	MachineID, DisplayName string
	Before, After          aiRoleCell
	Eligibility            localizedText
}

type aiAssignmentReviewPage struct {
	Preview                        store.AIAssignmentPreview
	Scope, ScopeID, DeviceName     string
	ScopeLabel                     localizedText
	Assignment                     aiRoleCell
	Digest, Choice, IdempotencyKey string
	Changed                        int
	Devices                        []aiChangeRow
}

func aiEligibility(value string) localizedText {
	switch value {
	case "managed":
		return localized("ai_assignment.eligibility.managed")
	case "monitor_only":
		return localized("ai_assignment.eligibility.monitor_only")
	case "retired":
		return localized("ai_assignment.eligibility.retired")
	case "agent_update_required":
		return localized("ai_assignment.eligibility.agent_update_required")
	default:
		return localized("ai_policy.delivered.unknown")
	}
}

func (s *Server) previewAIAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	failed := localized("flows.ai_assignment.preview_failed")
	scope := r.PostFormValue("scope")
	target := strings.TrimSpace(r.PostFormValue("target"))
	choice := r.PostFormValue("choice")
	mode, role, n, ok := parseAIChoice(choice)
	if (scope != "machine" && scope != "channel") || target == "" || !ok {
		s.renderRefusal(w, r, http.StatusBadRequest, target, aiPolicyBack, failed, localized("action.refusal.incomplete"))
		return
	}
	if scope == "channel" && mode == "inherit" {
		s.renderRefusal(w, r, http.StatusBadRequest, target, aiPolicyBack, failed, localized("ai_policy.refusal.channel_inherit"))
		return
	}
	scopeID, deviceName := target, ""
	if scope == "machine" {
		scopeID, deviceName, ok = s.assignmentMachineID(w, r, target, aiPolicyBack)
		if !ok {
			return
		}
	}
	preview, err := s.operator.PreviewAIAssignment(store.AIAssignmentRequest{
		ScopeType: scope, ScopeID: scopeID, Mode: mode, Role: role, RoleRevision: n,
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "AI assignment preview", scopeID, aiPolicyBack, failed)
		return
	}
	key, err := operator.NewIdempotencyKey("web-ai-assign")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, scopeID, aiPolicyBack, failed, localized("flows.refusal.request_key"))
		return
	}
	title := localized("ai_assignment.review.heading", deviceName)
	if scope == "channel" {
		title = localized("ai_assignment.review.heading", localized("ai_assignment.review.channel", scopeID))
	}
	v := &aiAssignmentReviewPage{
		Preview: preview, Scope: scope, ScopeID: scopeID, ScopeLabel: aiScope(scope), DeviceName: deviceName,
		Assignment: aiRoleCell{Role: role, Revision: n, Inherit: mode == "inherit"},
		Digest:     aiDigestShort(preview.RoleDigest), Choice: choice, IdempotencyKey: key,
	}
	for _, m := range preview.Machines {
		if m.Before.Role != m.After.Role || m.Before.Revision != m.After.Revision {
			v.Changed++
		}
		v.Devices = append(v.Devices, aiChangeRow{
			MachineID: m.MachineID, DisplayName: m.DisplayName, Eligibility: aiEligibility(m.Eligibility),
			Before: aiEffectiveView(m.Before), After: aiEffectiveView(m.After),
		})
	}
	s.render(w, r, "ai_assignment_review.html", page{
		TitleText: title, Nav: "ai-policy", ReturnTo: aiPolicyBack, Now: time.Now().Format("2006-01-02 15:04"), AIAssignmentReview: v,
	})
}

func (s *Server) applyAIAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	failed := localized("flows.ai_assignment.failed")
	scope, scopeID := r.PostFormValue("scope"), r.PostFormValue("scope_id")
	mode, role, n, ok := parseAIChoice(r.PostFormValue("choice"))
	expected, err := strconv.ParseInt(r.PostFormValue("expected_assignment_revision"), 10, 64)
	if (scope != "machine" && scope != "channel") || scopeID == "" || !ok || err != nil || expected < 0 {
		s.renderRefusal(w, r, http.StatusBadRequest, scopeID, aiPolicyBack, failed, localized("action.refusal.incomplete"))
		return
	}
	if r.PostFormValue("confirm_scope_id") != scopeID {
		s.renderRefusal(w, r, http.StatusBadRequest, scopeID, aiPolicyBack, failed, localized("ai_policy.refusal.confirm"))
		return
	}
	result, err := s.operator.AssignAIRole(operator.ActorFromRequest(r, operator.SourceKindWeb), r.PostFormValue("idempotency_key"), store.AIAssignmentRequest{
		ScopeType: scope, ScopeID: scopeID, Mode: mode, Role: role, RoleRevision: n,
		ExpectedAssignmentRevision: &expected, PreviewDigest: r.PostFormValue("preview_digest"),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "AI assignment", scopeID, aiPolicyBack, failed)
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, aiPolicyBack+"#devices", http.StatusSeeOther)
}
