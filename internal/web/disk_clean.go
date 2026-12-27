package web

import (
	"encoding/json"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/maintenance"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// diskCleanBack is the disk cleanup board. Every disk-clean review and result
// returns here.
const diskCleanBack = "/tenant/disk-clean"

// diskCleanRoutes serves the disk-clean rollout: publish a profile revision,
// dry-run it, open a one-device canary, then continue or abandon. Every read
// and write goes through the operator service the JSON API uses, so audit and
// idempotency come from there.
func (s *Server) diskCleanRoutes(mux *http.ServeMux) []string {
	routes := []struct {
		pattern string
		handler http.HandlerFunc
	}{
		{"GET /tenant/disk-clean", s.diskClean},
		{"POST /tenant/disk-clean/profile-preview", s.previewDiskCleanProfile},
		{"POST /tenant/disk-clean/profiles", s.publishDiskCleanProfile},
		{"POST /tenant/disk-clean/dry-run-preview", s.previewDiskCleanDryRun},
		{"POST /tenant/disk-clean/dry-runs", s.applyDiskCleanDryRun},
		{"POST /tenant/disk-clean/canary-preview", s.previewDiskCleanCanary},
		{"POST /tenant/disk-clean/canaries", s.applyDiskCleanCanary},
		{"POST /tenant/disk-clean/rollouts/{id}/continuation-preview", func(w http.ResponseWriter, r *http.Request) { s.previewDiskCleanControl(w, r, true) }},
		{"POST /tenant/disk-clean/rollouts/{id}/continuations", func(w http.ResponseWriter, r *http.Request) { s.applyDiskCleanControl(w, r, true) }},
		{"POST /tenant/disk-clean/rollouts/{id}/abandonment-preview", func(w http.ResponseWriter, r *http.Request) { s.previewDiskCleanControl(w, r, false) }},
		{"POST /tenant/disk-clean/rollouts/{id}/abandonments", func(w http.ResponseWriter, r *http.Request) { s.applyDiskCleanControl(w, r, false) }},
	}
	patterns := make([]string, 0, len(routes))
	for _, route := range routes {
		mux.HandleFunc(route.pattern, route.handler)
		patterns = append(patterns, route.pattern)
	}
	return patterns
}

// diskCleanStates names each rollout state and its status color.
var diskCleanStates = map[string]struct{ text, class string }{
	"canary":    {"diskclean.state.canary", "st blue"},
	"paused":    {"diskclean.state.paused", "st amber"},
	"blocked":   {"diskclean.state.blocked", "st red"},
	"expanding": {"diskclean.state.expanding", "st blue"},
	"finished":  {"diskclean.state.finished", "st green"},
	"abandoned": {"diskclean.state.abandoned", "st grey"},
}

// diskCleanRefusalTexts says what a disk-clean refusal or preview blocker
// means and the next step. Other codes fall back to operatorRefusal.
var diskCleanRefusalTexts = map[string]localizedText{
	store.OperatorCodeMaintenanceRevisionConflict:      localized("diskclean.refusal.revision_changed"),
	store.OperatorCodeMaintenancePreviewStale:          localized("action.refusal.preview_stale"),
	store.OperatorCodeMaintenanceRolloutConflict:       localized("diskclean.refusal.rollout_changed"),
	store.OperatorCodeMaintenanceNotFound:              localized("diskclean.refusal.not_found"),
	store.OperatorCodeMaintenanceDryRunRequired:        localized("diskclean.refusal.dry_run_required"),
	store.OperatorCodeMaintenanceCapabilityUnconfirmed: localized("diskclean.blocker.capability"),
	store.OperatorCodeAgentExecutionUnknown:            localized("diskclean.blocker.execution_unknown"),
	store.OperatorCodeAgentExecutionDisabled:           localized("diskclean.blocker.execution_disabled"),
	store.OperatorCodeMachineActiveJob:                 localized("diskclean.blocker.active_job"),
	store.OperatorCodeMachineRetired:                   localized("diskclean.refusal.machine_retired"),
	store.OperatorCodeConfirmationMismatch:             localized("diskclean.refusal.confirmation"),
	store.OperatorCodePreconditionRequired:             localized("action.refusal.incomplete"),
}

func diskCleanCodeText(code string) localizedText {
	if text, ok := diskCleanRefusalTexts[code]; ok {
		return text
	}
	return localized("action.refusal.other", code)
}

// diskCleanNames maps machine IDs to display names for scope and canary labels.
type diskCleanNames map[string]string

func (n diskCleanNames) name(id string) string {
	if name := n[id]; name != "" {
		return name
	}
	return id
}

func (n diskCleanNames) scope(scopeType, scopeID string) localizedText {
	switch {
	case scopeType == "machine":
		return localized("diskclean.scope.machine", n.name(scopeID))
	case scopeID == "canary":
		return localized("diskclean.scope.canary")
	case scopeID == "stable":
		return localized("diskclean.scope.stable")
	}
	return localized("diskclean.scope.channel", scopeID)
}

// diskCleanSubject names the scope a result page is about in the request
// language, so a channel reads as its name and not as its id.
func diskCleanSubject(r *http.Request, scopeType, scopeID string) string {
	text, err := diskCleanNames{}.scope(scopeType, scopeID).render(navigationLocaleFromRequest(r))
	if err != nil {
		return scopeID
	}
	return text
}

// diskCleanState names a rollout state and its status color.
func diskCleanState(state string) (localizedText, string) {
	if known, ok := diskCleanStates[state]; ok {
		return localized(known.text), known.class
	}
	return localized("diskclean.state.unknown", state), "st grey"
}

// diskCleanMode says what a rollout run of a revision does on a device. It is
// zero when the revision is not on the board.
type diskCleanMode struct {
	Text    localizedText
	Deletes bool
}

func newDiskCleanMode(profile maintenance.Profile) diskCleanMode {
	switch profile.ExpectedApplyMode() {
	case "apply":
		return diskCleanMode{localized("diskclean.mode.apply"), true}
	case "mixed":
		return diskCleanMode{localized("diskclean.mode.mixed"), true}
	}
	return diskCleanMode{Text: localized("diskclean.mode.dry_run")}
}

// revisionMode is the mode of one published revision on the board.
func revisionMode(board store.DiskCleanBoard, scopeType, scopeID string, revision int64) diskCleanMode {
	for _, row := range board.Revisions {
		if row.ScopeType == scopeType && row.ScopeID == scopeID && row.Revision == revision {
			return newDiskCleanMode(row.Profile)
		}
	}
	return diskCleanMode{}
}

func diskCleanTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

type diskCleanRevisionRow struct {
	store.DiskCleanRevisionView
	Scope     localizedText
	ScopeKey  string
	Published string
	Mode      diskCleanMode
	// Passed are the targets with a passed dry run: the canary candidates.
	Passed []store.DiskCleanTargetView
}

// diskCleanRolloutRow is one rollout on the board. Waiting counts the targets
// that have no job yet: they run only after a continue. Wait says why an open
// rollout offers no action now; it is zero when an action is offered or the
// rollout is over.
type diskCleanRolloutRow struct {
	store.DiskCleanRolloutView
	Scope      localizedText
	Canary     string
	StateText  localizedText
	StateClass string
	Updated    string
	Waiting    int
	Wait       localizedText
}

type diskCleanScopeOption struct {
	Value    string
	Label    localizedText
	Selected bool
}

// diskCleanBoardView is the board. Publish is nil unless the operator may write.
type diskCleanBoardView struct {
	Revisions []diskCleanRevisionRow
	Rollouts  []diskCleanRolloutRow
	Publish   *diskCleanPublishForm
}

type diskCleanPublishForm struct {
	Scopes  []diskCleanScopeOption
	Profile string
}

type diskCleanProfileReview struct {
	store.DiskCleanProfilePreview
	Scope                  localizedText
	Profile                string
	Reason, IdempotencyKey string
}

type diskCleanBlockerRow struct {
	Machine string
	Text    localizedText
}

type diskCleanDryRunReview struct {
	store.DiskCleanDryRunPreview
	Scope                  localizedText
	Machines               []string
	Blockers               []diskCleanBlockerRow
	Reason, IdempotencyKey string
}

// diskCleanCanaryReview is the canary plan: the one device that runs first and
// the devices that wait for a continue.
type diskCleanCanaryReview struct {
	store.DiskCleanCanaryPreview
	Scope                  localizedText
	Mode                   diskCleanMode
	Canary                 string
	Waiting                []string
	Blockers               []diskCleanBlockerRow
	Reason, IdempotencyKey string
}

// diskCleanRolloutReview is a continue or abandon review. Preview is the state
// the confirm binds; Ran names what already ran on devices.
type diskCleanRolloutReview struct {
	diskCleanRolloutRow
	Continue               bool
	Mode                   diskCleanMode
	Ran                    localizedText
	Preview                store.DiskCleanControlPreview
	Reason, IdempotencyKey string
}

func newDiskCleanRolloutRow(view store.DiskCleanRolloutView, names diskCleanNames) diskCleanRolloutRow {
	text, class := diskCleanState(view.State)
	row := diskCleanRolloutRow{
		DiskCleanRolloutView: view, Scope: names.scope(view.ScopeType, view.ScopeID),
		Canary: names.name(view.CanaryMachineID), StateText: text, StateClass: class,
		Updated: diskCleanTime(view.UpdatedAt),
	}
	if view.OpenedBatch == 1 {
		row.Waiting = view.Targets - 1
	}
	switch {
	case view.CanAbandon():
	case view.State == "canary":
		row.Wait = localized("diskclean.rollout.wait_canary")
	case view.State == "expanding":
		row.Wait = localized("diskclean.rollout.wait_expanding")
	case view.RunningJobs > 0:
		row.Wait = localized("diskclean.rollout.wait_jobs")
	}
	return row
}

// diskCleanBoardRead reads the board and the display names its labels use.
func (s *Server) diskCleanBoardRead() (store.DiskCleanBoard, diskCleanNames, error) {
	board, err := s.operator.DiskCleanBoard()
	names := diskCleanNames{}
	for _, revision := range board.Revisions {
		for _, target := range revision.Targets {
			names[target.MachineID] = target.DisplayName
		}
	}
	return board, names, err
}

// diskCleanStarterProfile is a user-scope dry-run profile that cleans only
// week-old files the agent's user owns in /tmp.
func diskCleanStarterProfile() maintenance.Profile {
	zero, thirty, timeout, depth, dry := 0, 30, 30, 2, true
	return maintenance.Profile{
		SchemaVersion: maintenance.SchemaVersion, Scope: maintenance.ScopeUser, DryRun: &dry,
		Categories: []string{"user_tmp"}, TmpDirs: []string{"/tmp"}, TmpAgeDays: 7,
		NpmCleanMinMB: &zero, PipCacheMinMB: &zero, GoCacheMinMB: &zero,
		ThumbAgeDays: &thirty, TrashAgeDays: &thirty, DuTimeoutS: &timeout, DuDepth: &depth,
		AttentionPct: 90, Mount: "/",
	}
}

func diskCleanProfileJSON(profile maintenance.Profile) string {
	raw, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return ""
	}
	return string(raw)
}

