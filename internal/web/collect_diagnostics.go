package web

import (
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// collectDiagnosticsPreviewView is the confirm page for "Collect diagnostics".
type collectDiagnosticsPreviewView struct {
	MachineID       string
	DisplayName     string
	Reason          string
	PreviewDigest   string
	IdempotencyKey  string
	Timeout         int
	CurrentRevision int64
	PlannedRevision int64
	ActiveJobCount  int64
	LatestCheckin   string
	Capability      localizedText
	JobsEnabled     localizedText
	Blockers        []localizedText
}

func (s *Server) previewCollectDiagnostics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	back := "/machines/" + id
	reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
	headline := localized("machine.collect_diagnostics.preview_failed")
	if reasonErr != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, back, headline, localized("action.refusal.reason"))
		return
	}
	timeout, err := strconv.Atoi(r.FormValue("timeout"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, back, headline,
			localized("jobs.diagnostics.refusal.timeout_format"))
		return
	}
	preview, err := s.operator.PreviewCollectDiagnostics(operator.CollectDiagnosticsPreviewRequest{
		MachineID: id, ExecutionTimeoutSeconds: timeout,
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "collect diagnostics preview", id, back, headline)
		return
	}
	key, err := operator.NewIdempotencyKey("web-collect-diagnostics")
	if err != nil {
		log.Printf("operator collect diagnostics preview key failed machine=%s: %v", id, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.DisplayName, back, headline,
			localized("jobs.diagnostics.refusal.confirmation"))
		return
	}
	view := &collectDiagnosticsPreviewView{
		MachineID: preview.MachineID, DisplayName: preview.DisplayName,
		Reason: reason, PreviewDigest: preview.PreviewDigest, IdempotencyKey: key,
		Timeout:         preview.ExecutionTimeoutSeconds,
		CurrentRevision: int64(preview.CurrentResourceRevision), PlannedRevision: int64(preview.PlannedRevision),
		ActiveJobCount: preview.ActiveJobCount,
		Capability:     collectDiagnosticsCapabilityLabel(preview.CollectDiagnosticsV1, preview.LatestCheckinSentAt != nil),
		JobsEnabled:    diagnosticExecutionLabel(preview.JobsEnabled),
	}
	if preview.LatestCheckinReceivedAt != nil {
		view.LatestCheckin = preview.LatestCheckinReceivedAt.Local().Format("2006-01-02 15:04")
	}
	for _, blocker := range preview.Blockers {
		view.Blockers = append(view.Blockers, collectDiagnosticsBlockerLabel(blocker, preview))
	}
	s.render(w, r, "collect_diagnostics_preview.html", page{
		ReturnTo:  machineActionsURL(id),
		TitleText: localized("machine.collect_diagnostics.confirm.heading", preview.DisplayName), Nav: "machines",
		Now: time.Now().Local().Format("2006-01-02 15:04"), CollectDiagnosticsPreview: view,
	})
}

// collectDiagnosticsBlockerLabel says why the preview offers no create button. A
// blocker the catalog has no sentence for names its code.
func collectDiagnosticsBlockerLabel(blocker store.OperatorCollectDiagnosticsBlocker, preview store.OperatorCollectDiagnosticsPreviewResult) localizedText {
	switch blocker {
	case store.OperatorCollectDiagnosticsBlockerRetired:
		return localized("jobs.diagnostics.blocker.retired")
	case store.OperatorCollectDiagnosticsBlockerCapabilityUnconfirmed:
		if preview.LatestCheckinSentAt == nil {
			return localized("jobs.diagnostics.blocker.never_reported")
		}
		return localized("machine.collect_diagnostics.blocker.capability")
	case store.OperatorCollectDiagnosticsBlockerNonterminalJob:
		return localized("jobs.diagnostics.blocker.active_jobs", preview.ActiveJobCount)
	case store.OperatorCollectDiagnosticsBlockerExecutionUnknown:
		return localized("jobs.diagnostics.blocker.execution_unknown")
	case store.OperatorCollectDiagnosticsBlockerExecutionDisabled:
		return localized("jobs.diagnostics.blocker.execution_disabled")
	default:
		return localized("action.refusal.other", string(blocker))
	}
}

// collectDiagnosticsCapabilityLabel reads the latest check-in's diagnostics
// flag. An agent that has checked in without the flag has not confirmed it;
// only a device with no check-in at all is still waiting for one.
func collectDiagnosticsCapabilityLabel(supported *bool, reported bool) localizedText {
	if supported != nil && *supported {
		return localized("machine.collect_diagnostics.capability.yes")
	}
	if !reported {
		return localized("jobs.diagnostics.execution.waiting")
	}
	return localized("machine.collect_diagnostics.capability.no")
}

