package web

import (
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// deviceSyncPreviewView is the confirm page for "Sync device data".
type deviceSyncPreviewView struct {
	MachineID      string
	DisplayName    string
	Reason         string
	PreviewDigest  string
	IdempotencyKey string
	Timeout        int
	ActiveJobCount int64
	LatestCheckin  string
	Capability     localizedText
	JobsEnabled    localizedText
	Blockers       []localizedText
	Waits          []localizedText
}

func (s *Server) previewDeviceSync(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	back := "/machines/" + id
	reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
	headline := localized("machine.device_sync.preview_failed")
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
	preview, err := s.operator.PreviewDeviceSync(operator.DeviceSyncPreviewRequest{
		MachineID: id, ExecutionTimeoutSeconds: timeout,
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "device sync preview", id, back, headline)
		return
	}
	key, err := operator.NewIdempotencyKey("web-device-sync")
	if err != nil {
		log.Printf("operator device sync preview key failed machine=%s: %v", id, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, preview.DisplayName, back, headline,
			localized("jobs.diagnostics.refusal.confirmation"))
		return
	}
	view := &deviceSyncPreviewView{
		MachineID: preview.MachineID, DisplayName: preview.DisplayName,
		Reason: reason, PreviewDigest: preview.PreviewDigest, IdempotencyKey: key,
		Timeout:        preview.ExecutionTimeoutSeconds,
		ActiveJobCount: preview.ActiveJobCount,
		Capability:     deviceSyncCapabilityLabel(preview.DeviceSyncV1, preview.LatestCheckinSentAt != nil),
		JobsEnabled:    diagnosticExecutionLabel(preview.JobsEnabled),
	}
	if preview.LatestCheckinReceivedAt != nil {
		view.LatestCheckin = preview.LatestCheckinReceivedAt.Local().Format("2006-01-02 15:04")
	}
	for _, blocker := range preview.Blockers {
		view.Blockers = append(view.Blockers, deviceSyncBlockerLabel(blocker, preview))
	}
	view.Waits = jobWaitTexts(preview.JobWait)
	s.render(w, r, "device_sync_preview.html", page{
		ReturnTo:  machineActionsURL(id),
		TitleText: localized("machine.device_sync.confirm.heading", preview.DisplayName), Nav: "machines",
		Now: time.Now().Local().Format("2006-01-02 15:04"), DeviceSyncPreview: view,
	})
}

// deviceSyncBlockerLabel says why the preview offers no create button. A
// blocker the catalog has no sentence for names its code.
func deviceSyncBlockerLabel(blocker store.OperatorDeviceSyncBlocker, preview store.OperatorDeviceSyncPreviewResult) localizedText {
	switch blocker {
	case store.OperatorDeviceSyncBlockerRetired:
		return localized("jobs.diagnostics.blocker.retired")
	case store.OperatorDeviceSyncBlockerCapabilityUnconfirmed:
		if preview.LatestCheckinSentAt == nil {
			return localized("jobs.diagnostics.blocker.never_reported")
		}
		return localized("machine.device_sync.blocker.capability")
	case store.OperatorDeviceSyncBlockerNonterminalJob:
		return localized("jobs.diagnostics.blocker.active_jobs", preview.ActiveJobCount)
	case store.OperatorDeviceSyncBlockerExecutionUnknown:
		return localized("jobs.diagnostics.blocker.execution_unknown")
	case store.OperatorDeviceSyncBlockerExecutionDisabled:
		return localized("jobs.diagnostics.blocker.execution_disabled")
	default:
		return localized("action.refusal.other", string(blocker))
	}
}

// jobWaitTexts says what a new job on the device waits for before it starts.
func jobWaitTexts(wait store.JobWait) []localizedText {
	var out []localizedText
	if wait.NotReportingSince != nil {
		out = append(out, localized("jobs.wait.not_reporting", wait.NotReportingSince.Local().Format("2006-01-02 15:04")))
	}
	if hold := wait.ComplianceHold; hold != nil {
		out = append(out, localized("jobs.wait.compliance", hold.PolicyID))
		for _, result := range hold.Unmet {
			out = append(out, localized("jobs.wait.compliance_unmet", complianceFindingText(operator.ComplianceRuleResult{
				Finding: result.Finding, Rule: result.Rule, Observed: result.Observed, ReportedVersion: result.ReportedVersion,
			})))
		}
	}
	return out
}

// deviceSyncCapabilityLabel reads the latest check-in's sync flag. An agent
// that has checked in without the flag has not confirmed it; only a device
// with no check-in at all is still waiting for one.
func deviceSyncCapabilityLabel(supported *bool, reported bool) localizedText {
	if supported != nil && *supported {
		return localized("machine.device_sync.capability.yes")
	}
	if !reported {
		return localized("jobs.diagnostics.execution.waiting")
	}
	return localized("machine.device_sync.capability.no")
}

func (s *Server) applyDeviceSync(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	back := "/machines/" + id
	headline := localized("machine.device_sync.create_failed")
	timeout, err := strconv.Atoi(r.FormValue("timeout"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, back, headline,
			localized("jobs.diagnostics.refusal.timeout_format"))
		return
	}
	result, err := s.operator.CreateDeviceSync(operator.DeviceSyncRequest{
		MachineID: id, ExecutionTimeoutSeconds: timeout,
		ConfirmDisplayName: r.FormValue("confirm"), PreviewDigest: r.FormValue("preview_digest"),
		Reason: r.FormValue("reason"), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "device sync apply", id, back, headline)
		return
	}
	if result.MachineID != id || result.DisplayName == "" || result.JobID == "" || result.DesiredID == "" {
		log.Printf("operator device sync apply inconsistent machine=%s", id)
		s.renderRefusal(w, r, http.StatusInternalServerError, id, back, headline,
			localized("jobs.diagnostics.refusal.incomplete"), localized("flows.refusal.receipt"))
		return
	}
	http.Redirect(w, r, "/jobs/"+result.JobID, http.StatusSeeOther)
}
