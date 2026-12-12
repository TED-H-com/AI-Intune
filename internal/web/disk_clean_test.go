package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// readyWebDiskMachine is an online machine that has confirmed it runs the
// embedded disk-clean script.
func readyWebDiskMachine(t *testing.T, st *store.Store, name, channel string) string {
	t.Helper()
	id := onlineMachine(t, st, name)
	now := time.Now().UTC().Truncate(time.Second)
	report := checkin(now)
	report.MaintenanceDiskCleanV1 = true
	if err := st.RecordCheckin(id, report, now); err != nil {
		t.Fatal(err)
	}
	if channel != "" {
		if err := st.SetMachineChannel(id, channel); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

var diskCleanHiddenInput = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// diskCleanForm returns the hidden fields of the form that posts to action,
// exactly as the review page rendered them.
func diskCleanForm(t *testing.T, body, action string) url.Values {
	t.Helper()
	start := strings.Index(body, `action="`+action+`"`)
	if start < 0 {
		t.Fatalf("no form posts to %s:\n%s", action, body)
	}
	form := body[start:]
	form = form[:strings.Index(form, "</form>")]
	values := url.Values{}
	for _, match := range diskCleanHiddenInput.FindAllStringSubmatch(form, -1) {
		values.Add(match[1], html.UnescapeString(match[2]))
	}
	return values
}

func diskCleanPost(t *testing.T, s *Server, path string, form url.Values, want int) string {
	t.Helper()
	rec := postForm(t, s, path, form)
	if rec.Code != want || !strings.Contains(rec.Body.String(), "</html>") {
		t.Fatalf("POST %s = %d, want %d:\n%s", path, rec.Code, want, rec.Body.String())
	}
	return rec.Body.String()
}

func diskCleanRows(t *testing.T, st *store.Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func diskCleanCapabilities(t *testing.T) operatorauth.CapabilityNames {
	t.Helper()
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// diskCleanStarter is the profile the admin board prefills for publishing.
func diskCleanStarter(t *testing.T, s *Server) string {
	t.Helper()
	board := renderWithCapabilities(t, s, "/tenant/disk-clean", operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin})
	profile := regexp.MustCompile(`(?s)<textarea name="profile"[^>]*>(.*?)</textarea>`).FindStringSubmatch(board)
	if profile == nil {
		t.Fatalf("admin board has no profile editor:\n%s", board)
	}
	return html.UnescapeString(profile[1])
}

// publishWebDiskClean publishes the board's starter profile through the
// console and returns the publish review page.
func publishWebDiskClean(t *testing.T, s *Server, scope string) string {
	t.Helper()
	review := diskCleanPost(t, s, "/tenant/disk-clean/profile-preview", url.Values{
		"scope": {scope}, "profile": {diskCleanStarter(t, s)}, "reason": {"publish the starter profile"},
	}, http.StatusOK)
	diskCleanPost(t, s, "/tenant/disk-clean/profiles", diskCleanForm(t, review, "/tenant/disk-clean/profiles"), http.StatusOK)
	return review
}

// openWebDiskCanary opens a canary rollout through the store, the way the
// JSON API does, so the board has a rollout to list.
func openWebDiskCanary(t *testing.T, st *store.Store, scopeType, scopeID string, revision int64, canary string, machines []string) store.DiskCleanCanaryResult {
	t.Helper()
	req := store.DiskCleanTargetRequest{
		ScopeType: scopeType, ScopeID: scopeID, Revision: revision, MachineIDs: machines, CanaryMachineID: canary,
	}
	preview, err := st.PreviewDiskCleanCanary(req)
	if err != nil || len(preview.Blockers) != 0 {
		t.Fatalf("canary preview: %+v %v", preview, err)
	}
	req.PreviewDigest, req.ConfirmScopeID, req.Reason = preview.PreviewDigest, scopeID, "canary one machine"
	req.IdempotencyKey, req.RequestDigest = "web-disk-canary", webDigest("web-disk-canary")
	req.Audit = store.AuditEntry{SourceAddr: "127.0.0.1"}
	result, err := st.ApplyDiskCleanCanary(req)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// succeedWebDiskDryRuns finishes every open dry-run job with a summary of the
// scope's newest revision and returns that revision's config digest.
func succeedWebDiskDryRuns(t *testing.T, st *store.Store) string {
	t.Helper()
	board, err := st.DiskCleanBoard()
	if err != nil || len(board.Revisions) == 0 {
		t.Fatalf("board: %+v %v", board, err)
	}
	digest := board.Revisions[len(board.Revisions)-1].ConfigDigest
	rows, err := st.DB().Query(`SELECT job_id FROM jobs WHERE irreversible=0 AND state NOT IN ('succeeded','failed','cancelled')`)
	if err != nil {
		t.Fatal(err)
	}
	var jobs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, id)
	}
	rows.Close()
	if len(jobs) == 0 {
		t.Fatal("no open dry-run job")
	}
	for _, id := range jobs {
		succeedWebDiskJob(t, st, id, webDiskSummary(t, digest), time.Now().UTC().Truncate(time.Second))
	}
	return digest
}

// readyWebDiskRollout publishes the starter profile to the stable channel of
// two devices and passes a dry run on both through the console.
func readyWebDiskRollout(t *testing.T, s *Server, st *store.Store) (hostA, hostB string) {
	t.Helper()
	hostA = readyWebDiskMachine(t, st, "host-a", "stable")
	hostB = readyWebDiskMachine(t, st, "host-b", "stable")
	publishWebDiskClean(t, s, "channel:stable")
	admin := operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin}
	dryForm := diskCleanForm(t, renderWithCapabilities(t, s, "/tenant/disk-clean", admin), "/tenant/disk-clean/dry-run-preview")
	dryForm["machine_id"] = []string{hostA, hostB}
	dryForm.Set("reason", "dry-run the stable channel")
	review := diskCleanPost(t, s, "/tenant/disk-clean/dry-run-preview", dryForm, http.StatusOK)
	diskCleanPost(t, s, "/tenant/disk-clean/dry-runs", diskCleanForm(t, review, "/tenant/disk-clean/dry-runs"), http.StatusOK)
	succeedWebDiskDryRuns(t, st)
	return hostA, hostB
}

// webDiskCanaryForm is the board's canary form with host-a as the canary and
// both devices in the rollout.
func webDiskCanaryForm(t *testing.T, s *Server, hostA, hostB string) url.Values {
	t.Helper()
	board := renderWithCapabilities(t, s, "/tenant/disk-clean", operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin})
	form := diskCleanForm(t, board, "/tenant/disk-clean/canary-preview")
	form.Set("canary_machine_id", hostA)
	form["machine_id"] = []string{hostA, hostB}
	form.Set("reason", "canary the stable channel")
	return form
}

