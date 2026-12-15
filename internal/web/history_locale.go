package web

import (
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func init() { funcs["auditWho"] = auditWho }

// historyError answers a history page request with catalog message id in the
// request's language.
func historyError(w http.ResponseWriter, r *http.Request, code int, id string, args ...any) {
	localizedHTTPError(w, r, code, localized(id, args...))
}

// auditWho is operator.AuditEvent.WhoLabel in the page's language: the
// transport source the row recorded, never an invented actor.
func auditWho(e operator.AuditEvent) displayText {
	source := auditSource(e.SourceAddr)
	switch {
	case e.WhoNode != nil && e.WhoUser != nil:
		return localized("history.audit.who.node_user", *e.WhoNode, *e.WhoUser)
	case e.WhoNode != nil:
		return verbatimText(*e.WhoNode)
	case e.WhoUser != nil:
		return localized("history.audit.who.node_user", source, *e.WhoUser)
	case e.SourceAddr != "" && e.WhoUnavailable != nil:
		return localized("history.audit.who.unavailable", source, *e.WhoUnavailable)
	case e.SourceAddr != "":
		return source
	default:
		return localized("history.audit.who.no_source")
	}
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
