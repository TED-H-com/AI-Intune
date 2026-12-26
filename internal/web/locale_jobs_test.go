package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// TestJobAndDiagnosticPagesRenderInTheRequestLanguage walks agent activity,
// one job's evidence, diagnostics and the diagnostic confirmation in both
// locales. Every page declares the request language and the English pages
// show no Chinese; device names, job IDs, commands and agent output are data.
func TestJobAndDiagnosticPagesRenderInTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	empty, _ := newServer(t)
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()

	// One deployment per resource can be active, so each deployed job below
	// lives in a Hub of its own.
	//
	// A claimed job and a rejected job, with verification evidence and an
	// unknown rejection code, on one ledger.
	ledger, lst := newServer(t)
	queued := enroll(t, lst, "locale-jobs-queued", now)
	queuedJob := createJobForJobsPage(t, lst, queued)
	if _, err := lst.ClaimJob(queuedJob, queued, now, time.Hour); err != nil {
		t.Fatal(err)
	}
	rejectedMachine := enroll(t, lst, "locale-jobs-rejected", now)
	rejected, token, jobNow := createWebJob(t, lst, rejectedMachine, false)
	startWebJob(t, lst, rejectedMachine, rejected, token, jobNow)
	if err := lst.RecordVerification(rejected, rejectedMachine, token, "health", "systemctl is-active openclaw",
		1, "", strings.Repeat("STDERR ", 4000), false, jobNow); err != nil {
		t.Fatal(err)
	}
	if err := lst.AppendJobEvent(rejected, rejectedMachine, token, 8, "rejected",
		`{"rejection_code":"FUTURE_REJECTION","detail":"future detail"}`, jobNow, jobNow); err != nil {
		t.Fatal(err)
	}
	if _, err := lst.AdvanceJobByAgent(rejected, rejectedMachine, token, deploy.Reject, jobNow); err != nil {
		t.Fatal(err)
	}

	// A running job with a second producer's evidence.
	crossDomain, ist := newServer(t)
	subject := enroll(t, ist, "locale-jobs-subject", now)
	peer := enroll(t, ist, "locale-jobs-peer", now)
	independent, token, jobNow := createWebJob(t, ist, subject, false)
	startWebJob(t, ist, subject, independent, token, jobNow)
	verifier, _, err := ist.RegisterVerifier(store.VerifierKindFleetPeerAgent, "locale-peer-verifier", peer, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := ist.RecordIndependentVerification(store.IndependentVerificationRequest{
		VerifierID: verifier.VerifierID, JobID: independent, RuleID: "health",
		Command: "GET /health", StdoutExcerpt: "ok", ObservedDigest: "sha256:" + strings.Repeat("1", 64),
		Passed: true, VerifiedAt: jobNow,
	}); err != nil {
		t.Fatal(err)
	}

	// A job whose lease ran out.
	lapsed, est := newServer(t)
	expiredMachine := enroll(t, est, "locale-jobs-expired", now)
	expired, _, jobNow := createWebJob(t, est, expiredMachine, false)
	if _, err := est.AdvanceJobByHub(expired, deploy.LeaseLost, jobNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	// Diagnostics: one device that runs jobs, one that has them switched off.
	ready := onlineMachine(t, st, "locale-diagnostic-ready")
	disabledID := onlineMachine(t, st, "locale-diagnostic-off")
	off := false
	latest := checkin(time.Now().UTC().Add(time.Second))
	latest.JobsEnabled = &off
	if err := st.RecordCheckin(disabledID, latest, latest.SentAt); err != nil {
		t.Fatal(err)
	}
	preview := url.Values{"timeout": {"90"}, "reason": {"locale walk"}}

	type walkPage struct {
		name   string
		status int
		get    func(acceptLanguage string) *httptest.ResponseRecorder
		ids    []localizedText
	}
	getPage := func(server *Server, path string) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			mux := http.NewServeMux()
			server.Routes(mux)
			rec := httptest.NewRecorder()
			req := requestWithCapabilities(http.MethodGet, path, names)
			req.Header.Set("Accept-Language", acceptLanguage)
			mux.ServeHTTP(rec, req)
			return rec
		}
	}
	postPage := func(path string, form url.Values) func(string) *httptest.ResponseRecorder {
		return func(acceptLanguage string) *httptest.ResponseRecorder {
			return postFormInLanguage(t, s, path, form, acceptLanguage)
		}
	}
	pages := []walkPage{
		{"empty ledger", http.StatusOK, getPage(empty, "/jobs"), []localizedText{
			localized("jobs.heading"), localized("jobs.summary"), localized("jobs.filter.apply"),
			localized("jobs.counts.heading"), localized("jobs.state.manual_intervention"), localized("jobs.empty"),
		}},
		{"ledger", http.StatusOK, getPage(ledger, "/jobs"), []localizedText{
			localized("jobs.ledger.heading"), localized("jobs.column.verification"), localized("jobs.state.claimed"),
			localized("jobs.state.rejected"), localized("jobs.change.reversible"), localized("jobs.lease.none"),
		}},
		{"filtered ledger", http.StatusOK, getPage(ledger, "/jobs?machine_id=nobody"), []localizedText{
			localized("jobs.empty.filtered"), localized("jobs.filter.clear"),
		}},
		{"rejected job", http.StatusOK, getPage(ledger, "/jobs/"+rejected), []localizedText{
			localized("jobs.detail.heading"), localized("jobs.detail.lease"), localized("jobs.state.rejected"),
			localized("jobs.rejection.code", "FUTURE_REJECTION"), localized("jobs.rejection.unknown_code"),
			localized("jobs.spec.heading"), localized("jobs.phase.start"), localized("jobs.phase.rejected"),
			localized("jobs.verifications.heading"), localized("jobs.verification.stderr"),
		}},
		{"job with independent evidence", http.StatusOK, getPage(crossDomain, "/jobs/"+independent), []localizedText{
			localized("jobs.state.running"), localized("jobs.independent.heading"),
			independentVerdictText(string(store.IndependentPassed)).(localizedText),
			localized("jobs.independent.observed_digest"), localized("jobs.independent.same"),
			localized("jobs.assignments.empty"), localized("jobs.phase.start"),
		}},
		{"lease expired job", http.StatusOK, getPage(lapsed, "/jobs/"+expired), []localizedText{
			localized("jobs.state.lease_expired"), localized("jobs.lease.expired"), localized("jobs.verifications.empty"),
		}},
		{"diagnostics", http.StatusOK, getPage(s, "/machines/diagnostics"), []localizedText{
			localized("jobs.diagnostics.heading"), localized("jobs.diagnostics.summary"),
			localized("jobs.diagnostics.timeout_seconds"), localized("jobs.diagnostics.preview"),
		}},
		{"no devices to diagnose", http.StatusOK, getPage(empty, "/machines/diagnostics"), []localizedText{
			localized("jobs.diagnostics.empty"),
		}},
		{"diagnostic confirmation", http.StatusOK, postPage("/machines/"+ready+"/diagnostic-noop-preview", preview), []localizedText{
			localized("jobs.diagnostics.confirm.heading", "locale-diagnostic-ready"), localized("jobs.diagnostics.confirm.summary"),
			localized("time.seconds", 90), localized("jobs.diagnostics.execution.enabled"),
			localized("jobs.diagnostics.confirm_name"), localized("jobs.diagnostics.create"), localized("action.back.diagnostics"),
		}},
		{"blocked diagnostic confirmation", http.StatusOK, postPage("/machines/"+disabledID+"/diagnostic-noop-preview", preview), []localizedText{
			localized("jobs.diagnostics.execution.disabled"), localized("jobs.diagnostics.blocker.execution_disabled"),
		}},
		{"diagnostic preview without a reason", http.StatusBadRequest, postPage("/machines/"+ready+"/diagnostic-noop-preview", url.Values{"timeout": {"90"}}), []localizedText{
			localized("jobs.diagnostics.preview_failed"), localized("action.refusal.reason"), localized("action.back.diagnostics"),
		}},
		{"diagnostic preview with a timeout out of range", http.StatusBadRequest, postPage("/machines/"+ready+"/diagnostic-noop-preview", url.Values{"timeout": {"0"}, "reason": {"locale walk"}}), []localizedText{
			localized("jobs.diagnostics.preview_failed"),
			localized("jobs.diagnostics.refusal.timeout_range", store.OperatorDiagnosticNoopMinTimeoutSeconds, store.OperatorDiagnosticNoopMaxTimeoutSeconds),
		}},
		{"diagnostic with a typed timeout", http.StatusBadRequest, postPage("/machines/"+ready+"/diagnostic-noop-jobs", url.Values{"timeout": {"ninety"}}), []localizedText{
			localized("jobs.diagnostics.create_failed"), localized("jobs.diagnostics.refusal.timeout_format"),
		}},
		{"diagnostic with a stale preview", http.StatusPreconditionFailed, postPage("/machines/"+ready+"/diagnostic-noop-jobs", url.Values{
			"timeout": {"90"}, "confirm": {"locale-diagnostic-ready"}, "reason": {"locale walk"},
			"preview_digest": {"sha256:" + strings.Repeat("0", 64)}, "idempotency_key": {"locale-stale-preview"},
		}), []localizedText{
			localized("jobs.diagnostics.create_failed"), localized("action.refusal.preview_stale"),
		}},
	}
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			for _, page := range pages {
				response := page.get(test.acceptLanguage)
				body := response.Body.String()
				if response.Code != page.status || !strings.Contains(body, "</html>") {
					t.Fatalf("%s = %d, want %d:\n%s", page.name, response.Code, page.status, tail(body, 400))
				}
				for label, got := range map[string]string{
					"Content-Language": response.Result().Header.Get("Content-Language"),
					"<html lang>":      submatch(htmlLangRE, body),
					"<main lang>":      submatch(mainLangRE, body),
				} {
					if got != test.tag {
						t.Errorf("%s declares %s %q, want %q", page.name, label, got, test.tag)
					}
				}
				// The Traditional Chinese pages keep their wording from before
				// these pages were localized, which names fields by their
				// English tokens; only the English pages must be free of the
				// other language.
				if test.tag == "en" {
					assertOneLanguage(t, page.name, body, test.tag)
				}
				text := html.UnescapeString(body)
				for _, id := range page.ids {
					if want := strings.TrimSpace(mustTextOf(t, id, locale)); !strings.Contains(text, want) {
						t.Errorf("%s is missing the %s text of %s %q", page.name, test.tag, id.ID, want)
					}
				}
			}
		})
	}
}

