package web

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/sessionid"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web/terminalassets"
)

type terminalPage struct {
	CSS   template.CSS
	XTerm template.JS
	Fit   template.JS
	Page  template.JS
	// IdleTimeout and MaxLifetime render in the page's language ("30 min",
	// "1 hr 30 min"); IdleTimeoutMS feeds the page's cosmetic idle warning.
	IdleTimeout   terminalDuration
	MaxLifetime   terminalDuration
	IdleTimeoutMS int64
	Deadline      string
}

func terminalDocumentAssets() terminalPage {
	return terminalPage{
		CSS:   template.CSS(string(terminalassets.XTermCSS)),
		XTerm: template.JS(string(terminalassets.XTermJS)),
		Fit:   template.JS(string(terminalassets.FitJS)),
		Page:  template.JS(string(terminalassets.PageJS)),
	}
}

// terminalDocument serves the one operator page that runs JavaScript.
//
// The browser speaks aiintune.operator-terminal.v1 as text JSON. No frame in
// either direction carries a session identifier; the socket path is the
// binding. Output bytes are the operator's shell and can contain that
// machine's BAT token when the operator prints the file. Those bytes must
// not be copied into a log, an audit row, persistence, or an error string.
// The page script does not log a frame, and the socket handler that later
// accepts these frames has to keep the same rule.
func (s *Server) terminalDocument(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	machine, err := s.store.GetMachine(r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		s.renderRefusal(w, r, http.StatusNotFound, "", "/machines", localized("action.refusal.machine_not_found"))
		return
	}
	if err != nil {
		s.fail(w, r, "讀取終端失敗", err)
		return
	}
	// Reject a segment the session grammar does not accept before it reaches
	// the database. Every session miss uses the same message: describing the
	// grammar would tell the caller which check failed.
	missingSession := func() {
		s.renderRefusal(w, r, http.StatusNotFound, "", "/machines/"+url.PathEscape(machine.MachineID),
			localized("jobs.terminal.open_failed"), localized(string(TerminalSessionMissing)))
	}
	sessionID := r.PathValue("session")
	if !sessionid.Valid(sessionID) {
		missingSession()
		return
	}
	principal, ok := operatorauth.PrincipalFromContext(r.Context())
	if !ok || principal.TailnetUserID == "" {
		missingSession()
		return
	}
	// The ledger column is the stable tailnet user id, not the login and not
	// the audit subject prefix. Login equality is a different person.
	session, err := s.store.AgentSessionForOperator(machine.MachineID, sessionID, principal.TailnetUserID)
	if errors.Is(err, store.ErrNotFound) {
		missingSession()
		return
	}
	if err != nil {
		s.fail(w, r, "讀取終端失敗", err)
		return
	}
	if session.MachineID != machine.MachineID || session.ClosedAt != nil ||
		session.OperatorTailnetUserID != principal.TailnetUserID {
		missingSession()
		return
	}
	deadline := session.OpenedAt.Add(s.terminalMaxLifetime).Local().Format("2006-01-02 15:04")
	assets := terminalDocumentAssets()
	assets.IdleTimeout = terminalDuration(s.terminalIdleTimeout)
	assets.MaxLifetime = terminalDuration(s.terminalMaxLifetime)
	assets.IdleTimeoutMS = s.terminalIdleTimeout.Milliseconds()
	assets.Deadline = deadline

	s.render(w, r, "terminal.html", page{
		TitleText: localized("jobs.terminal.title", machine.DisplayName),
		Now:       time.Now().Local().Format("2006-01-02 15:04"),
		Machine: machinePageMachine{
			MachineID: machine.MachineID, DisplayName: machine.DisplayName,
		},
		Terminal: assets,
	})
}