// startWebDiskCanary opens the canary through the console review and returns
// the rollout ID.
func startWebDiskCanary(t *testing.T, s *Server, st *store.Store, hostA, hostB string) string {
	t.Helper()
	review := diskCleanPost(t, s, "/tenant/disk-clean/canary-preview", webDiskCanaryForm(t, s, hostA, hostB), http.StatusOK)
	apply := diskCleanForm(t, review, "/tenant/disk-clean/canaries")
	apply.Set("confirm_scope_id", "stable")
	diskCleanPost(t, s, "/tenant/disk-clean/canaries", apply, http.StatusOK)
	board, err := st.DiskCleanBoard()
	if err != nil || len(board.Rollouts) != 1 {
		t.Fatalf("board after the canary: %+v %v", board, err)
	}
	return board.Rollouts[0].RolloutID
}

// webDiskRolloutJob is the one irreversible job a device has.
func webDiskRolloutJob(t *testing.T, st *store.Store, machineID string) string {
	t.Helper()
	var id string
	if err := st.DB().QueryRow(`SELECT job_id FROM jobs WHERE irreversible=1 AND machine_id=?`, machineID).Scan(&id); err != nil {
		t.Fatalf("irreversible job of %s: %v", machineID, err)
	}
	return id
}

// rejectWebDiskJob has the agent refuse a job, which ends it as failed.
func rejectWebDiskJob(t *testing.T, st *store.Store, jobID string) {
	t.Helper()
	job, err := st.Job(jobID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	token, err := st.ClaimJob(job.JobID, job.MachineID, now.Add(-time.Minute), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdvanceJobByAgent(job.JobID, job.MachineID, token, deploy.Reject, now); err != nil {
		t.Fatal(err)
	}
}

func cloneDiskCleanForm(form url.Values) url.Values {
	clone := url.Values{}
	for key, values := range form {
		clone[key] = append([]string(nil), values...)
	}
	return clone
}

func TestDiskCleanBoardShowsStateToViewersAndFormsOnlyToAdmins(t *testing.T) {
	s, st := newServer(t)
	names := diskCleanCapabilities(t)
	viewer := operatorauth.CapabilityNames{View: names.View}
	admin := operatorauth.CapabilityNames{Admin: names.Admin}

	empty := renderWithCapabilities(t, s, "/tenant/disk-clean", viewer)
	for _, want := range []string{"<h1>Disk cleanup</h1>", "No rollouts yet.", "No profile is published yet.", `href="/tenant/maintenance#disk-clean"`} {
		if !strings.Contains(empty, want) {
			t.Errorf("empty viewer board missing %q", want)
		}
	}
	if strings.Contains(empty, `action="/tenant/disk-clean/`) {
		t.Fatal("viewer received a disk-clean write control")
	}

	hostA := readyWebDiskMachine(t, st, "host-a", "")
	published := publishWebDiskProfile(t, st, hostA)
	applyWebDiskDryRun(t, st, hostA, published.Revision)
	view := renderWithCapabilities(t, s, "/tenant/disk-clean", viewer)
	for _, want := range []string{"Device host-a, revision 1", "Reports only, deletes nothing", "Not passed", published.ConfigDigest} {
		if !strings.Contains(view, want) {
			t.Errorf("viewer board missing %q", want)
		}
	}
	if strings.Contains(view, `action="/tenant/disk-clean/`) || strings.Contains(view, "?edit=") {
		t.Fatal("viewer received a disk-clean write control")
	}
	running := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	for _, want := range []string{
		`action="/tenant/disk-clean/dry-run-preview"`, `action="/tenant/disk-clean/profile-preview"`,
		`href="/tenant/disk-clean?edit=machine%3a` + hostA + `#publish"`,
		"A canary opens once a device passes a dry run of this revision.",
	} {
		if !strings.Contains(running, want) {
			t.Errorf("admin board missing %q", want)
		}
	}
	if strings.Contains(running, `action="/tenant/disk-clean/canary-preview"`) {
		t.Fatal("admin board offers a canary before any dry run passed")
	}
	operate := renderWithCapabilities(t, s, "/tenant/disk-clean", operatorauth.CapabilityNames{Operate: names.Operate})
	if strings.Contains(operate, `action="/tenant/disk-clean/`) || strings.Contains(operate, "A canary opens") {
		t.Fatal("an operate grant received a disk-clean write control")
	}

	succeedWebDiskDryRuns(t, st)
	if passed := renderWithCapabilities(t, s, "/tenant/disk-clean", admin); !strings.Contains(passed, `action="/tenant/disk-clean/canary-preview"`) ||
		!strings.Contains(passed, `name="canary_machine_id" value="`+hostA+`"`) {
		t.Fatalf("admin board does not offer the canary after a passed dry run:\n%s", passed)
	}
	if strings.Contains(renderWithCapabilities(t, s, "/tenant/disk-clean", viewer), `action="/tenant/disk-clean/canary-preview"`) {
		t.Fatal("viewer received the canary form")
	}
	canary := openWebDiskCanary(t, st, "machine", hostA, published.Revision, hostA, []string{hostA})
	board := renderWithCapabilities(t, s, "/tenant/disk-clean", viewer)
	for _, want := range []string{"Passed", canary.RolloutID[:12], "Canary running", "Jobs still running: 1"} {
		if !strings.Contains(board, want) {
			t.Errorf("board with a rollout missing %q", want)
		}
	}
	if strings.Contains(board, "Continue or abandon opens") {
		t.Fatal("viewer board explains an action the viewer cannot take")
	}
	adminRunning := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	for _, want := range []string{
		"Continue or abandon opens when the canary job finishes.",
		"This revision has an open rollout. Continue or abandon it under Rollouts before another canary.",
	} {
		if !strings.Contains(adminRunning, want) {
			t.Errorf("admin board with a running canary missing %q", want)
		}
	}
	for _, offered := range []string{"continuation-preview", "abandonment-preview", `action="/tenant/disk-clean/canary-preview"`} {
		if strings.Contains(adminRunning, offered) {
			t.Errorf("admin board offers %s while the canary job runs", offered)
		}
	}

	chinese := getInLanguage(t, s, "/tenant/disk-clean", "zh-Hant")
	for _, want := range []string{"<h1>磁碟清理</h1>", "機器 host-a，第 1 版", "只回報，不刪檔", "通過", "金絲雀執行中"} {
		if !strings.Contains(chinese, want) {
			t.Errorf("Traditional Chinese board missing %q", want)
		}
	}
	if !strings.Contains(get(t, s, "/tenant/maintenance"), `<a href="/tenant/disk-clean">`) {
		t.Fatal("maintenance board does not link to the disk-clean page")
	}
}

func TestDiskCleanPublishPreviewChangesNothingAndApplyReplays(t *testing.T) {
	s, st := newServer(t)
	hostA := readyWebDiskMachine(t, st, "host-a", "")
	desired, audit := `SELECT COUNT(*) FROM desired_state`, `SELECT COUNT(*) FROM audit_log`
	beforeDesired, beforeAudit := diskCleanRows(t, st, desired), diskCleanRows(t, st, audit)

	profile := diskCleanStarter(t, s)
	invalid := diskCleanPost(t, s, "/tenant/disk-clean/profile-preview", url.Values{
		"scope": {"machine:" + hostA}, "profile": {strings.Replace(profile, `"tmp_age_days": 7`, `"tmp_age_days": 0`, 1)}, "reason": {"publish"},
	}, http.StatusBadRequest)
	if !strings.Contains(invalid, "The profile is not valid.") || !strings.Contains(invalid, `<pre class="copy">tmp_age_days must be between`) {
		t.Fatalf("invalid profile refusal does not name the key:\n%s", invalid)
	}
	review := diskCleanPost(t, s, "/tenant/disk-clean/profile-preview", url.Values{
		"scope": {"machine:" + hostA}, "profile": {profile}, "reason": {"publish the starter profile"},
	}, http.StatusOK)
	for _, want := range []string{"Review profile publish", "None, this is the first", "TMP_AGE_DAYS=7", "Publish revision"} {
		if !strings.Contains(review, want) {
			t.Errorf("publish review missing %q", want)
		}
	}
	if got := diskCleanRows(t, st, desired); got != beforeDesired {
		t.Fatalf("publish preview wrote desired state: %d -> %d", beforeDesired, got)
	}
	if got := diskCleanRows(t, st, audit); got != beforeAudit {
		t.Fatalf("publish preview wrote audit: %d -> %d", beforeAudit, got)
	}

	form := diskCleanForm(t, review, "/tenant/disk-clean/profiles")
	stale := url.Values{}
	for key, values := range form {
		stale[key] = values
	}
	stale.Set("preview_digest", "sha256:"+strings.Repeat("0", 64))
	stale.Set("idempotency_key", "web-disk-clean-stale-test")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/profiles", stale, http.StatusPreconditionFailed); !strings.Contains(body, "Preview again") {
		t.Fatalf("stale publish refusal:\n%s", body)
	}
	if got := diskCleanRows(t, st, desired); got != beforeDesired {
		t.Fatalf("stale publish wrote desired state: %d -> %d", beforeDesired, got)
	}
	if body := diskCleanPost(t, s, "/tenant/disk-clean/profiles", form, http.StatusOK); !strings.Contains(body, "Revision 1 published") ||
		!strings.Contains(body, "<b>Device "+hostA+"</b>") {
		t.Fatalf("publish result does not name the revision and the scope:\n%s", body)
	}
	if body := diskCleanPost(t, s, "/tenant/disk-clean/profiles", form, http.StatusOK); !strings.Contains(body, "Revision 1 was already published") {
		t.Fatalf("publish replay:\n%s", body)
	}
	form.Set("reason", "the same key for another request")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/profiles", form, http.StatusConflict); !strings.Contains(body, "already used for a different request") {
		t.Fatalf("reused publish key:\n%s", body)
	}
	if got := diskCleanRows(t, st, desired); got != beforeDesired+1 {
		t.Fatalf("publish, replay and reuse desired rows: %d -> %d", beforeDesired, got)
	}
}

