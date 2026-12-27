package web

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const configurationBack = "/machines/configuration"

// configurationPageView is the Devices > Configuration projection. The applied
// column is the digest a machine echoed back, never an inference from how
// often it checked in.
type configurationPageView struct {
	Defaults    settingpolicy.Settings
	Policies    []store.SettingPolicySummary
	Machines    []configurationMachineRow
	Applied     int
	Pending     int
	Unreported  int
	Mismatch    int
	NextPolicy  string
	DefaultRows bool
}

type configurationMachineRow struct {
	MachineID   string
	DisplayName string
	Channel     string
	SourceLabel localizedText
	PolicyID    string
	Revision    int64
	Checkin     int
	Observation int
	Verdict     settingpolicy.Verdict
	Label       localizedText
	ReportedAt  *time.Time
	Tone        string
}

type settingPolicyReviewPage struct {
	Preview        operator.SettingPolicyPreviewResult
	Reason         string
	IdempotencyKey string
}

type settingAssignmentReviewPage struct {
	Preview        operator.SettingAssignmentPreviewResult
	Reason         string
	IdempotencyKey string
	ScopeLabel     localizedText
	// DeviceName names the device a machine-scope assignment targets.
	DeviceName string
}

// assignmentMachineID resolves the device an assignment form names: its
// machine ID, or the exact name of one active registration. Any other value
// is refused with the next step.
func (s *Server) assignmentMachineID(w http.ResponseWriter, r *http.Request, target, back string) (string, string, bool) {
	failed := localized("flows.assignment.preview_failed")
	matches, err := s.store.MachineTarget(target)
	shown := safeWebDerivedText(target, nil)
	switch {
	case err != nil:
		s.renderOperatorRefusal(w, r, err, "assignment target", shown, back, failed)
	case len(matches) == 1:
		return matches[0].MachineID, safeWebDerivedText(matches[0].DisplayName, nil), true
	case len(matches) == 0:
		s.renderRefusal(w, r, http.StatusNotFound, shown, back, failed, localized("flows.assignment.target_missing", shown))
	default:
		s.renderRefusal(w, r, http.StatusBadRequest, shown, back, failed, localized("flows.assignment.target_shared", shown, len(matches)))
	}
	return "", "", false
}

var configurationVerdictTextIDs = map[settingpolicy.Verdict]string{
	settingpolicy.VerdictApplied:       "configuration.verdict.applied",
	settingpolicy.VerdictPending:       "configuration.verdict.pending",
	settingpolicy.VerdictMismatch:      "configuration.verdict.mismatch",
	settingpolicy.VerdictUnknown:       "configuration.verdict.unknown",
	settingpolicy.VerdictNeverReported: "configuration.verdict.never_reported",
}

func init() { funcs["configurationDevices"] = configurationDeviceCount }

// configurationDeviceCount is a number of devices in the review headings.
func configurationDeviceCount(n int) localizedText {
	if n == 1 {
		return localized("configuration.devices.one")
	}
	return localized("configuration.devices.other", n)
}

func configurationScopeText(scope settingpolicy.Scope) localizedText {
	if scope == settingpolicy.ScopeChannel {
		return localized("configuration.scope.channel")
	}
	return localized("configuration.scope.machine")
}

func (s *Server) configuration(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	board, err := s.operator.SettingBoard()
	if err != nil {
		s.fail(w, r, "讀取裝置組態失敗", err)
		return
	}
	view := &configurationPageView{
		Defaults: board.Defaults, Policies: board.Policies,
		Machines:   make([]configurationMachineRow, 0, len(board.Machines)),
		Applied:    board.Counts[settingpolicy.VerdictApplied],
		Pending:    board.Counts[settingpolicy.VerdictPending],
		Unreported: board.Counts[settingpolicy.VerdictUnknown] + board.Counts[settingpolicy.VerdictNeverReported],
		Mismatch:   board.Counts[settingpolicy.VerdictMismatch],
		NextPolicy: nextConfigurationPolicyID(board.Policies),
	}
	for _, machine := range board.Machines {
		view.Machines = append(view.Machines, configurationMachineRow{
			MachineID: machine.MachineID, DisplayName: machine.DisplayName, Channel: machine.Channel,
			SourceLabel: configurationSourceText(machine.Source), PolicyID: machine.PolicyID,
			Revision: machine.Revision, Checkin: machine.Settings.CheckinIntervalSeconds,
			Observation: machine.Settings.ObservationIntervalSeconds, Verdict: machine.Verdict,
			Label: localized(configurationVerdictTextIDs[machine.Verdict]), ReportedAt: machine.ReportedAt,
			Tone: configurationVerdictTone(machine.Verdict),
		})
		if machine.Source == settingpolicy.SourceDefault {
			view.DefaultRows = true
		}
	}
	s.render(w, r, "configuration.html", page{
		TitleText: localized("configuration.heading"), Nav: "machines-configuration",
		Now: now.Local().Format("2006-01-02 15:04"), Configuration: view,
	})
}