func (s *Server) diskClean(w http.ResponseWriter, r *http.Request) {
	board, names, err := s.diskCleanBoardRead()
	if err != nil {
		s.fail(w, r, "讀取磁碟清理失敗", err)
		return
	}
	view := &diskCleanBoardView{}
	edit := r.URL.Query().Get("edit")
	profile := diskCleanStarterProfile()
	for _, revision := range board.Revisions {
		row := diskCleanRevisionRow{
			DiskCleanRevisionView: revision, Scope: names.scope(revision.ScopeType, revision.ScopeID),
			ScopeKey: revision.ScopeType + ":" + revision.ScopeID, Published: diskCleanTime(revision.PublishedAt),
			Mode: newDiskCleanMode(revision.Profile),
		}
		for _, target := range revision.Targets {
			if target.DryRunPassed {
				row.Passed = append(row.Passed, target)
			}
		}
		if row.ScopeKey == edit {
			profile = revision.Profile
		}
		view.Revisions = append(view.Revisions, row)
	}
	for _, rollout := range board.Rollouts {
		view.Rollouts = append(view.Rollouts, newDiskCleanRolloutRow(rollout, names))
	}
	if accessFromRequest(r).CanAdmin {
		machines, err := s.operator.ListMachinesPage(operator.MachineListRequest{
			Lifecycle: operator.MachineLifecycleActive, Limit: operator.MaxMachineReadLimit,
		}, time.Now().UTC())
		if err != nil {
			s.fail(w, r, "讀取機器名冊失敗", err)
			return
		}
		form := &diskCleanPublishForm{Profile: diskCleanProfileJSON(profile)}
		for _, channel := range []string{"canary", "stable"} {
			form.Scopes = append(form.Scopes, diskCleanScopeOption{Value: "channel:" + channel, Label: names.scope("channel", channel)})
		}
		for _, machine := range machines.Items {
			form.Scopes = append(form.Scopes, diskCleanScopeOption{
				Value: "machine:" + machine.MachineID, Label: localized("diskclean.scope.machine", machine.DisplayName),
			})
		}
		for i := range form.Scopes {
			form.Scopes[i].Selected = form.Scopes[i].Value == edit
		}
		view.Publish = form
	}
	s.render(w, r, "disk_clean.html", page{
		TitleText: localized("diskclean.heading"), Nav: "tenant-disk-clean",
		Now: time.Now().Local().Format("2006-01-02 15:04"), DiskClean: view,
	})
}

