package web

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const auditWebPageLimit = 100

type auditPageView struct {
	Result operator.AuditListResult

	AuditID         string
	SurroundingHref string

	MachineID   string
	Actions     []auditActionFilter
	Outcome     string
	Principal   string
	Capability  string
	SourceKind  string
	Correlation string
	From        string
	To          string
	Denials     string
	Limit       int
	// DenialSample is how many operator denials the sampled view keeps.
	DenialSample int

	HasFilters    bool
	NextHref      string
	FirstPageHref string
}

type auditActionFilter struct {
	Value    string
	Label    displayText
	Selected bool
}

// auditActionIDs names every audit action this Hub writes. Only the page shows
// the name; filters, the CSV and the operator API keep the stored code.
var auditActionIDs = map[string]string{
	"chat-command":                        "history.audit.action.chat_command",
	"chat-approval-request":               "history.audit.action.chat_approval_request",
	"chat-approval-approve":               "history.audit.action.chat_approval_approve",
	"chat-approval-deny":                  "history.audit.action.chat_approval_deny",
	"certificate_create":                  "history.audit.action.certificate_create",
	"certificate_update":                  "history.audit.action.certificate_update",
	"certificate_delete":                  "history.audit.action.certificate_delete",
	"certificate_probe":                   "history.audit.action.certificate_probe",
	"disk_ownership":                      "history.audit.action.disk_ownership",
	"disk_ownership_handoff":              "history.audit.action.disk_ownership_handoff",
	"disk_ownership_rollback":             "history.audit.action.disk_ownership_rollback",
	"disk_ownership_observed":             "history.audit.action.disk_ownership_observed",
	"disk_ownership_rollback_complete":    "history.audit.action.disk_ownership_rollback_complete",
	"disk_setup_approve":                  "history.audit.action.disk_setup_approve",
	"disk_setup_cancel":                   "history.audit.action.disk_setup_cancel",
	"disk_setup_result":                   "history.audit.action.disk_setup_result",
	"disk_report_complete":                "history.audit.action.disk_report_complete",
	"disk_pressure_trigger":               "history.audit.action.disk_pressure_trigger",
	"disk_alert_ack":                      "history.audit.action.disk_alert_ack",
	"service-token-create":                "history.audit.action.service_token_create",
	"service-token-create-denied":         "history.audit.action.service_token_create_denied",
	"service-token-revoke":                "history.audit.action.service_token_revoke",
	"service-token-revoke-denied":         "history.audit.action.service_token_revoke_denied",
	"service-token-rotate":                "history.audit.action.service_token_rotate",
	"service-token-reissue":               "history.audit.action.service_token_reissue",
	"service-token-routes-edit":           "history.audit.action.service_token_routes_edit",
	"service-token-routes-edit-denied":    "history.audit.action.service_token_routes_edit_denied",
	"service-token-list":                  "history.audit.action.service_token_list",
	"service-token-request":               "history.audit.action.service_token_request",
	"service-token-hermes-preset-migrate": "history.audit.action.service_token_hermes_preset_migrate",

	"machine-execution-policy-preview": "history.audit.action.machine_execution_policy_preview",
	"machine-execution-policy-apply":   "history.audit.action.machine_execution_policy_apply",
	"signin_start":                     "history.audit.action.signin_start",
	"signin_code_submitted":            "history.audit.action.signin_code_submitted",
	"signin_cancel":                    "history.audit.action.signin_cancel",
	"signin_result":                    "history.audit.action.signin_result",
	"signin_notifications":             "history.audit.action.signin_notifications",
	"loop-policy":                      "history.audit.action.loop_policy",
	"finding-acknowledge":              "history.audit.action.finding_acknowledge",
	"finding-defer":                    "history.audit.action.finding_defer",
	"finding-reopen":                   "history.audit.action.finding_reopen",
	"loop-acknowledge":                 "history.audit.action.loop_acknowledge",
	"loop-resolve":                     "history.audit.action.loop_resolve",
	"fleet_readiness_profile":          "history.audit.action.fleet_readiness_profile",
	"host_readiness_config":            "history.audit.action.host_readiness_config",
	"fleet_host_profile":               "history.audit.action.fleet_host_profile",
	"channel-manage":                   "history.audit.action.channel_manage",
	"channel-test":                     "history.audit.action.channel_test",
	"chat-allowlist":                   "history.audit.action.chat_allowlist",
	"secret-test":                      "history.audit.action.secret_test",
	"disk-policy-preview":              "history.audit.action.disk_policy_preview",
	"disk-policy-apply":                "history.audit.action.disk_policy_apply",
	"ops-approval":                     "history.audit.action.ops_approval",
	"schedule-upsert-preview":          "history.audit.action.schedule_upsert_preview",
	"schedule-upsert-apply":            "history.audit.action.schedule_upsert_apply",
	"schedule-set-enabled-preview":     "history.audit.action.schedule_set_enabled_preview",
	"schedule-set-enabled-apply":       "history.audit.action.schedule_set_enabled_apply",
	"schedule-run":                     "history.audit.action.schedule_run",
	"schedule-run-now":                 "history.audit.action.schedule_run_now",
	"schedule-job-cancel":              "history.audit.action.schedule_job_cancel",
	"script-run-preview":               "history.audit.action.script_run_preview",
	"script-run-apply":                 "history.audit.action.script_run_apply",
	"script-run-complete":              "history.audit.action.script_run_complete",
	"hub-login-guessing":               "history.audit.action.hub_login_guessing",
	"hub-setup":                        "history.audit.action.hub_setup",
	"hub-user-created":                 "history.audit.action.hub_user_created",
	"hub-user-disabled":                "history.audit.action.hub_user_disabled",
	"hub-user-enabled":                 "history.audit.action.hub_user_enabled",
	"hub-user-renamed":                 "history.audit.action.hub_user_renamed",
	"hub-user-email-changed":           "history.audit.action.hub_user_email_changed",
	"hub-user-role-changed":            "history.audit.action.hub_user_role_changed",
	"hub-login-ok":                     "history.audit.action.hub_login_ok",
	"hub-login-failed":                 "history.audit.action.hub_login_failed",
	"hub-lockout":                      "history.audit.action.hub_lockout",
	"hub-logout":                       "history.audit.action.hub_logout",
	"hub-password-changed":             "history.audit.action.hub_password_changed",
	"mfa-enabled":                      "history.audit.action.mfa_enabled",
	"mfa-disabled":                     "history.audit.action.mfa_disabled",
	"mfa-failed":                       "history.audit.action.mfa_failed",
	"recovery-code-used":               "history.audit.action.recovery_code_used",
	"recovery-codes-regenerated":       "history.audit.action.recovery_codes_regenerated",
	"connect":                          "history.audit.action.connect",
	"retire":                           "history.audit.action.retire",
	"unretire":                         "history.audit.action.unretire",
	"join_approve":                     "history.audit.action.join_approve",
	"join_reject":                      "history.audit.action.join_reject",
	"keyed-installer-download":         "history.audit.action.keyed_installer_download",
	"enroll-token":                     "history.audit.action.enroll_token",
	"revoke-token":                     "history.audit.action.revoke_token",
	"enrollment-limit":                 "history.audit.action.enrollment_limit",
	"deployment-create":                "history.audit.action.deployment_create",
	"deployment-retry":                 "history.audit.action.deployment_retry",
	"deployment-continue":              "history.audit.action.deployment_continue",
	"deployment-skip-failed-batch":     "history.audit.action.deployment_skip_failed_batch",
	"deployment-pause":                 "history.audit.action.deployment_pause",
	"deployment-abandon":               "history.audit.action.deployment_abandon",
	"deployment-expedite":              "history.audit.action.deployment_expedite",
	"ring-pause":                       "history.audit.action.ring_pause",
	"ring-resume":                      "history.audit.action.ring_resume",
	"ring-soak":                        "history.audit.action.ring_soak",
	"artifact-fetch":                   "history.audit.action.artifact_fetch",
	"catalog-manifest":                 "history.audit.action.catalog_manifest",
	"machine-profile":                  "history.audit.action.machine_profile",
	"machine-profile-assign":           "history.audit.action.machine_profile_assign",
	"machine-channel":                  "history.audit.action.machine_channel",
	"machine-assigned-user":            "history.audit.action.machine_assigned_user",
	"agent-session-open":               "history.audit.action.agent_session_open",
	"agent-session-close":              "history.audit.action.agent_session_close",
	"machine-lifecycle":                "history.audit.action.machine_lifecycle",
	"identity-accept":                  "history.audit.action.identity_accept",
	"machine-rename":                   "history.audit.action.machine_rename",
	"machine-notes":                    "history.audit.action.machine_notes",
	"agent-credential-rotate":          "machine.agent_credential.audit.rotate",
	"agent-credential-revoke":          "machine.agent_credential.audit.revoke",
	"agent-credential-issue":           "machine.agent_credential.audit.issue",
	"agent-credential-switch":          "machine.agent_credential.audit.switch",
	"package-removal":                  "history.audit.action.package_removal",
	"diagnostic-noop":                  "history.audit.action.diagnostic_noop",
	"device-sync":                      "history.audit.action.device_sync",
	"collect-diagnostics":              "history.audit.action.collect_diagnostics",
	"tailnet-peer-ignore":              "history.audit.action.tailnet_peer_ignore",
	"retention-prune":                  "history.audit.action.retention_prune",
	"restore-drill":                    "history.audit.action.restore_drill",
	"verifier-register":                "history.audit.action.verifier_register",
	"verifier-revoke":                  "history.audit.action.verifier_revoke",
	"verification-assign":              "history.audit.action.verification_assign",
	"setting-policy":                   "history.audit.action.setting_policy",
	"setting-assign":                   "history.audit.action.setting_assign",
	"ai-role-publish":                  "history.audit.action.ai_role_publish",
	"ai-role-assign":                   "history.audit.action.ai_role_assign",
	"ai-file-restore":                  "history.audit.action.ai_file_restore",
	"compliance-policy":                "history.audit.action.compliance_policy",
	"compliance-assign":                "history.audit.action.compliance_assign",
	"maintenance-profile":              "history.audit.action.maintenance_profile",
	"maintenance-dry-run":              "history.audit.action.maintenance_dry_run",
	"maintenance-canary":               "history.audit.action.maintenance_canary",
	"maintenance-continue":             "history.audit.action.maintenance_continue",
	"maintenance-abandon":              "history.audit.action.maintenance_abandon",
	"operator-denied":                  "history.audit.action.operator_denied",
	"usage-alert-settings":             "history.audit.action.usage_alert_settings",
	"offline-alert-settings":           "history.audit.action.offline_alert_settings",
}

