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
	if strings.Contains(empty, "<form class=\"disk-form\"") || strings.Contains(empty, `action="/tenant/disk-clean/`) {
		t.Fatal("viewer received a disk-clean write form")
	}

	hostA := readyWebDiskMachine(t, st, "host-a", "")
	published := publishWebDiskProfile(t, st, hostA)
	dry := applyWebDiskDryRun(t, st, hostA, published.Revision)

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
	for _, want := range []string{`action="/tenant/disk-clean/dry-run-preview"`, `action="/tenant/disk-clean/profile-preview"`, `href="/tenant/disk-clean?edit=machine%3a` + hostA + `#publish"`} {
		if !strings.Contains(running, want) {
			t.Errorf("admin board missing %q", want)
		}
	}
	if strings.Contains(running, `action="/tenant/disk-clean/canary-preview"`) {
		t.Fatal("admin board offers a canary before any dry run passed")
	}

	succeedWebDiskJob(t, st, dry.JobIDs[0], webDiskSummary(t, published.ConfigDigest), time.Now().UTC().Truncate(time.Second))
	passed := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	if !strings.Contains(passed, `action="/tenant/disk-clean/canary-preview"`) || !strings.Contains(passed, "Passed") {
		t.Fatalf("admin board does not offer the canary after a passed dry run:\n%s", passed)
	}

	chinese := getInLanguage(t, s, "/tenant/disk-clean", "zh-Hant")
	for _, want := range []string{"<h1>磁碟清理</h1>", "機器 host-a，第 1 版", "只回報，不刪檔", "通過"} {
		if !strings.Contains(chinese, want) {
			t.Errorf("Traditional Chinese board missing %q", want)
		}
	}
	maintenance := get(t, s, "/tenant/maintenance")
	if !strings.Contains(maintenance, `<a href="/tenant/disk-clean">`) {
		t.Fatal("maintenance board does not link to the disk-clean page")
	}
}