func (s *Server) applyCollectDiagnostics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	back := "/machines/" + id
	headline := localized("machine.collect_diagnostics.create_failed")
	timeout, err := strconv.Atoi(r.FormValue("timeout"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, back, headline,
			localized("jobs.diagnostics.refusal.timeout_format"))
		return
	}
	result, err := s.operator.CreateCollectDiagnostics(operator.CollectDiagnosticsRequest{
		MachineID: id, ExecutionTimeoutSeconds: timeout,
		ConfirmDisplayName: r.FormValue("confirm"), PreviewDigest: r.FormValue("preview_digest"),
		Reason: r.FormValue("reason"), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "collect diagnostics apply", id, back, headline)
		return
	}
	if result.MachineID != id || result.DisplayName == "" || result.JobID == "" || result.DesiredID == "" {
		log.Printf("operator collect diagnostics apply inconsistent machine=%s", id)
		s.renderRefusal(w, r, http.StatusInternalServerError, id, back, headline,
			localized("jobs.diagnostics.refusal.incomplete"), localized("flows.refusal.receipt"))
		return
	}
	http.Redirect(w, r, "/jobs/"+url.PathEscape(result.JobID)+"/diagnostics", http.StatusSeeOther)
}

// jobDiagnosticsView is the page that shows the redacted bundle one collect
// diagnostics job sent. Until the bundle arrives it says so and shows the
// job's state instead.
type jobDiagnosticsView struct {
	JobID              string
	MachineID          string
	DisplayName        string
	State              deploy.JobState
	Received           bool
	ReceivedAt         string
	CollectedAt        string
	Agent              model.DiagnosticsAgent
	AgentStartedAt     string
	Uptime             localizedText
	LastObservationAge localizedText
	DiskFree           string
	DiskTotal          string
	Journal            []model.DiagnosticsJournalEntry
	JournalOmitted     int
	Lines              []string
	OmittedLines       int
	RedactedLines      int
}

func (s *Server) jobDiagnostics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	result, err := s.operator.JobDiagnostics(r.PathValue("id"))
	if errors.Is(err, store.ErrDiagnosticsJobNotFound) {
		s.renderRefusal(w, r, http.StatusNotFound, "", "/jobs", localized("jobs.collect_diagnostics.not_found"))
		return
	}
	if err != nil {
		s.fail(w, r, "read collect diagnostics bundle", err)
		return
	}
	view := &jobDiagnosticsView{
		JobID: result.JobID, MachineID: result.MachineID, DisplayName: result.DisplayName,
		State: deploy.JobState(result.State), Received: result.Received,
	}
	if result.Received && result.Bundle != nil && result.ReceivedAt != nil {
		bundle := result.Bundle
		view.ReceivedAt = result.ReceivedAt.Local().Format("2006-01-02 15:04:05")
		view.CollectedAt = bundle.CollectedAt.Local().Format("2006-01-02 15:04:05")
		view.Agent = bundle.Agent
		view.AgentStartedAt = bundle.Agent.StartedAt.Local().Format("2006-01-02 15:04:05")
		view.Uptime = diagnosticsSecondsText(bundle.Host.UptimeSeconds)
		view.LastObservationAge = diagnosticsSecondsText(bundle.Host.LastObservationAgeSeconds)
		view.DiskFree = humanBytes(bundle.Host.RootDiskFreeBytes)
		view.DiskTotal = humanBytes(bundle.Host.RootDiskTotalBytes)
		view.Journal, view.JournalOmitted = bundle.Journal, bundle.JournalOmitted
		view.Lines = bundle.RecentLog.Lines
		view.OmittedLines, view.RedactedLines = bundle.RecentLog.OmittedLines, bundle.RecentLog.RedactedLines
	}
	s.render(w, r, "job_diagnostics.html", page{
		TitleText: localized("jobs.collect_diagnostics.heading", result.DisplayName), Nav: "jobs-detail",
		Now: time.Now().Local().Format("2006-01-02 15:04"), JobDiagnostics: view,
	})
}

// diagnosticsSecondsText shows a reading the Agent may not have been able to
// take; a missing reading says so rather than showing zero.
func diagnosticsSecondsText(seconds *int64) localizedText {
	if seconds == nil {
		return localized("jobs.collect_diagnostics.unknown")
	}
	return localized("time.seconds", *seconds)
}
