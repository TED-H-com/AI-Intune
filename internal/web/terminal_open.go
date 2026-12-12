package web

import (
	"errors"
	"log"
	"net/http"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// openTerminal records one terminal session and sends the browser to its page.
// session_id and idempotency_key come from the machine page. Minting either
// here would make one double submit into two sessions.
func (s *Server) openTerminal(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	machineID := r.PathValue("id")
	if s.terminalLinks == nil || !s.terminalLinks.HasLink(machineID) {
		s.refuseTerminalOpen(w, r, machineID, http.StatusConflict, localized("jobs.terminal.open.not_linked"))
		return
	}
	principal, _ := operatorauth.PrincipalFromContext(r.Context())
	result, err := s.operator.OpenAgentSession(operator.AgentSessionOpenRequest{
		SessionID: r.FormValue("session_id"), MachineID: machineID,
		IdempotencyKey: r.FormValue("idempotency_key"), Principal: principal,
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		status, detail := terminalOpenRefusal(err)
		if status == http.StatusInternalServerError {
			log.Printf("operator terminal open failed machine=%s: %v", machineID, err)
		}
		s.refuseTerminalOpen(w, r, machineID, status, detail)
		return
	}
	http.Redirect(w, r, "/machines/"+result.MachineID+"/terminals/"+result.SessionID, http.StatusSeeOther)
}

func (s *Server) refuseTerminalOpen(w http.ResponseWriter, r *http.Request, machineID string, status int, detail localizedText) {
	s.renderRefusal(w, r, status, machineID, "/machines/"+machineID, localized("jobs.terminal.open_failed"), detail)
}

// terminalOpenRefusal is the status and catalog sentence for a refused open.
func terminalOpenRefusal(err error) (int, localizedText) {
	var rejection *store.OperatorRequestError
	if !errors.As(err, &rejection) {
		return http.StatusInternalServerError, localized("jobs.terminal.open.internal")
	}
	switch rejection.Code {
	case store.OperatorCodeAgentSessionMachineNotFound:
		return http.StatusNotFound, localized("action.refusal.machine_not_found")
	case store.OperatorCodeAgentSessionMachineRetired:
		return http.StatusConflict, localized("jobs.terminal.open.retired")
	case store.OperatorCodeAgentSessionMachineUnassigned:
		return http.StatusForbidden, localized("jobs.terminal.open.unassigned")
	case store.OperatorCodeAgentSessionAssignedUserMismatch:
		return http.StatusForbidden, localized("jobs.terminal.open.not_assigned_user")
	case store.OperatorCodeAgentSessionOperatorUserRequired:
		return http.StatusForbidden, localized("jobs.terminal.open.no_tailnet_user")
	case store.OperatorCodeAgentSessionLimitReached:
		return http.StatusConflict, localized("jobs.terminal.open.limit", store.MaxOpenAgentSessionsPerMachine)
	case store.OperatorCodeAgentSessionExists:
		return http.StatusConflict, localized("jobs.terminal.open.used")
	case store.OperatorCodeAgentSessionClosed:
		return http.StatusConflict, localized("jobs.terminal.open.used_closed")
	case store.OperatorCodeIdempotencyKeyRequired, store.OperatorCodeAgentSessionInvalid, store.OperatorCodeIdempotencyConflict:
		return http.StatusBadRequest, localized("jobs.terminal.open.incomplete")
	default:
		return http.StatusInternalServerError, localized("jobs.terminal.open.internal")
	}
}