// auditActionText names a stored audit action. A code this Hub has no name for
// shows as stored, so a newer or foreign action is still readable.
func auditActionText(action string) displayText { return codeText(auditActionIDs, action) }

// changeKindText names a stored change kind for the change count header.
func changeKindText(kind string) displayText { return codeText(changeKindIDs, kind) }

func init() {
	funcs["auditActionText"] = auditActionText
	funcs["changeKindText"] = changeKindText
}

// Translate only the framing and count at the end of each identity. Hints
// and UTC times are evidence. Preserve an unrecognized detail verbatim.
var identityReportSuffix = regexp.MustCompile(` \(([0-9]+) reports?(, kept)?\)$`)

type identityEvidenceText string

func (e identityEvidenceText) render(locale navigationLocale) (string, error) {
	body, ok := strings.CutPrefix(string(e), "Identities reported: ")
	if !ok {
		return string(e), nil
	}
	var parts []string
	for item := range strings.SplitSeq(body, "; ") {
		match := identityReportSuffix.FindStringSubmatch(item)
		if match == nil {
			return string(e), nil
		}
		count, err := strconv.Atoi(match[1])
		if err != nil {
			return string(e), nil
		}
		id := "machine.identity.reports"
		if match[2] != "" {
			id = "machine.identity.reports_kept"
		}
		part, err := locale.text(id, strings.TrimSuffix(item, match[0]), countText{"machine.identity.count_one", "machine.identity.count_many", count})
		if err != nil {
			return "", err
		}
		parts = append(parts, part)
	}
	sep, err := locale.text("machine.identity.separator")
	if err != nil {
		return "", err
	}
	return locale.text("machine.identity.reported", strings.Join(parts, sep))
}

