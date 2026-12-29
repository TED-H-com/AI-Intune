package web

import (
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func init() {
	funcs["auditWho"] = auditWho
	funcs["auditIssueText"] = auditIssueText
	funcs["findingAction"] = findingAction
	funcs["findingSubject"] = findingSubject
}

func auditIssueText(issue string) localizedText {
	switch issue {
	case "invalid_at":
		return localized("history.audit.issue.invalid_at")
	case "unknown_action":
		return localized("history.audit.issue.unknown_action")
	case "unknown_outcome":
		return localized("history.audit.issue.unknown_outcome")
	case "empty_subject":
		return localized("history.audit.issue.empty_subject")
	case "empty_source_addr":
		return localized("history.audit.issue.empty_source_addr")
	default:
		return localized("history.audit.issue.unknown")
	}
}

func findingAction(action string) bool {
	switch store.AuditAction(action) {
	case store.AuditFindingAcknowledge, store.AuditFindingDefer, store.AuditFindingReopen:
		return true
	}
	return false
}

func findingSubject(raw string) displayText {
	code, subject, ok := strings.Cut(raw, " / ")
	if label, ai := aiFindingTarget(code, subject); ai {
		return aiFindingTitle(attentionTitle(code), label)
	}
	if !ok || code == "" || subject == "" {
		return verbatimText(raw)
	}
	return attentionTarget(attentionTitle(code), subject)
}

// Authentication identifies Hub sources. A tailnet node can itself be
// named browser or chat, so never infer its origin from the node name.
func auditWho(e operator.AuditEvent) displayText {
	source := auditOrigin(e)
	if e.WhoUser != nil {
		if source == nil {
			source = auditSource(e.SourceAddr)
		}
		return localized("history.audit.who.node_user", source, *e.WhoUser)
	}
	if source != nil {
		return source
	}
	if e.SourceAddr == "" {
		return localized("history.audit.who.no_source")
	}
	source = auditSource(e.SourceAddr)
	if e.WhoUnavailable != nil {
		return localized("history.audit.who.unavailable", source, *e.WhoUnavailable)
	}
	return source
}

func auditOrigin(e operator.AuditEvent) displayText {
	switch pointerString(e.AuthMethod) {
	case operatorauth.AuthMethodLocalAccountSession:
		return localized("history.audit.who.console")
	case operatorauth.AuthMethodChatAllowlist:
		return localized("history.audit.who.chat")
	case operatorauth.AuthMethodServiceToken:
		return localized("history.audit.who.service")
	case "machine_checkin":
		return localized("history.audit.who.checkin")
	case "host-cli":
		return localized("history.audit.who.host")
	case "migration":
		return localized("history.audit.who.hub")
	}
	if pointerString(e.SourceKind) == "chat" {
		return localized("history.audit.who.chat")
	}
	if e.WhoNode != nil {
		return verbatimText(*e.WhoNode)
	}
	if strings.HasPrefix(pointerString(e.AuthSubject), "scheduler:") {
		return localized("history.audit.who.scheduler")
	}
	switch pointerString(e.SourceKind) {
	case operator.SourceKindDirectDBCLI:
		return localized("history.audit.who.direct")
	case operator.SourceKindWeb:
		return localized("history.audit.who.console")
	case operator.SourceKindOperatorAPI:
		return localized("history.audit.who.api")
	case "operator-boundary", "operator-boundary-summary":
		return localized("history.audit.who.boundary")
	}
	return nil
}

// auditSource is the recorded source address, the typed state the store
// writes when the caller sent none, or an unknown device for a legacy row
// with no address at all.
func auditSource(addr string) displayText {
	switch {
	case addr == "":
		return localized("history.audit.who.unknown_device")
	case store.IsAuditMissingSourceAddr(addr):
		return localized("history.audit.who.missing_source")
	default:
		return verbatimText(addr)
	}
}

// changeKindIDs names the catalog label of every change kind the read
// returns. A kind added later without a label is still shown by its code.
var changeKindIDs = map[string]string{
	operator.ChangeKindState:      "history.changes.kind.state",
	operator.ChangeKindRegistry:   "history.changes.kind.registry",
	operator.ChangeKindIdentity:   "history.changes.kind.identity",
	operator.ChangeKindCredential: "history.changes.kind.credential",
	operator.ChangeKindCLITool:    "history.changes.kind.cli_tool",
	operator.ChangeKindSystemd:    "history.changes.kind.systemd",
	operator.ChangeKindOpenClaw:   "history.changes.kind.openclaw",
}

var changeSemanticsIDs = map[string]string{
	"transition":        "history.changes.semantics.transition",
	"window_comparison": "history.changes.semantics.window_comparison",
}

var changeBaselineIDs = map[string]string{
	"known":           "history.changes.baseline.known",
	"not_registered":  "history.changes.baseline.not_registered",
	"not_observed":    "history.changes.baseline.not_observed",
	"malformed":       "history.changes.baseline.malformed",
	"possibly_pruned": "history.changes.baseline.possibly_pruned",
}

// codeText is the catalog label ids names for code, or the code itself when
// the catalog has none, so a new code still reads as what it is.
func codeText(ids map[string]string, code string) displayText {
	if id, ok := ids[code]; ok {
		return localized(id)
	}
	return verbatimText(code)
}