func TestDiskCleanDryRunPreviewChangesNothingAndApplyReplays(t *testing.T) {
	s, st := newServer(t)
	hostA := readyWebDiskMachine(t, st, "host-a", "stable")
	hostB := readyWebDiskMachine(t, st, "host-b", "stable")
	publishWebDiskClean(t, s, "channel:stable")
	admin := operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin}

	dryForm := diskCleanForm(t, renderWithCapabilities(t, s, "/tenant/disk-clean", admin), "/tenant/disk-clean/dry-run-preview")
	dryForm["machine_id"] = []string{hostA, hostB}
	dryForm.Set("reason", "dry-run the stable channel")
	jobs, audit := `SELECT COUNT(*) FROM jobs`, `SELECT COUNT(*) FROM audit_log`
	beforeJobs, beforeAudit := diskCleanRows(t, st, jobs), diskCleanRows(t, st, audit)
	review := diskCleanPost(t, s, "/tenant/disk-clean/dry-run-preview", dryForm, http.StatusOK)
	if !strings.Contains(review, "Devices in this dry run: 2.") || !strings.Contains(review, "host-a, host-b") || !strings.Contains(review, "Nothing is deleted.") {
		t.Fatalf("dry-run review:\n%s", review)
	}
	if got := diskCleanRows(t, st, jobs); got != beforeJobs {
		t.Fatalf("dry-run preview created jobs: %d -> %d", beforeJobs, got)
	}
	if got := diskCleanRows(t, st, audit); got != beforeAudit {
		t.Fatalf("dry-run preview wrote audit: %d -> %d", beforeAudit, got)
	}
	apply := diskCleanForm(t, review, "/tenant/disk-clean/dry-runs")
	stale := url.Values{}
	for key, values := range apply {
		stale[key] = values
	}
	stale.Set("preview_digest", "sha256:"+strings.Repeat("0", 64))
	stale.Set("idempotency_key", "web-disk-clean-dry-run-stale-test")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/dry-runs", stale, http.StatusPreconditionFailed); !strings.Contains(body, "Preview again") {
		t.Fatalf("stale dry-run refusal:\n%s", body)
	}
	if got := diskCleanRows(t, st, jobs); got != beforeJobs {
		t.Fatalf("stale dry run created jobs: %d -> %d", beforeJobs, got)
	}
	if body := diskCleanPost(t, s, "/tenant/disk-clean/dry-runs", apply, http.StatusOK); !strings.Contains(body, "Dry run started. Devices running it: 2.") {
		t.Fatalf("dry-run result:\n%s", body)
	}
	if body := diskCleanPost(t, s, "/tenant/disk-clean/dry-runs", apply, http.StatusOK); !strings.Contains(body, "This dry run already started. Devices running it: 2.") {
		t.Fatalf("dry-run replay:\n%s", body)
	}
	if got := diskCleanRows(t, st, `SELECT COUNT(*) FROM jobs WHERE irreversible=0`); got != 2 {
		t.Fatalf("dry-run jobs after apply and replay=%d", got)
	}
	succeedWebDiskDryRuns(t, st)
	if passed := renderWithCapabilities(t, s, "/tenant/disk-clean", admin); strings.Count(passed, `<span class="st green">Passed</span>`) != 2 {
		t.Fatalf("board after both dry runs passed:\n%s", passed)
	}
}