// auditPage is an HTML adapter over the same safe read service used by the
// operator JSON API and official CLI. It must not scan or normalize audit rows
// independently: malformed legacy evidence belongs in the DTO's explicit
// null/Issues representation.
func (s *Server) auditPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	request, err := parseAuditPageRequest(r)
	if err != nil {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, auditPageRefusal(r))
		return
	}
	now := time.Now().UTC()
	result, err := s.operator.ListAuditContext(r.Context(), request, now)
	if err != nil {
		if errors.Is(err, operator.ErrInvalidAuditRead) {
			s.renderQueryRefusal(w, r, http.StatusBadRequest, auditPageRefusal(r))
			return
		}
		log.Printf("failed to read audit page: %v", err)
		localizedHTTPError(w, r, http.StatusInternalServerError, localized("history.audit.read_failed"))
		return
	}

	locale := navigationLocaleFromRequest(r)
	for i, event := range result.Items {
		if evidence := event.IdentityEvidence(); evidence != "" {
			detail, err := identityEvidenceText(evidence).render(locale)
			if err != nil {
				localizedHTTPError(w, r, http.StatusInternalServerError, localized("history.audit.read_failed"))
				return
			}
			result.Items[i].Detail = &detail
		}
	}

	selected := make(map[store.AuditAction]bool, len(request.Actions))
	for _, action := range request.Actions {
		selected[action] = true
	}
	view := &auditPageView{
		Result: result, MachineID: request.MachineID,
		Outcome: string(request.Outcome), Principal: request.Principal, Capability: request.Capability,
		SourceKind: request.SourceKind, Correlation: request.Correlation,
		From: auditWebTime(request.From), To: auditWebTime(request.To),
		Denials: string(result.Denials.Mode), Limit: request.Limit,
		DenialSample: operator.DefaultAuditOperatorDenialSample,
		HasFilters: request.AuditID != nil || request.MachineID != "" || len(request.Actions) > 0 || request.Outcome != "" ||
			request.Principal != "" || request.Capability != "" || request.SourceKind != "" ||
			request.Correlation != "" || request.From != nil || request.To != nil ||
			request.Denials == operator.AuditDenialsAll || request.Limit != auditWebPageLimit,
	}
	if request.AuditID != nil {
		view.AuditID = strconv.FormatInt(*request.AuditID, 10)
		surrounding := operator.AuditListRequest{
			MachineID: request.MachineID, From: request.From, To: request.To,
			Denials: request.Denials, Limit: request.Limit,
		}
		if surrounding.MachineID == "" && len(result.Items) == 1 {
			surrounding.MachineID = pointerString(result.Items[0].MachineID)
		}
		view.SurroundingHref = auditWebURL(surrounding, "")
	}
	for _, action := range store.AuditActions() {
		view.Actions = append(view.Actions, auditActionFilter{
			Value: string(action), Label: auditActionText(string(action)), Selected: selected[action],
		})
	}
	if result.NextCursor != nil {
		view.NextHref = auditWebURL(request, *result.NextCursor)
	}
	if request.Cursor != "" {
		view.FirstPageHref = auditWebURL(request, "")
	}

	// ⚠ Title 不帶「· clawctl」—— base.html 已經接了。
	s.render(w, r, "audit.html", page{
		Title: "稽核記錄", TitleText: localized("history.audit.heading"), Nav: "audit",
		Now: now.Local().Format("2006-01-02 15:04"), Audit: view,
	})
}

