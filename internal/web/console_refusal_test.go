package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

func consoleRefusalMatches(rec *httptest.ResponseRecorder, want string) bool {
	body := html.UnescapeString(rec.Body.String())
	return strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") &&
		strings.Contains(body, "<nav aria-label=") &&
		(strings.Contains(body, "<h1>"+want+"</h1>") || strings.Contains(body, `<p class="status-detail">`+want+"</p>"))
}

func TestConsoleRefusalsKeepNavigation(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "refusal-device")
	device := "/machines/" + id
	mux := http.NewServeMux()
	s.Routes(mux)
	const refused = "boundary.refusal.title"
	const missing = "action.refusal.machine_not_found"
	const language = "POST /preferences/navigation-language"
	const join = "POST /machines/join/decide"
	const notify = "POST /signins/notifications"
	type refusal struct {
		name, route, body, access string
		status                    int
		back, headline, detail    string
	}
	cases := []refusal{
		{"device", "GET /machines/missing", "", "admin", 404, "/machines", missing, ""},
		{"bot", "GET /machines/missing?view=bot", "", "admin", 404, "/machines", missing, ""},
		{"connect", "POST /machines/missing/connect", "", "admin", 404, "/machines", missing, ""},
		{"timeline", "GET /machines/missing/timeline", "", "admin", 404, "/machines", missing, ""},
		{"data", "GET /machines/missing/data", "", "admin", 404, "/machines", missing, ""},
		{"data-invalid", "GET /machines/%20id/data", "", "admin", 400, "/machines", "timeline.data.refusal.invalid", ""},
		{"terminal-device", "GET /machines/missing/terminals/missing", "", "admin", 404, "/machines", missing, ""},
		{"terminal-session", "GET " + device + "/terminals/missing", "", "admin", 404, device, "jobs.terminal.open_failed", string(TerminalSessionMissing)},
		{"restore", "GET /tenant/maintenance/restore-drills/missing", "", "admin", 404, "/tenant/maintenance", "maintenance.drill.not_found", ""},
		{"job", "GET /jobs/missing", "", "admin", 404, "/jobs", "jobs.detail.not_found", ""},
		{"job-invalid", "GET /jobs/%20id", "", "admin", 400, "/jobs", "jobs.detail.invalid_id", ""},
		{"diagnostics", "GET /jobs/missing/diagnostics", "", "admin", 404, "/jobs", "jobs.collect_diagnostics.not_found", ""},
		{"deployment", "GET /deployments/missing", "", "admin", 404, "/deployments", "deployment.refusal.not_found", ""},
		{"ring", "GET /updates/rings/missing", "", "admin", 404, "/updates/rings", "link.invalid", "update_rings.not_found"},
		{"join-access", join, "", "viewer", 403, "/machines/join", "flows.refusal.admin_required", "flows.refusal.admin_session"},
		{"join-form", join, "extra=1", "admin", 400, "/machines/join", "flows.join.decision_failed", "flows.join.refusal.form"},
		{"join-selection", join, "decision=approve", "admin", 400, "/machines/join", "flows.join.decision_failed", "flows.join.refusal.selection"},
		{"join-decision", join, "join_id=x&display_name=Sample&decision=", "admin", 400, "/machines/join", "flows.join.decision_failed", "flows.join.refusal.selection"},
		{"language", language, "locale=fr&return_to=%2Fmachines%3Fstate%3DOnline", "admin", 400, "/machines?state=Online", "errors.language_unchanged", "errors.language_unsupported"},
		{"language-unsafe", language, "locale=en&return_to=%2F%2Fexample.com", "admin", 400, "/", "errors.language_unchanged", "errors.language_request"},
		{"language-malformed", language, "locale=en&locale=en&return_to=%2Fjobs", "admin", 400, "/jobs", "errors.language_unchanged", "errors.language_request"},
		{"language-query", language + "?invalid", "locale=en&return_to=%2Fjobs", "admin", 400, "/jobs", "errors.language_unchanged", "errors.language_request"},
		{"signins", "GET /signins", "", "none", 403, "/", refused, "signins.refusal.view"},
		{"notification-form", notify, "channel=x&channel=y", "admin", 400, "/signins", refused, "signins.refusal.form"},
		{"notification-key", notify, "channel=", "admin", 400, "/signins", "signins.notify.failed", "settings_write.refusal.incomplete"},
		{"notification-origin", notify, "", "cross-site", 403, "/signins", refused, "signins.refusal.same_origin"},
		{"start", "POST /signins/start", "", "admin", 400, "/signins", refused, "signins.refusal.target"},
		{"target", "POST /signins/start", "target=missing", "admin", 400, "/signins", refused, "signins.refusal.target_missing"},
		{"cancel", "POST /signins/missing/cancel", "", "admin", 409, "/signins", refused, "signins.refusal.ended"},
		{"code", "POST /signins/missing/code", "", "admin", 409, "/signins", refused, "signins.refusal.ended"},
		{"secrets", "GET /secrets", "", "viewer", 403, "/", refused, "secrets.refusal.access"},
		{"secret-test", "POST /secrets/test", "ref=missing", "admin", 404, "/secrets", refused, "secrets.refusal.not_found"},
		{"secret-origin", "POST /secrets/test", "", "cross-site", 403, "/secrets", refused, "secrets.refusal.origin"},
		{"channels", "GET /channels", "", "none", 403, "/", refused, "channels.refusal.access"},
		{"channel-test", "POST /channels/test", "id=missing", "admin", 404, "/channels", refused, "channels.refusal.not_found"},
		{"channel-save", "POST /channels/save", "id=%", "admin", 400, "/channels", refused, "channels.refusal.form"},
		{"channel-origin", "POST /channels/save", "", "cross-site", 403, "/channels", refused, "channels.refusal.origin"},
		{"certificates", "GET /tenant/certificates", "", "none", 403, "/", refused, "certificates.refusal.access"},
		{"profile", "GET /machines/host-profile", "", "none", 403, "/", refused, "host_profile.refusal.access"},
		{"profile-form", "POST /machines/host-profile", "extra=1", "admin", 400, "/machines/host-profile", "host_profile.save_failed", "host_profile.refusal.form"},
		{"readiness", "GET /readiness", "", "none", 403, "/", refused, "readiness.refusal.access"},
		{"readiness-form", "POST /readiness", "extra=1", "admin", 400, "/readiness", refused, "readiness.refusal.form"},
		{"disk-approve", "POST " + device + "/disks/approve", "extra=1", "admin", 400, device + "#disks", refused, "flows.disk_setup.refusal.form"},
		{"disk-cancel", "POST " + device + "/disks/cancel", "", "viewer", 403, device + "#disks", refused, "flows.disk_setup.refusal.access"},
		{"disk-missing", "POST /machines/missing/disks/approve", "", "admin", 404, "/machines", missing, ""},
		{"loops", "POST /attention/loops", "action=missing", "admin", 400, "/attention/loops", "flows.loops.update_failed", "loops.refusal.form"},
		{"attention-access", "POST /attention/decision-preview", "", "viewer", 403, "/attention", "flows.refusal.admin_required", "flows.refusal.admin_session"},
		{"attention-form", "POST /attention/decisions", "extra=1", "admin", 400, "/attention", "nav.attention", ""},
	}
	// Exceed all five fleet report limits with one roster.
	limit := max(operator.MaxEnrollmentReportMachines, operator.MaxSoftwareReportMachines, operator.MaxInstallReportMachines, operator.MaxProfileReportMachines, operator.MaxUpdateReportMachines)
	if _, err := st.DB().Exec(`WITH RECURSIVE devices(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM devices WHERE n < ?)
 INSERT INTO machine_registry(machine_id,display_name,expected,created_at)
 SELECT 'bulk-'||n,'bulk-'||n,1,'2026-01-01T00:00:00Z' FROM devices`, limit+1); err != nil {
		t.Fatal(err)
	}
	for _, report := range []string{"enrollment", "software", "install", "profile", "updates"} {
		cases = append(cases, refusal{"report-" + report, "GET /reports/" + report, "", "admin", 400, "/reports", "gaps.report_unavailable", ""})
	}
	for _, tc := range cases {
		for _, lang := range []string{"en", "zh-Hant"} {
			t.Run(tc.name+"/"+lang, func(t *testing.T) {
				method, path, _ := strings.Cut(tc.route, " ")
				r := httptest.NewRequest(method, path, strings.NewReader(tc.body))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.Header.Set("Accept-Language", lang)
				r.Header.Set("Sec-Fetch-Site", "same-origin")
				if tc.access == "cross-site" {
					r.Header.Set("Sec-Fetch-Site", "cross-site")
				}
				if tc.access != "none" {
					r = operatorauth.WithPrincipal(r, diskWebPrincipal(tc.access != "viewer", false, ""))
				}
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, r)
				body := html.UnescapeString(rec.Body.String())
				headline := mustText(t, navigationLocale(lang), tc.headline)
				if rec.Code != tc.status || rec.Result().Header.Get("Content-Language") != lang || !consoleRefusalMatches(rec, headline) || !strings.Contains(body, "<h1>"+headline+"</h1>") {
					t.Fatalf("%s = %d %s, want %d console page headed %q", tc.route, rec.Code, rec.Header().Get("Content-Type"), tc.status, headline)
				}
				_, after, _ := strings.Cut(body, `<div class="panel">`)
				panel, _, _ := strings.Cut(after, "</div>")
				if !strings.Contains(panel, `<a href="`+tc.back+`">← `) {
					t.Errorf("missing panel link to %q", tc.back)
				}
				if tc.detail != "" && !strings.Contains(panel, `<p class="status-detail">`+mustText(t, navigationLocale(lang), tc.detail)+"</p>") {
					t.Errorf("missing detail %s", tc.detail)
				}
				back, _, _ := strings.Cut(tc.back, "#")
				if !strings.Contains(body, `name="return_to" value="`+back+`"`) {
					t.Errorf("language switch should return to %q", back)
				}
			})
		}
	}
}

