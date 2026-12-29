package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/diskreport"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/restoredrill"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// consolePlace is what a console page selects: a workload of the primary
// rail and, when the page has a second rail, the current item there. Both are
// catalog ids, so the walk reads the same place in English and Chinese.
type consolePlace struct {
	workload workload
	item     string
}

// consolePlaces lists every registered console GET route with its place.
var consolePlaces = map[string]consolePlace{
	"GET /{$}": {workloadDashboard, ""},

	"GET /machines":                   {workloadDevices, "nav.all_devices"},
	"GET /machines/enrollment":        {workloadDevices, "nav.enroll_devices"},
	"GET /machines/join":              {workloadDevices, "nav.join_device"},
	"GET /machines/configuration":     {workloadDevices, "nav.configuration"},
	"GET /machines/host-profile":      {workloadDevices, "nav.configuration"},
	"GET /machines/compliance":        {workloadDevices, "nav.compliance"},
	"GET /ai-policy":                  {workloadDevices, "nav.ai_policy"},
	"GET /ai-policy/roles/{role}":     {workloadDevices, "nav.ai_policy"},
	"GET /readiness":                  {workloadDevices, "nav.readiness"},
	"GET /machines/lifecycle":         {workloadDevices, "nav.registry_cleanup"},
	"GET /updates":                    {workloadDevices, "nav.update_overview"},
	"GET /updates/rings":              {workloadDevices, "nav.update_rings"},
	"GET /updates/rings/{ring}":       {workloadDevices, "nav.update_rings"},
	"GET /machines/{id}":              {workloadDevices, "nav.overview"},
	"GET /machines/{id}/disk":         {workloadDevices, "nav.disk"},
	"GET /machines/{id}/quarantine":   {workloadDevices, "nav.disk"},
	"GET /disk-reports/{id}":          {workloadDevices, "nav.disk"},
	"GET /machines/{id}/timeline":     {workloadDevices, "nav.event_timeline"},
	"GET /machines/{id}/data":         {workloadDevices, "nav.data"},
	"GET /apps":                       {workloadApps, "nav.overview"},
	"GET /apps/artifacts/{id}":        {workloadApps, "nav.installation_packages"},
	"GET /apps/artifact-fetches/{id}": {workloadApps, "nav.operations"},
	"GET /signins":                    {workloadApps, "nav.signins"},
	"GET /deployments":                {workloadApps, "nav.all"},
	"GET /deployments/{id}":           {workloadApps, "nav.overview"},
	"GET /settings/tailnet":           {workloadEndpointSecurity, ""},
	"GET /jobs":                       {workloadAgents, ""},
	"GET /jobs/{id}":                  {workloadAgents, "nav.overview"},
	"GET /jobs/{id}/diagnostics":      {workloadAgents, "nav.diagnostics_bundle"},
	"GET /reports":                    {workloadReports, "nav.reports_overview"},
	"GET /checks":                     {workloadReports, "nav.checks"},
	"GET /reports/changes":            {workloadReports, "nav.changes"},
	"GET /reports/tickets":            {workloadReports, "nav.ticket_usage"},
	"GET /reports/usage":              {workloadReports, "nav.ai_usage"},
	"GET /reports/enrollment":         {workloadReports, "nav.enrollment"},
	"GET /reports/software":           {workloadReports, "nav.software_inventory"},
	"GET /reports/install":            {workloadReports, "nav.installation_status"},
	"GET /reports/errors":             {workloadReports, "nav.errors"},
	"GET /reports/errors/records":     {workloadReports, "nav.errors"},
	"GET /reports/updates":            {workloadReports, "nav.update_status"},
	"GET /reports/profile":            {workloadReports, "nav.published_assigned"},
	"GET /audit":                      {workloadReports, "nav.audit_log"},
	"GET /reports/daily":              {workloadReports, "nav.daily_report"},

	"GET /tenant/maintenance":                     {workloadTenant, "nav.maintenance"},
	"GET /tenant/maintenance/restore-drills/{id}": {workloadTenant, "nav.maintenance"},
	"GET /tenant/usage-alerts":                    {workloadTenant, "nav.usage_alerts"},
	"GET /tenant/offline-alerts":                  {workloadTenant, "nav.offline_alerts"},
	"GET /channels":                               {workloadTenant, "nav.channels"},
	"GET /tenant/disk-policies":                   {workloadTenant, "nav.disk_policies"},
	"GET /tenant/disk-policies/{id}":              {workloadTenant, "nav.disk_policies"},
	"GET /tenant/disk-clean":                      {workloadTenant, "nav.disk_cleanup"},
	"GET /tenant/approvals":                       {workloadTenant, "nav.approvals"},
	"GET /tenant/disk-alerts":                     {workloadTenant, "nav.disk_alerts"},
	"GET /tenant/schedules":                       {workloadTenant, "nav.schedules"},
	"GET /tenant/schedules/new":                   {workloadTenant, "nav.schedules"},
	"GET /tenant/schedules/{id}":                  {workloadTenant, "nav.schedules"},
	"GET /tenant/schedules/{id}/edit":             {workloadTenant, "nav.schedules"},
	"GET /tenant/certificates":                    {workloadTenant, "nav.certificates"},
	"GET /secrets":                                {workloadTenant, "nav.secrets"},
	"GET /tenant/verifiers":                       {workloadTenant, "nav.verifiers"},
	"GET /tenant/verifiers/{id}":                  {workloadTenant, "nav.verifiers"},
	"GET /tenant/data":                            {workloadTenant, "nav.data_disclosure"},
	"GET /tenant/api":                             {workloadTenant, "nav.api_reference"},
	"GET /tenant/network":                         {workloadTenant, "nav.network_requirements"},

	"GET /machines/diagnostics": {workloadSupport, "nav.device_diagnostics"},
	"GET /attention":            {workloadSupport, "nav.attention"},
	"GET /attention/loops":      {workloadSupport, "nav.loops"},
}