func TestDiskCleanPublishPreviewChangesNothingAndApplyReplays(t *testing.T) {
	s, st := newServer(t)
	hostA := readyWebDiskMachine(t, st, "host-a", "")
	desired := `SELECT COUNT(*) FROM desired_state`
	audit := `SELECT COUNT(*) FROM audit_log`
	beforeDesired, beforeAudit := diskCleanRows(t, st, desired), diskCleanRows(t, st, audit)

	profile := diskCleanStarter(t, s)
	invalid := diskCleanPost(t, s, "/tenant/disk-clean/profile-preview", url.Values{
		"scope": {"machine:" + hostA}, "profile": {strings.Replace(profile, `"tmp_age_days": 7`, `"tmp_age_days": 0`, 1)}, "reason": {"publish"},
	}, http.StatusBadRequest)
	if !strings.Contains(invalid, "The profile is not valid: tmp_age_days") {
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

	if body := diskCleanPost(t, s, "/tenant/disk-clean/profiles", form, http.StatusOK); !strings.Contains(body, "Revision 1 published") {
		t.Fatalf("publish result:\n%s", body)
	}
	if body := diskCleanPost(t, s, "/tenant/disk-clean/profiles", form, http.StatusOK); !strings.Contains(body, "Revision 1 was already published") {
		t.Fatalf("publish replay:\n%s", body)
	}
	if got := diskCleanRows(t, st, desired); got != beforeDesired+1 {
		t.Fatalf("publish and replay desired rows: %d -> %d", beforeDesired, got)
	}
}

func TestDiskCleanRolloutMovesThroughDryRunCanaryAndContinue(t *testing.T) {
	s, st := newServer(t)
	hostA := readyWebDiskMachine(t, st, "host-a", "stable")
	hostB := readyWebDiskMachine(t, st, "host-b", "stable")
	publishWebDiskClean(t, s, "channel:stable")
	admin := operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin}

	board := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	dryForm := diskCleanForm(t, board, "/tenant/disk-clean/dry-run-preview")
	dryForm["machine_id"] = []string{hostA, hostB}
	dryForm.Set("reason", "dry-run the stable channel")
	jobs := `SELECT COUNT(*) FROM jobs`
	beforeJobs := diskCleanRows(t, st, jobs)
	dryReview := diskCleanPost(t, s, "/tenant/disk-clean/dry-run-preview", dryForm, http.StatusOK)
	if !strings.Contains(dryReview, "Devices in this dry run: 2.") || !strings.Contains(dryReview, "host-a, host-b") {
		t.Fatalf("dry-run review:\n%s", dryReview)
	}
	if got := diskCleanRows(t, st, jobs); got != beforeJobs {
		t.Fatalf("dry-run preview created jobs: %d -> %d", beforeJobs, got)
	}
	dryApply := diskCleanForm(t, dryReview, "/tenant/disk-clean/dry-runs")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/dry-runs", dryApply, http.StatusOK); !strings.Contains(body, "Dry run started. Devices running it: 2.") {
		t.Fatalf("dry-run result:\n%s", body)
	}
	if body := diskCleanPost(t, s, "/tenant/disk-clean/dry-runs", dryApply, http.StatusOK); !strings.Contains(body, "This dry run already started. Devices running it: 2.") {
		t.Fatalf("dry-run replay:\n%s", body)
	}
	read, err := st.DiskCleanBoard()
	if err != nil || len(read.Revisions) != 1 {
		t.Fatalf("board: %+v %v", read, err)
	}
	digest := read.Revisions[0].ConfigDigest
	now := time.Now().UTC().Truncate(time.Second)
	var dryJobs []string
	rows, err := st.DB().Query(`SELECT job_id FROM jobs WHERE irreversible=0 ORDER BY job_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		dryJobs = append(dryJobs, id)
	}
	rows.Close()
	if len(dryJobs) != 2 {
		t.Fatalf("dry-run jobs=%v", dryJobs)
	}
	for _, id := range dryJobs {
		succeedWebDiskJob(t, st, id, webDiskSummary(t, digest), now)
	}

	page := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	canaryForm := diskCleanForm(t, page, "/tenant/disk-clean/canary-preview")
	canaryForm.Set("canary_machine_id", hostA)
	canaryForm["machine_id"] = []string{hostA, hostB}
	canaryForm.Set("reason", "canary host-a")
	canaryReview := diskCleanPost(t, s, "/tenant/disk-clean/canary-preview", canaryForm, http.StatusOK)
	if !strings.Contains(canaryReview, "host-a runs this revision first. Devices that wait until you continue: 1.") ||
		!strings.Contains(canaryReview, `name="confirm_scope_id" autocomplete="off" required`) {
		t.Fatalf("canary review:\n%s", canaryReview)
	}
	canaryApply := diskCleanForm(t, canaryReview, "/tenant/disk-clean/canaries")
	canaryApply.Set("confirm_scope_id", "canary")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/canaries", canaryApply, http.StatusBadRequest); !strings.Contains(body, "The typed ID does not match") {
		t.Fatalf("wrong canary confirmation:\n%s", body)
	}
	if got := diskCleanRows(t, st, `SELECT COUNT(*) FROM maintenance_rollouts`); got != 0 {
		t.Fatalf("wrong confirmation opened a rollout: %d", got)
	}
	canaryApply.Set("confirm_scope_id", "stable")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/canaries", canaryApply, http.StatusConflict); !strings.Contains(body, "already used for a different request") {
		t.Fatalf("refused key reused with another confirmation:\n%s", body)
	}
	canaryReview = diskCleanPost(t, s, "/tenant/disk-clean/canary-preview", canaryForm, http.StatusOK)
	canaryApply = diskCleanForm(t, canaryReview, "/tenant/disk-clean/canaries")
	canaryApply.Set("confirm_scope_id", "stable")
	if body := diskCleanPost(t, s, "/tenant/disk-clean/canaries", canaryApply, http.StatusOK); !strings.Contains(body, "Canary started on host-a") {
		t.Fatalf("canary result:\n%s", body)
	}

	running := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	if !strings.Contains(running, "Canary running") || strings.Contains(running, "continuation-preview") || strings.Contains(running, "abandonment-preview") {
		t.Fatalf("board while the canary job runs:\n%s", running)
	}
	rollouts, err := st.DiskCleanBoard()
	if err != nil || len(rollouts.Rollouts) != 1 {
		t.Fatalf("rollouts: %+v %v", rollouts, err)
	}
	rollout := rollouts.Rollouts[0]
	var canaryJob string
	if err := st.DB().QueryRow(`SELECT job_id FROM maintenance_rollout_targets WHERE rollout_id=? AND machine_id=?`, rollout.RolloutID, hostA).Scan(&canaryJob); err != nil {
		t.Fatal(err)
	}
	succeedWebDiskJob(t, st, canaryJob, webDiskSummary(t, digest), now.Add(time.Second))

	paused := renderWithCapabilities(t, s, "/tenant/disk-clean", admin)
	if !strings.Contains(paused, "Canary passed, waiting to continue") || !strings.Contains(paused, "Continue starts this revision on the remaining devices (1)") {
		t.Fatalf("board after the canary passed:\n%s", paused)
	}
	var stored string
	if err := st.DB().QueryRow(`SELECT state FROM maintenance_rollouts WHERE rollout_id=?`, rollout.RolloutID).Scan(&stored); err != nil || stored != "canary" {
		t.Fatalf("reading the board wrote the rollout: %s %v", stored, err)
	}
	continuePath := "/tenant/disk-clean/rollouts/" + rollout.RolloutID + "/continuation-preview"
	continueReview := diskCleanPost(t, s, continuePath, url.Values{"reason": {"continue to host-b"}}, http.StatusOK)
	if !strings.Contains(continueReview, "Continuing starts this revision on the remaining devices (1)") {
		t.Fatalf("continue review:\n%s", continueReview)
	}
	applyPath := "/tenant/disk-clean/rollouts/" + rollout.RolloutID + "/continuations"
	continueApply := diskCleanForm(t, continueReview, applyPath)
	continueApply.Set("confirm_rollout_id", "wrong")
	if body := diskCleanPost(t, s, applyPath, continueApply, http.StatusBadRequest); !strings.Contains(body, "The typed ID does not match") {
		t.Fatalf("wrong continue confirmation:\n%s", body)
	}
	continueReview = diskCleanPost(t, s, continuePath, url.Values{"reason": {"continue to host-b"}}, http.StatusOK)
	continueApply = diskCleanForm(t, continueReview, applyPath)
	continueApply.Set("confirm_rollout_id", rollout.RolloutID)
	if body := diskCleanPost(t, s, applyPath, continueApply, http.StatusOK); !strings.Contains(body, "The rollout continued. Devices now running it: 1.") {
		t.Fatalf("continue result:\n%s", body)
	}
	if body := diskCleanPost(t, s, applyPath, continueApply, http.StatusOK); !strings.Contains(body, "Rollout state: Running on the other devices") {
		t.Fatalf("continue replay:\n%s", body)
	}
	if got := diskCleanRows(t, st, `SELECT COUNT(*) FROM jobs WHERE irreversible=1`); got != 2 {
		t.Fatalf("apply jobs after continue=%d", got)
	}
}

func TestDiskCleanAbandonRefusesAStalePreviewAndShowsBlockers(t *testing.T) {
	s, st := newServer(t)
	hostA := readyWebDiskMachine(t, st, "host-a", "")
	published := publishWebDiskProfile(t, st, hostA)
	dry := applyWebDiskDryRun(t, st, hostA, published.Revision)
	now := time.Now().UTC().Truncate(time.Second)
	succeedWebDiskJob(t, st, dry.JobIDs[0], webDiskSummary(t, published.ConfigDigest), now)

	canaryReview := diskCleanPost(t, s, "/tenant/disk-clean/canary-preview", url.Values{
		"scope_type": {"machine"}, "scope_id": {hostA}, "revision": {"1"},
		"canary_machine_id": {hostA}, "reason": {"canary the only machine"},
	}, http.StatusOK)
	canaryApply := diskCleanForm(t, canaryReview, "/tenant/disk-clean/canaries")
	canaryApply.Set("confirm_scope_id", hostA)
	diskCleanPost(t, s, "/tenant/disk-clean/canaries", canaryApply, http.StatusOK)
	board, err := st.DiskCleanBoard()
	if err != nil || len(board.Rollouts) != 1 {
		t.Fatalf("board: %+v %v", board, err)
	}
	rollout := board.Rollouts[0]
	refused := postForm(t, s, "/tenant/disk-clean/rollouts/"+rollout.RolloutID+"/abandonment-preview", url.Values{"reason": {"stop"}})
	if refused.Code != http.StatusConflict || !strings.Contains(html.UnescapeString(refused.Body.String()), "The rollout changed after your preview") {
		t.Fatalf("abandon preview while the canary job runs = %d:\n%s", refused.Code, refused.Body.String())
	}
	var canaryJob string
	if err := st.DB().QueryRow(`SELECT job_id FROM maintenance_rollout_targets WHERE rollout_id=?`, rollout.RolloutID).Scan(&canaryJob); err != nil {
		t.Fatal(err)
	}
	succeedWebDiskJob(t, st, canaryJob, webDiskSummary(t, published.ConfigDigest), now.Add(time.Second))

	base := "/tenant/disk-clean/rollouts/" + rollout.RolloutID
	continueReview := diskCleanPost(t, s, base+"/continuation-preview", url.Values{"reason": {"finish"}}, http.StatusOK)
	if !strings.Contains(continueReview, "Continuing finishes the rollout") {
		t.Fatalf("one-machine continue review:\n%s", continueReview)
	}
	abandonReview := diskCleanPost(t, s, base+"/abandonment-preview", url.Values{"reason": {"stop here"}}, http.StatusOK)
	abandon := diskCleanForm(t, abandonReview, base+"/abandonments")
	abandon.Set("confirm_rollout_id", rollout.RolloutID)
	if body := diskCleanPost(t, s, base+"/abandonments", abandon, http.StatusOK); !strings.Contains(body, "Rollout abandoned") {
		t.Fatalf("abandon result:\n%s", body)
	}
	if body := diskCleanPost(t, s, base+"/abandonments", abandon, http.StatusOK); !strings.Contains(body, "Rollout state: Abandoned") {
		t.Fatalf("abandon replay:\n%s", body)
	}
	stale := diskCleanForm(t, continueReview, base+"/continuations")
	stale.Set("confirm_rollout_id", rollout.RolloutID)
	if body := diskCleanPost(t, s, base+"/continuations", stale, http.StatusPreconditionFailed); !strings.Contains(body, "Preview again") {
		t.Fatalf("stale continue after abandon:\n%s", body)
	}
	after := renderWithCapabilities(t, s, "/tenant/disk-clean", operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin})
	if !strings.Contains(after, "Abandoned") || strings.Contains(after, "abandonment-preview") {
		t.Fatalf("board after abandon:\n%s", after)
	}

	hostB := onlineMachine(t, st, "host-b")
	if err := st.SetMachineChannel(hostB, "canary"); err != nil {
		t.Fatal(err)
	}
	publishWebDiskClean(t, s, "channel:canary")
	page := renderWithCapabilities(t, s, "/tenant/disk-clean", operatorauth.CapabilityNames{Admin: diskCleanCapabilities(t).Admin})
	form := diskCleanForm(t, page, "/tenant/disk-clean/dry-run-preview")
	if form.Get("scope_id") != "canary" {
		t.Fatalf("first dry-run form is for %v, want the canary channel", form)
	}
	form.Set("machine_id", hostB)
	form.Set("reason", "dry-run a machine without disk-clean")
	blocked := diskCleanPost(t, s, "/tenant/disk-clean/dry-run-preview", form, http.StatusOK)
	if !strings.Contains(blocked, "Some devices cannot run this yet") || !strings.Contains(blocked, "has not confirmed it can run disk cleanup") ||
		strings.Contains(blocked, `action="/tenant/disk-clean/dry-runs"`) {
		t.Fatalf("blocked dry-run review:\n%s", blocked)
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

// diskCleanPages walks one rollout in acceptLanguage and returns every page
// on the way: the board as viewer and admin, each review, each result and a
// refusal. Two stable devices pass a dry run, host-a runs the canary and it
// passes, so the board offers continue and abandon.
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
		if status == 0 {
			status = http.StatusOK
		}
		if rec.Code != status {
			t.Fatalf("%s = %d, want %d:\n%s", name, rec.Code, status, rec.Body.String())
		}
		pages = append(pages, languagePage{name: name, response: rec, status: status})
		return rec
	}
	add("empty-board", board(names), 0)
	publish := add("publish-review", post("/tenant/disk-clean/profile-preview", url.Values{
		"scope": {"channel:stable"}, "profile": {diskCleanStarter(t, s)}, "reason": reason("clean week-old temporary files", "清理一週前的暫存檔"),
	}), 0)
	add("published", post("/tenant/disk-clean/profiles", diskCleanForm(t, publish.Body.String(), "/tenant/disk-clean/profiles")), 0)
	dryForm := diskCleanForm(t, board(names).Body.String(), "/tenant/disk-clean/dry-run-preview")
	dryForm["machine_id"] = []string{hostA, hostB}
	dryForm["reason"] = reason("dry-run the stable channel", "先預覽穩定頻道")
	dry := add("dry-run-review", post("/tenant/disk-clean/dry-run-preview", dryForm), 0)
	add("dry-run-started", post("/tenant/disk-clean/dry-runs", diskCleanForm(t, dry.Body.String(), "/tenant/disk-clean/dry-runs")), 0)
	add("board-dry-run-running", board(names), 0)
	read, err := st.DiskCleanBoard()
	if err != nil || len(read.Revisions) != 1 {
		t.Fatalf("board: %+v %v", read, err)
	}
	digest := read.Revisions[0].ConfigDigest
	now := time.Now().UTC().Truncate(time.Second)
	rows, err := st.DB().Query(`SELECT job_id FROM jobs WHERE irreversible=0`)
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
	for _, id := range jobs {
		succeedWebDiskJob(t, st, id, webDiskSummary(t, digest), now)
	}
	canaryForm := diskCleanForm(t, board(names).Body.String(), "/tenant/disk-clean/canary-preview")
	canaryForm.Set("canary_machine_id", hostA)
	canaryForm["machine_id"] = []string{hostA, hostB}
	canaryForm["reason"] = reason("canary host-a first", "先讓 host-a 試")
	canary := add("canary-review", post("/tenant/disk-clean/canary-preview", canaryForm), 0)
	wrong := diskCleanForm(t, canary.Body.String(), "/tenant/disk-clean/canaries")
	wrong.Set("confirm_scope_id", "canary")
	add("canary-refused", post("/tenant/disk-clean/canaries", wrong), http.StatusBadRequest)
	canary = post("/tenant/disk-clean/canary-preview", canaryForm)
	apply := diskCleanForm(t, canary.Body.String(), "/tenant/disk-clean/canaries")
	apply.Set("confirm_scope_id", "stable")
	add("canary-started", post("/tenant/disk-clean/canaries", apply), 0)
	add("board-canary-running", board(names), 0)
	read, err = st.DiskCleanBoard()
	if err != nil || len(read.Rollouts) != 1 {
		t.Fatalf("rollouts: %+v %v", read, err)
	}
	rollout := read.Rollouts[0].RolloutID
	var canaryJob string
	if err := st.DB().QueryRow(`SELECT job_id FROM maintenance_rollout_targets WHERE rollout_id=? AND machine_id=?`, rollout, hostA).Scan(&canaryJob); err != nil {
		t.Fatal(err)
	}
	succeedWebDiskJob(t, st, canaryJob, webDiskSummary(t, digest), now.Add(time.Second))
	add("board-paused-admin", board(names), 0)
	add("board-paused-viewer", board(operatorauth.CapabilityNames{View: names.View}), 0)
	base := "/tenant/disk-clean/rollouts/" + rollout
	add("abandon-review", post(base+"/abandonment-preview", url.Values{"reason": reason("stop after the canary", "金絲雀之後停止")}), 0)
	review := add("continue-review", post(base+"/continuation-preview", url.Values{"reason": reason("clean host-b too", "也清理 host-b")}), 0)
	cont := diskCleanForm(t, review.Body.String(), base+"/continuations")
	cont.Set("confirm_rollout_id", rollout)
	add("continued", post(base+"/continuations", cont), 0)
	add("board-expanding", board(names), 0)
	return pages
}

func TestDiskCleanPagesRenderInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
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
			}
		})
	}
}