func configurationSourceText(source settingpolicy.Source) localizedText {
	switch source {
	case settingpolicy.SourceMachine:
		return localized("configuration.source.machine")
	case settingpolicy.SourceChannel:
		return localized("configuration.source.channel")
	default:
		return localized("configuration.defaults")
	}
}

// configurationVerdictTone maps the verdict onto the console's status colours.
// Everything the Hub cannot measure shares one tone, so a page that looks calm
// always means measured.
func configurationVerdictTone(verdict settingpolicy.Verdict) string {
	switch verdict {
	case settingpolicy.VerdictApplied:
		return "green"
	case settingpolicy.VerdictPending:
		return "blue"
	case settingpolicy.VerdictMismatch:
		return "red"
	default:
		return "grey"
	}
}

// nextConfigurationPolicyID prefills the publish form with the policy an
// operator is most likely editing: the one already carrying machines.
func nextConfigurationPolicyID(policies []store.SettingPolicySummary) string {
	best := ""
	var reach int64 = -1
	for _, policy := range policies {
		if policy.Assignments > reach {
			best, reach = policy.PolicyID, policy.Assignments
		}
	}
	return best
}

func (s *Server) previewSettingPolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	policyID := strings.TrimSpace(r.FormValue("policy_id"))
	checkin, checkinErr := strconv.Atoi(r.FormValue("checkin_interval_seconds"))
	observation, observationErr := strconv.Atoi(r.FormValue("observation_interval_seconds"))
	if checkinErr != nil || observationErr != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, policyID, configurationBack, localized("flows.configuration.policy_preview_failed"), localized("flows.configuration.refusal.intervals"))
		return
	}
	reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
	if reasonErr != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, policyID, configurationBack, localized("flows.configuration.policy_preview_failed"), localized("flows.refusal.reason_bounded"))
		return
	}
	preview, err := s.operator.PreviewSettingPolicy(operator.SettingPolicyPreviewRequest{
		PolicyID: policyID, Settings: settingpolicy.Settings{
			SchemaVersion: settingpolicy.SchemaVersion, CheckinIntervalSeconds: checkin,
			ObservationIntervalSeconds: observation,
		},
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "setting policy preview", policyID, configurationBack, localized("flows.configuration.policy_preview_failed"))
		return
	}
	key, err := operator.NewIdempotencyKey("web-setting-policy")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, policyID, configurationBack, localized("flows.configuration.policy_preview_failed"), localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "configuration_policy_review.html", page{
		ReturnTo:  configurationBack,
		TitleText: localized("configuration.policy_review.title"), Nav: "machines-configuration",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		SettingPolicyReview: &settingPolicyReviewPage{
			Preview: preview, Reason: reason, IdempotencyKey: key,
		},
	})
}