// consoleRoutesWithoutShell are GET routes that answer with no console shell.
var consoleRoutesWithoutShell = map[string]string{
	"GET /downloads/agent/{arch}":            "an Agent binary",
	"GET /machines/{id}/terminals/{session}": "the terminal, a full-window page of its own",
}

// consoleQueries are further views that a route's query selects.
var consoleQueries = []struct {
	pattern, query string
	place          consolePlace
}{
	{"GET /machines", "?lifecycle=retired", consolePlace{workloadDevices, "nav.retired"}},
	{"GET /machines", "?state=Degraded", consolePlace{workloadDevices, "nav.all_devices"}},
	{"GET /machines", "?section=findings", consolePlace{workloadDevices, "nav.all_devices"}},
	{"GET /machines/{id}", "?view=bot", consolePlace{workloadDevices, "nav.overview"}},
	{"GET /machines/{id}", "?section=properties", consolePlace{workloadDevices, "nav.properties"}},
	{"GET /apps", "?view=store", consolePlace{workloadApps, "nav.app_catalog"}},
	{"GET /apps", "?view=fetch", consolePlace{workloadApps, "nav.package_fetches"}},
	{"GET /deployments", "?view=stuck", consolePlace{workloadApps, "nav.paused_stuck"}},
	{"GET /jobs", "?section=job-ledger", consolePlace{workloadAgents, ""}},
	{"GET /jobs/{id}", "?section=job-events", consolePlace{workloadAgents, "nav.events"}},
	{"GET /updates", "?section=channel-stable", consolePlace{workloadDevices, "nav.stable"}},
	{"GET /updates", "?section=artifacts", consolePlace{workloadDevices, "nav.update_overview"}},
}

var workloadLabels = map[workload]string{
	workloadDashboard: "shell.nav.dashboard", workloadDevices: "shell.nav.devices",
	workloadApps: "shell.nav.apps", workloadEndpointSecurity: "shell.nav.endpoint_security",
	workloadAgents: "shell.nav.agents", workloadReports: "shell.nav.reports",
	workloadTenant: "shell.nav.tenant", workloadSupport: "shell.nav.support",
}

var (
	currentWorkloadRE = regexp.MustCompile(`class="nav-item on" aria-current="page">\s*<span class="nav-icon"[^>]*>.*?</span><span>([^<]+)</span>`)
	currentRailItemRE = regexp.MustCompile(`aria-current="(?:page|location)">([^<]+)<`)
	railHrefRE        = regexp.MustCompile(`<a href="([^"]+)" class="subnav-item`)
)

