package web

import (
	"html"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/artifact"
	"github.com/TED-H-com/AI-Intune/internal/artifact/standardfixture"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/restoredrill"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
)

const languageAction = "/preferences/navigation-language"

func languageSwitchForm(t *testing.T, body string) url.Values {
	t.Helper()
	_, rest, found := strings.Cut(body, `action="`+languageAction+`"`)
	fields, _, closed := strings.Cut(rest, "</form>")
	if !found || !closed {
		t.Fatal("missing language form")
	}
	form := url.Values{}
	for _, match := range diskCleanHiddenInput.FindAllStringSubmatch(fields, -1) {
		form.Add(match[1], html.UnescapeString(match[2]))
	}
	return form
}

func TestLanguageReturnAfterForm(t *testing.T) {
	actor := diskWebPrincipal(true, false, "")
	actor.GrantedCapabilities.Operate = scheduleWebPrincipal().GrantedCapabilities.Operate
	actor.ActionMFAAuthorized = true
	for _, group := range []struct {
		name    string
		prepare func(*testing.T, *Server, *store.Store) []languagePost
	}{
		{"devices", deviceLanguagePosts},
		{"settings", settingsLanguagePosts},
		{"schedules", scheduleLanguagePosts},
		{"disk", diskLanguagePosts},
		{"cleanup", cleanupLanguagePosts},
		{"rollout", rolloutLanguagePosts},
		{"fetch", fetchLanguagePosts},
		{"apps", appLanguagePosts},
		{"profiles", profileLanguagePosts},
		{"deployments", deploymentLanguagePosts},
		{"resume", resumeLanguagePosts},
		{"verifiers", verifierLanguagePosts},
	} {
		for _, lang := range []struct{ from, to string }{{"en", "zh-Hant"}, {"zh-Hant", "en"}} {
			t.Run(group.name+"/"+lang.from, func(t *testing.T) {
				s, st := newServer(t)
				for _, tc := range group.prepare(t, s, st) {
					t.Run(tc.path, func(t *testing.T) {
						w := settingsWriteRequest(t, s, "POST", tc.path, tc.form, actor, lang.from)
						if w.Code != tc.status {
							t.Fatalf("%s POST status %d, want %d", tc.path, w.Code, tc.status)
						}
						if tc.path == "/tenant/maintenance/retention/prune-preview" && !strings.Contains(w.Body.String(), `action="/tenant/maintenance/retention/prunes"`) {
							t.Fatal("expected a cleanup review")
						}
						// The page answering a form keeps the section of the form current.
						if _, query, ok := strings.Cut(tc.back, "?"); ok {
							values, err := url.ParseQuery(query)
							if err != nil {
								t.Fatal(err)
							}
							item := "#" + values.Get("section") + `" class="subnav-item`
							if values.Get("section") != "" && strings.Contains(w.Body.String(), item) && !strings.Contains(w.Body.String(), item+` on"`) {
								t.Fatalf("%s does not mark the %s section current", tc.path, values.Get("section"))
							}
						}
						form := languageSwitchForm(t, w.Body.String())
						back := form.Get("return_to")
						// Host profile and verifier registration serve the form by GET on the submission path.
						if back != tc.back || (back == tc.path && tc.path != "/machines/host-profile" && tc.path != "/tenant/verifiers") {
							t.Fatalf("%s return_to = %q, want GET %q", tc.path, back, tc.back)
						}
						switched := postNavigationLocale(t, s, languageAction, form.Encode())
						if switched.Code != 303 || switched.Header().Get("Location") != back || len(switched.Result().Cookies()) != 1 {
							t.Fatalf("language redirect %d to %q", switched.Code, switched.Header().Get("Location"))
						}
						page := getWithNavigationLocale(t, s, back, switched.Result().Cookies()[0])
						if page.Code != 200 || page.Header().Get("Content-Language") != lang.to {
							t.Fatalf("GET %s returned %d %s", back, page.Code, page.Header().Get("Content-Language"))
						}
					})
				}
			})
		}
	}
}

type languagePost struct {
	path   string
	form   url.Values
	back   string
	status int
}

func deviceLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	id := onlineMachine(t, st, "device")
	base := "/machines/" + id
	machine, err := st.GetMachine(id)
	if err != nil {
		t.Fatal(err)
	}
	conflict := onlineMachine(t, st, "rebuilt")
	conflictObservation(t, st, conflict)
	sync := "/machines/" + syncCapableMachine(t, st, "sync")
	diagnostics := "/machines/" + diagnosticsCapableMachine(t, st, "diagnostics")
	pending, _, err := st.CreateEnrollTokenFor("pending", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, issue := previewEnrollForm(t, s, "new-device", "onboard")
	s.SetTailnetStatus(assignedUserWebStatus())
	reason := url.Values{"reason": {"review"}}
	timed := url.Values{"timeout": {"60"}, "reason": {"review"}}
	return []languagePost{
		{"/enrollments/preview", url.Values{"name": {"another-device"}, "monitor_only": {"false"}}, "/machines/enrollment", 200},
		{"/enrollments", issue, "/machines/enrollment", 200},
		{"/machines/enrollment/limit-preview", url.Values{"max_machines": {"50"}, "reason": {"capacity"}}, "/machines/enrollment", 200},
		{"/machines/" + pending + "/revoke-token/preview", reason, "/machines/" + pending + "?section=actions", 200},
		{base + "/display-name-preview", url.Values{"display_name": {"renamed"}, "reason": {"review"}}, base + "?section=actions", 200},
		{base + "/notes-preview", url.Values{"notes": {"device notes"}, "reason": {"review"}}, base + "?section=actions", 200},
		{base + "/assigned-user-preview", url.Values{"user_id": {"42"}, "expected_revision": {"0"}}, base + "?section=actions", 200},
		{"/machines/" + conflict + "/identity-preview", reason, "/machines/" + conflict + "?section=actions", 200},
		{sync + "/device-sync-preview", timed, sync + "?section=actions", 200},
		{diagnostics + "/collect-diagnostics-preview", timed, diagnostics + "?section=actions", 200},
		{base + "/diagnostic-noop-preview", timed, base + "?section=actions", 200},
		{base + "/diagnostic-noop-preview", url.Values{"source": {"diagnostics"}, "timeout": {"60"}, "reason": {"review"}}, "/machines/diagnostics", 200},
		{base + "/lifecycle-preview", url.Values{"desired_state": {"retired"}, "expected_revision": {strconv.FormatInt(machine.LifecycleRevision, 10)}, "reason": {"review"}}, base + "?section=actions", 200},
		{base + "/credential-rotation-preview", reason, base + "?section=actions", 200},
		{base + "/credential-revocation-preview", reason, base + "?section=actions", 200},
		{"/machines/" + pending + "/execution-policy/preview", url.Values{"mode": {"monitor_only"}, "revision": {"1"}, "reason": {"review"}}, "/machines/" + pending, 200},
	}
}

func settingsLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	id := onlineMachine(t, st, "managed")
	s.SetTailnetStatus(tailnet.Status{Available: true, Peers: []tailnet.Peer{{StableID: "phone", Hostname: "phone", OS: "iOS"}}})
	publishConfigurationPolicy(t, s, "managed", 120, 600, "set intervals")
	publishCompliancePolicyWeb(t, s, "managed", url.Values{"rule_checkin_max_age": {"on"}, "max_age_seconds": {"900"}}, "check age")
	assign := url.Values{"scope": {"machine"}, "scope_id": {id}, "policy_id": {"managed"}, "policy_revision": {"1"}, "reason": {"review"}}
	directory := filepath.Join(t.TempDir(), "backups")
	maintenanceRestoreDrillBackup(t, directory)
	s.operator.ConfigureRestoreDrill(restoredrill.Runner{BackupsDir: directory, StampPath: filepath.Join(t.TempDir(), "stamp"), Live: st})
	at := time.Now().UTC().Add(-30 * 24 * time.Hour)
	if err := st.RecordCheckin(id, checkin(at), at); err != nil {
		t.Fatal(err)
	}
	reason := url.Values{"reason": {"review"}}
	bad := url.Values{"unknown": {"field"}}
	return []languagePost{
		{"/machines/configuration/policy-preview", url.Values{"policy_id": {"intervals"}, "checkin_interval_seconds": {"120"}, "observation_interval_seconds": {"600"}, "reason": {"review"}}, "/machines/configuration", 200},
		{"/machines/configuration/assignment-preview", assign, "/machines/configuration", 200},
		{"/machines/compliance/policy-preview", url.Values{"policy_id": {"age"}, "rule_checkin_max_age": {"on"}, "max_age_seconds": {"900"}, "reason": {"review"}}, "/machines/compliance", 200},
		{"/machines/compliance/assignment-preview", assign, "/machines/compliance", 200},
		{"/settings/tailnet/peer-ignore-preview", url.Values{"peer_id": {"phone"}, "action": {"ignore"}, "days": {"30"}, "reason": {"review"}}, "/settings/tailnet", 200},
		{"/tenant/maintenance/retention/prune-preview", reason, "/tenant/maintenance", 200},
		{"/tenant/maintenance/restore-drill-preview", reason, "/tenant/maintenance", 200},
		{"/tenant/offline-alerts/preview", url.Values{"minutes": {"8"}, "reason": {"review"}}, "/tenant/offline-alerts", 200},
		{"/machines/host-profile", bad, "/machines/host-profile", 400},
		{"/channels/test", nil, "/channels", 404},
		{"/channels/save", bad, "/channels", 400},
		{"/signins/start", bad, "/signins", 400},
		{"/signins/session/code", bad, "/signins", 400},
		{"/signins/session/cancel", bad, "/signins", 400},
		{"/signins/notifications", bad, "/signins", 400},
		{"/secrets/test", nil, "/secrets", 404},
	}
}

func scheduleLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	id := onlineMachine(t, st, "scheduled")
	c := checkin(time.Now().UTC())
	c.ScriptV1 = true
	if err := st.RecordCheckin(id, c, c.SentAt); err != nil {
		t.Fatal(err)
	}
	p := scheduleWebPrincipal()
	form := scheduleTestForm(id)
	preview := diskWebRequest(t, s, "POST", schedulesBack+"/preview", form, p, false)
	apply := diskWebHidden(t, preview.Body.String(), "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm")
	result := diskWebRequest(t, s, "POST", schedulesBack+"/apply", apply, p, false)
	if result.Code != 303 {
		t.Fatalf("schedule creation returned %d", result.Code)
	}
	detail := result.Header().Get("Location")
	schedule := strings.TrimPrefix(detail, schedulesBack+"/")
	form.Set("id", schedule)
	form.Set("expected_revision", "1")
	form.Set("cron", "0 13 * * *")
	create := scheduleTestForm(id)
	create.Set("name", "another-probe")
	bad := scheduleTestForm(id)
	bad.Set("cron", "invalid")
	return []languagePost{
		{"/checks/schedules/preview", url.Values{"target": {id}}, "/checks", 200},
		{"/tenant/schedules/preview", create, "/tenant/schedules/new", 200},
		{"/tenant/schedules/preview", bad, "/tenant/schedules/new", 400},
		{"/tenant/schedules/preview", form, detail + "/edit", 200},
		{"/tenant/schedules/preview", url.Values{"id": {schedule}, "operation": {"set-enabled"}, "expected_revision": {"1"}, "enabled": {"false"}, "reason": {"maintenance"}}, detail, 200},
		{detail + "/run-now", nil, detail, 200},
	}
}

func verifierLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	job, verifier, _ := assignmentFixture(t, st)
	peer := onlineMachine(t, st, "verifier")
	register := url.Values{"kind": {store.VerifierKindFleetPeerAgent}, "display_name": {"peer-check"}, "failure_domain": {peer}, "reason": {"review"}}
	preview := postForm(t, s, "/tenant/verifiers/preview", register)
	apply := verifierForm(t, preview.Body.String(), "kind", "display_name", "failure_domain", "reason", "preview_digest", "idempotency_key")
	return []languagePost{
		{"/tenant/verifiers/preview", register, "/tenant/verifiers", 200},
		{"/tenant/verifiers", apply, "/tenant/verifiers", 200},
		{"/tenant/verifiers/" + verifier.VerifierID + "/revocation-preview", url.Values{"reason": {"review"}}, "/tenant/verifiers/" + verifier.VerifierID, 200},
		{"/jobs/" + job + "/verifier-assignment-preview", url.Values{"verifier_id": {verifier.VerifierID}, "reason": {"review"}}, "/jobs/" + job, 200},
	}
}

func TestRenderLanguageReturn(t *testing.T) {
	s, _ := newServer(t)
	for _, tc := range []struct{ name, method, back, want string }{
		{"missing", "POST", "", "/"},
		{"external", "POST", "//example.com", "/"},
		{"fragment", "POST", "/machines#actions", "/"},
		{"other method", "PUT", "/machines", "/machines"},
		{"get", "GET", "/machines", "/jobs?state=running"},
		{"head", "HEAD", "/machines", "/jobs?state=running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.render(w, httptest.NewRequest(tc.method, "/jobs?state=running", nil), "dashboard.html", page{ReturnTo: tc.back})
			if got := languageSwitchForm(t, w.Body.String()).Get("return_to"); got != tc.want {
				t.Fatalf("return_to = %q, want %q", got, tc.want)
			}
		})
	}
}