func TestDiskCleanDryRunReviewShowsBlockersWithoutAConfirm(t *testing.T) {
	s, st := newServer(t)
	hostB := onlineMachine(t, st, "host-b")
	if err := st.SetMachineChannel(hostB, "canary"); err != nil {
		t.Fatal(err)
	}
	publishWebDiskClean(t, s, "channel:canary")
	form := diskCleanForm(t, renderWithCapabilities(t, s, "/tenant/disk-clean", operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin}), "/tenant/disk-clean/dry-run-preview")
	form.Set("machine_id", hostB)
	form.Set("reason", "dry-run a machine without disk-clean")
	blocked := diskCleanPost(t, s, "/tenant/disk-clean/dry-run-preview", form, http.StatusOK)
	if !strings.Contains(blocked, "Some devices cannot run this yet") || !strings.Contains(blocked, "has not confirmed it can run disk cleanup") ||
		strings.Contains(blocked, `action="/tenant/disk-clean/dry-runs"`) {
		t.Fatalf("blocked dry-run review:\n%s", blocked)
	}
	form.Set("machine_id", "not-a-device")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/dry-run-preview", form, http.StatusNotFound); !strings.Contains(body, "This device is not in the registry.") {
		t.Fatalf("dry run of an unknown device:\n%s", body)
	}
}