// TestEveryConsolePageSelectsOneWorkload walks every registered console GET
// route in English and Traditional Chinese. Each page selects exactly one
// workload of the primary rail and, where it has a second rail, exactly one
// item there; every rail link leads to a page of the same workload, and an
// action result that returns to the page keeps that workload.
func TestEveryConsolePageSelectsOneWorkload(t *testing.T) {
	s, paths := navigationWalkServer(t)
	mux := http.NewServeMux()
	patterns := s.Routes(mux)
	fetch := func(path, language string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := verifiedWebRequest(httptest.NewRequest(http.MethodGet, path, nil), "example.com/cap/clawctl-admin")
		req.Header.Set("Accept-Language", language)
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "</html>") {
			t.Fatalf("GET %s (%s) = %d: %s", path, language, rec.Code, tail(rec.Body.String(), 600))
		}
		return rec.Body.String()
	}

	type request struct {
		pattern, path string
		place         consolePlace
	}
	var requests []request
	walked := map[string]bool{}
	for _, pattern := range patterns {
		method, route, _ := strings.Cut(pattern, " ")
		if method != http.MethodGet || strings.HasPrefix(route, "/v1/") || strings.HasSuffix(route, ".csv") {
			continue
		}
		if _, ok := consoleRoutesWithoutShell[pattern]; ok {
			walked[pattern] = true
			continue
		}
		place, ok := consolePlaces[pattern]
		if !ok {
			t.Errorf("%s has no place in consolePlaces", pattern)
			continue
		}
		walked[pattern] = true
		path, ok := paths[pattern]
		if !ok {
			path = strings.TrimSuffix(route, "{$}")
		}
		requests = append(requests, request{pattern, path, place})
	}
	for _, query := range consoleQueries {
		path, ok := paths[query.pattern]
		if !ok {
			path = strings.TrimPrefix(query.pattern, "GET ")
		}
		requests = append(requests, request{query.pattern + query.query, path + query.query, query.place})
	}
	var stale []string
	for pattern := range consolePlaces {
		if !walked[pattern] {
			stale = append(stale, pattern)
		}
	}
	for pattern := range consoleRoutesWithoutShell {
		if !walked[pattern] {
			stale = append(stale, pattern)
		}
	}
	sort.Strings(stale)
	for _, pattern := range stale {
		t.Errorf("%s is listed but not registered", pattern)
	}

	landed := map[string]string{}
	for _, req := range requests {
		hrefs := map[string][]string{}
		for _, language := range []string{"en", "zh-Hant"} {
			locale := navigationLocaleEnglish
			if language == "zh-Hant" {
				locale = navigationLocaleTraditionalChinese
			}
			body := fetch(req.path, language)
			got := currentWorkloadLabels(body)
			want, err := locale.text(workloadLabels[req.place.workload])
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0] != want {
				t.Errorf("%s (%s) selects workloads %q, want [%q]", req.pattern, language, got, want)
			}
			rail := renderedRail(body)
			switch {
			case req.place.item == "" && rail != "":
				t.Errorf("%s (%s) shows a second rail, want none: %s", req.pattern, language, rail)
			case req.place.item != "":
				wantItem, err := locale.text(req.place.item)
				if err != nil {
					t.Fatal(err)
				}
				current := currentRailItemRE.FindAllStringSubmatch(rail, -1)
				if len(current) != 1 || html.UnescapeString(current[0][1]) != wantItem {
					t.Errorf("%s (%s) marks rail items %q, want [%q]: %s", req.pattern, language, current, wantItem, rail)
				}
			}
			for _, match := range railHrefRE.FindAllStringSubmatch(rail, -1) {
				hrefs[language] = append(hrefs[language], match[1])
			}
		}
		if strings.Join(hrefs["en"], " ") != strings.Join(hrefs["zh-Hant"], " ") {
			t.Errorf("%s rail differs by language: en=%q zh-Hant=%q", req.pattern, hrefs["en"], hrefs["zh-Hant"])
		}
		// A link on a workload's rail keeps the operator in that workload.
		want, _ := navigationLocaleEnglish.text(workloadLabels[req.place.workload])
		for _, href := range hrefs["en"] {
			target, _, _ := strings.Cut(href, "#")
			if _, ok := landed[target]; !ok {
				labels := currentWorkloadLabels(fetch(strings.ReplaceAll(target, "&amp;", "&"), "en"))
				landed[target] = strings.Join(labels, ", ")
			}
			if landed[target] != want {
				t.Errorf("%s rail link %s lands in %q, want %q", req.pattern, href, landed[target], want)
			}
		}
		path, _, _ := strings.Cut(req.path, "?")
		if got := navPlaces[actionNav(path)].Workload; got != req.place.workload {
			t.Errorf("an action result returning to %s selects workload %q, want %q", path, got, req.place.workload)
		}
	}

	// Disk policies and Secrets open only for an administrator, so their rail
	// items do too.
	viewer := renderWithCapabilities(t, s, "/tenant/maintenance", viewerNames(t))
	for _, href := range []string{diskPoliciesBack, "/secrets"} {
		if strings.Contains(renderedRail(viewer), `href="`+href+`"`) {
			t.Errorf("viewer's tenant rail links to %s", href)
		}
	}
}