// previewDiskCleanProfile changes nothing. It renders the conf, freezes the
// preview digest and mints the one key the publish must reuse.
func (s *Server) previewDiskCleanProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeType, scopeID, _ := strings.Cut(r.FormValue("scope"), ":")
	subject := diskCleanSubject(r, scopeType, scopeID)
	failed := localized("diskclean.publish.preview_failed")
	reason, err := boundedtext.Reason(r.FormValue("reason"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, subject, diskCleanBack, failed, localized("action.refusal.reason"))
		return
	}
	profile, err := maintenance.ParseProfile([]byte(r.FormValue("profile")))
	if err != nil {
		s.renderAction(w, r, http.StatusBadRequest, actionResult{Subject: subject, Back: diskCleanBack, Status: &actionStatus{
			Headline: failed, Detail: []displayText{localized("diskclean.refusal.profile")}, Evidence: diskCleanCheck(err.Error()),
		}})
		return
	}
	preview, err := s.operator.PreviewDiskCleanProfile(scopeType, scopeID, profile)
	if err != nil {
		s.diskCleanRefusal(w, r, "publish preview", subject, failed, err)
		return
	}
	canonical, err := profile.Canonical()
	key, keyErr := operator.NewIdempotencyKey("web-disk-clean-publish")
	if err != nil || keyErr != nil {
		log.Printf("operator disk-clean publish preview could not freeze the request scope=%s: %v %v", scopeID, err, keyErr)
		s.renderRefusal(w, r, http.StatusInternalServerError, subject, diskCleanBack, failed, localized("action.refusal.internal"))
		return
	}
	_, names, _ := s.diskCleanBoardRead()
	s.render(w, r, "disk_clean_profile_review.html", page{
		ReturnTo:  diskCleanBack,
		TitleText: localized("diskclean.publish_review.heading"), Nav: "tenant-disk-clean",
		Now: time.Now().Local().Format("2006-01-02 15:04"),
		DiskCleanProfileReview: &diskCleanProfileReview{
			DiskCleanProfilePreview: preview, Scope: names.scope(scopeType, scopeID),
			Profile: string(canonical), Reason: reason, IdempotencyKey: key,
		},
	})
}