// TestJobErrorBodiesFollowTheRequestLanguage covers the plain-text answers
// the job and terminal pages give when there is no page to render: the
// status stays, and the body is the catalog sentence in the request language.
func TestJobErrorBodiesFollowTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	machineID := enroll(t, st, "locale-terminal-errors", time.Now().UTC())
	for _, test := range []struct {
		name, path string
		status     int
		id         localizedText
	}{
		{"unknown job", "/jobs/no-such-job", http.StatusNotFound, localized("jobs.detail.not_found")},
		{"job ID with a leading space", "/jobs/%20job", http.StatusBadRequest, localized("jobs.detail.invalid_id")},
		{"unknown filter", "/jobs?bogus=1", http.StatusBadRequest, localized("jobs.query.unsupported", "bogus")},
		{"limit out of range", "/jobs?limit=0", http.StatusBadRequest, localized("jobs.query.limit_range", operator.MaxJobReadLimit)},
		{"unknown state", "/jobs?state=asleep", http.StatusBadRequest, queryFilterText("jobs.query.state", "asleep")},
		{"resource ID without a kind", "/jobs?resource_id=noop", http.StatusBadRequest, localized("jobs.query.resource_id")},
		{"bad cursor", "/jobs?cursor=not-a-cursor", http.StatusBadRequest, localized("jobs.query.cursor")},
		{"terminal on an unknown device", "/machines/missing/terminals/session-x", http.StatusNotFound, localized("action.refusal.machine_not_found")},
		{"unknown terminal", "/machines/" + machineID + "/terminals/session-x", http.StatusNotFound, localized(string(TerminalSessionMissing))},
	} {
		for _, lang := range []string{"en", "zh-Hant"} {
			t.Run(test.name+" "+lang, func(t *testing.T) {
				mux := http.NewServeMux()
				s.Routes(mux)
				rec := httptest.NewRecorder()
				req := verifiedWebRequest(httptest.NewRequest(http.MethodGet, test.path, nil), "example.com/cap/clawctl-operate")
				req.Header.Set("Accept-Language", lang)
				mux.ServeHTTP(rec, req)
				want := mustTextOf(t, test.id, navigationLocale(lang))
				if rec.Code != test.status || !refusalMatches(rec, test.path, want) {
					t.Fatalf("status=%d body=%q, want %d %q", rec.Code, rec.Body.String(), test.status, want)
				}
				if got := rec.Result().Header.Get("Content-Language"); got != lang {
					t.Fatalf("Content-Language=%q, want %q", got, lang)
				}
			})
		}
	}
}