func TestDiskCleanCanaryAndContinueGoThroughReviewPages(t *testing.T) {
	s, st := newServer(t)
	hostA, hostB := readyWebDiskRollout(t, s, st)
	admin := operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin}
	irreversible, audit := `SELECT COUNT(*) FROM jobs WHERE irreversible=1`, `SELECT COUNT(*) FROM audit_log`
	beforeAudit := diskCleanRows(t, st, audit)

	unproven := webDiskCanaryForm(t, s, hostA, hostB)
	hostC := readyWebDiskMachine(t, st, "host-c", "stable")
	unproven.Add("machine_id", hostC)
	if body := diskCleanPost(t, s, "/tenant/disk-clean/canary-preview", unproven, http.StatusConflict); !strings.Contains(body, "needs a passed dry run of this revision") ||
		strings.Contains(body, `action="/tenant/disk-clean/canaries"`) {
		t.Fatalf("canary preview with a device that never passed a dry run:\n%s", body)
	}

	review := diskCleanPost(t, s, "/tenant/disk-clean/canary-preview", webDiskCanaryForm(t, s, hostA, hostB), http.StatusOK)
	for _, want := range []string{
		"<h1>Review canary</h1>", "host-a runs this revision first. Devices that wait until you continue: 1.",
		"<dd>host-b</dd>", "Type the scope ID stable to confirm", "Start canary on host-a",
	} {
		if !strings.Contains(review, want) {
			t.Errorf("canary review missing %q", want)
		}
	}
	if got := diskCleanRows(t, st, irreversible); got != 0 {
		t.Fatalf("canary preview created %d jobs", got)
	}
	if got := diskCleanRows(t, st, audit); got != beforeAudit {
		t.Fatalf("canary preview wrote audit: %d -> %d", beforeAudit, got)
	}
	apply := diskCleanForm(t, review, "/tenant/disk-clean/canaries")
	apply.Set("confirm_scope_id", "canary")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/canaries", apply, http.StatusBadRequest); !strings.Contains(body, "The typed ID does not match.") {
		t.Fatalf("canary with the wrong typed scope:\n%s", body)
	}
	if got := diskCleanRows(t, st, irreversible); got != 0 {
		t.Fatalf("refused canary created %d jobs", got)
	}

	review = diskCleanPost(t, s, "/tenant/disk-clean/canary-preview", webDiskCanaryForm(t, s, hostA, hostB), http.StatusOK)
	apply = diskCleanForm(t, review, "/tenant/disk-clean/canaries")
	apply.Set("confirm_scope_id", "stable")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/canaries", apply, http.StatusOK); !strings.Contains(body, "Canary started on host-a") ||
		!strings.Contains(body, "Devices that wait for the canary and your continue: 1.") {
		t.Fatalf("canary result:\n%s", body)
	}
	if body := diskCleanPost(t, s, "/tenant/disk-clean/canaries", apply, http.StatusOK); !strings.Contains(body, "This canary already started on host-a") {
		t.Fatalf("canary replay:\n%s", body)
	}
	if got := diskCleanRows(t, st, irreversible); got != 1 {
		t.Fatalf("irreversible jobs after canary and replay=%d, want 1", got)
	}
	read, err := st.DiskCleanBoard()
	if err != nil || len(read.Rollouts) != 1 {
		t.Fatalf("board: %+v %v", read, err)
	}
	rollout := read.Rollouts[0].RolloutID
	continuePreview := "/tenant/disk-clean/rollouts/" + rollout + "/continuation-preview"

	// Continue is not offered while the canary job runs.
	if body := diskCleanPost(t, s, continuePreview, url.Values{"reason": {"too early"}}, http.StatusConflict); !strings.Contains(body, "The rollout changed after your preview.") ||
		strings.Contains(body, "/continuations") {
		t.Fatalf("continue preview while the canary runs:\n%s", body)
	}

	succeedWebDiskJob(t, st, webDiskRolloutJob(t, st, hostA), webDiskSummary(t, read.Revisions[0].ConfigDigest), time.Now().UTC().Truncate(time.Second))
	paused := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	for _, want := range []string{
		"Canary passed, waiting to continue", `id="rollout-` + rollout + `"`,
		"Continue starts this revision on the remaining devices (1). Abandon stops here.",
		`formaction="` + continuePreview + `"`,
	} {
		if !strings.Contains(paused, want) {
			t.Errorf("board with a passed canary missing %q", want)
		}
	}
	contReview := diskCleanPost(t, s, continuePreview, url.Values{"reason": {"the canary passed"}}, http.StatusOK)
	for _, want := range []string{
		"<h1>Review continue</h1>", "The canary passed. Continuing starts this revision on the remaining devices (1).",
		`<dd class="mono">` + rollout + `</dd>`, "<dd>host-a (canary)</dd>", "Waiting devices that start now", "Continue rollout",
	} {
		if !strings.Contains(contReview, want) {
			t.Errorf("continue review missing %q", want)
		}
	}
	if got := diskCleanRows(t, st, irreversible); got != 1 {
		t.Fatalf("continue preview created jobs: %d", got)
	}
	continuations := "/tenant/disk-clean/rollouts/" + rollout + "/continuations"
	cont := diskCleanForm(t, contReview, continuations)
	cont.Set("confirm_rollout_id", rollout[:12])
	if body := diskCleanPost(t, s, continuations, cont, http.StatusBadRequest); !strings.Contains(body, "The typed ID does not match.") {
		t.Fatalf("continue with a short rollout ID:\n%s", body)
	}
	cont = diskCleanForm(t, diskCleanPost(t, s, continuePreview, url.Values{"reason": {"the canary passed"}}, http.StatusOK), continuations)
	cont.Set("confirm_rollout_id", rollout)
	if body := diskCleanPost(t, s, continuations, cont, http.StatusOK); !strings.Contains(body, "The rollout continued. Devices now running it: 1.") {
		t.Fatalf("continue result:\n%s", body)
	}
	if body := diskCleanPost(t, s, continuations, cont, http.StatusOK); !strings.Contains(body, "This was already done. Rollout state: Running on the other devices") {
		t.Fatalf("continue replay:\n%s", body)
	}
	if got := diskCleanRows(t, st, irreversible); got != 2 {
		t.Fatalf("irreversible jobs after continue and replay=%d, want 2", got)
	}
	webDiskRolloutJob(t, st, hostB)
	expanding := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	if !strings.Contains(expanding, "Running on the other devices") || !strings.Contains(expanding, "The rollout finishes when these jobs succeed.") ||
		strings.Contains(expanding, `id="rollout-`+rollout+`"`) {
		t.Fatalf("board while the rest runs:\n%s", expanding)
	}
	if body := diskCleanPost(t, s, continuePreview, url.Values{"reason": {"continue twice"}}, http.StatusConflict); strings.Contains(body, "/continuations") {
		t.Fatalf("continue offered twice:\n%s", body)
	}
}