// diskCleanCheck is the profile check that failed, in the validator's words.
func diskCleanCheck(detail string) string {
	return strings.TrimPrefix(detail, maintenance.ErrInvalid.Error()+": ")
}

func (s *Server) publishDiskCleanProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeType, scopeID := r.FormValue("scope_type"), r.FormValue("scope_id")
	subject := diskCleanSubject(r, scopeType, scopeID)
	failed := localized("diskclean.publish.failed")
	profile, err := maintenance.ParseProfile([]byte(r.FormValue("profile")))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, subject, diskCleanBack, failed, localized("action.refusal.incomplete"))
		return
	}
	var expected *int64
	if revision, err := strconv.ParseInt(r.FormValue("expected_revision"), 10, 64); err == nil {
		expected = &revision
	}
	result, err := s.operator.PublishDiskCleanProfile(operator.DiskCleanProfilePublishRequest{
		ScopeType: scopeType, ScopeID: scopeID, Profile: profile,
		ExpectedRevision: expected, PreviewDigest: r.FormValue("preview_digest"),
		ConfirmScopeID: r.FormValue("confirm_scope_id"), Reason: strings.TrimSpace(r.FormValue("reason")),
		IdempotencyKey: r.FormValue("idempotency_key"), Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.diskCleanRefusal(w, r, "publish", subject, failed, err)
		return
	}
	headline := localized("diskclean.published", result.Revision)
	switch {
	case result.Replayed:
		headline = localized("diskclean.published.replayed", result.Revision)
	case result.Unchanged:
		headline = localized("diskclean.published.unchanged", result.Revision)
	}
	s.renderAction(w, r, http.StatusOK, actionResult{
		Subject: subject, Back: diskCleanBack, Changed: !result.Unchanged,
		Status: &actionStatus{Headline: headline, Detail: []displayText{
			localized("diskclean.published.digest", result.ConfigDigest), localized("diskclean.published.next"),
		}},
	})
}

