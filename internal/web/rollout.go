package web

import (
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/rollout"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// deploymentLedgerRow is deliberately based on the safe operator DTO. The
// Updates page still has a private Store-backed planning row below, but the
// public deployment ledger never receives Spec or CreatedBy in its view model.
type deploymentLedgerRow struct {
	Summary   operator.DeploymentSummary
	Version   string
	JobCounts []deploymentJobCount
}

type deploymentJobCount struct {
	State deploy.JobState
	Count int
	Href  string
}

type deploymentsPage struct {
	Rows      []deploymentLedgerRow
	View      string
	NavItem   string
	Heading   localizedText
	Empty     localizedText
	Total     int
	IsNew     bool
	Artifacts []deploymentArtifactOption
}

type deploymentActionEligibility struct {
	Eligible bool
	Reason   deploymentActionReason
}

type deploymentPage struct {
	Summary          operator.DeploymentSummary
	PreviousRelease  *operator.DeploymentPreviousRelease
	Version          string
	Status           localizedText
	JobCounts        []deploymentJobCount
	JobsURL          string
	RestartCount     int
	TerminalStuck    []deploymentTargetRow
	SilentStuck      []deploymentTargetRow
	Included         []deploymentTargetRow
	Excluded         []deploymentExcluded
	ShowCanarySilent bool
	CanarySilent     []deploymentSilentFailure
	Independent      deploymentIndependentSummary
	Continue         deploymentActionEligibility
	SkipFailedBatch  deploymentActionEligibility
	Pause            deploymentActionEligibility
	// OperatorPause is set when a person paused the deployment; Continue then
	// reads as Resume and the page shows their reason.
	OperatorPause *deploymentOperatorPause
	// RingPause is set when the deployment stopped because a person paused
	// its update ring; the page names the ring and the ring's reason.
	RingPause *deploymentRingPause
	// Expedite is set when this Stable deployment skipped the wait after its
	// canary: who allowed it, why, and what was skipped.
	Expedite     *deploymentExpedite
	Retry        deploymentActionEligibility
	Abandon      deploymentActionEligibility
	Rollout      rollout.CanaryAssessment
	CanaryReason localizedText
}

// deploymentExpedite is a Stable deployment's skip of the business-day wait
// after its canary, with its times already in the Hub's local time.
// InheritedFrom names the earlier attempt a retry carried the skip over from.
type deploymentExpedite struct {
	CanaryDeploymentID string
	Reason             string
	ApprovedBy         string
	ApprovedAt         string
	SkippedDays        int
	SkippedUntil       string
	InheritedFrom      string
}

// deploymentOperatorPause is a person's pause of a deployment: the batch it
// stopped after, when, and the reason they gave.
type deploymentOperatorPause struct {
	AfterBatch int
	PausedAt   string
	Reason     string
}

// deploymentRingPause is a stop at a batch boundary because the deployment's
// update ring was paused: which ring, the batch it stopped after, when, and
// the reason the ring was paused with.
type deploymentRingPause struct {
	Ring       string
	LabelID    string
	AfterBatch int
	PausedAt   string
	Reason     string
}

// deploymentSilentFailure is one canary silent failure row. Reason is the
// judge's or the Store's sentence, shown in the page's language.
type deploymentSilentFailure struct {
	DisplayName string
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	Reason      judgeText
}

// deploymentIndependentSummary is the deployment's own cross-domain line. It
// counts targets, never claims the deployment itself was verified, and keeps
// the verdicts in contract order so two deployments read the same way.
type deploymentIndependentSummary struct {
	OpenedTargets int
	PassedTargets int
	LiveProducers int
	Verdicts      []deploymentIndependentVerdictRow
}

type deploymentIndependentVerdictRow struct {
	Verdict string
	Targets int
}

type deploymentExcluded struct {
	Target deploymentTargetRow
	Reason localizedText
}

type deploymentTargetRow struct {
	MachineID, DisplayName, JobID, ExcludedReason string
	JobState                                      deploy.JobState
	BatchNo                                       int
	TerminalAt                                    *time.Time
	// Independent is empty exactly when the target has no job. An opened job
	// that nobody verified carries the absent verdict instead, because the
	// ledger was read for it and the answer was nothing.
	Independent     string
	IndependentRows int
	IndependentLive int
}

type deploymentArtifactOption struct {
	Version, SHA256, EnginesNode string
	SizeBytes                    int64
}

func (s *Server) deployments(w http.ResponseWriter, r *http.Request) {
	list, err := parseDeploymentsPageRequest(r)
	if err != nil {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, queryFilterText("link.views.deployments"))
		return
	}
	now := time.Now().UTC()
	if list.IsNew {
		entries, readErr := artifact.ScanCatalog(s.artifactsDir)
		if readErr != nil {
			s.fail(w, r, "讀取 Hub 產出物目錄失敗", readErr)
			return
		}
		for _, entry := range entries {
			// The creation picker is metadata-only, but it must still require a
			// trustworthy sidecar plus a present regular tarball whose size matches.
			// One malformed neighbor remains catalog evidence and cannot blank the
			// deployable choices for every other artifact.
			if entry.Status != artifact.CatalogAvailableUnverified || entry.Record == nil ||
				entry.Record.Name != "openclaw" {
				continue
			}
			record := *entry.Record
			list.Artifacts = append(list.Artifacts, deploymentArtifactOption{
				Version: record.Version, SHA256: record.SHA256, EnginesNode: record.EnginesNode, SizeBytes: record.Size,
			})
		}
		s.render(w, r, "deployments.html", page{
			Title: "新增部署", TitleText: localized("deployments.new.heading"), Nav: "deployments",
			Now: now.Local().Format("2006-01-02 15:04"), DeploymentList: &list,
		})
		return
	}
	items, total, err := s.operatorDeployments(now)
	if err != nil {
		s.fail(w, r, "讀取部署帳本失敗", err)
		return
	}
	// ⚠ 擋的是一張舊 finished 把仍在跑或暫停的部署推到第一屏下面。
	sort.SliceStable(items, func(i, j int) bool {
		if (items[i].State == store.DeploymentFinished) != (items[j].State == store.DeploymentFinished) {
			return items[i].State != store.DeploymentFinished
		}
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	list.Total = total
	rows := make([]deploymentLedgerRow, 0, len(items))
	for _, item := range items {
		if !deploymentSummaryMatchesListView(item, list.View) {
			continue
		}
		rows = append(rows, deploymentLedgerRow{
			Summary: item, Version: deploymentMaterialVersion(item.Material),
			JobCounts: deploymentSafeJobCounts(item.DeploymentID, item.JobStateCounts),
		})
	}
	list.Rows = rows
	s.render(w, r, "deployments.html", page{
		Title: "部署", TitleText: localized("deployments.title"), Nav: "deployments",
		Now: now.Local().Format("2006-01-02 15:04"), DeploymentList: &list,
	})
}

func (s *Server) operatorDeployments(now time.Time) ([]operator.DeploymentSummary, int, error) {
	request := operator.DeploymentListRequest{Limit: operator.MaxDeploymentReadLimit}
	items := []operator.DeploymentSummary{}
	total := 0
	for {
		result, err := s.operator.ListDeployments(request, now)
		if err != nil {
			return nil, 0, err
		}
		if total == 0 {
			total = result.Total
		}
		items = append(items, result.Items...)
		if result.NextCursor == nil {
			return items, total, nil
		}
		request.Cursor = *result.NextCursor
	}
}

// errPageQuery is a page link whose query the page does not take. Handlers
// answer it with the gaps.link_invalid message.
var errPageQuery = errors.New("page query is not valid")

func parseDeploymentsPageRequest(r *http.Request) (deploymentsPage, error) {
	if r == nil || r.URL == nil {
		return deploymentsPage{}, errPageQuery
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return deploymentsPage{}, errPageQuery
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return deploymentsPage{}, errPageQuery
	}
	for key := range values {
		if key != "view" && key != "section" {
			return deploymentsPage{}, errPageQuery
		}
	}
	if section, present := values["section"]; present {
		if len(section) != 1 || (section[0] != "deployment-ledger" && section[0] != "deployment-new") {
			return deploymentsPage{}, errPageQuery
		}
	}
	view := "all"
	if raw, present := values["view"]; present {
		if len(raw) != 1 || raw[0] == "" || raw[0] != strings.TrimSpace(raw[0]) {
			return deploymentsPage{}, errPageQuery
		}
		view = raw[0]
	}
	listView, ok := deploymentListViews[view]
	if !ok {
		return deploymentsPage{}, errPageQuery
	}
	return deploymentsPage{
		View: view, NavItem: listView.navItem, IsNew: view == "new",
		Heading: localized(listView.heading), Empty: localized(listView.empty),
	}, nil
}

// deploymentListViews names each ledger view's rail item and the
// catalog heading and empty sentence of its table. The new view shows the
// settings form instead of a table, so it has no empty sentence.
var deploymentListViews = map[string]struct{ navItem, heading, empty string }{
	"all":      {"nav.all", "deployments.view.all.heading", "deployments.view.all.empty"},
	"active":   {"nav.active", "deployments.view.active.heading", "deployments.view.active.empty"},
	"stuck":    {"nav.paused_stuck", "deployments.view.stuck.heading", "deployments.view.stuck.empty"},
	"finished": {"nav.finished", "deployments.view.finished.heading", "deployments.view.finished.empty"},
	"new":      {"nav.new_deployment", "deployments.new.heading", ""},
}

func deploymentSummaryMatchesListView(item operator.DeploymentSummary, selected string) bool {
	switch selected {
	case "active":
		return item.State != store.DeploymentFinished
	case "stuck":
		return item.State == store.DeploymentPaused || item.Stuck > 0
	case "finished":
		return item.State == store.DeploymentFinished
	default:
		return true
	}
}

func (s *Server) deployment(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	detail, err := s.operator.DeploymentDetail(r.PathValue("id"), now)
	if err != nil {
		if errors.Is(err, store.ErrDeploymentNotFound) {
			s.renderRefusal(w, r, http.StatusNotFound, "", "/deployments", localized("deployment.refusal.not_found"))
			return
		}
		s.fail(w, r, "讀取部署失敗", err)
		return
	}
	events, err := s.store.HubEventsBetween(detail.Item.CreatedAt, now)
	if err != nil {
		s.fail(w, r, "讀取部署期間的 Hub 日誌失敗", err)
		return
	}
	dp := &deploymentPage{
		Summary: detail.Item, PreviousRelease: detail.PreviousRelease, Version: deploymentMaterialVersion(detail.Item.Material),
		Status:    deploymentStatus(detail.Item),
		JobCounts: deploymentSafeJobCounts(detail.Item.DeploymentID, detail.Item.JobStateCounts),
		JobsURL:   deploymentJobsURL(detail.Item.DeploymentID), RestartCount: hubRestartCount(events),
	}
	if detail.Item.Channel == "canary" && detail.Item.State == store.DeploymentFinished && detail.Item.FinishedAt != nil {
		dp.ShowCanarySilent = true
		failures, err := s.deploymentCanarySilentFailures(detail, now)
		if err != nil {
			s.fail(w, r, "讀取 canary 已完成之後的沉默失敗證據失敗", err)
			return
		}
		for _, failure := range failures {
			dp.CanarySilent = append(dp.CanarySilent, deploymentSilentFailure{
				DisplayName: failure.DisplayName, FirstSeenAt: failure.FirstSeenAt, LastSeenAt: failure.LastSeenAt,
				Reason: judgeText{failure.Reason, localized(silentFailureReasonID(failure.Reason))},
			})
		}
	}
	for _, target := range detail.Targets {
		row := deploymentTargetFromSafe(target)
		if target.StuckKind != nil {
			switch *target.StuckKind {
			case "terminal_failure":
				dp.TerminalStuck = append(dp.TerminalStuck, row)
			case "no_event":
				dp.SilentStuck = append(dp.SilentStuck, row)
			}
		}
		if target.ExcludedReason == nil {
			dp.Included = append(dp.Included, row)
		} else {
			dp.Excluded = append(dp.Excluded, deploymentExcluded{Target: row, Reason: exclusionReason(*target.ExcludedReason)})
		}
	}
	dp.Independent = deploymentIndependentFromSafe(detail.Independent)
	dp.Rollout = canaryAssessment(detail)
	dp.CanaryReason = canaryReasonText(dp.Rollout, detail.Item.PauseAfterCanary)
	dp.Continue = deploymentActionView("continue", detail.Actions.Continue)
	dp.SkipFailedBatch = deploymentActionView("skip_failed_batch", detail.Actions.SkipFailedBatch)
	dp.Pause = deploymentActionView("pause", detail.Actions.Pause)
	if pause := detail.Item.BoundaryPause; pause != nil && pause.Kind == store.DeploymentPauseOperator && pause.Reason != nil {
		dp.OperatorPause = &deploymentOperatorPause{
			AfterBatch: pause.OpenedBatch, Reason: *pause.Reason,
			PausedAt: pause.PausedAt.Local().Format("2006-01-02 15:04"),
		}
	}
	if pause := detail.Item.BoundaryPause; pause != nil && pause.Kind == store.DeploymentPauseRing && pause.Reason != nil {
		dp.RingPause = &deploymentRingPause{
			Ring: detail.Item.Channel, LabelID: updateRingLabelID(detail.Item.Channel),
			AfterBatch: pause.OpenedBatch, Reason: *pause.Reason,
			PausedAt: pause.PausedAt.Local().Format("2006-01-02 15:04"),
		}
	}
	if expedite := detail.Expedite; expedite != nil {
		dp.Expedite = &deploymentExpedite{
			CanaryDeploymentID: expedite.CanaryDeploymentID, Reason: expedite.Reason,
			ApprovedBy: expedite.ApprovedBy, ApprovedAt: expedite.ApprovedAt.Local().Format("2006-01-02 15:04"),
			SkippedDays: expedite.SkippedBusinessDays, SkippedUntil: expedite.SkippedUntil.Local().Format("2006-01-02 15:04"),
		}
		if expedite.InheritedFrom != nil {
			dp.Expedite.InheritedFrom = *expedite.InheritedFrom
		}
	}
	dp.Retry = deploymentActionView("retry", detail.Actions.Retry)
	dp.Abandon = deploymentActionView("abandon", detail.Actions.Abandon)
	s.render(w, r, "deployment.html", page{
		Title:     "部署 " + short(detail.Item.DeploymentID, 8),
		TitleText: localized("deployment.label", short(detail.Item.DeploymentID, 8)), Nav: "deployments-detail",
		Now: now.Local().Format("2006-01-02 15:04"), Deployment: dp,
	})
}

func canaryAssessment(detail operator.DeploymentDetailResult) rollout.CanaryAssessment {
	in := rollout.CanaryInput{
		State: detail.Item.State, OpenedBatch: detail.Item.OpenedBatch,
		TotalBatches: detail.Item.TotalBatches, BatchSize: detail.Item.BatchSize,
		PauseAfterCanary: detail.Item.PauseAfterCanary,
	}
	for _, target := range detail.Targets {
		machine := rollout.CanaryMachine{
			MachineID: target.MachineID, DisplayName: target.DisplayName, BatchNo: target.BatchNo,
			Excluded: target.ExcludedReason != nil,
			Opened:   target.JobID != nil && *target.JobID != "",
		}
		if target.JobState != nil {
			machine.JobState = *target.JobState
		}
		if target.Independent != nil {
			machine.IndependentVerdict = target.Independent.Verdict
		}
		in.Targets = append(in.Targets, machine)
	}
	return rollout.AssessCanary(in)
}

func deploymentTargetFromSafe(target operator.DeploymentTargetSummary) deploymentTargetRow {
	row := deploymentTargetRow{MachineID: target.MachineID, DisplayName: target.DisplayName, BatchNo: target.BatchNo}
	if target.JobID != nil {
		row.JobID = *target.JobID
	}
	if target.JobState != nil {
		row.JobState = *target.JobState
	}
	if target.ExcludedReason != nil {
		row.ExcludedReason = *target.ExcludedReason
	}
	row.TerminalAt = target.TerminalAt
	if target.Independent != nil {
		row.Independent = target.Independent.Verdict
		row.IndependentRows = target.Independent.Rows
		row.IndependentLive = target.Independent.LiveProducers
	}
	return row
}

func deploymentIndependentFromSafe(summary operator.DeploymentIndependentSummary) deploymentIndependentSummary {
	view := deploymentIndependentSummary{
		OpenedTargets: summary.OpenedTargets, PassedTargets: summary.PassedTargets,
		LiveProducers: summary.LiveProducers,
		Verdicts:      make([]deploymentIndependentVerdictRow, 0, len(summary.Verdicts)),
	}
	// Only verdicts some target actually reached are shown. A row of six zeroes
	// is noise on a page whose question is "which targets did a second producer
	// speak for"; the JSON keeps every verdict for clients that compare shapes.
	for _, count := range summary.Verdicts {
		if count.Targets == 0 {
			continue
		}
		view.Verdicts = append(view.Verdicts,
			deploymentIndependentVerdictRow{Verdict: count.Verdict, Targets: count.Targets})
	}
	return view
}

// deploymentMaterialVersion is the recorded OpenClaw version, or "" when the
// ledger has none; the page says unknown in its own language.
func deploymentMaterialVersion(material operator.DeploymentMaterialSummary) string {
	if material.Status == operator.DeploymentMaterialRecorded && material.Version != nil {
		return *material.Version
	}
	return ""
}

func deploymentSafeJobCounts(deploymentID string, counts []operator.JobStateCount) []deploymentJobCount {
	byState := make(map[deploy.JobState]int, len(counts))
	for _, count := range counts {
		byState[count.State] = count.Count
	}
	return deploymentJobCounts(deploymentID, byState)
}

func deploymentActionView(action string, eligibility operator.DeploymentActionEligibility) deploymentActionEligibility {
	return deploymentActionEligibility{
		Eligible: eligibility.Eligible,
		Reason:   deploymentActionReason{action: action, eligibility: eligibility},
	}
}

// deploymentActionReason is operator.DeploymentActionImpact in the page's
// language: what confirming the action does, or why it cannot run. The zero
// value, like an unknown action, renders nothing.
type deploymentActionReason struct {
	action      string
	eligibility operator.DeploymentActionEligibility
}

func (r deploymentActionReason) render(locale navigationLocale) (string, error) {
	e := r.eligibility
	switch r.action {
	case "continue", "retry", "abandon", "skip_failed_batch", "pause":
	default:
		return "", nil
	}
	if e.Eligible {
		switch r.action {
		case "continue":
			if e.Outcome == "finish" {
				return locale.text("deployment.impact.finish")
			}
			return locale.text("deployment.impact.continue", e.AffectedTargets)
		case "skip_failed_batch":
			return locale.text("deployment.impact.skip_failed_batch", e.AffectedTargets)
		case "retry":
			return locale.text("deployment.impact.retry", e.AffectedTargets)
		case "abandon":
			return locale.text("deployment.impact.abandon", e.AffectedTargets)
		case "pause":
			return locale.text("deployment.impact.pause", e.AffectedTargets)
		}
	}
	return deploymentBlockerList(e.Blockers).render(locale)
}

// deploymentBlockerIDs names the catalog label of each blocker token that
// operator.DeploymentBlockerLabel words; tokens that share a sentence there
// share a label here.
var deploymentBlockerIDs = map[string]string{
	"deployment_not_paused":               "deployment.blocker.state",
	"deployment_not_running":              "deployment.blocker.not_running",
	"deployment_not_retryable":            "deployment.blocker.state",
	"nonterminal_jobs":                    "deployment.blocker.nonterminal_jobs",
	"no_terminal_failure_targets":         "deployment.blocker.no_terminal_failure_targets",
	"stable_promotion_locked":             "deployment.blocker.stable_promotion_locked",
	"invalid_material":                    "deployment.blocker.material",
	"material_unavailable":                "deployment.blocker.material",
	"material_identity_changed":           "deployment.blocker.material",
	"active_resource_deployment":          "deployment.blocker.active_resource_deployment",
	"no_opened_batch":                     "deployment.blocker.no_opened_batch",
	"next_batch_empty":                    "deployment.blocker.no_targets",
	"no_included_targets":                 "deployment.blocker.no_targets",
	"target_snapshot_changed":             "deployment.blocker.target_snapshot_changed",
	"control_revision_exhausted":          "deployment.blocker.control_revision_exhausted",
	"failed_batch_requires_explicit_skip": "deployment.blocker.failed_batch_requires_explicit_skip",
	"opened_batch_not_failed":             "deployment.blocker.opened_batch_not_failed",
	"artifact_not_available":              "maintenance.updates.blocker.artifact_not_available",
	"ring_paused":                         "deployment.blocker.ring_paused",
	"stable_wait_over":                    "deployment.blocker.stable_wait_over",
}

// deploymentBlocker is a blocker token's label. A token the catalog does not
// know is named as it is, so a new blocker still reads as a blocker.
func deploymentBlocker(token string) localizedText {
	if id, ok := deploymentBlockerIDs[token]; ok {
		return localized(id)
	}
	return localized("deployment.blocker.unknown", token)
}

// deploymentBlockerList is blocker tokens as one text: their labels joined
// the way operator.DeploymentActionImpact joins them.
type deploymentBlockerList []string

func (l deploymentBlockerList) render(locale navigationLocale) (string, error) {
	separator, err := locale.text("deployment.blocker.separator")
	if err != nil {
		return "", err
	}
	words := make([]string, len(l))
	for i, token := range l {
		if words[i], err = deploymentBlocker(token).render(locale); err != nil {
			return "", err
		}
	}
	return strings.Join(words, separator), nil
}

// deploymentBlockers is the template's list of blocker tokens, as one text.
func deploymentBlockers(tokens []string) deploymentBlockerList {
	return deploymentBlockerList(tokens)
}

// promotionNextStepIDs names the catalog wording of each promotion next step.
// A step the catalog does not know reads as the general canary rerun.
var promotionNextStepIDs = map[string]string{
	operator.PromotionNextStepNone:                       "deployment.next.none",
	operator.PromotionNextStepAssignVerifier:             "deployment.next.assign_verifier",
	operator.PromotionNextStepWaitForVerifier:            "deployment.next.wait_for_verifier",
	operator.PromotionNextStepRerunVerifier:              "deployment.next.rerun_verifier",
	operator.PromotionNextStepAssignActiveVerifier:       "deployment.next.assign_active_verifier",
	operator.PromotionNextStepReassignVerifier:           "deployment.next.reassign_verifier",
	operator.PromotionNextStepUpgradeAndReassignVerifier: "deployment.next.upgrade_and_reassign_verifier",
	operator.PromotionNextStepRepairAndRerunCanary:       "deployment.next.repair_and_rerun_canary",
	operator.PromotionNextStepRerunCanary:                "deployment.next.rerun_canary",
}

func promotionNextStepID(step string) string {
	if id, ok := promotionNextStepIDs[step]; ok {
		return id
	}
	return "deployment.next.rerun_canary"
}

// deploymentRollback is rollout.RollbackSentences in the page's language.
var deploymentRollback = []localizedText{
	localized("deployment.rollback.previous"),
	localized("deployment.rollback.abandon"),
	localized("deployment.rollback.outcomes"),
	localized("deployment.rollback.hold"),
	localized("deployment.rollback.promotion"),
	localized("deployment.rollback.succeeded"),
}

// canaryReasonText is the Reason rollout.AssessCanary wrote for a, in the
// page's language. The English catalog text is the rollout sentence itself.
func canaryReasonText(a rollout.CanaryAssessment, pauseAfterCanary bool) localizedText {
	switch a.Phase {
	case rollout.CanaryNoTargets:
		return localized("deployment.canary.reason.no_targets")
	case rollout.CanaryNotSingular:
		return localized("deployment.canary.reason.not_singular", a.FirstBatchMachines)
	case rollout.CanaryStopped:
		switch deploy.JobState(a.CanaryJobState) {
		case deploy.Failed:
			return localized("deployment.canary.reason.failed")
		case deploy.ManualIntervention:
			return localized("deployment.canary.reason.manual_intervention")
		case deploy.Rejected:
			return localized("deployment.canary.reason.rejected")
		case deploy.LeaseExpired:
			return localized("deployment.canary.reason.lease_expired")
		}
		return localized("deployment.canary.reason.stopped", jobStateText(deploy.JobState(a.CanaryJobState)))
	case rollout.CanaryPending:
		if a.CanaryJobState == "" {
			return localized("deployment.canary.reason.not_open")
		}
		return localized("deployment.canary.reason.pending", jobStateText(deploy.JobState(a.CanaryJobState)))
	case rollout.CanaryExpandStopped:
		return localized("deployment.canary.reason.expand_stopped")
	case rollout.CanaryReadyToExpand:
		switch a.DeploymentState {
		case "running":
			if pauseAfterCanary {
				return localized("deployment.canary.reason.ready_hold")
			}
			return localized("deployment.canary.reason.ready_driver")
		case "paused":
			return localized("deployment.canary.reason.ready_paused")
		}
		return localized("deployment.canary.reason.ready")
	case rollout.CanaryExpanding:
		return localized("deployment.canary.reason.expanding")
	}
	return localized("deployment.canary.reason.finished")
}

// silentFailureReasonID names the short label that stands in for a canary
// silent failure's reason when the page cannot show it in its language.
func silentFailureReasonID(reason string) string {
	if reason == store.UnreachableSilentFailure {
		return "deployment.canary_silent.unreachable"
	}
	for _, failure := range openClawFailureIDs {
		if strings.HasPrefix(reason, failure.reason) {
			return failure.id
		}
	}
	return shortJudgeReason(reason, "attention.workload")
}

// openClawFailureIDs words the OpenClaw failures the Store measured; a reason
// starts with the Store's sentence and may add the agent's own detail.
var openClawFailureIDs = []struct{ reason, id string }{
	{store.OpenClawFailureInstallMissing, "store.openclaw.install_missing"},
	{store.OpenClawFailureUnitMissing, "store.openclaw.unit_missing"},
	{store.OpenClawFailureNoMainPID, "store.openclaw.no_main_pid"},
	{store.OpenClawFailureVersionMismatch, "store.openclaw.version_mismatch"},
	{store.OpenClawFailureDatabaseMissing, "store.openclaw.database_missing"},
	{store.OpenClawFailureNeverRan, "store.openclaw.never_ran"},
}

func deploymentJobsURL(deploymentID string) string {
	query := make(url.Values)
	query.Set("deployment_id", deploymentID)
	return "/jobs?" + query.Encode()
}

func deploymentJobCounts(deploymentID string, counts map[deploy.JobState]int) []deploymentJobCount {
	rows := make([]deploymentJobCount, 0, len(deploy.AllJobStates))
	for _, state := range []deploy.JobState{
		deploy.Succeeded, deploy.Failed, deploy.ManualIntervention, deploy.Rejected,
		deploy.LeaseExpired, deploy.Running, deploy.Verifying, deploy.Claimed, deploy.NotStarted,
	} {
		if counts[state] == 0 {
			continue
		}
		query := make(url.Values)
		query.Set("deployment_id", deploymentID)
		query.Set("state", string(state))
		rows = append(rows, deploymentJobCount{State: state, Count: counts[state], Href: "/jobs?" + query.Encode()})
	}
	return rows
}

// deploymentCanarySilentFailures 讓最新一張 retry 的詳細頁和 promote gate 看同一組
// ancestry targets；舊 deployment 則仍只陳述自己當時的 snapshot，不能借用後來的結果。
func (s *Server) deploymentCanarySilentFailures(detail operator.DeploymentDetailResult, now time.Time) ([]rollout.SilentFailure, error) {
	item := detail.Item
	if item.Material.Status == operator.DeploymentMaterialRecorded && item.Material.Version != nil &&
		item.Material.ArtifactDigest != nil {
		facts, err := s.store.PromoteFacts(*item.Material.Version,
			strings.TrimPrefix(*item.Material.ArtifactDigest, "sha256:"), now)
		if err != nil {
			return nil, err
		}
		if facts.Canary != nil && facts.Canary.DeploymentID == item.DeploymentID {
			return facts.Silent, nil
		}
	}
	ids := make([]string, 0, len(detail.Targets))
	for _, target := range detail.Targets {
		ids = append(ids, target.MachineID)
	}
	return s.store.CanarySilentFailuresSince(ids, *item.FinishedAt, now)
}

func deploymentStatus(item operator.DeploymentSummary) localizedText {
	switch item.State {
	case store.DeploymentPaused:
		if pause := item.BoundaryPause; pause != nil {
			// A person's pause is not the safety gate's: say who stopped it.
			switch pause.Kind {
			case store.DeploymentPauseOperator:
				return localized("deployment.status.operator_paused", pause.OpenedBatch)
			case store.DeploymentPauseRing:
				return localized("deployment.status.ring_paused", pause.OpenedBatch, localized(updateRingLabelID(item.Channel)))
			}
			return localized("deployment.status.boundary", pause.OpenedBatch, pause.Kind)
		}
		return localized("deployment.status.failed_batch", item.OpenedBatch)
	case store.DeploymentFinished:
		if item.Stuck > 0 {
			return localized("deployment.status.finished_stuck", item.Stuck)
		}
		return localized("deployment.status.finished")
	default:
		return localized("deployment.status.running", item.OpenedBatch, item.TotalBatches)
	}
}

func exclusionReason(reason string) localizedText {
	switch reason {
	case "conflict":
		return localized("deployment.exclusion.conflict")
	case "missing_package":
		return localized("deployment.exclusion.missing_package")
	case "unknown_node":
		return localized("deployment.exclusion.unknown_node")
	case "noncompliant":
		return localized("deployment.exclusion.noncompliant")
	default:
		return localized("deployment.exclusion.unknown", reason)
	}
}

func hubRestartCount(events []store.HubEvent) int {
	n := 0
	for _, event := range events {
		// ⚠ 只看列舉 kind；detail 是自由文字，掃它會把「started 不算」也算進來。
		if event.Kind == store.HubStarted {
			n++
		}
	}
	return n
}

type deploymentHeadlineRow struct {
	DeploymentID string
	Text         localizedText
	Stuck        bool
	Unknown      bool
}

// deploymentHeadlineRows 產生 SPEC §8.2 的第四句，一張進行中的部署一行；
// 卡住的部署先講。
func (names deviceNames) deploymentHeadlineRows(views []store.DeploymentView) []deploymentHeadlineRow {
	active := make([]store.DeploymentView, 0, len(views))
	for _, view := range views {
		if view.State != store.DeploymentFinished {
			active = append(active, view)
		}
	}
	if len(active) == 0 {
		return []deploymentHeadlineRow{{Text: localized("dashboard.deployments.none")}}
	}
	sort.SliceStable(active, func(i, j int) bool {
		iStuck := active[i].State == store.DeploymentPaused || active[i].Stuck > 0
		jStuck := active[j].State == store.DeploymentPaused || active[j].Stuck > 0
		if iStuck != jStuck {
			return iStuck
		}
		return active[i].CreatedAt.After(active[j].CreatedAt)
	})
	rows := make([]deploymentHeadlineRow, 0, len(active))
	for _, view := range active {
		id := short(view.DeploymentID, 8)
		isStuck := view.State == store.DeploymentPaused || view.Stuck > 0
		if !isStuck {
			rows = append(rows, deploymentHeadlineRow{DeploymentID: view.DeploymentID,
				Text: localized("dashboard.deployments.running", view.Channel, id, jobCountsText(view.Counts))})
			continue
		}
		if view.BoundaryPause != nil {
			rows = append(rows, deploymentHeadlineRow{DeploymentID: view.DeploymentID, Stuck: true,
				Text: localized("dashboard.deployments.boundary", view.Channel, id, view.BoundaryPause.OpenedBatch,
					boundaryReasonText(view.BoundaryPause.Kind, view.BoundaryPause.Reason))})
			continue
		}
		var machines localizedList
		for _, target := range view.Targets {
			if target.StuckKind == "" {
				continue
			}
			if len(machines) == 3 {
				break
			}
			name := names.mention(target.DisplayName, target.MachineID)
			if target.StuckKind == "no_event" {
				machines = append(machines, localized("dashboard.deployments.no_event", name, target.JobState))
			} else {
				machines = append(machines, localized("dashboard.deployments.terminal", name, localized(terminalOutcomeID(target.JobState)), target.JobState))
			}
		}
		if more := view.Stuck - len(machines); more > 0 {
			machines = append(machines, localized("dashboard.deployments.more", more))
		}
		if len(machines) == 0 {
			machines = append(machines, localized("dashboard.deployments.no_stuck_targets"))
		}
		rows = append(rows, deploymentHeadlineRow{DeploymentID: view.DeploymentID, Stuck: true,
			Text: localized("dashboard.deployments.stuck", view.Channel, id, machines)})
	}
	return rows
}

// terminalOutcomeID names a terminal job state that did not succeed, so
// failed, rejected, expired and manual jobs never share one sentence.
func terminalOutcomeID(s deploy.JobState) string {
	switch s {
	case deploy.Failed:
		return "dashboard.deployments.outcome.failed"
	case deploy.Rejected:
		return "dashboard.deployments.outcome.rejected"
	case deploy.LeaseExpired:
		return "dashboard.deployments.outcome.lease_expired"
	case deploy.ManualIntervention:
		return "dashboard.deployments.outcome.manual_intervention"
	}
	return "dashboard.deployments.outcome.other"
}

type updatesPage struct {
	Artifacts     []updateArtifactRow
	ArtifactTotal int
	Channels      []channelUpdate
	NextHref      string
	StartOverHref string
	Continuation  bool
}

type updatesPageRequest struct {
	Section string
	Cursor  string
}

type channelUpdate struct {
	Name     string
	Members  []operator.UpdateMachineSummary
	Latest   *operator.DeploymentSummary
	Previews []channelPreview
	// RingPaused is set when the previews say the channel's ring is paused;
	// the page then says so before any preview.
	RingPaused bool
	RingLabel  string
}

type updateArtifactRow struct {
	ArtifactID                 string
	Version                    string
	SHA256                     string
	Size                       int64
	SizeKnown                  bool
	EnginesNode                string
	FetchedAt                  *time.Time
	Status                     operator.ArtifactReadStatus
	Issue                      string
	DeploymentReferences       int
	ActiveDeploymentReferences int
}

type channelPreview struct {
	Artifact  updateArtifactRow
	Summary   localizedText
	Promotion *operator.DeploymentPromotionPreview
}

func (s *Server) updates(w http.ResponseWriter, r *http.Request) {
	pageRequest, err := parseUpdatesPageRequest(r)
	if err != nil {
		s.renderQueryRefusal(w, r, http.StatusBadRequest, queryFilterText("link.sections.updates"))
		return
	}
	now := time.Now().UTC()
	request := operator.UpdateReadRequest{Limit: operator.MaxArtifactReadLimit, Cursor: pageRequest.Cursor}
	if pageRequest.Section == "channel-canary" {
		request.Channel = "canary"
	} else if pageRequest.Section == "channel-stable" {
		request.Channel = "stable"
	}
	result, err := s.operator.Updates(request, now)
	if err != nil {
		if errors.Is(err, operator.ErrInvalidUpdateRead) {
			s.renderQueryRefusal(w, r, http.StatusBadRequest, localized("gaps.updates_cursor"))
			return
		}
		s.fail(w, r, "讀取 updates 原生模型失敗", err)
		return
	}
	view := &updatesPage{
		Artifacts:     make([]updateArtifactRow, 0, len(result.Artifacts.Items)),
		ArtifactTotal: result.Artifacts.Total, Continuation: pageRequest.Cursor != "",
	}
	if result.Artifacts.NextCursor != nil {
		view.NextHref = updatesPageURL(pageRequest.Section, *result.Artifacts.NextCursor)
	}
	if pageRequest.Cursor != "" {
		view.StartOverHref = updatesPageURL(pageRequest.Section, "")
	}
	artifactRows := make(map[string]updateArtifactRow, len(result.Artifacts.Items))
	for _, item := range result.Artifacts.Items {
		row := updateArtifactRow{
			ArtifactID: item.ArtifactID, Version: pointerString(item.Version),
			SHA256: pointerString(item.SHA256), EnginesNode: pointerString(item.EnginesNode),
			FetchedAt: item.FetchedAt, Status: item.Status,
			DeploymentReferences: item.DeploymentReferences, ActiveDeploymentReferences: item.ActiveDeploymentReferences,
		}
		if item.SizeBytes != nil {
			row.Size = *item.SizeBytes
			row.SizeKnown = true
		}
		if item.Issue != nil {
			row.Issue = string(*item.Issue)
		}
		view.Artifacts = append(view.Artifacts, row)
		artifactRows[item.ArtifactID] = row
	}
	for _, channel := range result.Channels {
		block := channelUpdate{Name: channel.Name, Members: channel.Members, Latest: channel.LatestDeployment}
		block.RingLabel = updateRingLabelID(channel.Name)
		for _, item := range channel.Previews {
			for _, blocker := range item.Blockers {
				if blocker == "ring_paused" {
					block.RingPaused = true
				}
			}
			block.Previews = append(block.Previews, channelPreview{
				Artifact: artifactRows[item.Artifact.ArtifactID], Summary: updatePlanText(item), Promotion: item.Promotion,
			})
		}
		view.Channels = append(view.Channels, block)
	}
	s.render(w, r, "updates.html", page{Title: "更新", TitleText: localized("maintenance.updates.heading"), Nav: "updates",
		Now: now.Local().Format("2006-01-02 15:04"), Updates: view})
}

// updatePlanText is the rollout plan an Updates preview counted, or the
// blockers that kept the Hub from counting one.
func updatePlanText(item operator.UpdateArtifactPreview) localizedText {
	plan := item.Plan
	switch {
	case plan == nil:
		return localized("maintenance.updates.preview.blocked", deploymentBlockers(item.Blockers))
	case plan.UnknownNodes > 0:
		return localized("maintenance.updates.preview.plan_unknown_node",
			plan.Impact, plan.Conflicts, plan.MissingPackages, plan.Unreachable, plan.UnknownNodes)
	}
	return localized("maintenance.updates.preview.plan", plan.Impact, plan.Conflicts, plan.MissingPackages, plan.Unreachable)
}

func parseUpdatesPageRequest(r *http.Request) (updatesPageRequest, error) {
	if r == nil || r.URL == nil {
		return updatesPageRequest{}, errPageQuery
	}
	if r.URL.ForceQuery && r.URL.RawQuery == "" {
		return updatesPageRequest{}, errPageQuery
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return updatesPageRequest{}, errPageQuery
	}
	for key := range values {
		if key != "section" && key != "cursor" {
			return updatesPageRequest{}, errPageQuery
		}
	}
	result := updatesPageRequest{}
	if raw, present := values["section"]; present {
		if len(raw) != 1 || !validUpdatesPageQueryValue(raw[0], 32) {
			return updatesPageRequest{}, errPageQuery
		}
		switch raw[0] {
		case "artifacts", "channel-canary", "channel-stable":
			result.Section = raw[0]
		default:
			return updatesPageRequest{}, errPageQuery
		}
	}
	if raw, present := values["cursor"]; present {
		if len(raw) != 1 || !validUpdatesPageQueryValue(raw[0], 2048) {
			return updatesPageRequest{}, errPageQuery
		}
		result.Cursor = raw[0]
	}
	return result, nil
}

func validUpdatesPageQueryValue(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes || !utf8.ValidString(value) || value != strings.TrimSpace(value) {
		return false
	}
	for _, char := range value {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) {
			return false
		}
	}
	return true
}

func updatesPageURL(section, cursor string) string {
	values := make(url.Values)
	if section != "" {
		values.Set("section", section)
	}
	if cursor != "" {
		values.Set("cursor", cursor)
	}
	fragment := section
	if fragment == "" {
		fragment = "artifacts"
	}
	return (&url.URL{Path: "/updates", RawQuery: values.Encode(), Fragment: fragment}).String()
}

func pointerString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
