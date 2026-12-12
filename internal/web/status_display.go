package web

import (
	"reflect"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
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
		id := attentionFindingIDs[f.Kind]
		if f.Kind == "workload" && f.Advisory {
			id = "attention.workload_advisory"
		}
		if id == "" {
			id = "attention.finding"
		}
		add(localized(shortJudgeReason(f.Message, id)))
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

func detailAttentionReasons(j operator.MachineJudgement, e *operator.MachineEvidenceResult) []localizedText {
	var credentials []state.CredFact
	if e != nil {
		for _, c := range e.Credentials.Items {
			credentials = append(credentials, state.CredFact{Provider: c.Provider.Text, Status: string(c.Status), ExpiresAt: c.ExpiresAt})
		}
	}
	var findings []state.Finding
	for _, f := range j.Findings.Items {
		findings = append(findings, state.Finding{Kind: f.Kind, Severity: f.Severity, Advisory: f.Advisory, Message: f.Message.Text})
	}
	return attentionReasons(j.State, credentials, findings, j.Reason.Text)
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
