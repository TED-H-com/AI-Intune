package web

import (
	"encoding/json"
	"github.com/TED-H-com/AI-Intune/docs/runbooks"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/tailnet"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChecksPreviewFiveDisabledSchedules(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "Sample machine")
	enabled := true
	now := time.Now().UTC()
	if err := st.RecordCheckin(id, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, ScriptV1: true}, now); err != nil {
		t.Fatal(err)
	}
	p := scheduleWebPrincipal()
	w := diskWebRequest(t, s, "POST", "/checks/schedules/preview", url.Values{"target": {id}}, p, false)
	body := w.Body.String()
	if w.Code != 200 || strings.Count(body, `name="request"`) != 5 || !strings.Contains(body, "</html>") {
		t.Fatal(w.Code, body)
	}
	if dir := os.Getenv("CLAWCTL_SCREENSHOT_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "disabled-schedules.html"), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// Every form uses the existing apply route and an independently bound preview.
	for _, part := range strings.Split(body, `<form class="disk-form"`)[1:] {
		form := diskWebHidden(t, part, "request", "operation", "preview_digest", "idempotency_key", "expected_revision", "confirm")
		var req store.ScheduleRequest
		if err := json.Unmarshal([]byte(form.Get("request")), &req); err != nil {
			t.Fatal(err)
		}
		if req.Enabled || req.CatchUp || len(req.Targets) != 1 || req.Targets[0] != id {
			t.Fatal(req)
		}
		altered := req
		altered.Enabled = true
		raw, _ := json.Marshal(altered)
		bad := url.Values{}
		for k, v := range form {
			bad[k] = v
		}
		bad.Set("request", string(raw))
		if got := diskWebRequest(t, s, "POST", "/tenant/schedules/apply", bad, p, false); got.Code < 400 {
			t.Fatal("enabled tampering accepted")
		}
		if got := diskWebRequest(t, s, "POST", "/tenant/schedules/apply", form, p, false); got.Code != 303 {
			t.Fatal(got.Code, got.Body.String())
		}
	}
	schedules, err := st.ScheduleList()
	if err != nil || len(schedules) != 5 {
		t.Fatal(schedules, err)
	}
	for _, v := range schedules {
		if v.Enabled || v.CatchUp {
			t.Fatal(v)
		}
	}
	for _, form := range []url.Values{{"target": {id, id}}, {"target": {"missing"}}, {"target": {id}, "enabled": {"true"}}} {
		if got := diskWebRequest(t, s, "POST", "/checks/schedules/preview", form, p, false); got.Code < 400 {
			t.Fatal("invalid target or field allowed", got.Code)
		}
	}
	if got := diskWebRequest(t, s, "POST", "/checks/schedules/preview", url.Values{"target": {id}}, diskWebPrincipal(false, false, ""), false); got.Code != 403 {
		t.Fatal(got.Code)
	}
}
func TestChecksExampleCatalogBinding(t *testing.T) {
	var reqs []store.ScheduleRequest
	if err := json.Unmarshal(runbooks.Phase0Schedules, &reqs); err != nil {
		t.Fatal(err)
	}
	if len(reqs) != 5 {
		t.Fatal(len(reqs))
	}
	for _, r := range reqs {
		e, ok := scriptcatalog.Lookup(r.ScriptID)
		if !ok || e.SHA256 != r.ScriptSHA256 || r.Enabled || r.CatchUp {
			t.Fatal(r)
		}
	}
}
func TestChecksSSRLatestAndRedaction(t *testing.T) {
	s, st := newServer(t)
	s.SetTailnetStatus(tailnet.Status{})
	id := onlineMachine(t, st, "Sample appliance")
	secret := "ocid1.tenancy.secret private-peer user@example.invalid token=secret"
	desired, rev, err := st.CreateDesiredState("machine", id, scriptcatalog.Kind, "network-watch-v1", `{}`, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.CreateJob(id, desired, rev, store.NewJob{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB().Exec(`UPDATE desired_state SET spec='{"kind":"script_v1","script_id":"network-watch-v1"}' WHERE desired_id=?`, desired); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	lease, err := st.ClaimJob(job, id, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.AdvanceJobByAgent(job, id, lease, deploy.Start, now); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"schema_version": 1, "status": "warn", "summary": secret, "metrics": map[string]any{"online_peer_count": 2, "expected_offline_count": 1, "derp_only_count": 1, "dns_failure_count": 0, "cloudflared_active": true}, "findings": []any{map[string]any{"reason": "expected_peers_offline", "peer": secret}}})
	if _, err = st.DB().Exec(`INSERT INTO verification_results(verification_id,job_id,machine_id,rule_id,command,stdout_excerpt,passed,verified_at) VALUES ('check-proof',?,?,?,'',?,1,?)`, job, id, scriptcatalog.Kind, string(raw), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	for _, locale := range []navigationLocale{navigationLocaleTraditionalChinese, navigationLocaleEnglish} {
		for _, path := range []string{"/checks", "/machines/" + id} {
			body := getInLanguage(t, s, path, string(locale))
			text := html.UnescapeString(body)
			for _, id := range []string{"checks.heading", "checks.result.warn", "checks.finding.expected_peers_offline", "checks.metric.online_peer_count", "checks.metric.yes"} {
				if want := mustText(t, locale, id); !strings.Contains(text, want) {
					t.Fatalf("%s in %s is missing %q", path, locale, want)
				}
			}
			if path == "/checks" {
				assertOneLanguage(t, "checks page", body, string(locale))
			}
		}
	}
	for _, path := range []string{"/checks", "/machines/" + id} {
		body := get(t, s, path)
		for _, bad := range []string{"ocid1.tenancy.secret", "private-peer", "user@example.invalid", "token=secret"} {
			if strings.Contains(body, bad) {
				t.Fatal("identity leaked", bad)
			}
		}
		if dir := os.Getenv("CLAWCTL_SCREENSHOT_DIR"); dir != "" {
			name := "checks.html"
			if path != "/checks" {
				name = "machine-checks.html"
			}
			if err := os.MkdirAll(dir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A newer run without usable evidence replaces an older warning; no stale green.
	newDesired, newRev, err := st.CreateDesiredState("machine", id, scriptcatalog.Kind, "network-watch-v1", `{}`, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	newer, err := st.CreateJob(id, newDesired, newRev, store.NewJob{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB().Exec(`UPDATE desired_state SET spec='{"kind":"script_v1","script_id":"network-watch-v1"}' WHERE desired_id=?`, newDesired); err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB().Exec(`UPDATE jobs SET created_at=? WHERE job_id=?`, time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano), newer); err != nil {
		t.Fatal(err)
	}
	if body := get(t, s, "/checks"); !strings.Contains(body, "Awaiting result") {
		t.Fatal(body)
	}
}

func TestChecksScheduledResults(t *testing.T) {
	for _, tc := range []struct{ name, state, badge string }{
		{"failure", "failed", "checks.result.failed"}, {"rejection", "rejected", "checks.result.failed"}, {"expired", "lease_expired", "checks.result.failed"}, {"never ran", "", "checks.result.not_run"}, {"all pass", "succeeded", "checks.result.passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, st := newServer(t)
			id := onlineMachine(t, st, "Scheduled worker")
			now := time.Now().UTC().Truncate(time.Second)
			enabled := true
			if err := st.RecordCheckin(id, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, ScriptV1: true}, now); err != nil {
				t.Fatal(err)
			}
			entry, _ := scriptcatalog.Lookup("fleet-probe-v1")
			req := store.ScheduleRequest{Name: "fleet-daily-health", ScriptID: entry.ID, ScriptSHA256: entry.SHA256, Args: json.RawMessage(`{}`), Targets: []string{id}, Cron: "*/5 * * * *", TZ: "UTC", Enabled: true, Reason: "scheduled fixture"}
			actor := store.AuditEntry{AuthSubject: "test-operator", AuthCapability: "operate"}
			preview, err := st.ScheduleManage(req, "upsert", false, "", actor)
			if err != nil {
				t.Fatal(err)
			}
			req.PreviewDigest = preview.PreviewDigest
			schedule, err := st.ScheduleManage(req, "upsert", true, "fixture-schedule", actor)
			if err != nil {
				t.Fatal(err)
			}
			slot := now.Truncate(5 * time.Minute)
			if _, err := st.DB().Exec(`UPDATE schedules SET updated_at=?,next_run_at=? WHERE id=?`, slot.Add(-time.Hour).Format(time.RFC3339), slot.Format(time.RFC3339), schedule.Schedule.ID); err != nil {
				t.Fatal(err)
			}
			if tc.state != "" {
				if err := st.TickSchedules(slot); err != nil {
					t.Fatal(err)
				}
				current, err := st.ScheduleGet(schedule.Schedule.ID)
				if err != nil || len(current.LastJobIDs) != 1 {
					t.Fatal(err)
				}
				job := current.LastJobIDs[0]
				if _, err := st.DB().Exec(`UPDATE jobs SET state=?,terminal_at=? WHERE job_id=?`, tc.state, slot.Add(time.Second).Format(time.RFC3339), job); err != nil {
					t.Fatal(err)
				}
				if tc.state != "succeeded" {
					// Synthetic credential-shaped text must never reach rendered HTML.
					reason := "create private script directory <untrusted> token=synthetic-test-value\nignored line"
					if _, err := st.DB().Exec(`INSERT INTO verification_results(verification_id,job_id,machine_id,rule_id,command,exit_code,stderr_excerpt,passed,verified_at) VALUES ('scheduled-failure',?,?,'script_v1','',1,?,0,?)`, job, id, reason, slot.Format(time.RFC3339)); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
				queue := getInLanguage(t, server, "/attention", string(locale))
				if strings.Contains(queue, mustText(t, locale, "attention.checks")+" (1)") != (tc.badge == "checks.result.failed") {
					t.Errorf("failed check count %s", locale)
				}
				body := getInLanguage(t, server, "/checks", string(locale))
				name := mustText(t, locale, "checks.name.schedule", mustText(t, locale, "checks.name.fleet_health"), "fleet-daily-health")
				for _, want := range []string{name, ">" + mustText(t, locale, tc.badge) + "</span>"} {
					if !strings.Contains(body, want) {
						t.Fatalf("%s page is missing %q", locale, want)
					}
				}
			}
			body := get(t, server, "/checks")
			if tc.state != "" && tc.state != "succeeded" && !strings.Contains(body, "create private script directory &lt;untrusted&gt;") {
				t.Fatal("missing escaped reason")
			}
			for _, bad := range []string{"synthetic-test-value", "ignored line", "<untrusted>"} {
				if strings.Contains(body, bad) {
					t.Fatal("unsafe reason rendered")
				}
			}
			if dir := os.Getenv("CLAWCTL_SCREENSHOT_DIR"); dir != "" && tc.name == "failure" {
				if err := os.MkdirAll(dir, 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "scheduled-checks.html"), []byte(body), 0644); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// TestCheckReportsRenderInThePageLanguage fills every measurement and every
// finding the reviewed reports can carry, and reads them back on the device
// page and the checks page in each locale.
func TestCheckReportsRenderInThePageLanguage(t *testing.T) {
	s, st := newServer(t)
	s.SetTailnetStatus(tailnet.Status{})
	id := onlineMachine(t, st, "report-machine")
	var findings []any
	for _, reason := range operator.CheckFindingReasons() {
		findings = append(findings, map[string]any{"reason": reason})
	}
	reports := map[string]map[string]any{
		"oci-cost-report-v1":   {"schema_version": 1, "status": "urgent", "metrics": map[string]any{"mtd_usd": 12.5, "running_instances": 3}},
		"network-watch-v1":     {"schema_version": 1, "status": "warn", "metrics": map[string]any{"online_peer_count": 2, "cloudflared_active": false, "listen_ports_changed": true}, "findings": findings},
		"bat-release-check-v1": {"schema_version": 1, "status": "ok", "metrics": map[string]any{"installed_version": "v3.2.14", "latest_stable": "v3.2.15", "newer_available": true}},
	}
	for script, report := range reports {
		raw, _ := json.Marshal(report)
		recordReadReport(t, st, id, script, string(raw))
	}
	var ids []string
	for _, id := range checkMetricIDs {
		ids = append(ids, id)
	}
	for reason, id := range checkFindingIDs {
		if !strings.HasPrefix(reason, "failed_runs") {
			ids = append(ids, id)
		}
	}
	ids = append(ids, "checks.name.oci_cost", "checks.name.network", "checks.name.bat_release",
		"checks.result.urgent", "checks.result.warn", "checks.result.ok", "checks.metric.yes", "checks.metric.no", "checks.metric.unknown")
	for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		for _, path := range []string{"/checks", "/machines/" + id} {
			body := getInLanguage(t, s, path, string(locale))
			text := html.UnescapeString(body)
			for _, id := range ids {
				if want := mustText(t, locale, id); !strings.Contains(text, want) {
					t.Errorf("%s in %s is missing %s %q", path, locale, id, want)
				}
			}
			for _, data := range []string{"USD 12.50", "v3.2.14", "v3.2.15"} {
				if !strings.Contains(text, data) {
					t.Errorf("%s in %s is missing the measured %q", path, locale, data)
				}
			}
			if path == "/checks" {
				assertOneLanguage(t, "checks page", body, string(locale))
			}
		}
	}
}

// TestEveryCheckFindingHasWords keeps the finding table in step with the
// reasons the operator package passes on, so no finding renders as the
// generic incomplete-check sentence by omission.
func TestEveryCheckFindingHasWords(t *testing.T) {
	reasons := operator.CheckFindingReasons()
	for _, reason := range reasons {
		id := checkFindingIDs[reason]
		if _, known := messages[id]; !known || id != "checks.finding."+reason {
			t.Errorf("finding %q reads catalog sentence %q, want checks.finding.%s", reason, id, reason)
		}
	}
	if len(checkFindingIDs) != len(reasons) {
		t.Errorf("the finding table names %d reasons; the operator package passes on %d", len(checkFindingIDs), len(reasons))
	}
}

// recordReadReport stores raw as the verified output of a finished run of
// script on machine.
func recordReadReport(t *testing.T, st *store.Store, machine, script, raw string) {
	t.Helper()
	desired, rev, err := st.CreateDesiredState("machine", machine, scriptcatalog.Kind, script, `{}`, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	job, err := st.CreateJob(machine, desired, rev, store.NewJob{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB().Exec(`UPDATE desired_state SET spec=? WHERE desired_id=?`, `{"kind":"script_v1","script_id":"`+script+`"}`, desired); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	lease, err := st.ClaimJob(job, machine, now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.AdvanceJobByAgent(job, machine, lease, deploy.Start, now); err != nil {
		t.Fatal(err)
	}
	if _, err = st.DB().Exec(`INSERT INTO verification_results(verification_id,job_id,machine_id,rule_id,command,stdout_excerpt,passed,verified_at) VALUES (?,?,?,?,'',?,1,?)`, "proof-"+script, job, machine, scriptcatalog.Kind, raw, now.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
}

func TestChecksPreviewTargetAndReasons(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "Sample machine")
	enabled := true
	now := time.Now().UTC()
	if err := st.RecordCheckin(id, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: now, JobsEnabled: &enabled, ScriptV1: true}, now); err != nil {
		t.Fatal(err)
	}
	digests := make(map[string]string)
	for _, tc := range []struct {
		lang, label string
		reasons     []string
	}{
		{"en", "Target device: ", []string{"OCI costs, saved disabled", "OCI costs, saved disabled", "Network, saved disabled", "Network, saved disabled", "BAT updates, saved disabled"}},
		{"zh-Hant", "目標裝置：", []string{"雲端費用，以停用狀態儲存", "雲端費用，以停用狀態儲存", "網路，以停用狀態儲存", "網路，以停用狀態儲存", "BAT 版本更新，以停用狀態儲存"}},
	} {
		w := settingsWriteRequest(t, s, "POST", "/checks/schedules/preview", url.Values{"target": {id}}, scheduleWebPrincipal(), tc.lang)
		body := w.Body.String()
		parts := strings.Split(body, `<section class="panel">`)
		if w.Code != 200 || len(parts) != 6 || !strings.Contains(parts[0], tc.label+"Sample machine · "+id[:8]) || strings.Contains(body, "Phase 0") {
			t.Fatalf("%s: HTTP %d, expected target before five previews", tc.lang, w.Code)
		}
		for i, part := range parts[1:] {
			form := diskWebHidden(t, part, "request", "preview_digest")
			var req store.ScheduleRequest
			if err := json.Unmarshal([]byte(form.Get("request")), &req); err != nil {
				t.Fatal(err)
			}
			digest := form.Get("preview_digest")
			if digest == "" || digest == digests[req.Name] {
				t.Errorf("%s: expected a distinct digest for the localized reason", req.Name)
			}
			digests[req.Name] = digest
			if req.Reason != tc.reasons[i] || !strings.Contains(part, tc.reasons[i]) {
				t.Errorf("%s preview %d: reason %q, want %q", tc.lang, i, req.Reason, tc.reasons[i])
			}
		}
	}
}

func TestChecksPreviewUnavailableTarget(t *testing.T) {
	for _, tc := range []struct{ lang, headline, next, back string }{
		{"en", "This device can't run checks.", "Choose a device on Checks.", "Back to checks"},
		{"zh-Hant", "這台裝置無法執行檢查。", "請到「檢查」選擇裝置。", "返回檢查"},
	} {
		for _, kind := range []string{"unknown", "retired", "monitor"} {
			t.Run(kind+"/"+tc.lang, func(t *testing.T) {
				s, st := newServer(t)
				id := "unknown-device"
				switch kind {
				case "retired":
					id = enroll(t, st, "Retired", st.Now())
					if err := st.RetireMachine(id, st.Now()); err != nil {
						t.Fatal(err)
					}
				case "monitor":
					id = enroll(t, st, "Monitor", st.Now())
					if _, err := st.DB().Exec("UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?", id); err != nil {
						t.Fatal(err)
					}
				}
				w := scheduleRequestInLanguage(t, s, "POST", "/checks/schedules/preview", url.Values{"target": {id}}, scheduleWebPrincipal(), tc.lang)
				body := html.UnescapeString(w.Body.String())
				if w.Code != 400 || !strings.Contains(body, "<h1>"+tc.headline+"</h1>") || !strings.Contains(body, tc.next) ||
					!strings.Contains(body, `<a href="/checks">← `+tc.back+`</a>`) {
					t.Errorf("HTTP %d, want 400 with a device refusal and a link back to Checks", w.Code)
				}
				if schedules, err := st.ScheduleList(); err != nil || len(schedules) != 0 {
					t.Errorf("saved %d schedules, want none (error %v)", len(schedules), err)
				}
				audit, err := st.ListAuditReads(store.AuditReadFilter{Actions: []store.AuditAction{store.AuditScheduleUpsertPreview}, Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				if len(audit.Items) != 1 || audit.Failed != 1 || audit.Items[0].SourceKind != operator.SourceKindWeb || audit.Items[0].Detail != "invalid schedule form" {
					t.Errorf("want one rejected web form before any previews, got %d entries, %d failed", len(audit.Items), audit.Failed)
				}
			})
		}
	}
}

func TestChecksTargetSelection(t *testing.T) {
	s, st := newServer(t)
	id := enroll(t, st, "Twin", st.Now())
	other := enroll(t, st, "Twin", st.Now())
	const notice = "The device in this link can't run checks. Choose a device."
	for _, tc := range []struct{ name, query, lang, message, prompt string }{
		{"unknown", "?target=unknown", "en", notice, "Choose a device"},
		{"unknown-zh", "?target=unknown", "zh-Hant", "此連結中的裝置無法執行檢查。請選擇裝置。", "選擇裝置"},
		{"valid", "?target=" + id, "en", "", ""},
		{"default", "", "en", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := scheduleRequestInLanguage(t, s, "GET", "/checks"+tc.query, nil, scheduleWebPrincipal(), tc.lang)
			body := html.UnescapeString(w.Body.String())
			before, form, ok := strings.Cut(body, `action="/checks/schedules/preview"`)
			_, options, required := strings.Cut(form, `<select name="target" required>`)
			options, _, closed := strings.Cut(options, "</select>")
			if w.Code != 200 || !ok || !required || !closed {
				t.Fatalf("HTTP %d, missing required Checks selector", w.Code)
			}
			for _, device := range []string{id, other} {
				if !strings.Contains(options, `<option value="`+device+`"`) || !strings.Contains(options, "Twin · "+device[:8]) {
					t.Error("missing device option or short ID")
				}
			}
			if tc.message != "" {
				if !strings.Contains(before, tc.message) {
					t.Error("missing notice above the preview form")
				}
				if !strings.HasPrefix(strings.TrimSpace(options), `<option value="" selected>`+tc.prompt+`</option>`) || strings.Count(options, "selected") != 1 {
					t.Error("only the first, empty option should be selected")
				}
				return
			}
			if strings.Contains(body, notice) || strings.Contains(options, `value=""`) {
				t.Error("unexpected notice or empty option")
			}
			if tc.query == "" {
				if strings.Contains(options, "selected") {
					t.Error("plain Checks should keep the browser's first-device default")
				}
			} else if !strings.Contains(options, `<option value="`+id+`" selected>`) || strings.Count(options, "selected") != 1 {
				t.Error("only the linked device should be selected")
			}
		})
	}
}

func TestChecksLinkWithoutAvailableDevices(t *testing.T) {
	s, _ := newServer(t)
	w := scheduleRequestInLanguage(t, s, "GET", "/checks?target=unknown", nil, scheduleWebPrincipal(), "en")
	body := html.UnescapeString(w.Body.String())
	if w.Code != 200 || !strings.Contains(body, "The device in this link can't run checks. No other devices are available.") || strings.Contains(body, `action="/checks/schedules/preview"`) {
		t.Error("want an unavailable device notice without a setup form")
	}
}