// TestAppsWorkloadCarriesTheSignInsThatNeedYou shows the number of sign-ins
// waiting for an operator on Apps and on its Sign-ins item, in words for a
// screen reader.
func TestAppsWorkloadCarriesTheSignInsThatNeedYou(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "signin-machine")
	if err := st.RecordSigninHealth(id, []model.AuthHealth{{CLI: "agy", Slot: 1, Account: "ops@example.com", Status: "logged_out"}}, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	for language, words := range map[string]string{"en": "Sign-ins that need you: 1", "zh-Hant": "需要你處理的登入：1"} {
		body := getInLanguage(t, s, "/signins", language)
		if got := strings.Count(body, `<span class="chip" aria-hidden="true">1</span><span class="sr-only">`+words+`</span>`); got != 2 {
			t.Errorf("%s: count shows %d times, want on Apps and on Sign-ins", language, got)
		}
	}
	empty, _ := newServer(t)
	if body := get(t, empty, "/signins"); strings.Contains(body, `class="chip"`) {
		t.Error("a count of zero is shown")
	}
}

func currentWorkloadLabels(body string) []string {
	start := strings.Index(body, `<aside class="sidebar">`)
	if start < 0 {
		return nil
	}
	end := strings.Index(body[start:], `</aside>`)
	var labels []string
	for _, match := range currentWorkloadRE.FindAllStringSubmatch(body[start:start+end], -1) {
		labels = append(labels, html.UnescapeString(match[1]))
	}
	if strings.Count(body[start:start+end], `aria-current=`) != len(labels) {
		labels = append(labels, "(unlabelled current item)")
	}
	return labels
}

func renderedRail(body string) string {
	start := strings.Index(body, `<nav class="subnav"`)
	if start < 0 {
		return ""
	}
	end := strings.Index(body[start:], `</nav>`)
	return body[start : start+end]
}

