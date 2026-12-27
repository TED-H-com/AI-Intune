package web

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type diagnosticPageView struct {
	Rows []diagnosticPageRow
}

type diagnosticPageRow struct {
	MachineID   string
	DisplayName string
	State       state.State
}

type diagnosticPreviewView struct {
	MachineID       string
	DisplayName     string
	Reason          string
	PreviewDigest   string
	IdempotencyKey  string
	Timeout         int
	CurrentRevision int64
	PlannedRevision int64
	ActiveJobCount  int64
	JobsEnabled     localizedText
	Blockers        []localizedText
}

func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request) {
	result, err := s.operator.ListMachines(time.Now().UTC())
	if err != nil {
		s.fail(w, r, "讀取診斷目標失敗", err)
		return
	}
	overview, ok := result.StoreOverview()
	if !ok {
		s.fail(w, r, "讀取診斷目標失敗", errors.New("operator machine overview unavailable"))
		return
	}
	revoked, err := s.store.RevokedAgentCredentials()
	if err != nil {
		s.fail(w, r, "Read revoked Agent credentials", err)
		return
	}
	view := &diagnosticPageView{Rows: make([]diagnosticPageRow, 0, len(overview.Machines))}
	for _, machine := range overview.Machines {
		view.Rows = append(view.Rows, diagnosticPageRow{
			MachineID: machine.MachineID, DisplayName: machine.DisplayName, State: machine.State,
		})
	}
	s.render(w, r, "diagnostics.html", page{
		TitleText: localized("jobs.diagnostics.heading"), Nav: "machines-diagnostics",
		Now: time.Now().Local().Format("2006-01-02 15:04"), Diagnostics: view, RevokedCredentials: revoked,
	})
}

func (s *Server) previewDiagnosticNoop(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
	headline := localized("jobs.diagnostics.preview_failed")
	if reasonErr != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, diagnosticsBack, headline,
			localized("action.refusal.reason"))
		return
	}
	timeout, err := strconv.Atoi(r.FormValue("timeout"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, diagnosticsBack, headline,
			localized("jobs.diagnostics.refusal.timeout_format"))
		return
	}
	preview, err := s.operator.PreviewDiagnosticNoop(operator.DiagnosticNoopPreviewRequest{
		MachineID: id, ExecutionTimeoutSeconds: timeout,
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "diagnostic preview", id, diagnosticsBack, headline)
		return
	}
	key, err := operator.NewIdempotencyKey("web-diagnostic-noop")
	if err != nil {
		log.Printf("operator diagnostic preview key failed machine=%s: %v", id, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.DisplayName, diagnosticsBack, headline,
			localized("jobs.diagnostics.refusal.confirmation"))
		return
	}
	view := &diagnosticPreviewView{
		MachineID: preview.MachineID, DisplayName: preview.DisplayName,
		Reason: reason, PreviewDigest: preview.PreviewDigest, IdempotencyKey: key,
		Timeout:         preview.ExecutionTimeoutSeconds,
		CurrentRevision: int64(preview.CurrentResourceRevision), PlannedRevision: int64(preview.PlannedRevision),
		ActiveJobCount: preview.ActiveJobCount,
		JobsEnabled:    diagnosticExecutionLabel(preview.JobsEnabled),
	}
	for _, blocker := range preview.Blockers {
		view.Blockers = append(view.Blockers, diagnosticBlockerLabel(blocker, preview.ActiveJobCount))
	}
	back := machineActionsURL(id)
	if r.PostForm.Get("source") == "diagnostics" {
		back = diagnosticsBack
	}
	s.render(w, r, "diagnostic_noop_preview.html", page{
		ReturnTo:  back,
		TitleText: localized("jobs.diagnostics.confirm.heading", preview.DisplayName), Nav: "machines-diagnostics",
		Now: time.Now().Local().Format("2006-01-02 15:04"), DiagnosticPreview: view,
	})
}

// diagnosticsBack is where a diagnostics refusal sends the operator.
const diagnosticsBack = "/machines/diagnostics"

// diagnosticBlockerLabel says why the preview offers no create button. A
// blocker the catalog has no sentence for names its code.
func diagnosticBlockerLabel(blocker store.OperatorDiagnosticNoopBlocker, activeJobs int64) localizedText {
	switch blocker {
	case store.OperatorDiagnosticNoopBlockerRetired:
		return localized("jobs.diagnostics.blocker.retired")
	case store.OperatorDiagnosticNoopBlockerNeverReported:
		return localized("jobs.diagnostics.blocker.never_reported")
	case store.OperatorDiagnosticNoopBlockerNonterminalJob:
		return localized("jobs.diagnostics.blocker.active_jobs", activeJobs)
	case store.OperatorDiagnosticNoopBlockerExecutionUnknown:
		return localized("jobs.diagnostics.blocker.execution_unknown")
	case store.OperatorDiagnosticNoopBlockerExecutionDisabled:
		return localized("jobs.diagnostics.blocker.execution_disabled")
	default:
		return localized("action.refusal.other", string(blocker))
	}
}

func diagnosticExecutionLabel(enabled *bool) localizedText {
	if enabled == nil {
		return localized("jobs.diagnostics.execution.waiting")
	}
	if *enabled {
		return localized("jobs.diagnostics.execution.enabled")
	}
	return localized("jobs.diagnostics.execution.disabled")
}

func (s *Server) applyDiagnosticNoop(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	headline := localized("jobs.diagnostics.create_failed")
	timeout, err := strconv.Atoi(r.FormValue("timeout"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, diagnosticsBack, headline,
			localized("jobs.diagnostics.refusal.timeout_format"))
		return
	}
	result, err := s.operator.CreateDiagnosticNoop(operator.DiagnosticNoopRequest{
		MachineID: id, ExecutionTimeoutSeconds: timeout,
		ConfirmDisplayName: r.FormValue("confirm"), PreviewDigest: r.FormValue("preview_digest"),
		Reason: r.FormValue("reason"), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "diagnostic apply", id, diagnosticsBack, headline)
		return
	}
	if result.MachineID != id || result.DisplayName == "" || result.JobID == "" || result.DesiredID == "" {
		log.Printf("operator diagnostic apply inconsistent machine=%s", id)
		s.renderRefusal(w, r, http.StatusInternalServerError, id, diagnosticsBack, headline,
			localized("jobs.diagnostics.refusal.incomplete"), localized("flows.refusal.receipt"))
		return
	}
	http.Redirect(w, r, "/jobs/"+result.JobID, http.StatusSeeOther)
}
