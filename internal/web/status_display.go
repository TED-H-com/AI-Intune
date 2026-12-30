package web

import (
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/phrase"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// statusDisplayLabel is UI-only; wire values and filter values stay canonical.
func statusDisplayLabel(s state.State) string {
	if s == state.Degraded {
		return "Needs attention"
	}
	return string(s)
}

type deviceFindingCounts map[string]int

// fleetFindingDecisions holds each active device's open findings with an
// acknowledgement or deferral in effect, by finding key.
type fleetFindingDecisions store.FindingDecisionsByMachine

func (d fleetFindingDecisions) current(machine string, f state.Finding) (store.FindingDecision, bool) {
	if f.Advisory {
		return store.FindingDecision{}, false
	}
	decision, ok := d[machine][f.Key()]
	return decision, ok
}

// Deadline is the decision in effect on one of a device's findings, in
// Attention's words, or nil when there is none.
func (d fleetFindingDecisions) Deadline(machine string, f state.Finding) displayText {
	decision, ok := d.current(machine, f)
	if !ok {
		return nil
	}
	return findingDeadline(decision)
}

// nextUndecided returns the finding the dashboard names for the device: the
// judge's lead finding (the one its reason states) while it has no decision in
// effect, otherwise the most severe finding without one, the first of equals.
// The device's assessment and the daily report name the same finding. open
// reports whether the device has any finding that a decision can cover.
func (d fleetFindingDecisions) nextUndecided(m store.MachineRow) (next state.Finding, undecided, open bool) {
	for _, f := range m.Findings {
		if f.Advisory {
			continue
		}
		open = true
		if _, ok := d.current(m.MachineID, f); ok {
			continue
		}
		if f.Message == m.Reason {
			return f, true, true
		}
		if !undecided || f.Severity > next.Severity {
			next, undecided = f, true
		}
	}
	return next, undecided, open
}

func (counts deviceFindingCounts) ReviewURL(machine string, reasons []localizedText) string {
	if counts[machine] > 0 {
		return attentionURL(machine, "", "")
	}
	if len(reasons) > 0 {
		return "/machines/" + url.PathEscape(machine) + "#attention-next-action"
	}
	return ""
}

// attentionReasons builds short reasons from structured states and finding
// categories, never from credential notes, errors or diagnostic text, which may
// hold secrets. Templates render the reasons through the catalog.
func attentionReasons(s state.State, credentials []state.CredFact, findings []state.Finding, judgeReason ...string) []localizedText {
	if s != state.Degraded {
		return nil
	}
	var reasons []localizedText
	add := func(reason localizedText) {
		for _, existing := range reasons {
			if reflect.DeepEqual(existing, reason) {
				return
			}
		}
		reasons = append(reasons, reason)
	}
	for _, c := range credentials {
		known := false
		switch c.Provider {
		case "grok", "claude", "codex", "gemini", "openai", "agy":
			known = true
		}
		ids, ok := attentionCredentialIDs[c.Status]
		if model.InvalidSavedSignin(model.CredStatus(c.Status), c.Source) {
			ids.named, ids.unnamed = "attention.saved_signin_invalid", "machine.credential.saved_invalid"
		}
		switch {
		case !ok:
		case known:
			add(localized(ids.named, c.Provider))
		default:
			add(localized(ids.unnamed))
		}
	}
	credentialReasonCount := len(reasons)
	for _, f := range findings {
		if f.Severity < 2 || f.Advisory {
			continue
		}
		if f.Kind == "credential" && credentialReasonCount > 0 {
			continue
		}
		add(localized(findingSummaryID(f)))
	}
	// An advisory finding does not affect the status, so it is named only when
	// nothing that does explains why the machine needs attention.
	if len(reasons) == 0 {
		for _, f := range findings {
			if f.Advisory {
				add(localized(findingSummaryID(f)))
			}
		}
	}
	if len(reasons) == 0 {
		id := "attention.judge"
		if len(judgeReason) > 0 {
			id = shortJudgeReason(judgeReason[0], id)
		}
		add(localized(id))
	}
	if len(reasons) > 3 {
		return append(reasons[:3:3], localized("attention.more", len(reasons)-3))
	}
	return reasons
}

// attentionCredentialIDs names the reason for each credential status, with
// the provider named or, for a provider the Hub does not know, unnamed.
var attentionCredentialIDs = map[string]struct{ named, unnamed string }{
	"expired":      {"attention.signin_expired", "attention.provider_signin_expired"},
	"expires_soon": {"attention.login_expires_soon", "attention.provider_login_expires_soon"},
	"failed":       {"attention.request_failed", "attention.provider_request_failed"},
}

var attentionFindingIDs = map[string]string{
	"memory":     "attention.memory",
	"disk":       "attention.disk",
	"workload":   "attention.workload",
	"agent":      "attention.agent",
	"clock":      "attention.clock",
	"config":     "attention.config",
	"credential": "attention.credential",
	"machine":    "attention.machine",
}

// findingSummaryID is the catalog id of a finding's short, safe summary.
func findingSummaryID(f state.Finding) string {
	id := attentionFindingIDs[f.Kind]
	if f.Kind == "workload" {
		switch {
		case strings.HasPrefix(f.Code, "workload.artifact"), strings.HasPrefix(f.Code, "workload.events"):
			id = "attention.declared_workload"
			if f.Advisory {
				id = "attention.declared_workload_advisory"
			}
		case f.Advisory:
			id = "attention.workload_advisory"
		}
	}
	if id == "" {
		id = "attention.finding"
	}
	return shortJudgeReason(f.Message, id)
}

// chineseSourceText is a sentence that another package writes only in
// Traditional Chinese, such as a judge reason from internal/state. Pages in
// that locale show the sentence; other locales show the catalog stand-in.
type chineseSourceText struct {
	sentence string
	standIn  localizedText
}

func (t chineseSourceText) render(locale navigationLocale) (string, error) {
	if locale == navigationLocaleTraditionalChinese {
		return t.sentence, nil
	}
	return t.standIn.render(locale)
}

// sourceText is a sentence another package wrote. Those packages write
// English; a sentence stored before they did is Traditional Chinese. Pages
// in the sentence's language show it, other pages show the stand-in.
func sourceText(sentence string, standIn localizedText) displayText {
	if hasHan(sentence) {
		return chineseSourceText{sentence, standIn}
	}
	return englishSourceText{sentence, standIn}
}

// hasHan reports that text holds a Chinese character.
func hasHan(text string) bool {
	return strings.IndexFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
}

func credentialStatusLabelID(status model.CredStatus, source string) string {
	if model.InvalidSavedSignin(status, source) {
		return "machine.credential.saved_invalid"
	}
	return credentialStatusLabelIDs[status]
}

// credentialStatusLabelIDs names the catalog label of each credential state.
var credentialStatusLabelIDs = map[model.CredStatus]string{
	model.CredAbsent:      "machine.credential.absent",
	model.CredConfigured:  "machine.credential.configured",
	model.CredExpiresSoon: "machine.credential.expires_soon",
	model.CredExpired:     "machine.credential.expired",
	model.CredUnknown:     "machine.credential.unknown",
	model.CredFailed:      "machine.credential.failed",
}

// verifyMethodLabelIDs names how each credential state was learned. An
// observation stored before the method was recorded has an empty method.
var verifyMethodLabelIDs = map[model.VerifyMethod]string{
	model.VerifyFileParse:   "machine.credential.file_parse",
	model.VerifyLiveRequest: "machine.credential.live_request",
	"":                      "machine.credential.source_unknown",
}

func findingText(f state.Finding) judgeText {
	return judgeText{f.Message, localized(findingSummaryID(f))}
}

// judgeText shows the full judge sentence in the reader's language.
type judgeText struct {
	sentence string
	standIn  localizedText
}

func (t judgeText) render(locale navigationLocale) (string, error) {
	parts, ok := state.ParseSentence(t.sentence)
	if !ok {
		return sourceText(t.sentence, t.standIn).render(locale)
	}
	return judgeParts(parts).render(locale)
}

type judgeParts []phrase.Part

func (parts judgeParts) render(locale navigationLocale) (string, error) {
	var out strings.Builder
	for _, part := range parts {
		id, ok := judgeSentenceIDs[part.Code]
		if !ok {
			return "", fmt.Errorf("no catalog text for judge sentence %q", part.Code)
		}
		args := make([]any, len(part.Args))
		for i, arg := range part.Args {
			if d, ok := arg.(time.Duration); ok {
				args[i] = durationText(d)
				continue
			}
			if file, ok := arg.(string); ok && strings.HasPrefix(string(part.Code), "ai_file_") {
				if label, ok := aiFileLabel(file); ok {
					args[i] = label
					continue
				}
			}
			args[i] = arg
		}
		text, err := locale.text(id, args...)
		if err != nil {
			return "", err
		}
		out.WriteString(text)
	}
	return out.String(), nil
}

// judgeReasonText is a device's judge reason. Its stand-in comes from the
// device's state and facts, or, for a device that needs attention, from the
// finding the judge promoted to its reason.
func judgeReasonText(machine store.MachineRow) judgeText {
	return judgementReasonText(machine.State, machine.Reason, machine.Facts.LastCheckinReceived, machine.Findings)
}

// detailJudgeReasonText is judgeReasonText for the single-device page.
func detailJudgeReasonText(j operator.MachineJudgement, m operator.MachineMonitor) judgeText {
	var lastCheckin time.Time
	if m.LastCheckinReceivedAt != nil {
		lastCheckin = *m.LastCheckinReceivedAt
	}
	return judgementReasonText(j.State, j.Reason.Text, lastCheckin, detailFindings(j))
}

func judgementReasonText(s state.State, reason string, lastCheckin time.Time, findings []state.Finding) judgeText {
	standIn := localized(shortJudgeReason(reason, "attention.judge"))
	switch s {
	case state.Online:
		standIn = localized("dashboard.reason.online", relativeTime(lastCheckin))
	case state.Unreachable:
		standIn = localized("dashboard.reason.unreachable", relativeTime(lastCheckin))
	case state.NeverReported:
		standIn = localized("dashboard.reason.never_reported")
	case state.IdentityConflict:
		standIn = localized("dashboard.reason.identity_conflict")
	case state.Degraded:
		for _, f := range findings {
			if f.Message == reason {
				standIn = localized(findingSummaryID(f))
				break
			}
		}
	}
	return judgeText{reason, standIn}
}

// stateSpanReasonText is the judge reason of a past state. Only its wording
// is kept, so the stand-in comes from the state and that wording.
func stateSpanReasonText(span operator.MachineStateSpan) displayText {
	if parts, ok := state.ParseSentence(span.Reason.Text); ok {
		return judgeParts(state.HistoryParts(parts))
	}
	id := "attention.judge"
	switch span.State {
	case state.Online:
		id = "machine.history.reason.online"
	case state.Unreachable:
		id = "machine.history.reason.unreachable"
	case state.NeverReported:
		id = "dashboard.reason.never_reported"
	case state.IdentityConflict:
		id = "dashboard.reason.identity_conflict"
	}
	return sourceText(span.Reason.Text, localized(id))
}

// findingKindIDs name the judge's finding kinds, which operator.MachineFinding
// lists as the only kinds it passes on.
var findingKindIDs = map[string]string{
	"agent":        "machine.findings.kind.agent",
	"clock":        "machine.findings.kind.clock",
	"config":       "machine.findings.kind.config",
	"credential":   "machine.findings.kind.credential",
	"disk":         "machine.findings.kind.disk",
	"machine":      "machine.findings.kind.machine",
	"memory":       "machine.findings.kind.memory",
	"reachability": "machine.findings.kind.reachability",
	"workload":     "machine.findings.kind.workload",
}

// findingKindText names a finding's kind; an unknown kind shows as stored.
func findingKindText(kind string) displayText { return codeText(findingKindIDs, kind) }

func init() { funcs["findingKindText"] = findingKindText }

// machineFindingText is findingText for a finding on the single-device page.
func machineFindingText(f operator.MachineFinding) judgeText {
	return findingText(machineFinding(f))
}

func machineFinding(f operator.MachineFinding) state.Finding {
	_, rest, _ := strings.Cut(f.FindingKey, "|")
	code, _, _ := strings.Cut(rest, "|")
	return state.Finding{Kind: f.Kind, Code: code, Severity: f.Severity, Advisory: f.Advisory, Message: f.Message.Text}
}

func detailFindings(j operator.MachineJudgement) []state.Finding {
	findings := make([]state.Finding, 0, len(j.Findings.Items))
	for _, f := range j.Findings.Items {
		findings = append(findings, machineFinding(f))
	}
	return findings
}

// deadSignalText is an evidence check's finding: what the operator cannot see
// while the column stays empty.
func deadSignalText(d operator.FleetDeadSignal) localizedText {
	what, ok := deadSignalWhatIDs[d.Column]
	if !ok {
		what = "dashboard.dead_signal.other"
	}
	return localized("dashboard.dead_signal", d.Rows, localized(what))
}

var deadSignalWhatIDs = map[string]string{
	"observation_age_seconds": "dashboard.dead_signal.observation_age",
	"agent_started_at":        "dashboard.dead_signal.agent_started_at",
	"clock_skew_seconds":      "dashboard.dead_signal.clock_skew",
	"provider":                "dashboard.dead_signal.provider",
}

// doubleAgentText is the finding that more than one agent reports for one
// device, built from the overlap the store measured.
func doubleAgentText(d operator.FleetDoubleAgent) localizedText {
	id := "dashboard.double_agent.ended"
	if d.Ongoing {
		id = "dashboard.double_agent.ongoing"
	}
	return localized(id, d.DisplayName, d.Peak,
		d.From.Local().Format("15:04"), d.Until.Local().Format("15:04"), int(d.OverlapSeconds/60))
}

func detailAttentionReasons(j operator.MachineJudgement, e *operator.MachineEvidenceResult) []localizedText {
	var credentials []state.CredFact
	if e != nil {
		for _, c := range e.Credentials.Items {
			credentials = append(credentials, state.CredFact{Provider: c.Provider.Text, Source: c.FailureSource, Status: string(c.Status), ExpiresAt: c.ExpiresAt})
		}
	}
	return attentionReasons(j.State, credentials, detailFindings(j), j.Reason.Text)
}

// shortJudgeReason recognizes Hub judge wording but only returns the catalog
// id of a fixed, safe summary.
func shortJudgeReason(message, fallback string) string {
	parts, _ := state.ParseSentence(message)
	for _, part := range parts {
		if id, ok := judgeAttentionIDs[part.Code]; ok {
			return id
		}
	}
	return fallback
}

// judgeAttentionIDs names the short summary of a judge sentence part that has
// a more specific one than its finding kind.
var judgeAttentionIDs = map[phrase.Code]string{
	"artifact_missing":    "attention.artifact_missing",
	"artifact_stale":      "attention.artifact_stale",
	"artifact_unreadable": "attention.artifact_unreadable",
	"artifact_no_time":    "attention.artifact_no_time",
	"artifact_ahead":      "attention.artifact_ahead",
	"artifact_unmeasured": "attention.artifact_unmeasured",
	"events_reported":     "attention.events_reported",
	"events_unreadable":   "attention.events_unreadable",
	"events_quiet":        "attention.events_quiet",
	"events_undeclared":   "attention.events_undeclared",
	"events_malformed":    "attention.events_malformed",

	"events_malformed_one": "attention.events_malformed",

	"history_artifact_stale":    "attention.artifact_stale",
	"history_openclaw_stalled":  "attention.openclaw_stalled",
	"history_observation_stale": "attention.observation_stale",

	"openclaw_stopped":       "attention.openclaw_stopped",
	"openclaw_database":      "attention.openclaw_database",
	"openclaw_no_tasks":      "attention.openclaw_no_tasks",
	"openclaw_stalled":       "attention.openclaw_stalled",
	"agent_crash_loop":       "attention.agent_restarting",
	"agent_restarts_unknown": "attention.agent_restarting",
	"agent_systemd_once":     "attention.agent_restarting",
	"observation_missing":    "attention.observation_missing",
	"observation_stale":      "attention.observation_stale",
	"linger_off":             "attention.linger",
}

// judgeSentenceIDs names the catalog text of each judge sentence part.
var judgeSentenceIDs = map[phrase.Code]string{
	"ai_file_symlink":                      "judge.ai_file_symlink",
	"ai_file_alias":                        "judge.ai_file_alias",
	"ai_file_not_regular":                  "judge.ai_file_not_regular",
	"ai_file_too_large":                    "judge.ai_file_too_large",
	"ai_file_unsafe_permissions":           "judge.ai_file_unsafe_permissions",
	"ai_file_unreadable":                   "judge.ai_file_unreadable",
	"ai_file_helper_unreadable":            "judge.ai_file_helper_unreadable",
	"ai_file_parse_failed":                 "judge.ai_file_parse_failed",
	"ai_file_write_failed":                 "judge.ai_file_write_failed",
	"ai_file_concurrent_change":            "judge.ai_file_concurrent_change",
	"ai_file_takeover":                     "judge.ai_file_takeover",
	"ai_file_drifted":                      "judge.ai_file_drifted",
	"ai_file_secret":                       "judge.ai_file_secret",
	"ai_agent_rejected_bundle_invalid":     "judge.ai_agent_rejected_bundle_invalid",
	"ai_agent_rejected_signature_invalid":  "judge.ai_agent_rejected_signature_invalid",
	"ai_agent_rejected_key_mismatch":       "judge.ai_agent_rejected_key_mismatch",
	"ai_agent_rejected_machine_mismatch":   "judge.ai_agent_rejected_machine_mismatch",
	"ai_agent_rejected_revision_rollback":  "judge.ai_agent_rejected_revision_rollback",
	"ai_agent_rejected_not_yet_valid":      "judge.ai_agent_rejected_not_yet_valid",
	"ai_agent_rejected_expired":            "judge.ai_agent_rejected_expired",
	"ai_agent_rejected_role_invalid":       "judge.ai_agent_rejected_role_invalid",
	"ai_helper_rejected_config_invalid":    "judge.ai_helper_rejected_config_invalid",
	"ai_helper_rejected_inbox_unsafe":      "judge.ai_helper_rejected_inbox_unsafe",
	"ai_helper_rejected_bundle_invalid":    "judge.ai_helper_rejected_bundle_invalid",
	"ai_helper_rejected_signature_invalid": "judge.ai_helper_rejected_signature_invalid",
	"ai_helper_rejected_key_mismatch":      "judge.ai_helper_rejected_key_mismatch",
	"ai_helper_rejected_machine_mismatch":  "judge.ai_helper_rejected_machine_mismatch",
	"ai_helper_rejected_revision_rollback": "judge.ai_helper_rejected_revision_rollback",
	"ai_helper_rejected_not_yet_valid":     "judge.ai_helper_rejected_not_yet_valid",
	"ai_helper_rejected_expired":           "judge.ai_helper_rejected_expired",
	"ai_helper_rejected_role_invalid":      "judge.ai_helper_rejected_role_invalid",

	"agent_crash_loop":                 "judge.agent_crash_loop",
	"agent_restarts_manual":            "judge.agent_restarts_manual",
	"agent_restarts_unknown":           "judge.agent_restarts_unknown",
	"agent_systemd_once":               "judge.agent_systemd_once",
	"agent_systemd_restarts":           "judge.agent_systemd_restarts",
	"artifact_ahead":                   "judge.artifact_ahead",
	"artifact_fresh":                   "judge.artifact_fresh",
	"artifact_missing":                 "judge.artifact_missing",
	"artifact_no_time":                 "judge.artifact_no_time",
	"artifact_stale":                   "judge.artifact_stale",
	"artifact_unmeasured":              "judge.artifact_unmeasured",
	"artifact_unreadable":              "judge.artifact_unreadable",
	"clock_skew":                       "judge.clock_skew",
	"credential_expired":               "judge.credential_expired",
	"credential_expired_ago":           "judge.credential_expired_ago",
	"credential_expires_in":            "judge.credential_expires_in",
	"credential_expires_soon":          "judge.credential_expires_soon",
	"credential_expiry_ahead":          "judge.credential_expiry_ahead",
	"credential_failed":                "judge.credential_failed",
	"credential_grace":                 "judge.credential_grace",
	"credential_grace_watched":         "judge.credential_grace_watched",
	"credential_grace_once":            "judge.credential_grace_once",
	"credential_invalid":               "judge.credential_invalid",
	"credential_saved_signin_invalid":  "judge.credential_saved_signin_invalid",
	"credential_never_renewed":         "judge.credential_never_renewed",
	"credential_no_expiry":             "judge.credential_no_expiry",
	"credential_peer":                  "judge.credential_peer",
	"credential_peer_once":             "judge.credential_peer_once",
	"credential_peer_ahead":            "judge.credential_peer_ahead",
	"credential_peer_others":           "judge.credential_peer_others",
	"credential_peer_other":            "judge.credential_peer_other",
	"credential_peer_recent":           "judge.credential_peer_recent",
	"credential_peer_tail":             "judge.credential_peer_tail",
	"credential_renewals_stopped":      "judge.credential_renewals_stopped",
	"credential_stopped_once":          "judge.credential_stopped_once",
	"credential_sign_in_again":         "judge.credential_sign_in_again",
	"credential_unknown":               "judge.credential_unknown",
	"credential_unparseable":           "judge.credential_unparseable",
	"credential_unparseable_no_expiry": "judge.credential_unparseable_no_expiry",
	"credential_unrecognized":          "judge.credential_unrecognized",
	"credential_unreported":            "judge.credential_unreported",
	"disk_critical":                    "judge.disk_critical",
	"disk_free_critical":               "judge.disk_free_critical",
	"disk_free_low":                    "judge.disk_free_low",
	"disk_free_warning":                "judge.disk_free_warning",
	"disk_low":                         "judge.disk_low",
	"disk_warning":                     "judge.disk_warning",
	"events_malformed":                 "judge.events_malformed",
	"events_malformed_one":             "judge.events_malformed_one",
	"events_quiet":                     "judge.events_quiet",
	"events_reported":                  "judge.events_reported",
	"events_undeclared":                "judge.events_undeclared",
	"events_undeclared_more":           "judge.events_undeclared_more",
	"events_unreadable":                "judge.events_unreadable",
	"identity_conflict":                "judge.identity_conflict",
	"history_identity_conflict":        "judge.history_identity_conflict",
	"identity_shared":                  "judge.identity_shared",
	"history_identity_shared":          "judge.history_identity_shared",
	"linger_off":                       "judge.linger_off",
	"machine_reboots":                  "judge.machine_reboots",
	"never_checked_in":                 "judge.never_checked_in",
	"never_reported":                   "judge.never_reported",
	"observation_missing":              "judge.observation_missing",
	"observation_stale":                "judge.observation_stale",
	"online":                           "judge.online",
	"online_task_ago":                  "judge.online_task_ago",
	"online_task_ahead":                "judge.online_task_ahead",
	"oom_kills":                        "judge.oom_kills",
	"openclaw_absent":                  "judge.openclaw_absent",
	"openclaw_database":                "judge.openclaw_database",
	"openclaw_no_tasks":                "judge.openclaw_no_tasks",
	"openclaw_scan_off":                "judge.openclaw_scan_off",
	"openclaw_scan_unknown":            "judge.openclaw_scan_unknown",
	"openclaw_stalled":                 "judge.openclaw_stalled",
	"openclaw_stopped":                 "judge.openclaw_stopped",
	"openclaw_unobserved":              "judge.openclaw_unobserved",
	"task_ago":                         "judge.task_ago",
	"task_ahead":                       "judge.task_ahead",
	"unreachable":                      "judge.unreachable",
	"unreachable_at":                   "judge.unreachable_at",
	"unreachable_since":                "judge.unreachable_since",
	"unreachable_linger":               "judge.unreachable_linger",

	"history_artifact_fresh":              "judge.history_artifact_fresh",
	"history_artifact_stale":              "judge.history_artifact_stale",
	"history_credential_grace":            "judge.history_credential_grace",
	"history_credential_grace_watched":    "judge.history_credential_grace_watched",
	"history_credential_grace_once":       "judge.history_credential_grace_once",
	"history_credential_never_renewed":    "judge.history_credential_never_renewed",
	"history_credential_renewals_stopped": "judge.history_credential_renewals_stopped",
	"history_credential_stopped_once":     "judge.history_credential_stopped_once",
	"history_observation_stale":           "judge.history_observation_stale",
	"history_online":                      "judge.history_online",
	"history_openclaw_stalled":            "judge.history_openclaw_stalled",
	"history_task_ago":                    "judge.history_task_ago",
	"history_unreachable":                 "judge.history_unreachable",
}
