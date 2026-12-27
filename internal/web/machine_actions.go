package web

import (
	"net"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// 單機頁的動作目錄。
//
// 這一節是索引，不是第二套判斷：每一列的可用與否都直接來自
// operator.MachineActions，跟 JSON 與 CLI 看到的是同一份。畫面只多做一件事——
// 把可用的動作連到這一頁上真的擺著那張表單的地方。

// machineActionsView 是單機頁「動作」那一節。
type machineActionsView struct {
	Catalogue operator.MachineActionCatalogue
	Rows      []machineActionRow
}

// machineActionRow 是目錄的一列加上這一頁上那張表單的位置。
type machineActionRow struct {
	operator.MachineAction
	Anchor string
	// The row's words in the page's language. NextStepText is nil when
	// the blocker has nothing for the operator to do.
	LabelText, EffectText       localizedText
	SituationText, NextStepText displayText
}

// machineActionTextIDs are the catalog stand-ins for each action's label and
// effect.
var machineActionTextIDs = map[operator.MachineActionKind]struct{ label, effect string }{
	operator.MachineActionConnect:            {"machine.action.connect", "machine.action.connect.effect"},
	operator.MachineActionOpenTerminal:       {"machine.action.open_terminal", "machine.action.open_terminal.effect"},
	operator.MachineActionDiagnosticNoop:     {"machine.action.diagnostic_noop", "machine.action.diagnostic_noop.effect"},
	operator.MachineActionDeviceSync:         {"machine.action.device_sync", "machine.action.device_sync.effect"},
	operator.MachineActionCollectDiagnostics: {"machine.action.collect_diagnostics", "machine.action.collect_diagnostics.effect"},
	operator.MachineActionRename:             {"machine.action.rename", "machine.action.rename.effect"},
	operator.MachineActionNotes:              {"machine.action.notes", "machine.action.notes.effect"},
	operator.MachineActionChannel:            {"machine.action.channel", "machine.action.channel.effect"},
	operator.MachineActionRevokeEnrollToken:  {"machine.action.revoke_ticket", "machine.action.revoke_ticket.effect"},
	operator.MachineActionIdentityAccept:     {"machine.action.identity", "machine.action.identity.effect"},
	operator.MachineActionRetire:             {"machine.action.retire", "machine.action.retire.effect"},
	operator.MachineActionRestore:            {"machine.action.restore", "machine.action.restore.effect"},
	operator.MachineActionRotateCredential:   {"machine.agent_credential.action.rotate", "machine.agent_credential.action.rotate.effect"},
	operator.MachineActionRevokeCredential:   {"machine.agent_credential.action.revoke", "machine.agent_credential.action.revoke.effect"},
}

// machineActionBlockerTextIDs describe why an action is blocked and what to do next.
var machineActionBlockerTextIDs = map[operator.MachineActionBlocker]struct{ situation, nextStep string }{
	operator.MachineActionBlockerRetired:                {"machine.blocker.retired", "machine.blocker.retired.next"},
	operator.MachineActionBlockerNeverReported:          {"machine.blocker.never_reported", "machine.blocker.never_reported.next"},
	operator.MachineActionBlockerExecutionUnknown:       {"machine.blocker.execution_unknown", "machine.blocker.execution_unknown.next"},
	operator.MachineActionBlockerExecutionDisabled:      {"machine.blocker.execution_disabled", "machine.blocker.execution_disabled.next"},
	operator.MachineActionBlockerActiveJobs:             {"machine.blocker.active_jobs", "machine.blocker.active_jobs.next"},
	operator.MachineActionBlockerNoPendingToken:         {"machine.blocker.no_pending_ticket", ""},
	operator.MachineActionBlockerTicketExpired:          {"machine.blocker.ticket_expired", "machine.blocker.ticket_expired.next"},
	operator.MachineActionBlockerNoConnectAddress:       {"machine.blocker.no_connect_address", "machine.blocker.no_connect_address.next"},
	operator.MachineActionBlockerTerminalNotLinked:      {"machine.blocker.terminal_not_linked", "machine.blocker.terminal_not_linked.next"},
	operator.MachineActionBlockerTerminalLimitReached:   {"machine.blocker.terminal_limit", "machine.blocker.terminal_limit.next"},
	operator.MachineActionBlockerDeviceSyncUnsupported:  {"machine.blocker.device_sync_unsupported", "machine.blocker.device_sync_unsupported.next"},
	operator.MachineActionBlockerDiagnosticsUnsupported: {"machine.blocker.diagnostics_unsupported", "machine.blocker.device_sync_unsupported.next"},

	operator.MachineActionBlockerCredentialUnavailable:        {"machine.agent_credential.blocker.unavailable", "machine.agent_credential.blocker.unavailable.next"},
	operator.MachineActionBlockerCredentialRotationPending:    {"machine.agent_credential.blocker.rotation_pending", "machine.agent_credential.blocker.rotation_pending.next"},
	operator.MachineActionBlockerCredentialRotationNeedsAgent: {"machine.agent_credential.blocker.needs_agent", "machine.agent_credential.blocker.needs_agent.next"},
	operator.MachineActionBlockerMonitorOnly:                  {"machine.blocker.monitor_only", "machine.blocker.monitor_only.next"},
}

// connectWhyText is why this device has no BAT address. The Hub writes the
// reason in English; the stand-in, built from what the Hub observed, carries
// it on pages in another language.
func connectWhyText(c operator.MachineConnectResult) displayText {
	standIn := localized("machine.connect.why.no_address")
	switch bat := c.BAT.Value; {
	case !c.BAT.Observed:
		standIn = localized("machine.connect.why.no_observation")
	case !c.BAT.Decoded || c.BAT.Invalid || bat == nil:
		standIn = localized("machine.connect.why.unusable")
	case !bat.Running:
		standIn = localized("machine.connect.why.not_running")
	case loopbackOnly(bat.ListenAddrs.Items):
		standIn = localized("machine.connect.why.loopback_only")
	case c.Why.Text == model.ConnectWhyNoTailscale:
		standIn = localized("machine.connect.why.no_tailscale")
	case c.Why.Text == model.ConnectWhyNotListening(bat.Port):
		standIn = localized("machine.connect.why.not_listening", bat.Port)
	}
	return sourceText(c.Why.Text, standIn)
}

func loopbackOnly(addresses []operator.EvidenceText) bool {
	for _, address := range addresses {
		if ip := net.ParseIP(address.Text); ip != nil && !ip.IsLoopback() {
			return false
		}
	}
	return len(addresses) > 0
}

// machineActionAnchors 把每一個動作對到這一頁上放著它表單的那個段落。動作目錄
// 一旦列出某件事可以做，操作員就必須在同一頁按得到它。
var machineActionAnchors = map[operator.MachineActionKind]string{
	operator.MachineActionConnect:            "action-connect",
	operator.MachineActionOpenTerminal:       "action-terminal",
	operator.MachineActionDiagnosticNoop:     "action-diagnostic",
	operator.MachineActionDeviceSync:         "action-device-sync",
	operator.MachineActionCollectDiagnostics: "action-collect-diagnostics",
	operator.MachineActionRename:             "action-rename",
	operator.MachineActionNotes:              "action-notes",
	operator.MachineActionChannel:            "action-channel",
	operator.MachineActionRevokeEnrollToken:  "action-enrollment",
	operator.MachineActionIdentityAccept:     "action-identity",
	operator.MachineActionRetire:             "action-lifecycle",
	operator.MachineActionRestore:            "action-lifecycle",
	operator.MachineActionRotateCredential:   "action-credential",
	operator.MachineActionRevokeCredential:   "action-credential",
}

// machineTerminalOpen is the form shown when Open terminal is available.
type machineTerminalOpen struct {
	Effect         localizedText
	SessionID      string
	IdempotencyKey string
}

// Row also returns blocked actions, for panels that show device evidence.
func (v *machineActionsView) Row(kind operator.MachineActionKind) *machineActionRow {
	if v != nil {
		for i := range v.Rows {
			if v.Rows[i].Kind == kind {
				return &v.Rows[i]
			}
		}
	}
	return nil
}

// Form is the catalogue entry that permits rendering this kind's controls.
func (v *machineActionsView) Form(kind operator.MachineActionKind) *machineActionRow {
	if row := v.Row(kind); row != nil && row.Available {
		return row
	}
	return nil
}

func (a accessView) machineActionGrant() operator.MachineActionGrant {
	return operator.MachineActionGrant{Operate: a.CanOperate, Admin: a.CanAdmin}
}

func machineActionsViewFrom(catalogue operator.MachineActionCatalogue, grant operator.MachineActionGrant) *machineActionsView {
	if !operator.MachineActionsReachable(grant) {
		return nil
	}
	view := &machineActionsView{Catalogue: catalogue, Rows: make([]machineActionRow, 0, len(catalogue.Actions))}
	for _, action := range catalogue.Actions {
		view.Rows = append(view.Rows, machineActionRowFrom(action))
	}
	return view
}

func machineActionRowFrom(action operator.MachineAction) machineActionRow {
	row := machineActionRow{
		MachineAction: action, Anchor: machineActionAnchors[action.Kind],
		LabelText:  localized(machineActionTextIDs[action.Kind].label),
		EffectText: localized(machineActionTextIDs[action.Kind].effect),
	}
	if !action.Available {
		ids := machineActionBlockerTextIDs[action.Blocker]
		if action.Blocker == operator.MachineActionBlockerTicketExpired {
			// Only the API and CLI include the UTC expiry time.
			row.SituationText = localized(ids.situation)
		} else {
			row.SituationText = sourceText(action.Situation, localized(ids.situation))
		}
		if action.NextStep != "" {
			row.NextStepText = localized(ids.nextStep)
		}
	}
	return row
}