// A refusal after a form marks the section of the page that holds the form,
// not the section the page would choose on its own.
func TestRefusalAfterFormKeepsTheFormSection(t *testing.T) {
	s, _ := newServer(t)
	const back = "/machines/0123456789abcdef0123456789abcdef?section=apps-and-credentials"
	w := httptest.NewRecorder()
	s.renderStatus(w, httptest.NewRequest("POST", "/machines/0123456789abcdef0123456789abcdef/package-removal-preview", nil), 400, "action.html", page{
		ReturnTo: back, Nav: actionNav(back),
		Action: &actionResult{Back: back, Status: &actionStatus{Headline: localized("nav.actions")}},
	})
	if body := w.Body.String(); !strings.Contains(body, `#apps-and-credentials" class="subnav-item on"`) || strings.Contains(body, `#actions" class="subnav-item on"`) {
		t.Fatal("the refusal does not keep the section of its form current")
	}
}

func diskLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	policy := createDiskWebPolicy(t, s, st)
	a := createDiskWebApproval(t, s, st, "language-review")
	create := diskWebEditForm()
	create.Set("id", "new-policy")
	edit := diskWebEditForm()
	edit.Set("expected_revision", "1")
	edit.Set("warn_percent", "82")
	runID := onlineMachine(t, st, "disk-schedule")
	runPage := "/machines/" + runID + "/disk"
	id := onlineMachine(t, st, "disk-device")
	base := "/machines/" + id
	now := time.Now().UTC()
	now = now.Add(time.Second)
	c := checkin(now)
	c.ScriptV1, c.DiskOpsV2 = true, true
	if err := st.RecordCheckin(runID, c, now); err != nil {
		t.Fatal(err)
	}
	schedule := url.Values{"action": {"schedule"}, "scope": {"deep"}, "policy_id": {policy.ID}, "hour": {"8"}, "minute": {"30"}, "reason": {"review"}}
	preview := postForm(t, s, runPage+"/actions", schedule)
	apply := diskCleanForm(t, preview.Body.String(), runPage+"/actions")
	if w := postForm(t, s, runPage+"/actions", apply); w.Code != 303 {
		t.Fatalf("disk schedule status %d", w.Code)
	}
	schedules, err := st.ScheduleList()
	if err != nil || len(schedules) != 1 {
		t.Fatalf("disk schedule count %d, err %v", len(schedules), err)
	}
	d := model.BlockDevice{Type: "disk", Path: "/dev/nvme1n1", KName: "nvme1n1", Serial: "example", Model: "Example", SizeBytes: 2 << 30}
	batch := model.ObservationBatch{MeasuredAt: now, BlockDevices: []model.BlockDevice{d}, Readiness: &model.ReadinessFacts{ServiceUser: "agent", Config: model.ReadinessConfig{AutoRemediate: true}}}
	if err := st.RecordObservation(id, batch, now); err != nil {
		t.Fatal(err)
	}
	stamp := now.Format(time.RFC3339)
	if _, err := st.DB().Exec("INSERT INTO disk_alerts(id,machine_id,condition_key,severity,opened_at,last_reading) VALUES('review-me',?,'mount:example:critical','critical',?,?)", id, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec("INSERT INTO disk_ownership(machine_id,scope,state,revision,changed_at) VALUES (?,'user','hub-owned',1,?) ON CONFLICT(machine_id,scope) DO UPDATE SET state='hub-owned',revision=1", id, stamp); err != nil {
		t.Fatal(err)
	}
	report := "/disk-reports/report-actions"
	digest := diskReportForActions(t, st, id, policy)
	selection := url.Values{"report_digest": {digest}, "single_item": {"candidate-1"}, "action": {"quarantine"}, "reason": {"review"}}
	review := postForm(t, s, report+"/actions", selection)
	manifest := hiddenFormValue(t, review.Body.String(), "manifest_id")
	if _, err := st.DB().Exec("INSERT INTO disk_quarantine VALUES (?,'candidate-1',?,'quarantined','{}','[1,2]',?,?,?,4096)", manifest, id, stamp, now.Add(store.QuarantineTTL).Format(time.RFC3339), stamp); err != nil {
		t.Fatal(err)
	}
	return []languagePost{
		{"/tenant/disk-policies/preview", create, "/tenant/disk-policies", 200},
		{"/tenant/disk-policies/preview", edit, "/tenant/disk-policies/disk-default", 200},
		{"/tenant/approvals/preview", url.Values{"id": {a.ID}, "decision": {"approved"}, "reason": {"review"}}, "/tenant/approvals", 200},
		{"/tenant/disk-alerts/ack/preview", url.Values{"id": {"review-me"}, "reason": {"review"}}, "/tenant/disk-alerts", 200},
		{base + "/disks/approve", url.Values{"device": {d.Path}, "mount_point": {"/data"}, "fstype": {"ext4"}, "label": {"data"}, "owner": {"agent"}}, base, 200},
		{base + "/disk/ownership", url.Values{"action": {"rollback"}, "scope": {"user"}, "revision": {"1"}, "reason": {"review"}}, base + "/disk", 200},
		{runPage + "/actions", url.Values{"action": {"cleanup"}, "policy_id": {policy.ID}, "scope": {"user"}, "reason": {"review"}}, runPage, 200},
		{runPage + "/actions", url.Values{"action": {"run-now"}, "schedule_id": {schedules[0].ID}}, runPage, 200},
		{report + "/actions", selection, report, 200},
		{base + "/quarantine/restore", url.Values{"quarantine_id": {manifest}, "item_ids": {"candidate-1"}, "reason": {"restore"}}, base + "/quarantine", 200},
	}
}

func cleanupLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	hostA, hostB := readyWebDiskRollout(t, s, st)
	const board = "/tenant/disk-clean"
	dry := diskCleanForm(t, get(t, s, board), board+"/dry-run-preview")
	dry["machine_id"] = []string{hostA, hostB}
	dry.Set("reason", "review")
	canary := webDiskCanaryForm(t, s, hostA, hostB)
	return []languagePost{
		{board + "/profile-preview", url.Values{"scope": {"channel:stable"}, "profile": {diskCleanStarter(t, s)}, "reason": {"review"}}, board, 200},
		{board + "/dry-run-preview", dry, board, 200},
		{board + "/canary-preview", canary, board, 200},
	}
}

func rolloutLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	hostA, hostB := readyWebDiskRollout(t, s, st)
	const board = "/tenant/disk-clean"
	rollout := board + "/rollouts/" + startWebDiskCanary(t, s, st, hostA, hostB)
	read, err := st.DiskCleanBoard()
	if err != nil {
		t.Fatal(err)
	}
	succeedWebDiskJob(t, st, webDiskRolloutJob(t, st, hostA), webDiskSummary(t, read.Revisions[0].ConfigDigest), time.Now().UTC().Truncate(time.Second))
	reason := url.Values{"reason": {"review"}}
	return []languagePost{
		{rollout + "/continuation-preview", reason, board, 200},
		{rollout + "/abandonment-preview", reason, board, 200},
	}
}

func fetchLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	s.artifactOperator = &fakeArtifactWebOperator{preview: operator.ArtifactFetchPreviewResult{
		SchemaVersion: operator.ArtifactFetchPreviewSchemaVersion, PolicyVersion: artifact.FetchPolicyVersion, SourceKind: artifact.ArtifactSourceNPM,
		PreviewedAt: time.Now().UTC(), Name: "openclaw", Version: "2026.9.8", RegistryOrigin: artifact.ProductionRegistryOrigin,
		MaxBytes: artifact.DefaultArtifactMaxBytes, PreviewDigest: "sha256:" + strings.Repeat("c", 64), EnqueueAllowed: true, Blockers: []string{},
	}}
	return []languagePost{
		{"/apps/artifact-fetches/preview", url.Values{"name": {"openclaw"}, "version": {"2026.9.8"}, "reason": {"review"}}, "/apps?view=fetch", 200},
	}
}

func appLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	apply := prepareDefaultProfiles(t, s)
	node := writeCatalogWebArtifact(t, s.artifactsDir, "node-runtime", "24.21.0", "")
	id := removableMachine(t, st, "apps")
	reason := url.Values{"reason": {"review"}}
	return []languagePost{
		{"/apps/store/packages/preview", url.Values{"artifact_sha256": {node.SHA256}, "reason": {"review"}}, "/apps?view=store", 200},
		{"/apps/store/packages/preview", nil, "/apps?view=store", 400},
		{"/apps/profiles/default-preview", reason, "/apps?view=profiles", 200},
		{"/apps/profiles/default", apply, "/apps?view=profiles", 200},
		{"/apps/packages/claude-code/removal-preview", url.Values{"scope_type": {"machine"}, "scope_id": {id}, "reason": {"review"}}, "/machines/" + id + "?section=apps-and-credentials", 200},
	}
}

func deploymentLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	d, _, _ := webDeployment(t, st, "canary", "first", "second")
	_, record := attachVerifiedDeploymentMaterial(t, s, st, d)
	create := url.Values{"channel": {"canary"}, "version": {record.Version}, "artifact_sha256": {record.SHA256}, "batch_size": {"1"}, "execution_timeout_seconds": {"600"}, "irreversible": {"false"}, "reason": {"review"}}
	previous := cloneDiskCleanForm(create)
	previous.Set("from_deployment", d.DeploymentID)
	expedite := cloneDiskCleanForm(create)
	expedite.Set("channel", "stable")
	detail := "/deployments/" + d.DeploymentID
	const ring = "/updates/rings/canary"
	const stable = "/updates/rings/stable"
	reason := url.Values{"reason": {"review"}}
	pause := postForm(t, s, ring+"/pause-preview", reason)
	soakForm := url.Values{"business_days": {"2"}, "reason": {"review"}}
	soak := postForm(t, s, stable+"/soak-preview", soakForm)
	rows := []languagePost{
		{"/deployments/preview", create, "/deployments?view=new", 200},
		{"/deployments/preview", previous, detail + "?section=deployment-actions", 200},
		{"/deployments/expedite-preview", expedite, "/deployments?view=new", 200},
		{ring + "/pause-preview", reason, ring, 200},
		{ring + "/pause", ringPauseApplyForm(t, pause.Body.String(), true), ring, 200},
		{stable + "/soak-preview", soakForm, stable, 200},
		{stable + "/soak", ringSoakApplyForm(t, soak.Body.String()), stable, 200},
	}
	for _, op := range []string{"pause", "abandon", "continue", "retry", "skip-failed-batch"} {
		rows = append(rows, languagePost{detail + "/" + op + "-preview", reason, detail + "?section=deployment-actions", 200})
	}
	return rows
}

func resumeLanguagePosts(t *testing.T, s *Server, _ *store.Store) []languagePost {
	const ring = "/updates/rings/canary"
	pause := postForm(t, s, ring+"/pause-preview", url.Values{"reason": {"review"}})
	if w := postForm(t, s, ring+"/pause", ringPauseApplyForm(t, pause.Body.String(), true)); w.Code != 200 {
		t.Fatalf("pause status %d", w.Code)
	}
	resume := postForm(t, s, ring+"/resume-preview", nil)
	return []languagePost{
		{ring + "/resume-preview", nil, ring, 200},
		{ring + "/resume", ringPauseApplyForm(t, resume.Body.String(), false), ring, 200},
	}
}

func prepareDefaultProfiles(t *testing.T, s *Server) url.Values {
	t.Helper()
	dir := t.TempDir()
	for name, version := range map[string]string{"claude-code": "2.0.10", "codex": "0.155.1", "grok": "1.0.40", "antigravity": "1.2.14", "bat-server": "3.2.10"} {
		standardfixture.Write(t, dir, name, version)
	}
	s.SetArtifactsDir(dir)
	reason := url.Values{"reason": {"review"}}
	preview := postForm(t, s, "/apps/profiles/default-preview", reason)
	apply := diskWebHidden(t, preview.Body.String(), "reason", "preview_digest", "idempotency_key")
	apply.Set("confirm_profile_set", operator.DefaultProfileSetID)
	return apply
}

func profileLanguagePosts(t *testing.T, s *Server, st *store.Store) []languagePost {
	apply := prepareDefaultProfiles(t, s)
	if w := postForm(t, s, "/apps/profiles/default", apply); w.Code != 200 {
		t.Fatalf("publish profiles status %d", w.Code)
	}
	target := onlineMachine(t, st, "assignment")
	return []languagePost{
		{"/apps/profiles/preview", url.Values{"profile_id": {"example"}, "revision": {"1"}, "package": {"claude-code@2.0.10"}, "reason": {"review"}}, "/apps?view=profiles", 200},
		{"/apps/profile-assignments/preview", url.Values{"machine_id": {target}, "profile": {"default-ai-clis-linux@1"}, "reason": {"review"}}, "/apps?view=assignments", 200},
	}
}
