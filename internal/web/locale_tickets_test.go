package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// TestTicketPagesRenderInTheRequestLanguage walks ticket usage and the pages
// that used to pair Traditional Chinese with English labels, in each locale.
// Each page must say which language it is in and show nothing from the other
// language apart from data such as device names and agent output.
func TestTicketPagesRenderInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			for _, page := range ticketLanguagePages(t, test.acceptLanguage) {
				body := page.response.Body.String()
				if page.response.Code != page.status || !strings.Contains(body, "</html>") {
					t.Fatalf("%s = %d, want %d:\n%s", page.name, page.response.Code, page.status, tail(body, 400))
				}
				for label, got := range map[string]string{
					"Content-Language": page.response.Result().Header.Get("Content-Language"),
					"<html lang>":      submatch(htmlLangRE, body),
					"<main lang>":      submatch(mainLangRE, body),
				} {
					if got != test.tag {
						t.Errorf("%s declares %s %q, want %q", page.name, label, got, test.tag)
					}
				}
				assertOneLanguage(t, page.name, body, test.tag)
				text := html.UnescapeString(body)
				for _, want := range page.says {
					if want := mustText(t, locale, want.ID, want.Args...); !strings.Contains(text, want) {
						t.Errorf("%s does not say %q", page.name, want)
					}
				}
			}
		})
	}
}