func (s *Server) publishSettingPolicy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	policyID := strings.TrimSpace(r.FormValue("policy_id"))
	checkin, checkinErr := strconv.Atoi(r.FormValue("checkin_interval_seconds"))
	observation, observationErr := strconv.Atoi(r.FormValue("observation_interval_seconds"))
	expected, revisionErr := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64)
	if checkinErr != nil || observationErr != nil || revisionErr != nil || expected < 0 {
		s.renderRefusal(w, r, http.StatusBadRequest, policyID, configurationBack, localized("flows.configuration.policy_failed"), localized("flows.configuration.refusal.intervals_revision"))
		return
	}
	result, err := s.operator.PublishSettingPolicy(operator.SettingPolicyPublishRequest{
		PolicyID: policyID, Settings: settingpolicy.Settings{
			SchemaVersion: settingpolicy.SchemaVersion, CheckinIntervalSeconds: checkin,
			ObservationIntervalSeconds: observation,
		},
		ExpectedRevision: &expected, PreviewDigest: r.FormValue("preview_digest"),
		ConfirmPolicyID: r.FormValue("confirm_policy_id"), Reason: r.FormValue("reason"),
		IdempotencyKey: r.FormValue("idempotency_key"),
		Actor:          operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "setting policy publish", policyID, configurationBack, localized("flows.configuration.policy_failed"))
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, configurationBack, http.StatusSeeOther)
}

func (s *Server) previewSettingAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeID := strings.TrimSpace(r.FormValue("scope_id"))
	revision, revisionErr := strconv.ParseInt(r.FormValue("policy_revision"), 10, 64)
	if revisionErr != nil || revision <= 0 {
		s.renderRefusal(w, r, http.StatusBadRequest, scopeID, configurationBack, localized("flows.assignment.preview_failed"), localized("action.refusal.incomplete"))
		return
	}
	reason, reasonErr := boundedtext.Reason(r.FormValue("reason"))
	if reasonErr != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, scopeID, configurationBack, localized("flows.assignment.preview_failed"), localized("flows.refusal.reason_bounded"))
		return
	}
	scope, deviceName := settingpolicy.Scope(r.FormValue("scope")), ""
	if scope == settingpolicy.ScopeMachine {
		var ok bool
		if scopeID, deviceName, ok = s.assignmentMachineID(w, r, scopeID, configurationBack); !ok {
			return
		}
	}
	preview, err := s.operator.PreviewSettingAssignment(operator.SettingAssignmentPreviewRequest{
		Scope: scope, ScopeID: scopeID,
		PolicyID: strings.TrimSpace(r.FormValue("policy_id")), Revision: revision,
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "setting assignment preview", scopeID, configurationBack, localized("flows.assignment.preview_failed"))
		return
	}
	key, err := operator.NewIdempotencyKey("web-setting-assign")
	if err != nil {
		s.renderRefusal(w, r, http.StatusInternalServerError, scopeID, configurationBack, localized("flows.assignment.preview_failed"), localized("flows.refusal.request_key"))
		return
	}
	s.render(w, r, "configuration_assignment_review.html", page{
		ReturnTo:  configurationBack,
		TitleText: localized("configuration.assignment_review.title"), Nav: "machines-configuration",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		SettingAssignmentReview: &settingAssignmentReviewPage{
			Preview: preview, Reason: reason, IdempotencyKey: key,
			ScopeLabel: configurationScopeText(preview.Scope), DeviceName: deviceName,
		},
	})
}

func (s *Server) applySettingAssignment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeID := strings.TrimSpace(r.FormValue("scope_id"))
	revision, revisionErr := strconv.ParseInt(r.FormValue("policy_revision"), 10, 64)
	if revisionErr != nil || revision <= 0 {
		s.renderRefusal(w, r, http.StatusBadRequest, scopeID, configurationBack, localized("flows.configuration.assignment_failed"), localized("action.refusal.incomplete"))
		return
	}
	result, err := s.operator.AssignSettingPolicy(operator.SettingAssignmentRequest{
		Scope: settingpolicy.Scope(r.FormValue("scope")), ScopeID: scopeID,
		PolicyID: strings.TrimSpace(r.FormValue("policy_id")), Revision: revision,
		PreviewDigest: r.FormValue("preview_digest"), ConfirmScopeID: r.FormValue("confirm_scope_id"),
		Reason: r.FormValue("reason"), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.renderOperatorRefusal(w, r, err, "setting assignment", scopeID, configurationBack, localized("flows.configuration.assignment_failed"))
		return
	}
	if result.Replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	http.Redirect(w, r, configurationBack, http.StatusSeeOther)
}