// diskCleanTargetForm reads a dry-run or canary form. A canary form names the
// canary and the devices that wait; all of them are targets.
func diskCleanTargetForm(r *http.Request) (scopeType, scopeID string, revision int64, machines []string, canary string) {
	_ = r.ParseForm()
	revision, _ = strconv.ParseInt(r.PostFormValue("revision"), 10, 64)
	canary = r.PostFormValue("canary_machine_id")
	seen := map[string]bool{}
	for _, id := range append(r.PostForm["machine_id"], canary) {
		if id != "" && !seen[id] {
			seen[id] = true
			machines = append(machines, id)
		}
	}
	return r.PostFormValue("scope_type"), r.PostFormValue("scope_id"), revision, machines, canary
}

// previewDiskCleanDryRun changes nothing. It returns the dry-run plan with its
// digest and any blocker, and mints the one apply key.
func (s *Server) previewDiskCleanDryRun(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeType, scopeID, revision, machines, _ := diskCleanTargetForm(r)
	subject := diskCleanSubject(r, scopeType, scopeID)
	failed := localized("diskclean.dry_run.preview_failed")
	reason, err := boundedtext.Reason(r.PostFormValue("reason"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, subject, diskCleanBack, failed, localized("action.refusal.reason"))
		return
	}
	preview, err := s.operator.PreviewDiskCleanDryRun(scopeType, scopeID, revision, machines)
	if err != nil {
		s.diskCleanRefusal(w, r, "dry-run preview", subject, failed, err)
		return
	}
	key, err := operator.NewIdempotencyKey("web-disk-clean-dry-run")
	if err != nil {
		log.Printf("operator disk-clean dry-run preview failed to generate idempotency key scope=%s: %v", scopeID, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, subject, diskCleanBack, failed, localized("action.refusal.internal"))
		return
	}
	_, names, _ := s.diskCleanBoardRead()
	review := &diskCleanDryRunReview{
		DiskCleanDryRunPreview: preview, Scope: names.scope(scopeType, scopeID), Reason: reason, IdempotencyKey: key,
	}
	for _, id := range preview.MachineIDs {
		review.Machines = append(review.Machines, names.name(id))
	}
	sort.Strings(review.Machines)
	for _, blocker := range preview.Blockers {
		review.Blockers = append(review.Blockers, diskCleanBlockerRow{Machine: names.name(blocker.MachineID), Text: diskCleanCodeText(blocker.Code)})
	}
	s.render(w, r, "disk_clean_dry_run_review.html", page{
		ReturnTo:  diskCleanBack,
		TitleText: localized("diskclean.dry_run_review.heading"), Nav: "tenant-disk-clean",
		Now: time.Now().Local().Format("2006-01-02 15:04"), DiskCleanDryRunReview: review,
	})
}