func ticketLanguagePages(t *testing.T, acceptLanguage string) []machineFlowLanguagePage {
	t.Helper()
	get := func(s *Server, path string) *httptest.ResponseRecorder {
		return getWithLanguage(t, s, path, nil, acceptLanguage)
	}
	empty, _ := newServer(t)
	s, st := newServer(t)
	ticketUsageFleet(t, st)
	profile, profileStore := newServer(t)
	appliance, _, err := profileStore.CreateEnrollTokenFor("profile-appliance", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	signins := signinLanguageFleet(t)
	admin := func(s *Server, method, path string, form url.Values) *httptest.ResponseRecorder {
		return adminRequestInLanguage(t, s, method, path, form, acceptLanguage)
	}
	approvals, policy := approvalLanguageLedger(t, true)
	frozen, frozenPolicy := approvalLanguageLedger(t, false)
	return []machineFlowLanguagePage{
		{"approvals", http.StatusOK, admin(approvals, http.MethodGet, "/tenant/approvals", nil), []localizedText{
			localized("approvals.summary"), localized("approvals.state.expired"),
			localized("approvals.operation.usage_advice"), localized("approvals.item.policy_revision", policy.ID, policy.Revision),
			localized("approvals.approve"), localized("approvals.monitor_only"),
		}},
		{"approvals, disk changes off", http.StatusOK, admin(frozen, http.MethodGet, "/tenant/approvals", nil), []localizedText{
			localized("approvals.summary"), localized("disk.writes_off"), localized("approvals.state.expired"),
			localized("approvals.item.policy_revision", frozenPolicy.ID, frozenPolicy.Revision), localized("approvals.monitor_only"),
		}},
		{"approvals, viewer", http.StatusOK, principalRequestInLanguage(t, approvals, http.MethodGet, "/tenant/approvals?state=expired&operation=restore", nil,
			diskWebPrincipal(false, false, ""), acceptLanguage),
			[]localizedText{localized("approvals.empty"), localized("approvals.admin_only")}},
		{"sign-ins", http.StatusOK, admin(signins, http.MethodGet, "/signins", nil), []localizedText{
			localized("signins.summary"), localized("signins.state.waiting_for_code"), localized("signins.send_code"),
			localized("signins.reason.timeout"), localized("signins.state.logged_out"), localized("signins.sign_in_all"),
			localized("signins.healthy", 1), localized("machine.profile.monitor_only"), localized("signins.notifications"),
		}},
		{"sign-ins, viewer", http.StatusOK, get(signins, "/signins"),
			[]localizedText{localized("signins.summary"), localized("signins.state.expiring")}},
		{"device profile review", http.StatusOK, admin(profile, http.MethodPost, "/machines/"+appliance+"/execution-policy/preview", url.Values{
			"mode": {"monitor_only"}, "revision": {"1"}, "reason": {"protect appliance"},
		}), []localizedText{localized("machine.profile.review.monitor_only_effect"), localized("machine.profile.review.reason", "protect appliance")}},
		{"ticket usage, empty", http.StatusOK, get(empty, "/reports/tickets"),
			[]localizedText{localized("tickets.summary"), localized("tickets.empty"), localized("tickets.evidence.run_outcome.value")}},
		{"ticket usage", http.StatusOK, get(s, "/reports/tickets?days=14"), []localizedText{
			localized("tickets.scheduling_off.next"), localized("tickets.period.days", 14),
			localized("tickets.metric.reporting.note", 1, 5), localized("tickets.row.error_runs", 7),
			localized("tickets.row.errors_shown", 5, 6), localized("tickets.evidence.no_provider.value", 2),
		}},
	}
}

// adminRequestInLanguage is a request from a local administrator who
// passed MFA moments ago, with an Accept-Language header.
func adminRequestInLanguage(t *testing.T, s *Server, method, path string, form url.Values, acceptLanguage string) *httptest.ResponseRecorder {
	t.Helper()
	p := diskWebPrincipal(true, true, "fixture")
	p.MFAVerifiedAt = time.Now()
	return principalRequestInLanguage(t, s, method, path, form, p, acceptLanguage)
}

func principalRequestInLanguage(t *testing.T, s *Server, method, path string, form url.Values, p operatorauth.Principal, acceptLanguage string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	s.Routes(mux)
	r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Language", acceptLanguage)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, operatorauth.WithPrincipal(r, p))
	return w
}

// signinLanguageFleet has one sign-in waiting for a code, one that timed
// out, accounts that need signing in on two devices, one healthy account and
// a monitor-only device.
func signinLanguageFleet(t *testing.T) *Server {
	t.Helper()
	s, st := newServer(t)
	now := time.Now().UTC()
	for id, health := range map[string][]model.AuthHealth{
		"signin-a":       {{CLI: "agy", Slot: 1, Account: "person@example.com", Status: "logged_out"}, {CLI: "codex", Slot: 1, Status: "ok", LastSuccessAt: &now}},
		"signin-b":       {{CLI: "agy", Slot: 1, Account: "person@example.com", Status: "expiring", Reason: "token expires soon"}},
		"signin-monitor": {{CLI: "agy", Slot: 1, Account: "person@example.com", Status: "logged_out"}},
	} {
		if err := st.UpsertMachine(store.Machine{MachineID: id, DisplayName: "Example " + id, OS: "linux", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordSigninHealth(id, health, now); err != nil {
			t.Fatal(err)
		}
	}
	for machine, update := range map[string]model.SigninUpdate{
		"signin-a": {State: "waiting_for_code", URL: "https://accounts.example.com/device"},
		"signin-b": {State: "failed", Reason: "timeout"},
	} {
		session, err := st.StartSignin(context.Background(), machine, "agy", 1, store.AuditEntry{})
		if err != nil {
			t.Fatal(err)
		}
		st.SigninCommands(machine)
		update.ID = session.ID
		if err := st.UpdateSignin(machine, update); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB().Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id='signin-monitor'`); err != nil {
		t.Fatal(err)
	}
	return s
}

// approvalLanguageLedger has pending, approved, rejected and expired
// approvals, one of them for usage advice and one on a monitor-only device,
// with disk changes on or off.
func approvalLanguageLedger(t *testing.T, writes bool) (*Server, store.OpsPolicy) {
	t.Helper()
	s, st := newServer(t)
	policy := createDiskWebPolicy(t, s, st)
	st.ConfigureDiskOpsV2Writes(writes)
	now := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"approval-host", "approval-monitor"} {
		if err := st.UpsertMachine(store.Machine{MachineID: id, DisplayName: id, OS: "linux", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, row := range []struct {
		id, state, machine, operation string
		created                       time.Time
	}{
		{"approval-pending", "pending", "approval-host", "quarantine", now},
		{"approval-expired", "pending", "approval-host", "safe-clean", now.Add(-time.Hour)},
		{"approval-advice", "approved", "approval-host", "usage-recommendation-v1", now},
		{"approval-monitor", "rejected", "approval-monitor", "delete", now},
	} {
		var decider, decided any
		if row.state != "pending" {
			decider, decided = "example-admin", now.Format(time.RFC3339)
		}
		if _, err := st.DB().Exec(`INSERT INTO ops_approvals(id,state,actor,machine_id,operation,policy_id,policy_revision,policy_digest,item_digest,created_at,deadline,decision_actor,decided_at)
VALUES(?,?,'example-admin',?,?,?,?,?,?,?,?,?,?)`, row.id, row.state, row.machine, row.operation, policy.ID, policy.Revision, policy.Digest, digest,
			row.created.Format(time.RFC3339), row.created.Add(30*time.Minute).Format(time.RFC3339), decider, decided); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB().Exec(`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id='approval-monitor'`); err != nil {
		t.Fatal(err)
	}
	return s, policy
}

// ticketUsageFleet is five expected devices, one of them reporting, and a
// provider whose runs carry more error variants than the page lists.
func ticketUsageFleet(t *testing.T, st *store.Store) {
	t.Helper()
	id := onlineMachine(t, st, "ticket-host")
	for _, name := range []string{"ticket-quiet-1", "ticket-quiet-2", "ticket-quiet-3", "ticket-quiet-4"} {
		enroll(t, st, name, time.Now().UTC().Add(-time.Hour))
	}
	received := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	insert := func(observation, provider, measured, errorText string) {
		t.Helper()
		if _, err := st.DB().Exec(`INSERT INTO ticket_occupancy_observation
(observation_id,machine_id,provider,measured_at,received_at,occupant_evidence,agent_id,process_alive,run_status,last_error_text,source)
VALUES(?,?,?,?,?,?,?,?,?,?,?)`, observation, id, provider, measured, received, "run", "ticket-agent", 0, "ok", errorText, "cron_run_logs"); err != nil {
			t.Fatal(err)
		}
	}
	for i, errorText := range []string{"", "rate limit exceeded", "quota exhausted", "unauthorized", "timeout", "upstream reset", "bad gateway", "rate limit exceeded"} {
		insert("ticket-run-"+string(rune('a'+i)), "openai", received, errorText)
	}
	insert("ticket-run-malformed", "openai", "not-a-time", "")
	// The newest OpenClaw observation of each device carries the count of runs
	// without a provider.
	latest := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	if _, err := st.DB().Exec(`INSERT INTO observed_state(observation_id,machine_id,measured_at,received_at,kind,subject,payload,source)
VALUES('ticket-openclaw',?,?,?,'openclaw','','{"db":{"occupancy_rows_no_provider":2}}','agent')`, id, latest, latest); err != nil {
		t.Fatal(err)
	}
}

// Check the localized refusal pages alongside plain CSV and server errors.
func TestTicketPlainErrorsFollowTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	broken, brokenStore := newServer(t)
	if _, err := brokenStore.DB().Exec(`DROP TABLE ticket_occupancy_observation`); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		server *Server
		path   string
		status int
		id     string
	}{
		{s, "/reports/tickets?days=0", http.StatusBadRequest, "link.tickets.period"},
		{s, "/reports/tickets.csv?unknown=1", http.StatusBadRequest, "tickets.query_invalid"},
		{s, "/reports/tickets?days=31", http.StatusBadRequest, "link.tickets.period"},
		{broken, "/reports/tickets", http.StatusInternalServerError, "errors.internal"},
		{s, "/machines?limit=0", http.StatusBadRequest, "link.machine_limit"},
		{s, "/machines/missing-machine", http.StatusNotFound, "action.refusal.machine_not_found"},
		{s, "/jobs/missing-job", http.StatusNotFound, "jobs.detail.not_found"},
	} {
		for _, tag := range []string{"en", "zh-Hant"} {
			rec := getWithLanguage(t, test.server, test.path, nil, tag)
			want := mustTextOf(t, queryFilterText(test.id), navigationLocale(tag))
			if rec.Code != test.status || rec.Header().Get("Content-Language") != tag ||
				!refusalMatches(rec, test.path, want) {
				t.Errorf("%s %s: status=%d Content-Language=%q body=%q, want %d %q", tag, test.path, rec.Code,
					rec.Header().Get("Content-Language"), rec.Body.String(), test.status, want)
			}
		}
	}
}

// TestRefusalPagesFollowTheRequestLanguage covers the refusal pages that
// deployments, certificates, loops and disk setup return, which used to pass
// fixed text to a page declared Traditional Chinese.
func TestRefusalPagesFollowTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	machine := onlineMachine(t, st, "refusal-host")
	create := url.Values{"channel": {"canary"}, "version": {"1.2.3"}, "artifact_sha256": {strings.Repeat("a", 64)},
		"batch_size": {"0"}, "execution_timeout_seconds": {"60"}, "irreversible": {"false"}}
	control := url.Values{"preview_digest": {"sha256:x"}, "expected_control_revision": {"one"}, "expected_opened_batch": {"0"},
		"idempotency_key": {"refusal-key"}, "confirm_channel": {"canary"}}
	for _, test := range []struct {
		path   string
		form   url.Values
		status int
		says   []localizedText
	}{
		{"/deployments/preview", create, http.StatusBadRequest,
			[]localizedText{localized("deployment.refusal.create_preview"), localized("deployment.form.batch_size")}},
		{"/deployments/missing-deployment/skip-failed-batch-preview", url.Values{"reason": {""}}, http.StatusBadRequest,
			[]localizedText{localized("deployment.refusal.skip_preview"), localized("deployment.refusal.skip_reason")}},
		{"/deployments/missing-deployment/continue", control, http.StatusBadRequest,
			[]localizedText{localized("deployment.refusal.action"), localized("deployment.form.revision")}},
		{"/attention/loops", url.Values{"action": {"policy"}, "threshold": {"0"}, "window_seconds": {"60"}}, http.StatusBadRequest,
			[]localizedText{localized("flows.loops.update_failed"), localized("settings_write.refusal.incomplete")}},
		{"/attention/loops", url.Values{"action": {"policy"}, "threshold": {"0"}, "window_seconds": {"60"}, "idempotency_key": {"refusal-loop"}, "expected_revision": {"1"}}, http.StatusBadRequest,
			[]localizedText{localized("flows.loops.update_failed"), localized("loops.refusal.bounds")}},
		{"/attention/loops", url.Values{"action": {"policy"}, "threshold": {"10"}, "window_seconds": {"60"}, "idempotency_key": {"refusal-loop-stale"}, "expected_revision": {"7"}}, http.StatusConflict,
			[]localizedText{localized("flows.loops.update_failed"), localized("settings_write.refusal.changed")}},
		{"/attention/loops", url.Values{"action": {"resolve"}, "id": {"424242"}, "idempotency_key": {"refusal-loop-missing"}, "expected_revision": {"1"}}, http.StatusBadRequest,
			[]localizedText{localized("flows.loops.update_failed"), localized("loops.refusal.not_found")}},
		{"/tenant/certificates", url.Values{"operation": {"delete"}, "id": {"missing-monitor"}, "revision": {"1"}}, http.StatusBadRequest,
			[]localizedText{localized("flows.certificates.save_failed"), localized("flows.certificates.refusal.reload")}},
		{"/tenant/certificates", url.Values{"operation": {"delete"}, "id": {"missing-monitor"}, "revision": {"1"}, "idempotency_key": {"refusal-certificate"}}, http.StatusNotFound,
			[]localizedText{localized("flows.certificates.save_failed"), localized("flows.certificates.refusal.not_found")}},
		{"/machines/" + machine + "/disks/approve", url.Values{"device": {"/dev/sdz"}}, http.StatusBadRequest,
			[]localizedText{localized("flows.disk_setup.failed")}},
	} {
		for _, tag := range []string{"en", "zh-Hant"} {
			rec := adminRequestInLanguage(t, s, http.MethodPost, test.path, test.form, tag)
			body := rec.Body.String()
			if rec.Code != test.status || rec.Header().Get("Content-Language") != tag || submatch(htmlLangRE, body) != tag {
				t.Errorf("%s %s: status=%d Content-Language=%q <html lang>=%q, want %d:\n%s", tag, test.path, rec.Code,
					rec.Header().Get("Content-Language"), submatch(htmlLangRE, body), test.status, tail(body, 400))
				continue
			}
			assertOneLanguage(t, tag+" "+test.path, body, tag)
			for _, want := range test.says {
				if want := mustText(t, navigationLocale(tag), want.ID, want.Args...); !strings.Contains(html.UnescapeString(body), want) {
					t.Errorf("%s %s does not say %q", tag, test.path, want)
				}
			}
		}
	}
}
