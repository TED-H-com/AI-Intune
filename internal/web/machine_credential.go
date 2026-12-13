package web

import (
	"errors"
	"net/http"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// The machine page's Agent credential panel and its two review flows. The
// panel reads the credential status; whether rotate and revoke can run comes
// from the shared action catalogue, so the page, the CLI and the operator API
// give the same answer.

// machineCredentialView is the Agent credential panel on the machine page.
type machineCredentialView struct {
	Status operator.AgentCredentialStatus
	// StateText names the state; StateDetail says what it means for the
	// machine now. Tone is the badge colour class.
	StateText, StateDetail localizedText
	Tone                   string
	Revoked                bool
	// Rotate and Revoke are the catalogue rows for this operator. A row is
	// nil when the operator may not run that action.
	Rotate, Revoke *machineActionRow
	// MonitorOnly is true when the device is monitor only, whose page offers
	// no device actions, and this operator could otherwise run one of these.
	MonitorOnly bool
}

// agentCredentialReview is the review page before a rotation or revocation.
type agentCredentialReview struct {
	Revoke         bool
	Preview        operator.AgentCredentialPreview
	StateText      localizedText
	Reason         string
	IdempotencyKey string
}

// OverlapMinutes is how long the replaced credential keeps working after the
// Agent first uses its new one.
func (agentCredentialReview) OverlapMinutes() int {
	return int(store.AgentCredentialOverlap / time.Minute)
}

var agentCredentialStateIDs = map[string]struct{ label, detail, tone string }{
	store.AgentCredentialNone:                 {"machine.agent_credential.state.none", "machine.agent_credential.state.none.detail", "amber"},
	store.AgentCredentialActive:               {"machine.agent_credential.state.active", "machine.agent_credential.state.active.detail", "green"},
	store.AgentCredentialRotationRequested:    {"machine.agent_credential.state.rotation_requested", "machine.agent_credential.state.rotation_requested.detail", "amber"},
	store.AgentCredentialRotationIssued:       {"machine.agent_credential.state.rotation_issued", "machine.agent_credential.state.rotation_issued.detail", "amber"},
	store.AgentCredentialRotationWaitingAgent: {"machine.agent_credential.state.rotation_waiting_agent", "machine.agent_credential.state.rotation_waiting_agent.detail", "amber"},
	store.AgentCredentialRevoked:              {"machine.agent_credential.state.revoked", "machine.agent_credential.state.revoked.detail", "red"},
}

func agentCredentialStateText(state string) localizedText {
	return localized(agentCredentialStateIDs[state].label)
}

func machineCredentialViewFrom(status operator.AgentCredentialStatus, catalogue operator.MachineActionCatalogue, monitorOnly bool) *machineCredentialView {
	ids := agentCredentialStateIDs[status.State]
	view := &machineCredentialView{
		Status: status, StateText: localized(ids.label), StateDetail: localized(ids.detail),
		Tone: ids.tone, Revoked: status.State == store.AgentCredentialRevoked,
	}
	for _, action := range catalogue.Actions {
		row := machineActionRowFrom(action)
		switch action.Kind {
		case operator.MachineActionRotateCredential:
			view.Rotate = &row
		case operator.MachineActionRevokeCredential:
			view.Revoke = &row
		}
	}
	if monitorOnly {
		usable := view.Rotate != nil && view.Rotate.Available || view.Revoke != nil && view.Revoke.Available
		view.Rotate, view.Revoke, view.MonitorOnly = nil, nil, usable
	}
	return view
}

func init() {
	operatorRefusalTexts[store.OperatorCodeAgentCredentialUnavailable] = localized("machine.agent_credential.refusal.unavailable")
	operatorRefusalTexts[store.OperatorCodeAgentCredentialRotationPending] = localized("machine.agent_credential.refusal.rotation_pending")
	operatorRefusalTexts[store.OperatorCodeAgentCredentialConfirmationMismatch] = localized("action.refusal.confirmation_mismatch")
}

func (s *Server) agentCredentialRoutes(mux *http.ServeMux) []string {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"POST /machines/{id}/credential-rotation-preview", s.previewAgentCredential(false)},
		{"POST /machines/{id}/credential-rotations", s.applyAgentCredential(false)},
		{"POST /machines/{id}/credential-revocation-preview", s.previewAgentCredential(true)},
		{"POST /machines/{id}/credential-revocations", s.applyAgentCredential(true)},
	}
	patterns := make([]string, 0, len(routes))
	for _, route := range routes {
		mux.HandleFunc(route.pattern, route.handler)
		patterns = append(patterns, route.pattern)
	}
	return patterns
}