func (s *Server) applyDiskCleanDryRun(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeType, scopeID, revision, machines, _ := diskCleanTargetForm(r)
	subject := diskCleanSubject(r, scopeType, scopeID)
	result, err := s.operator.ApplyDiskCleanDryRun(operator.DiskCleanTargetApplyRequest{
		ScopeType: scopeType, ScopeID: scopeID, Revision: revision, MachineIDs: machines,
		PreviewDigest: r.PostFormValue("preview_digest"), ConfirmScopeID: r.PostFormValue("confirm_scope_id"),
		Reason: strings.TrimSpace(r.PostFormValue("reason")), IdempotencyKey: r.PostFormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.diskCleanRefusal(w, r, "dry-run", subject, localized("diskclean.dry_run.failed"), err)
		return
	}
	headline := localized("diskclean.dry_run.done", len(result.JobIDs))
	if result.Replayed {
		headline = localized("diskclean.dry_run.replayed", len(result.JobIDs))
	}
	s.renderAction(w, r, http.StatusOK, actionResult{Subject: subject, Back: diskCleanBack, Changed: true, Status: &actionStatus{
		Headline: headline, Detail: []displayText{localized("diskclean.dry_run.done.detail")},
	}})
}

// previewDiskCleanCanary changes nothing. It returns the canary plan with its
// digest and any blocker, and mints the one apply key.
func (s *Server) previewDiskCleanCanary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeType, scopeID, revision, machines, canary := diskCleanTargetForm(r)
	subject := diskCleanSubject(r, scopeType, scopeID)
	failed := localized("diskclean.canary.preview_failed")
	reason, err := boundedtext.Reason(r.PostFormValue("reason"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, subject, diskCleanBack, failed, localized("action.refusal.reason"))
		return
	}
	preview, err := s.operator.PreviewDiskCleanCanary(scopeType, scopeID, revision, canary, machines)
	if err != nil {
		s.diskCleanRefusal(w, r, "canary preview", subject, failed, err)
		return
	}
	key, err := operator.NewIdempotencyKey("web-disk-clean-canary")
	if err != nil {
		log.Printf("operator disk-clean canary preview failed to generate idempotency key scope=%s: %v", scopeID, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, subject, diskCleanBack, failed, localized("action.refusal.internal"))
		return
	}
	board, names, _ := s.diskCleanBoardRead()
	review := &diskCleanCanaryReview{
		DiskCleanCanaryPreview: preview, Scope: names.scope(scopeType, scopeID),
		Mode: revisionMode(board, scopeType, scopeID, preview.Revision), Canary: names.name(canary),
		Reason: reason, IdempotencyKey: key,
	}
	for _, id := range preview.MachineIDs {
		if id != canary {
			review.Waiting = append(review.Waiting, names.name(id))
		}
	}
	sort.Strings(review.Waiting)
	for _, blocker := range preview.Blockers {
		review.Blockers = append(review.Blockers, diskCleanBlockerRow{Machine: names.name(blocker.MachineID), Text: diskCleanCodeText(blocker.Code)})
	}
	s.render(w, r, "disk_clean_canary_review.html", page{
		ReturnTo:  diskCleanBack,
		TitleText: localized("diskclean.canary_review.heading"), Nav: "tenant-disk-clean",
		Now: time.Now().Local().Format("2006-01-02 15:04"), DiskCleanCanaryReview: review,
	})
}

