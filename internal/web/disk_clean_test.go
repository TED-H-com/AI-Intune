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
	if strings.Contains(empty, `action="/tenant/disk-clean/`) || strings.Contains(empty, "/v1/operator/disk-clean") {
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
		`href="/tenant/disk-clean?edit=machine%3a` + hostA + `#publish"`, "<code>/v1/operator/disk-clean</code>",
	} {
		if !strings.Contains(running, want) {
			t.Errorf("admin board missing %q", want)
		}
	}

	succeedWebDiskDryRuns(t, st)
	canary := openWebDiskCanary(t, st, "machine", hostA, published.Revision, hostA, []string{hostA})
	board := renderWithCapabilities(t, s, "/tenant/disk-clean", viewer)
	for _, want := range []string{"Passed", canary.RolloutID[:12], "Canary running", "Jobs still running: 1"} {
		if !strings.Contains(board, want) {
			t.Errorf("board with a rollout missing %q", want)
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

// TestDiskCleanWritesRefuseGET keeps every disk-clean write off GET, where a
// link preview or prefetch would run it.
func TestDiskCleanWritesRefuseGET(t *testing.T) {
	s, _ := newServer(t)
	mux := http.NewServeMux()
	s.Routes(mux)
	for _, path := range []string{
		"/tenant/disk-clean/profile-preview", "/tenant/disk-clean/profiles",
		"/tenant/disk-clean/dry-run-preview", "/tenant/disk-clean/dry-runs",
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
// publish, dry-run and pass; then a canary opened through the API shows on the
// board for a viewer and an admin.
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
	succeedWebDiskDryRuns(t, st)
	read, err := st.DiskCleanBoard()
	if err != nil || len(read.Revisions) != 1 {
		t.Fatalf("board: %+v %v", read, err)
	}
	openWebDiskCanary(t, st, "channel", "stable", read.Revisions[0].Revision, hostA, []string{hostA, hostB})
	add("board-canary-admin", board(names), http.StatusOK)
	add("board-canary-viewer", board(operatorauth.CapabilityNames{View: names.View}), http.StatusOK)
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