func TestDiskCleanAbandonSaysWhatRanAndStopsTheWaitingDevices(t *testing.T) {
	s, st := newServer(t)
	hostA, hostB := readyWebDiskRollout(t, s, st)
	admin := operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin}
	rollout := startWebDiskCanary(t, s, st, hostA, hostB)
	abandonPreview := "/tenant/disk-clean/rollouts/" + rollout + "/abandonment-preview"
	continuePreview := "/tenant/disk-clean/rollouts/" + rollout + "/continuation-preview"

	// Abandon waits for the running canary job.
	if body := diskCleanPost(t, s, abandonPreview, url.Values{"reason": {"stop now"}}, http.StatusConflict); strings.Contains(body, "/abandonments") {
		t.Fatalf("abandon offered while the canary job runs:\n%s", body)
	}

	rejectWebDiskJob(t, st, webDiskRolloutJob(t, st, hostA))
	blocked := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	for _, want := range []string{
		"Stopped: a cleanup job failed", "Abandon stops this rollout. Devices keep the profile they already have.",
		`action="` + abandonPreview + `"`,
	} {
		if !strings.Contains(blocked, want) {
			t.Errorf("board with a failed canary missing %q", want)
		}
	}
	if strings.Contains(blocked, "continuation-preview") {
		t.Fatal("board offers continue after the canary failed")
	}
	if body := diskCleanPost(t, s, continuePreview, url.Values{"reason": {"continue anyway"}}, http.StatusConflict); strings.Contains(body, "/continuations") {
		t.Fatalf("continue preview after the canary failed:\n%s", body)
	}

	review := diskCleanPost(t, s, abandonPreview, url.Values{"reason": {"the canary failed"}}, http.StatusOK)
	for _, want := range []string{
		"<h1>Review abandon</h1>",
		"Abandoning ends this rollout. Waiting devices never run it. Cleanup that already ran is not undone, and devices keep the profile they already have.",
		"<dt>Already ran</dt><dd>host-a (canary)</dd>", "<dt>Waiting devices that will not run</dt><dd>1</dd>", "Abandon rollout",
	} {
		if !strings.Contains(review, want) {
			t.Errorf("abandon review missing %q", want)
		}
	}
	abandonments := "/tenant/disk-clean/rollouts/" + rollout + "/abandonments"
	apply := diskCleanForm(t, review, abandonments)
	apply.Set("confirm_rollout_id", rollout)
	stale := cloneDiskCleanForm(apply)
	stale.Set("preview_digest", "sha256:"+strings.Repeat("0", 64))
	stale.Set("idempotency_key", "web-disk-clean-abandon-stale-test")
	if body := diskCleanPost(t, s, abandonments, stale, http.StatusPreconditionFailed); !strings.Contains(body, "Preview again") {
		t.Fatalf("stale abandon:\n%s", body)
	}
	if body := diskCleanPost(t, s, abandonments, apply, http.StatusOK); !strings.Contains(body, "Rollout abandoned") {
		t.Fatalf("abandon result:\n%s", body)
	}
	if body := diskCleanPost(t, s, abandonments, apply, http.StatusOK); !strings.Contains(body, "This was already done. Rollout state: Abandoned") {
		t.Fatalf("abandon replay:\n%s", body)
	}
	if got := diskCleanRows(t, st, `SELECT COUNT(*) FROM jobs WHERE irreversible=1 AND machine_id=?`, hostB); got != 0 {
		t.Fatalf("the waiting device got %d cleanup jobs after abandon", got)
	}
	after := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	if !strings.Contains(after, ">Abandoned</span>") {
		t.Fatalf("board after abandon does not show the state:\n%s", after)
	}
	if strings.Contains(after, `id="rollout-`+rollout+`"`) {
		t.Fatal("board still offers actions on an abandoned rollout")
	}
	if body := diskCleanPost(t, s, abandonPreview, url.Values{"reason": {"abandon twice"}}, http.StatusConflict); strings.Contains(body, "/abandonments") {
		t.Fatalf("abandon offered twice:\n%s", body)
	}
}