func parseAuditPageRequest(r *http.Request) (operator.AuditListRequest, error) {
	if r == nil || r.URL == nil {
		return operator.AuditListRequest{}, errors.New("missing request URL")
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return operator.AuditListRequest{}, errors.New("invalid query encoding")
	}
	allowed := map[string]bool{
		"audit_id": true, "machine": true, "machine_id": true, "action": true, "outcome": true,
		"principal": true, "capability": true, "source_kind": true, "correlation": true,
		"from": true, "to": true, "denials": true, "limit": true, "cursor": true,
	}
	for key := range values {
		if !allowed[key] {
			return operator.AuditListRequest{}, errors.New("unknown query field")
		}
	}
	if _, legacy := values["machine"]; legacy {
		if _, canonical := values["machine_id"]; canonical {
			return operator.AuditListRequest{}, errors.New("ambiguous machine filter")
		}
	}
	request := operator.AuditListRequest{Limit: auditWebPageLimit}
	if value, err := oneAuditWebValue(values, "audit_id"); err != nil {
		return request, err
	} else if value != "" {
		request.AuditID, err = operator.ParseAuditID(value)
		if err != nil {
			return request, err
		}
	}
	outcome := ""
	fields := []struct {
		name   string
		target *string
	}{
		{"outcome", &outcome}, {"principal", &request.Principal}, {"capability", &request.Capability},
		{"source_kind", &request.SourceKind}, {"correlation", &request.Correlation}, {"cursor", &request.Cursor},
	}
	if _, ok := values["machine_id"]; ok {
		fields = append(fields, struct {
			name   string
			target *string
		}{"machine_id", &request.MachineID})
	} else {
		fields = append(fields, struct {
			name   string
			target *string
		}{"machine", &request.MachineID})
	}
	for i := range fields {
		value, err := oneAuditWebValue(values, fields[i].name)
		if err != nil {
			return operator.AuditListRequest{}, err
		}
		*fields[i].target = value
	}
	request.Outcome = store.AuditOutcome(outcome)
	if raw, present := values["action"]; present {
		seen := make(map[store.AuditAction]bool, len(raw))
		for _, value := range raw {
			action := store.AuditAction(value)
			if value == "" || !store.IsKnownAuditAction(action) || seen[action] {
				return operator.AuditListRequest{}, errors.New("invalid action filter")
			}
			seen[action] = true
			request.Actions = append(request.Actions, action)
		}
	}
	if value, err := oneAuditWebValue(values, "denials"); err != nil {
		return operator.AuditListRequest{}, err
	} else if value != "" {
		request.Denials = operator.AuditDenialMode(value)
	} else {
		request.Denials = operator.AuditDenialsSampled
	}
	if value, err := oneAuditWebValue(values, "limit"); err != nil {
		return operator.AuditListRequest{}, err
	} else if value != "" {
		request.Limit, err = strconv.Atoi(value)
		if err != nil || request.Limit < 1 || request.Limit > operator.MaxAuditReadLimit {
			return operator.AuditListRequest{}, errors.New("invalid limit")
		}
	}
	for _, field := range []struct {
		name   string
		target **time.Time
	}{
		{"from", &request.From}, {"to", &request.To},
	} {
		value, err := oneAuditWebValue(values, field.name)
		if err != nil {
			return operator.AuditListRequest{}, err
		}
		if value == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil || parsed.Nanosecond() != 0 {
			return operator.AuditListRequest{}, errors.New("invalid time filter")
		}
		parsed = parsed.UTC()
		*field.target = &parsed
	}
	return request, nil
}