func (s *Server) applyDiskCleanCanary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scopeType, scopeID, revision, machines, canary := diskCleanTargetForm(r)
	subject := diskCleanSubject(r, scopeType, scopeID)
	result, err := s.operator.ApplyDiskCleanCanary(operator.DiskCleanTargetApplyRequest{
		ScopeType: scopeType, ScopeID: scopeID, Revision: revision, MachineIDs: machines, CanaryMachineID: canary,
		PreviewDigest: r.PostFormValue("preview_digest"), ConfirmScopeID: r.PostFormValue("confirm_scope_id"),
		Reason: strings.TrimSpace(r.PostFormValue("reason")), IdempotencyKey: r.PostFormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	})
	if err != nil {
		s.diskCleanRefusal(w, r, "canary", subject, localized("diskclean.canary.failed"), err)
		return
	}
	_, names, _ := s.diskCleanBoardRead()
	headline := localized("diskclean.canary.done", names.name(result.CanaryMachineID))
	if result.Replayed {
		headline = localized("diskclean.canary.replayed", names.name(result.CanaryMachineID))
	}
	s.renderAction(w, r, http.StatusOK, actionResult{Subject: subject, Back: diskCleanBack, Changed: true, Status: &actionStatus{
		Headline: headline, Detail: []displayText{localized("diskclean.canary.done.detail", result.RolloutID, len(result.MachineIDs)-1)},
	}})
}

// previewDiskCleanControl changes nothing the operator asked for: the service
// first applies any finished canary or batch result, then digests the state
// the operator would confirm. The review shows only an action the rollout
// allows now.
func (s *Server) previewDiskCleanControl(w http.ResponseWriter, r *http.Request, continueRollout bool) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	step, failed, title := "abandon preview", localized("diskclean.abandon.preview_failed"), localized("diskclean.abandon_review.heading")
	if continueRollout {
		step, failed, title = "continue preview", localized("diskclean.continue.preview_failed"), localized("diskclean.continue_review.heading")
	}
	reason, err := boundedtext.Reason(r.FormValue("reason"))
	if err != nil {
		s.renderRefusal(w, r, http.StatusBadRequest, id, diskCleanBack, failed, localized("action.refusal.reason"))
		return
	}
	var preview store.DiskCleanControlPreview
	if continueRollout {
		preview, err = s.operator.PreviewDiskCleanContinue(id)
	} else {
		preview, err = s.operator.PreviewDiskCleanAbandon(id)
	}
	if err != nil {
		s.diskCleanRefusal(w, r, step, id, failed, err)
		return
	}
	board, names, err := s.diskCleanBoardRead()
	if err != nil {
		s.diskCleanRefusal(w, r, step, id, failed, err)
		return
	}
	var review *diskCleanRolloutReview
	for _, rollout := range board.Rollouts {
		allowed := rollout.CanAbandon()
		if continueRollout {
			allowed = rollout.CanContinue()
		}
		if rollout.RolloutID == id && rollout.State == preview.State && allowed {
			review = &diskCleanRolloutReview{
				diskCleanRolloutRow: newDiskCleanRolloutRow(rollout, names),
				Mode:                revisionMode(board, rollout.ScopeType, rollout.ScopeID, rollout.Revision),
			}
		}
	}
	if review == nil {
		s.renderRefusal(w, r, http.StatusConflict, id, diskCleanBack, failed, localized("diskclean.refusal.rollout_changed"))
		return
	}
	review.Continue, review.Preview, review.Reason = continueRollout, preview, reason
	review.Ran = localized("diskclean.rollout_review.ran_all", review.Targets)
	if review.OpenedBatch == 1 {
		review.Ran = localized("diskclean.rollout_review.ran_canary", review.Canary)
	}
	if review.IdempotencyKey, err = operator.NewIdempotencyKey("web-disk-clean-" + strings.TrimSuffix(step, " preview")); err != nil {
		log.Printf("operator disk-clean %s failed to generate idempotency key rollout=%s: %v", step, id, err)
		s.renderRefusal(w, r, http.StatusInternalServerError, id, diskCleanBack, failed, localized("action.refusal.internal"))
		return
	}
	s.render(w, r, "disk_clean_rollout_review.html", page{
		ReturnTo:  diskCleanBack,
		TitleText: title, Nav: "tenant-disk-clean", Now: time.Now().Local().Format("2006-01-02 15:04"),
		DiskCleanRolloutReview: review,
	})
}

