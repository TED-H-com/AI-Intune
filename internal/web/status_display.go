package web

import (
	"reflect"
	"strings"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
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
		if f.Severity < 2 && !f.Advisory {
			continue
		}
		if f.Kind == "credential" && credentialReasonCount > 0 {
			continue
		}
		add(localized(findingSummaryID(f)))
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
	"expired":      {"attention.login_expired", "attention.provider_login_expired"},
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
	if f.Kind == "workload" && f.Advisory {
		id = "attention.workload_advisory"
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

func findingText(f state.Finding) chineseSourceText {
	return chineseSourceText{f.Message, localized(findingSummaryID(f))}
}

// judgeReasonText is a device's judge reason. Its stand-in comes from the
// device's state and facts, or, for a device that needs attention, from the
// finding the judge promoted to its reason.
func judgeReasonText(machine store.MachineRow) chineseSourceText {
	return judgementReasonText(machine.State, machine.Reason, machine.Facts.LastCheckinReceived, machine.Findings)
}

// detailJudgeReasonText is judgeReasonText for the single-device page.
func detailJudgeReasonText(j operator.MachineJudgement, m operator.MachineMonitor) chineseSourceText {
	var lastCheckin time.Time
	if m.LastCheckinReceivedAt != nil {
		lastCheckin = *m.LastCheckinReceivedAt
	}
	return judgementReasonText(j.State, j.Reason.Text, lastCheckin, detailFindings(j))
}

func judgementReasonText(s state.State, reason string, lastCheckin time.Time, findings []state.Finding) chineseSourceText {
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
	return chineseSourceText{reason, standIn}
}

// stateSpanReasonText is the judge reason of a past state. Only its wording
// is kept, so the stand-in comes from the state and that wording.
func stateSpanReasonText(span operator.MachineStateSpan) chineseSourceText {
	id := shortJudgeReason(span.Reason.Text, "attention.judge")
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
	return chineseSourceText{span.Reason.Text, localized(id)}
}

// machineFindingText is findingText for a finding on the single-device page.
func machineFindingText(f operator.MachineFinding) chineseSourceText {
	return findingText(machineFinding(f))
}

func machineFinding(f operator.MachineFinding) state.Finding {
	return state.Finding{Kind: f.Kind, Severity: f.Severity, Advisory: f.Advisory, Message: f.Message.Text}
}

func detailFindings(j operator.MachineJudgement) []state.Finding {
	findings := make([]state.Finding, 0, len(j.Findings.Items))
	for _, f := range j.Findings.Items {
		findings = append(findings, machineFinding(f))
	}
	return findings
}

// deadSignalText is an evidence check's finding. Its stand-in names what the
// operator cannot see while the column stays empty.
func deadSignalText(d store.DeadSignal) chineseSourceText {
	what, ok := deadSignalWhatIDs[d.Column]
	if !ok {
		what = "dashboard.dead_signal.other"
	}
	return chineseSourceText{d.Reason, localized("dashboard.dead_signal", d.Rows, localized(what))}
}

var deadSignalWhatIDs = map[string]string{
	"observation_age_seconds": "dashboard.dead_signal.observation_age",
	"agent_started_at":        "dashboard.dead_signal.agent_started_at",
	"clock_skew_seconds":      "dashboard.dead_signal.clock_skew",
	"provider":                "dashboard.dead_signal.provider",
}

// doubleAgentText is the finding that more than one agent reports for one
// device, with a stand-in built from the overlap the store measured.
func doubleAgentText(d store.DoubleAgent) chineseSourceText {
	id := "dashboard.double_agent.ended"
	if d.Ongoing {
		id = "dashboard.double_agent.ongoing"
	}
	return chineseSourceText{d.Reason, localized(id, d.DisplayName, d.Peak,
		d.From.Local().Format("15:04"), d.Until.Local().Format("15:04"), int(d.Overlap.Minutes()))}
}

func detailAttentionReasons(j operator.MachineJudgement, e *operator.MachineEvidenceResult) []localizedText {
	var credentials []state.CredFact
	if e != nil {
		for _, c := range e.Credentials.Items {
			credentials = append(credentials, state.CredFact{Provider: c.Provider.Text, Status: string(c.Status), ExpiresAt: c.ExpiresAt})
		}
	}
	return attentionReasons(j.State, credentials, detailFindings(j), j.Reason.Text)
}

// shortJudgeReason recognizes Hub judge wording but only returns the catalog
// id of a fixed, safe summary.
func shortJudgeReason(message, fallback string) string {
	for _, rule := range []struct{ match, id string }{
		{"OpenClaw process 不存在", "attention.openclaw_stopped"},
		{"狀態資料庫讀不到內容", "attention.openclaw_database"},
		{"找不到任何任務執行紀錄", "attention.openclaw_no_tasks"},
		{"沒有任何任務跑完", "attention.openclaw_stalled"},
		{"crash-loop", "attention.agent_restarting"},
		{"還沒有送過完整觀測", "attention.observation_missing"},
		{"狀態資料已經", "attention.observation_stale"},
		{"未啟用 linger", "attention.linger"},
	} {
		if strings.Contains(message, rule.match) {
			return rule.id
		}
	}
	return fallback
}
