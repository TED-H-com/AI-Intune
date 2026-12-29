package web

import (
	"net/http"
	"net/url"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type aiRestoreLink struct {
	JobID              string
	Operation, Outcome localizedText
	Created            string
}

type aiRestoreReviewPage struct {
	Plan                               store.AIFileRestorePlan
	Action, Back, Path, IdempotencyKey string
	File, Operation, Effect            localizedText
	Drift                              displayText
}

var aiRestoreOperations = map[string]struct{ label, title, keys, whole string }{
	"restore":  {"ai_restore.restore", "ai_restore.title.restore", "ai_restore.keys.restore", "ai_restore.whole.restore"},
	"takeover": {"ai_restore.takeover", "ai_restore.title.takeover", "ai_restore.keys.takeover", "ai_restore.whole.takeover"},
	"recreate": {"ai_restore.recreate", "ai_restore.title.recreate", "ai_restore.keys.recreate", "ai_restore.whole.recreate"},
}

func aiRestoreEffect(id aipolicy.FileID, op string) localizedText {
	target, _ := aipolicy.TargetByID(id)
	if target.Mode == aipolicy.ModeOwnedKeys {
		return localized(aiRestoreOperations[op].keys)
	}
	return localized(aiRestoreOperations[op].whole)
}

var aiRestoreOutcomes = map[string]string{
	"":                     "jobs.state.running",
	"restored":             "ai_restore.outcome.restored",
	"not_needed":           "ai_restore.outcome.not_needed",
	"precondition_changed": "ai_restore.outcome.precondition_changed",
	"target_changed":       "ai_restore.outcome.target_changed",
	"assignment_changed":   "ai_restore.outcome.assignment_changed",
	"monitor_only":         "ai_restore.outcome.monitor_only",
	"no_role":              "ai_restore.outcome.no_role",
	"concurrent_change":    "ai_restore.outcome.concurrent_change",
	"write_failed":         "ai_restore.outcome.write_failed",
	"parse_failed":         "ai_restore.outcome.parse_failed",
	"symlink":              "ai_restore.outcome.symlink",
	"alias":                "ai_restore.outcome.alias",
	"not_regular":          "ai_restore.outcome.not_regular",
	"too_large":            "ai_restore.outcome.too_large",
	"unsafe_permissions":   "ai_restore.outcome.unsafe_permissions",
	"unreadable":           "ai_restore.outcome.unreadable",
	"grant_invalid":        "ai_restore.outcome.grant_invalid",
	"grant_expired":        "ai_restore.outcome.grant_expired",
	"helper_not_installed": "ai_restore.outcome.helper_not_installed",
	"helper_timeout":       "ai_restore.outcome.helper_timeout",
	"grant_unavailable":    "ai_restore.outcome.grant_unavailable",
	"invalid_report":       "ai_restore.outcome.invalid_report",
	"job_failed":           "ai_restore.outcome.job_failed",
	"job_rejected":         "ai_restore.outcome.job_rejected",
	"lease_expired":        "ai_restore.outcome.lease_expired",
	"expired":              "ai_restore.outcome.expired",
}

// AIFileRestoreLabels supplies the same English text to the Hub CLI.
func AIFileRestoreLabels(id aipolicy.FileID, op, outcome string) (file, operation, effect, status string) {
	label, _ := aiFileLabel(string(id))
	return messages[label.ID].en, messages[aiRestoreOperations[op].label].en, messages[aiRestoreEffect(id, op).ID].en, messages[aiRestoreOutcomes[outcome]].en
}

func aiRestoreTime(raw string) string {
	if stamp := aiTime(raw); stamp.Time != nil {
		return stamp.Time.Local().Format("2006-01-02 15:04")
	}
	return raw
}

func aiRestoreURL(machine, file string) string {
	return "/machines/" + url.PathEscape(machine) + "/ai-files/" + url.PathEscape(file) + "/restore"
}

func (s *Server) aiRestoreRows(row *aiPolicyMachineView, admin bool) error {
	if len(row.Files) == 0 {
		return nil
	}
	rows, err := s.store.LatestAIFileRestores(row.MachineID)
	if err != nil {
		return err
	}
	for i := range row.Files {
		file := &row.Files[i]
		target, ok := aipolicy.TargetByID(aipolicy.FileID(file.FileID))
		if !ok || !target.Writable() {
			continue
		}
		for _, r := range rows {
			if r.FileID == target.ID {
				file.LatestRestore = &aiRestoreLink{JobID: r.JobID, Operation: localized(aiRestoreOperations[r.Operation].label),
					Outcome: localized(aiRestoreOutcomes[r.Outcome]), Created: aiRestoreTime(r.CreatedAt)}
			}
		}
		if admin {
			p, err := s.operator.PreviewAIFileRestore(store.AIFileRestoreRequest{MachineID: row.MachineID, FileID: target.ID})
			if err == nil {
				file.RestoreURL = aiRestoreURL(row.MachineID, file.FileID)
				file.RestoreLabel = localized(aiRestoreOperations[p.Operation].label)
			} else if status, _, _ := operator.HTTPError(err); status >= 500 {
				return err
			}
		}
	}
	return nil
}

var aiRestoreRefusals = map[string]string{
	"agent_update_required": "ai_assignment.eligibility.agent_update_required",
	"target_not_writable":   "ai_restore.refusal.target_not_writable",
	"jobs_disabled":         "diskclean.blocker.execution_disabled",
	"no_role":               "ai_restore.refusal.no_role",
	"assignment_changed":    "ai_restore.refusal.assignment_changed",
	"helper_not_installed":  "ai_restore.refusal.helper_not_installed",
	"disabled":              "ai_restore.refusal.disabled",
	"nothing_to_restore":    "ai_restore.refusal.nothing_to_restore",
	"restore_in_progress":   "ai_restore.refusal.restore_in_progress",
	"confirmation_mismatch": "ai_restore.refusal.confirmation_mismatch",
	"stale_preview":         "ai_restore.refusal.stale_preview",
}

func (s *Server) aiRestoreRefusal(w http.ResponseWriter, r *http.Request, err error, back string) {
	status, code, _ := operator.HTTPError(err)
	failed := localized("ai_restore.failed")
	if id, ok := aiRestoreRefusals[code]; ok {
		s.renderRefusal(w, r, status, r.PathValue("id"), back, failed, localized(id))
		return
	}
	s.renderOperatorRefusal(w, r, err, "AI file restore", r.PathValue("id"), back, failed)
}

func (s *Server) previewAIFileRestore(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, file := r.PathValue("id"), r.PathValue("file")
	back := "/machines/" + url.PathEscape(id) + "#ai-policy"
	p, err := s.operator.PreviewAIFileRestore(store.AIFileRestoreRequest{MachineID: id, FileID: aipolicy.FileID(file)})
	if err != nil {
		s.aiRestoreRefusal(w, r, err, back)
		return
	}
	key, err := operator.NewIdempotencyKey("web-ai-restore")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, id, back, localized("ai_restore.failed"), localized("flows.refusal.request_key"))
		return
	}
	machine, err := s.store.GetMachine(id)
	if err != nil {
		s.fail(w, r, "Read machine", err)
		return
	}
	target, _ := aipolicy.TargetByID(p.FileID)
	label, _ := aiFileLabel(file)
	op := aiRestoreOperations[p.Operation]
	v := &aiRestoreReviewPage{Plan: p, Action: aiRestoreURL(id, file), Back: back, Path: target.DisplayPath(scriptcatalog.OSFamily(machine.OS)),
		IdempotencyKey: key, File: label, Operation: localized(op.label), Effect: aiRestoreEffect(p.FileID, p.Operation), Drift: aiCategoryDetail(p.Drift, aiDriftLabels)}
	s.render(w, r, "ai_restore_review.html", page{TitleText: localized(op.title), Nav: "machines-detail", ReturnTo: back,
		Now: s.store.Now().Format(time.DateTime), AIRestoreReview: v})
}

func (s *Server) applyAIFileRestore(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	result, err := s.operator.ApplyAIFileRestore(operator.ActorFromRequest(r, operator.SourceKindWeb), r.PostFormValue("idempotency_key"),
		store.AIFileRestoreRequest{MachineID: id, FileID: aipolicy.FileID(r.PathValue("file")), PreviewDigest: r.PostFormValue("preview_digest"), ConfirmMachineID: r.PostFormValue("confirm_machine_id")})
	if err != nil {
		s.aiRestoreRefusal(w, r, err, "/machines/"+url.PathEscape(id)+"#ai-policy")
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, "/jobs/"+result.JobID, http.StatusSeeOther)
}