// navigationWalkServer is a Hub with one of every resource a console page
// shows, and the path of each route that names one.
func navigationWalkServer(t *testing.T) (*Server, map[string]string) {
	t.Helper()
	s, st := newServer(t)
	backups := filepath.Join(t.TempDir(), "backups")
	publishAIWebFixture(t, s, aiWebDraft("client"))
	maintenanceRestoreDrillBackup(t, backups)
	stamp := filepath.Join(t.TempDir(), "restore-drill.stamp")
	service := operator.New(st)
	service.ConfigureRestoreDrill(restoredrill.Runner{BackupsDir: backups, StampPath: stamp, Live: st})
	s.SetOperatorService(service)
	s.SetDrillStampReader(func() (time.Time, bool) { return restoredrill.ReadStamp(stamp) })

	// The restore drill runs on the operator service; the artifact catalog
	// below installs its own, and the drill stays readable from the store.
	preview := postForm(t, s, "/tenant/maintenance/restore-drill-preview", url.Values{"reason": {"walk"}})
	drill := postForm(t, s, "/tenant/maintenance/restore-drills", url.Values{
		"preview_digest":  {hiddenFormValue(t, preview.Body.String(), "preview_digest")},
		"reason":          {hiddenFormValue(t, preview.Body.String(), "reason")},
		"idempotency_key": {hiddenFormValue(t, preview.Body.String(), "idempotency_key")},
		"confirm":         {"VERIFY clawctl-20260911T120000Z-before-web.sqlite"},
	})
	if drill.Code != http.StatusSeeOther {
		t.Fatalf("restore drill=%d %s", drill.Code, drill.Body.String())
	}
	machine := onlineMachine(t, st, "walk-machine")
	enabled := true
	now := time.Now().UTC()
	if err := st.RecordCheckin(machine, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, ScriptV1: true}, now); err != nil {
		t.Fatal(err)
	}
	// A schedule targets a machine with no active job, so it comes first.
	schedulePreview := diskWebRequest(t, s, "POST", schedulesBack+"/preview", scheduleTestForm(machine), scheduleWebPrincipal(), false)
	schedule := diskWebRequest(t, s, "POST", schedulesBack+"/apply", diskWebHidden(t, schedulePreview.Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm"), scheduleWebPrincipal(), false)
	if schedule.Code != http.StatusSeeOther {
		t.Fatalf("schedule=%d %s", schedule.Code, schedule.Body.String())
	}
	job, _, _ := createWebJob(t, st, machine, false)
	deployments, err := st.ListDeployments(now)
	if err != nil || len(deployments) != 1 {
		t.Fatalf("deployments=%d err=%v", len(deployments), err)
	}
	digest, _, _, _ := installWebArtifact(t, s)
	fetch, err := st.ApplyOperatorArtifactFetch(store.OperatorArtifactFetchRequest{
		Name: "openclaw", Version: "2026.9.8", PreviewDigest: "sha256:" + strings.Repeat("a", 64),
		Reason: "walk", IdempotencyKey: "walk-fetch", RequestDigest: "sha256:" + strings.Repeat("b", 64),
	}, func() (store.ArtifactFetchPrepared, error) {
		return store.ArtifactFetchPrepared{
			Name: "openclaw", Version: "2026.9.8", RegistryOrigin: "https://registry.invalid",
			TarballURL: "https://registry.invalid/openclaw.tgz", SHA512Integrity: "sha512-" + strings.Repeat("A", 86) + "==",
			EnginesNode: ">=24", MaxBytes: 1 << 20, CurrentPreviewDigest: "sha256:" + strings.Repeat("a", 64),
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	policy := createDiskWebPolicy(t, s, st)
	desired, revision, err := st.CreateDesiredState("machine", machine, "script_v1", "disk-deep-report-v1", "{}", "walk")
	if err != nil {
		t.Fatal(err)
	}
	reportJob, err := st.CreateJob(machine, desired, revision, store.NewJob{})
	if err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(diskreport.Report{Schema: "disk-deep/v1", Items: []diskreport.Item{}})
	stampText := now.Format(time.RFC3339Nano)
	if _, err := st.DB().Exec(`INSERT INTO disk_reports(id,job_id,machine_id,created_at,completed_at,digest,item_count,metadata) VALUES ('walk-report',?,?,?,?,?,0,?)`,
		reportJob, machine, stampText, stampText, "sha256:"+strings.Repeat("c", 64), string(meta)); err != nil {
		t.Fatal(err)
	}
	verifier, _, err := st.RegisterVerifier(store.VerifierKindFleetPeerAgent, "walk-peer", machine, "")
	if err != nil {
		t.Fatal(err)
	}
	diagnosticsMachine := diagnosticsCapableMachine(t, st, "walk-diagnostics")
	diagnostics, _ := createWebCollectDiagnostics(t, s, diagnosticsMachine, "walk-diagnostics")
	if diagnostics.StatusCode != http.StatusSeeOther {
		t.Fatalf("collect diagnostics=%d", diagnostics.StatusCode)
	}
	s.operator.SetErrorIngestEnabled(true)
	return s, map[string]string{
		"GET /ai-policy/roles/{role}":                 "/ai-policy/roles/client",
		"GET /reports/errors/records":                 "/reports/errors/records?fingerprint=sample",
		"GET /machines/{id}":                          "/machines/" + machine,
		"GET /machines/{id}/disk":                     "/machines/" + machine + "/disk",
		"GET /machines/{id}/quarantine":               "/machines/" + machine + "/quarantine",
		"GET /machines/{id}/timeline":                 "/machines/" + machine + "/timeline",
		"GET /machines/{id}/data":                     "/machines/" + machine + "/data",
		"GET /disk-reports/{id}":                      "/disk-reports/walk-report",
		"GET /jobs/{id}":                              "/jobs/" + job,
		"GET /jobs/{id}/diagnostics":                  diagnostics.Header.Get("Location"),
		"GET /deployments/{id}":                       "/deployments/" + deployments[0].DeploymentID,
		"GET /updates/rings/{ring}":                   "/updates/rings/stable",
		"GET /apps/artifacts/{id}":                    "/apps/artifacts/" + digest,
		"GET /apps/artifact-fetches/{id}":             "/apps/artifact-fetches/" + fetch.Operation.OperationID,
		"GET /tenant/maintenance/restore-drills/{id}": drill.Header().Get("Location"),
		"GET /tenant/disk-policies/{id}":              diskPoliciesBack + "/" + policy.ID,
		"GET /tenant/schedules/{id}":                  schedule.Header().Get("Location"),
		"GET /tenant/schedules/{id}/edit":             schedule.Header().Get("Location") + "/edit",
		"GET /tenant/verifiers/{id}":                  verifiersBack + "/" + verifier.VerifierID,
	}
}