func agentCredentialBack(id string) string { return "/machines/" + id + "#action-credential" }

func (s *Server) previewAgentCredential(revoke bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		failed := localized("machine.agent_credential.rotate.preview_failed")
		preview := s.operator.PreviewAgentCredentialRotation
		step, keyPrefix := "agent credential rotation preview", "web-agent-credential-rotate"
		if revoke {
			failed = localized("machine.agent_credential.revoke.preview_failed")
			preview = s.operator.PreviewAgentCredentialRevocation
			step, keyPrefix = "agent credential revocation preview", "web-agent-credential-revoke"
		}
		reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
		if reasonErr != nil {
			s.renderRefusal(w, r, http.StatusBadRequest, id, agentCredentialBack(id), failed, localized("action.refusal.reason"))
			return
		}
		result, err := preview(id)
		if errors.Is(err, store.ErrNotFound) {
			s.renderRefusal(w, r, http.StatusNotFound, id, agentCredentialBack(id), failed, localized("action.refusal.machine_not_found"))
			return
		}
		if err != nil {
			s.renderOperatorRefusal(w, r, err, step, id, agentCredentialBack(id), failed)
			return
		}
		key, err := operator.NewIdempotencyKey(keyPrefix)
		if err != nil {
			s.renderRefusal(w, r, http.StatusInternalServerError, result.Credential.DisplayName, agentCredentialBack(id),
				failed, localized("flows.refusal.request_key"))
			return
		}
		title, titleText := "Rotate Agent credential "+result.Credential.DisplayName,
			localized("machine.agent_credential.rotate.page", result.Credential.DisplayName)
		if revoke {
			title, titleText = "Revoke Agent credential "+result.Credential.DisplayName,
				localized("machine.agent_credential.revoke.page", result.Credential.DisplayName)
		}
		w.Header().Set("Cache-Control", "no-store")
		s.render(w, r, "machine_credential_review.html", page{
			Title: title, TitleText: titleText, Nav: "machines-detail",
			Now: time.Now().Local().Format("2006-01-02 15:04"),
			AgentCredentialReview: &agentCredentialReview{
				Revoke: revoke, Preview: result, StateText: agentCredentialStateText(result.Credential.State),
				Reason: reason, IdempotencyKey: key,
			},
		})
	}
}

func (s *Server) applyAgentCredential(revoke bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		req := operator.AgentCredentialRequest{
			MachineID: id, PreviewDigest: r.FormValue("preview_digest"), Reason: r.FormValue("reason"),
			IdempotencyKey: r.FormValue("idempotency_key"),
			Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
		}
		apply, step, failed := s.operator.RotateAgentCredential, "agent credential rotation",
			localized("machine.agent_credential.rotate.failed")
		if revoke {
			req.ConfirmDisplayName = r.FormValue("confirm_display_name")
			apply, step, failed = s.operator.RevokeAgentCredential, "agent credential revocation",
				localized("machine.agent_credential.revoke.failed")
		}
		if _, err := apply(req); err != nil {
			s.renderOperatorRefusal(w, r, err, step, id, agentCredentialBack(id), failed)
			return
		}
		http.Redirect(w, r, "/machines/"+id+"?section=actions#action-credential", http.StatusSeeOther)
	}
}