// TestTerminalPageFollowsTheRequestLanguage reads the terminal page in both
// languages: its heading, limits and the sentences its script shows, which
// reach the static script through data attributes.
func TestTerminalPageFollowsTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	machineID := enroll(t, st, "locale-terminal", time.Now().UTC())
	openWebTerminalSession(t, st, machineID, "42", "operator@example.com", "session-locale")
	s.SetTerminalLimits(90*time.Second, 90*time.Minute)
	session, err := st.AgentSessionForOperator(machineID, "session-locale", "42")
	if err != nil {
		t.Fatal(err)
	}
	deadline := session.OpenedAt.Add(90 * time.Minute).Local().Format("2006-01-02 15:04")
	for _, lang := range []string{"en", "zh-Hant"} {
		t.Run(lang, func(t *testing.T) {
			locale := navigationLocale(lang)
			mux := http.NewServeMux()
			s.Routes(mux)
			rec := httptest.NewRecorder()
			req := verifiedWebRequest(httptest.NewRequest(http.MethodGet, "/machines/"+machineID+"/terminals/session-locale", nil),
				"example.com/cap/clawctl-operate")
			req.Header.Set("Accept-Language", lang)
			mux.ServeHTTP(rec, req)
			body := rec.Body.String()
			if rec.Code != http.StatusOK || !strings.Contains(body, "</html>") {
				t.Fatalf("status=%d body=%s", rec.Code, tail(body, 400))
			}
			if got := rec.Result().Header.Get("Content-Language"); got != lang {
				t.Errorf("Content-Language=%q, want %q", got, lang)
			}
			if got := submatch(htmlLangRE, body); got != lang {
				t.Errorf("<html lang>=%q, want %q", got, lang)
			}
			if lang == "en" {
				assertOneLanguage(t, "terminal page", body, lang)
			}
			text := html.UnescapeString(body)
			for _, id := range []localizedText{
				localized("jobs.terminal.title", "locale-terminal"), localized("jobs.terminal.impact"),
				localized("jobs.terminal.connecting"), localized("jobs.terminal.opened"), localized("jobs.terminal.closed"),
				localized("jobs.terminal.unavailable"), localized("jobs.terminal.malformed"),
				localized("jobs.terminal.idle_warning"), localized("jobs.terminal.exited", "{code}"),
				localized("jobs.terminal.limits", terminalDuration(90*time.Second), terminalDuration(90*time.Minute), deadline),
			} {
				if want := mustTextOf(t, id, locale); !strings.Contains(text, want) {
					t.Errorf("terminal page is missing the %s text of %s %q", lang, id.ID, want)
				}
			}
		})
	}
	// The English sentences the script shows say nothing in Chinese, even
	// though no browser text extraction would see a data attribute.
	mux := http.NewServeMux()
	s.Routes(mux)
	rec := httptest.NewRecorder()
	req := verifiedWebRequest(httptest.NewRequest(http.MethodGet, "/machines/"+machineID+"/terminals/session-locale", nil),
		"example.com/cap/clawctl-operate")
	req.Header.Set("Accept-Language", "en")
	mux.ServeHTTP(rec, req)
	status := rec.Body.String()
	start := strings.Index(status, `<p id="terminal-status"`)
	end := strings.Index(status[start:], "</p>")
	if start < 0 || end < 0 {
		t.Fatalf("terminal page has no status line:\n%s", status)
	}
	if line := status[start : start+end]; strings.ContainsFunc(line, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		t.Fatalf("English terminal status line carries Chinese: %s", line)
	}
}