func (s *Server) applyDiskCleanControl(w http.ResponseWriter, r *http.Request, continueRollout bool) {
	w.Header().Set("Cache-Control", "no-store")
	id := r.PathValue("id")
	revision, _ := strconv.ParseInt(r.FormValue("expected_control_revision"), 10, 64)
	batch, _ := strconv.Atoi(r.FormValue("expected_opened_batch"))
	req := operator.DiskCleanControlApplyRequest{
		RolloutID: id, ExpectedControlRevision: revision, ExpectedOpenedBatch: batch,
		PreviewDigest: r.FormValue("preview_digest"), ConfirmRolloutID: r.FormValue("confirm_rollout_id"),
		Reason: strings.TrimSpace(r.FormValue("reason")), IdempotencyKey: r.FormValue("idempotency_key"),
		Actor: operator.ActorFromRequest(r, operator.SourceKindWeb),
	}
	var (
		result store.DiskCleanRolloutResult
		err    error
	)
	step, failed := "abandon", localized("diskclean.abandon.failed")
	if continueRollout {
		step, failed = "continue", localized("diskclean.continue.failed")
		result, err = s.operator.ApplyDiskCleanContinue(req)
	} else {
		result, err = s.operator.ApplyDiskCleanAbandon(req)
	}
	if err != nil {
		s.diskCleanRefusal(w, r, step, id, failed, err)
		return
	}
	headline := localized("diskclean.rollout.abandoned")
	switch {
	case result.Replayed:
		state, _ := diskCleanState(result.State)
		headline = localized("diskclean.rollout.replayed", state)
	case result.State == "expanding":
		headline = localized("diskclean.rollout.expanding", len(result.JobIDs))
	case result.State == "finished":
		headline = localized("diskclean.rollout.finished")
	}
	s.renderAction(w, r, http.StatusOK, actionResult{
		Subject: id, Back: diskCleanBack, Changed: true,
		Status: &actionStatus{Headline: headline, Detail: []displayText{localized("diskclean.rollout.next")}},
	})
}

// diskCleanRefusal renders an operator service refusal. Only an unexpected
// failure is logged, and never with a request body.
func (s *Server) diskCleanRefusal(w http.ResponseWriter, r *http.Request, step, subject string, headline localizedText, err error) {
	status, code, detail := operator.HTTPError(err)
	if status == http.StatusInternalServerError {
		log.Printf("operator disk-clean %s failed subject=%q: %v", step, subject, err)
	}
	result := &actionStatus{Headline: headline, Detail: operatorRefusal(err)}
	if code == store.OperatorCodeMaintenanceProfileInvalid {
		result.Detail[len(result.Detail)-1], result.Evidence = localized("diskclean.refusal.invalid"), diskCleanCheck(detail)
	} else if text, ok := diskCleanRefusalTexts[code]; ok {
		result.Detail[len(result.Detail)-1] = text
	}
	s.renderAction(w, r, status, actionResult{Subject: subject, Back: diskCleanBack, Status: result})
}
