package web

import (
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func init() {
	funcs["readinessStatusText"] = readinessStatusText
	funcs["readinessItemName"] = readinessItemName
	funcs["readinessActionText"] = readinessActionText
}

var readinessStatusIDs = map[string]string{
	"pass":         "readiness.status.pass",
	"fail":         "readiness.status.fail",
	"not_assigned": "readiness.status.not_assigned",
}

// readinessStatusText is the label of a checklist status. Any status the
// catalog does not name reads Unknown, as the store reports it.
func readinessStatusText(status string) displayText {
	if id, ok := readinessStatusIDs[status]; ok {
		return localized(id)
	}
	return localized("readiness.unknown")
}

var readinessItemNameIDs = map[string]string{
	"checkin":       "readiness.item.checkin",
	"sudoers":       "readiness.item.sudoers",
	"notifications": "readiness.item.notifications",
	"backup_unit":   "readiness.item.backup_unit",
	"backup_recent": "readiness.item.backup_recent",
}

// readinessItemName names a checklist item by its key. The CLI, unit and
// access path in a name are data and keep their spelling.
func readinessItemName(item store.ReadinessItem) displayText {
	if id, ok := readinessItemNameIDs[item.Key]; ok {
		return localized(id)
	}
	switch {
	case item.Key == "reachability":
		if path, ok := strings.CutPrefix(item.Name, "Reachability ("); ok && strings.HasSuffix(path, ")") {
			return localized("readiness.item.reachability_path", strings.TrimSuffix(path, ")"))
		}
		return localized("readiness.item.reachability")
	case strings.HasPrefix(item.Key, "signin:"):
		return localized("readiness.item.signin", strings.TrimPrefix(item.Key, "signin:"))
	case strings.HasPrefix(item.Key, "unit:"):
		return localized("readiness.item.unit", strings.TrimPrefix(item.Key, "unit:"))
	}
	return verbatimText(item.Name)
}

// readinessActionIDs maps each next step the store writes to its catalog
// text. The store's sentence is the stable field: a sentence it adds without
// an entry here shows as written.
var readinessActionIDs = map[string]string{
	operator.SavedSigninAction:   "readiness.action.saved_invalid",
	operator.RequestFailedAction: "readiness.action.request_failed",
	"Check the agent service and reconnect; freshness limit is 10 minutes.":                                    "readiness.action.checkin",
	"The machine is off or unreachable. Turn it on and check its connection.":                                  "readiness.action.checkin_offline",
	"Waiting for the first report":                                                                             "readiness.waiting_first_report",
	"Configure the access path below and verify SSH from the operator box. Only Tailscale has agent evidence.": "readiness.action.reachability",
	"Choose an access path.":                                                                                 "readiness.action.choose_path",
	"Approve the machine in the Tailscale admin console.":                                                    "readiness.action.tailscale_approve",
	"Verify SSH access from your operator computer.":                                                         "readiness.action.verify_ssh",
	"Configure the expected drop-in below; install the reviewed scoped policy on the host.":                  "readiness.action.sudoers",
	"Choose the scoped sudoers drop-in.":                                                                     "readiness.action.choose_sudoers",
	"Sign in interactively as the agent service user, then wait for the agent to report the sign-in status.": "readiness.action.signin",
	"Sign in interactively as the agent service user and approve OAuth consent.":                             "readiness.action.signin_oauth",
	"No profile assigned to this machine installs this CLI.":                                                 "readiness.action.signin_not_assigned",
	"Open Channels and bind a selected channel to this machine; send a test there.":                          "readiness.action.notifications",
	"Configure the user backup service unit below and enable its timer on the host.":                         "readiness.action.backup_unit",
	"Inspect the selected backup service and run a backup; completion must be within 48 hours.":              "readiness.action.backup_recent",
	"Wait for the next report.":                                                                              "readiness.action.wait_next",
	"Last run failed; check the unit on the machine":                                                         "readiness.action.unit_last_failed",
	"Install this unit with the host bootstrap, then wait for the next report.":                              "readiness.action.unit_install",
	"The agent will turn on this installed user timer or service.":                                           "readiness.action.unit_auto",
	"Check the unit on the machine.":                                                                         "readiness.action.unit_check",
}

// readinessRemediationPrefix starts the one next step that carries the
// Agent's reason; the reason is data and keeps its spelling.
const readinessRemediationPrefix = "Could not turn on the unit: "

func readinessActionText(action string) displayText {
	if id, ok := readinessActionIDs[action]; ok {
		return localized(id)
	}
	if reason, ok := strings.CutPrefix(action, readinessRemediationPrefix); ok {
		return localized("readiness.action.unit_remediation_failed", reason)
	}
	return verbatimText(action)
}