// TestTerminalOpenRefusalFollowsTheRequestLanguage reads one refused open in
// English: the page names the refusal, the next step and the way back to the
// device in English.
func TestTerminalOpenRefusalFollowsTheRequestLanguage(t *testing.T) {
	s, st := newServer(t)
	machineID := assignedTerminalMachine(t, st, "locale-terminal-open")
	mux := http.NewServeMux()
	s.Routes(mux)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/machines/"+machineID+"/terminals",
		strings.NewReader(terminalOpenForm("session-locale-open", "key-locale-open").Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept-Language", "en")
	req.RemoteAddr = "100.64.200.2:54321"
	mux.ServeHTTP(rec, operatorauth.WithPrincipal(req, terminalOpenPrincipal()))
	body := rec.Body.String()
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", rec.Code, body)
	}
	if got := rec.Result().Header.Get("Content-Language"); got != "en" {
		t.Errorf("Content-Language=%q", got)
	}
	if got := submatch(mainLangRE, body); got != "en" {
		t.Errorf("<main lang>=%q", got)
	}
	assertOneLanguage(t, "terminal open refusal", body, "en")
	text := html.UnescapeString(body)
	for _, want := range []string{
		"<h1>Terminal not opened</h1>",
		mustTextOf(t, localized("jobs.terminal.open.not_linked"), navigationLocaleEnglish),
		mustTextOf(t, localized("action.back.device"), navigationLocaleEnglish),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("English refusal is missing %q:\n%s", want, body)
		}
	}
}