// TestDiskCleanWritesRefuseGET keeps every disk-clean write off GET, where a
// link preview or prefetch would run it.
func TestDiskCleanWritesRefuseGET(t *testing.T) {
	s, _ := newServer(t)
	mux := http.NewServeMux()
	s.Routes(mux)
	for _, path := range []string{
		"/tenant/disk-clean/profile-preview", "/tenant/disk-clean/profiles",
		"/tenant/disk-clean/dry-run-preview", "/tenant/disk-clean/dry-runs",
		"/tenant/disk-clean/canary-preview", "/tenant/disk-clean/canaries",
		"/tenant/disk-clean/rollouts/r/continuation-preview", "/tenant/disk-clean/rollouts/r/continuations",
		"/tenant/disk-clean/rollouts/r/abandonment-preview", "/tenant/disk-clean/rollouts/r/abandonments",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, verifiedWebRequest(httptest.NewRequest(http.MethodGet, path, nil), "example.com/cap/clawctl-admin"))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("GET %s = %d, want 405", path, rec.Code)
		}
	}
}

// diskCleanPages walks the console steps in acceptLanguage and returns every
// page on the way: each board, each review and each result. Two stable devices
// publish, dry-run and pass; host-a runs the canary, which passes; the admin
// reviews abandon and continue, then continues to host-b.
func diskCleanPages(t *testing.T, acceptLanguage string) []languagePage {
	t.Helper()
	s, st := newServer(t)
	hostA := readyWebDiskMachine(t, st, "host-a", "stable")
	hostB := readyWebDiskMachine(t, st, "host-b", "stable")
	names := diskCleanCapabilities(t)
	board := func(granted operatorauth.CapabilityNames) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		s.Routes(mux)
		req := requestWithCapabilities(http.MethodGet, "/tenant/disk-clean", granted)
		req.Header.Set("Accept-Language", acceptLanguage)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	post := func(path string, form url.Values) *httptest.ResponseRecorder {
		return postFormInLanguage(t, s, path, form, acceptLanguage)
	}
	// An operator types the reason in their own language.
	reason := func(english, chinese string) []string {
		if strings.HasPrefix(acceptLanguage, "zh") {
			return []string{chinese}
		}
		return []string{english}
	}
	var pages []languagePage
	add := func(name string, rec *httptest.ResponseRecorder, status int) *httptest.ResponseRecorder {
		if rec.Code != status {
			t.Fatalf("%s = %d, want %d:\n%s", name, rec.Code, status, rec.Body.String())
		}
		pages = append(pages, languagePage{name: name, response: rec, status: status})
		return rec
	}
	add("empty-board", board(names), http.StatusOK)
	add("profile-refused", post("/tenant/disk-clean/profile-preview", url.Values{
		"scope": {"channel:stable"}, "profile": {"{}"}, "reason": reason("clean week-old temporary files", "清理一週前的暫存檔"),
	}), http.StatusBadRequest)
	publish := add("publish-review", post("/tenant/disk-clean/profile-preview", url.Values{
		"scope": {"channel:stable"}, "profile": {diskCleanStarter(t, s)}, "reason": reason("clean week-old temporary files", "清理一週前的暫存檔"),
	}), http.StatusOK)
	add("published", post("/tenant/disk-clean/profiles", diskCleanForm(t, publish.Body.String(), "/tenant/disk-clean/profiles")), http.StatusOK)
	dryForm := diskCleanForm(t, board(names).Body.String(), "/tenant/disk-clean/dry-run-preview")
	dryForm["machine_id"] = []string{hostA, hostB}
	dryForm["reason"] = reason("dry-run the stable channel", "先預覽穩定頻道")
	dry := add("dry-run-review", post("/tenant/disk-clean/dry-run-preview", dryForm), http.StatusOK)
	add("dry-run-started", post("/tenant/disk-clean/dry-runs", diskCleanForm(t, dry.Body.String(), "/tenant/disk-clean/dry-runs")), http.StatusOK)
	add("board-dry-run-running", board(names), http.StatusOK)
	digest := succeedWebDiskDryRuns(t, st)

	canaryForm := diskCleanForm(t, board(names).Body.String(), "/tenant/disk-clean/canary-preview")
	canaryForm.Set("canary_machine_id", hostA)
	canaryForm["machine_id"] = []string{hostA, hostB}
	canaryForm["reason"] = reason("canary the stable channel", "先在一台機器試穩定頻道")
	canary := add("canary-review", post("/tenant/disk-clean/canary-preview", canaryForm), http.StatusOK)
	wrong := diskCleanForm(t, canary.Body.String(), "/tenant/disk-clean/canaries")
	wrong.Set("confirm_scope_id", "canary")
	add("canary-refused", post("/tenant/disk-clean/canaries", wrong), http.StatusBadRequest)
	apply := diskCleanForm(t, post("/tenant/disk-clean/canary-preview", canaryForm).Body.String(), "/tenant/disk-clean/canaries")
	apply.Set("confirm_scope_id", "stable")
	add("canary-started", post("/tenant/disk-clean/canaries", apply), http.StatusOK)
	add("board-canary-admin", board(names), http.StatusOK)
	add("board-canary-viewer", board(operatorauth.CapabilityNames{View: names.View}), http.StatusOK)

	succeedWebDiskJob(t, st, webDiskRolloutJob(t, st, hostA), webDiskSummary(t, digest), time.Now().UTC().Truncate(time.Second))
	add("board-canary-passed", board(names), http.StatusOK)
	read, err := st.DiskCleanBoard()
	if err != nil || len(read.Rollouts) != 1 {
		t.Fatalf("board: %+v %v", read, err)
	}
	rollout := "/tenant/disk-clean/rollouts/" + read.Rollouts[0].RolloutID
	add("abandon-review", post(rollout+"/abandonment-preview", url.Values{"reason": reason("stop after the canary", "金絲雀後就停")}), http.StatusOK)
	cont := add("continue-review", post(rollout+"/continuation-preview", url.Values{"reason": reason("the canary passed", "金絲雀已通過")}), http.StatusOK)
	contForm := diskCleanForm(t, cont.Body.String(), rollout+"/continuations")
	contForm.Set("confirm_rollout_id", read.Rollouts[0].RolloutID)
	add("continued", post(rollout+"/continuations", contForm), http.StatusOK)
	add("board-expanding", board(names), http.StatusOK)
	return pages
}

func TestDiskCleanPagesRenderInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag, stable string }{
		{"en-US,en;q=0.9", "en", "Stable channel"},
		{"zh-TW,zh;q=0.9", "zh-Hant", "穩定頻道"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			for _, page := range diskCleanPages(t, test.acceptLanguage) {
				body := page.response.Body.String()
				if !strings.Contains(body, "</html>") {
					t.Fatalf("%s is cut short:\n%s", page.name, tail(body, 400))
				}
				if got := submatch(mainLangRE, body); got != test.tag {
					t.Errorf("%s declares <main lang> %q, want %q", page.name, got, test.tag)
				}
				assertOneLanguage(t, page.name, body, test.tag)
				assertRenderedInterfaceCopy(t, page.name, body)
				if page.name == "profile-refused" && !strings.Contains(body, "<b>"+test.stable+"</b>") {
					t.Errorf("%s does not name the scope as %q", page.name, test.stable)
				}
			}
		})
	}
}