// The API and CSV routes share readers with console pages. Their 4xx
// responses still contain just the original sentence.
func TestSharedReadRefusalsStayPlain(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "missing-enrollment")
	if _, err := st.DB().Exec("UPDATE machine_registry SET enrolled_at=NULL WHERE machine_id=?", id); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	for _, tc := range []struct {
		path   string
		status int
		reason string
	}{
		{"/v1/operator/secrets", 403, "secrets.refusal.access"},
		{"/v1/operator/signins", 403, "signins.refusal.view"},
		{"/v1/operator/channels", 403, "channels.refusal.access"},
		{"/v1/operator/host-profile", 403, "host_profile.refusal.access"},
		{"/v1/operator/machines/missing/readiness", 403, "readiness.refusal.access"},
		{"/v1/operator/machines/missing/disks", 403, "flows.disk_setup.refusal.access"},
		{"/machines/missing/timeline.csv", 404, "action.refusal.machine_not_found"},
		{"/machines/missing/data.csv", 404, "action.refusal.machine_not_found"},
		{"/machines/%20id/data.csv", 400, "timeline.data.refusal.invalid"},
		{"/reports/enrollment.csv", 400, "gaps.report_unavailable"},
	} {
		for _, lang := range []string{"en", "zh-Hant"} {
			r := httptest.NewRequest("GET", tc.path, nil)
			r.Header.Set("Accept-Language", lang)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, r)
			if rec.Code != tc.status || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") || rec.Body.String() != mustText(t, navigationLocale(lang), tc.reason)+"\n" {
				t.Errorf("%s %s = %d %s, want %d plain %s", tc.path, lang, rec.Code, rec.Header().Get("Content-Type"), tc.status, tc.reason)
			}
		}
	}
	// ServeMux also routes HEAD to the disk inventory's GET handler.
	req := httptest.NewRequest(http.MethodHead, "/v1/operator/machines/"+id+"/disks", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, operatorauth.WithPrincipal(req, diskWebPrincipal(false, false, "")))
	if rec.Code != http.StatusBadRequest || rec.Body.String() != mustText(t, navigationLocaleEnglish, "flows.disk_setup.refusal.form")+"\n" {
		t.Errorf("disk inventory HEAD = %d %s, want plain 400", rec.Code, rec.Header().Get("Content-Type"))
	}
}