func TestJobReceiptAndVerifierScope(t *testing.T) {
	names, err := operatorauth.NamesForPrefix("example.com/cap/clawctl")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, kind, resource, spec string
		verify                     bool
	}{
		{"sync", model.DeviceSyncResourceKind, model.DeviceSyncResourceID, model.DeviceSyncSpecJSON, false},
		{"version", "sample", "version", `{"kind":"sample","version":"2026.6.10"}`, true},
		{"artifact", "sample", "bundle", `{"kind":"sample","artifact":{"sha256":"` + strings.Repeat("b", 64) + `"}}`, true},
		{"long", "sample", "bundle", `{"note":"` + strings.Repeat("x", operator.JobEvidenceMaxFieldBytes) + `","version":"1.2.3"}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, st := newServer(t)
			id := onlineMachine(t, st, "sample-host-1")
			peer := onlineMachine(t, st, "sample-host-2")
			if _, _, err := st.RegisterVerifier(store.VerifierKindFleetPeerAgent, "sample-verifier", peer, ""); err != nil {
				t.Fatal(err)
			}
			desired, revision, err := st.CreateDesiredState("machine", id, tt.kind, tt.resource, tt.spec, "sample job")
			if err != nil {
				t.Fatal(err)
			}
			digest := model.SpecDigest([]byte(tt.spec))
			if tt.name == "artifact" {
				digest = "sha256:" + strings.Repeat("b", 64)
			}
			job, err := st.CreateJob(id, desired, revision, store.NewJob{ArtifactDigest: digest, ExecutionTimeout: 60})
			if err != nil {
				t.Fatal(err)
			}
			for _, lang := range []string{"en", "zh-Hant"} {
				label := func(id string) string { return mustTextOf(t, localized(id), navigationLocale(lang)) }
				body := html.UnescapeString(renderWithCapabilitiesInLanguage(t, s, "/jobs/"+job, names, lang))
				before, receipt, ok := strings.Cut(body, `id="desired-state"`)
				receipt, _, end := strings.Cut(receipt, `id="job-events"`)
				if !ok || !end || !strings.Contains(before, label("jobs.detail.pickup")) || strings.Count(body, digest) != 1 || !strings.Contains(receipt, digest) ||
					tt.name != "long" && (strings.Count(body, tt.spec) != 1 || !strings.Contains(receipt, tt.spec)) {
					t.Errorf("%s expected state then one receipt, digest count %d", lang, strings.Count(body, digest))
				}
				for _, want := range []string{label("jobs.independent.heading"), label("jobs.assignments.heading"), label("jobs.assignments.empty"), "verifier-assignment-preview", ">absent<"} {
					if strings.Contains(body, want) != tt.verify {
						t.Errorf("%s %q visibility should be %v", lang, want, tt.verify)
					}
				}
			}
		})
	}
}