func oneAuditWebValue(values url.Values, name string) (string, error) {
	raw, present := values[name]
	if !present {
		return "", nil
	}
	if len(raw) != 1 {
		return "", fmt.Errorf("duplicate %s", name)
	}
	return raw[0], nil
}

func auditWebTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func auditWebURL(request operator.AuditListRequest, cursor string) string {
	values := make(url.Values)
	if request.AuditID != nil {
		values.Set("audit_id", strconv.FormatInt(*request.AuditID, 10))
	}
	if request.MachineID != "" {
		values.Set("machine_id", request.MachineID)
	}
	for _, action := range request.Actions {
		values.Add("action", string(action))
	}
	for _, field := range []struct{ name, value string }{
		{"outcome", string(request.Outcome)}, {"principal", request.Principal},
		{"capability", request.Capability}, {"source_kind", request.SourceKind},
		{"correlation", request.Correlation}, {"from", auditWebTime(request.From)},
		{"to", auditWebTime(request.To)}, {"denials", string(request.Denials)},
	} {
		if field.value != "" {
			values.Set(field.name, field.value)
		}
	}
	values.Set("limit", strconv.Itoa(request.Limit))
	if cursor != "" {
		values.Set("cursor", cursor)
	}
	encoded := values.Encode()
	if encoded == "" {
		return "/audit"
	}
	return "/audit?" + encoded
}
