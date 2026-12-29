package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestUsageAlertAPI(t *testing.T) {
	f := usageReportFixture(t)
	const path = "/v1/operator/usage-alerts"
	for _, pattern := range []string{"GET " + path, "POST " + path, "POST " + path + "/preview", "GET /tenant/usage-alerts", "POST /tenant/usage-alerts/preview", "POST /tenant/usage-alerts/apply"} {
		previous := "offline-alert-settings"
		if strings.Contains(pattern, "/tenant/") {
			previous = "offline-alerts"
		}
		policy, ok := operatorRoutePolicies[pattern]
		if !ok || policy.ServiceTokenEligible != serviceIneligible || policy != operatorRoutePolicies[strings.Replace(pattern, "usage-alerts", previous, 1)] {
			t.Fatal(pattern, policy)
		}
	}
	rec := reportGet(t, f, path)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || reportGet(t, f, path+"?").Code != 400 {
		t.Fatal(rec)
	}
	const values = `{"day_zone":"Asia/Tokyo","daily_budget_tokens":null,"rate_15m_tokens":null,"stall_runs":3,"stall_failures":3,"stall_hours":6}`
	for _, bad := range []string{
		strings.Replace(values, "day_zone", "DAY_ZONE", 1),
		strings.Replace(values, `"stall_hours":6`, `"stall_hours":6,"other":1`, 1),
		strings.Replace(values, `"stall_hours":6`, `"stall_hours":6,"stall_hours":6`, 1),
		strings.Replace(values, `"daily_budget_tokens":null,`, "", 1),
		strings.Replace(values, `"rate_15m_tokens":null,`, "", 1),
		strings.Replace(values, `"Asia/Tokyo"`, "null", 1), values + " {}",
	} {
		if r := limitPost(t, f, path+"/preview", bad, ""); r.Code != 400 {
			t.Fatal(bad, r.Code)
		}
	}
	rec = limitPost(t, f, path+"/preview", strings.Replace(values, ":6}", ":0}", 1), "")
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "USAGE_ALERT_INVALID") || !strings.Contains(rec.Body.String(), "Set stall_hours to a whole number from 1 to 168.") {
		t.Fatal(rec.Body)
	}
	rec = limitPost(t, f, path+"/preview", values, "")
	var preview store.UsageAlertSettingsPreview
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &preview) != nil || preview.Current.DayZone != "UTC" {
		t.Fatal(rec.Body)
	}
	body := fmt.Sprintf(`%s,"expected_revision":0,"preview_digest":%q,"reason":"use local days","confirm":"USAGE ALERTS"}`, strings.TrimSuffix(values, "}"), preview.PreviewDigest)
	if r := limitPost(t, f, path, body, ""); r.Code != 400 || !strings.Contains(r.Body.String(), store.OperatorCodeIdempotencyKeyRequired) {
		t.Fatal(r.Code, r.Body)
	}
	for i := 0; i < 2; i++ {
		r := limitPost(t, f, path, body, "usage-api")
		if r.Code != 200 || (r.Header().Get("Idempotency-Replayed") == "true") != (i == 1) {
			t.Fatal(r.Code, r.Body)
		}
	}
	rec = reportGet(t, f, "/v1/operator/usage")
	var report store.UsageReport
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &report) != nil || report.SchemaVersion != 2 || report.Zone != "Asia/Tokyo" || report.SettingsRevision != 1 || report.FirstDay != "2026-12-24" || report.LastDay != "2026-12-30" || len(report.Machines) != 1 ||
		!strings.Contains(rec.Body.String(), `"lights":`) || !strings.Contains(rec.Body.String(), `"jobs":[]`) || strings.Count(rec.Body.String(), `"threshold":null`) != 2 {
		t.Fatal(rec.Body)
	}
}

func TestUsageAlertCLI(t *testing.T) {
	f := usageReportFixture(t)
	base, deps := reportCLIServer(t, f)
	run := func(wantErr string, args ...string) (string, string) {
		t.Helper()
		var out, stderr bytes.Buffer
		err := runUsageAlertsCommand(t.Context(), append([]string{"--hub-url", base}, args...), &out, &stderr, deps)
		if (err != nil && (err.Error() != wantErr || out.Len() != 0)) || (err == nil && wantErr != "") {
			t.Fatalf("%v: %v %s %s", args, err, out.String(), stderr.String())
		}
		return out.String(), stderr.String()
	}
	get := func(dst any, args ...string) {
		t.Helper()
		text, _ := run("", args...)
		if err := json.Unmarshal([]byte(text), dst); err != nil {
			t.Fatal(text, err)
		}
	}
	var current store.UsageAlertSettings
	get(&current)
	if current.DayZone != "UTC" || current.StallRuns != 3 || current.Revision != 0 {
		t.Fatal(current)
	}
	for _, tc := range []struct{ flag, value, want string }{
		{"--day-zone", "Asia/Taipei", "day_zone"}, {"--daily-budget", "123", "daily_budget_tokens"}, {"--rate-15m", "21", "rate_15m_tokens"},
		{"--stall-runs", "1", "stall_runs"}, {"--stall-failures", "4", "stall_failures"}, {"--stall-hours", "24", "stall_hours"},
	} {
		var p store.UsageAlertSettingsPreview
		get(&p, tc.flag, tc.value, "--preview")
		raw, _ := json.Marshal(p.Values)
		old, _ := json.Marshal(current.UsageAlertValues)
		var before, after map[string]any
		if json.Unmarshal(raw, &after) != nil || json.Unmarshal(old, &before) != nil || fmt.Sprint(after[tc.want]) != tc.value {
			t.Fatal(tc, p)
		}
		for k, v := range before {
			if k != tc.want && v != after[k] {
				t.Fatal(tc, p)
			}
		}
	}
	run("Use clawctl-hub usage-alerts [--day-zone ZONE] [--daily-budget N|off] [--rate-15m N|off] [--stall-runs N] [--stall-failures N] [--stall-hours N] [--preview] [--reason TEXT --confirm 'USAGE ALERTS'] [--hub-url URL].", "extra")
	run("Set at least one of --day-zone, --daily-budget, --rate-15m, --stall-runs, --stall-failures or --stall-hours.", "--preview")
	run("Set --day-zone to an IANA time zone such as UTC or America/New_York.", "--day-zone", "Local")
	run("Set --daily-budget to off or a whole number from 1 to 1000000000000.", "--daily-budget", "1.5")
	run("Set --rate-15m to off or a whole number from 1 to 1000000000000.", "--rate-15m", "1000000000001")
	run("Set --stall-runs to a whole number from 1 to 20.", "--stall-runs", "0")
	run("Set --stall-runs to a whole number from 1 to 20.", "--stall-runs")
	run("Set --stall-failures to a whole number from 1 to 20.", "--stall-failures", "21")
	run("Set --stall-hours to a whole number from 1 to 168.", "--stall-hours", "y")
	run("Set --confirm 'USAGE ALERTS' to apply.", "--daily-budget", "150", "--reason", "enable")
	var result store.UsageAlertSettingsResult
	get(&result, "--daily-budget", "150", "--reason", "enable", "--confirm", "USAGE ALERTS")
	if result.Settings.Revision != 1 || *result.Settings.DailyBudgetTokens != 150 {
		t.Fatal(result)
	}
	var p store.UsageAlertSettingsPreview
	get(&p, "--rate-15m", "50", "--preview")
	args := []string{"--day-zone", "UTC", "--daily-budget", "150", "--rate-15m", "50", "--stall-runs", "3", "--stall-failures", "3", "--stall-hours", "6", "--idempotency-key", "retry", "--expected-revision", "1", "--preview-digest", p.PreviewDigest, "--reason", "enable", "--confirm", "USAGE ALERTS"}
	const retry = "A retry needs --idempotency-key, --preview-digest, --expected-revision and all six value flags, without --preview."
	run(retry, append(args, "--preview")...)
	for i := 0; i < 18; i += 2 {
		run(retry, append(append([]string{}, args[:i]...), args[i+2:]...)...)
	}
	get(&result, args...)
	if result.Settings.Revision != 2 || result.Replayed {
		t.Fatal(result)
	}
	get(&result, args...)
	if !result.Replayed {
		t.Fatal(result)
	}
	args[13] = "changed"
	_, msg := run("The usage alert settings changed after your preview. Preview again.", args...)
	if msg != "Retry the same request with --idempotency-key changed --expected-revision 1 --preview-digest "+p.PreviewDigest+" and the same value flags.\n" {
		t.Fatal(msg)
	}
	var out, stderr bytes.Buffer
	if err := runUsageReportCommandWithDeps(t.Context(), []string{"--hub-url", base, "--machine", f.machine.id}, &out, &stderr, deps); err != nil || !strings.Contains(out.String(), "Over budget, 175 of 150 tokens today") || !strings.Contains(out.String(), "Not enough data, data in 0 of the last 60 minutes") {
		t.Fatal(err, out.String())
	}
	get(&result, "--daily-budget", "off", "--rate-15m", "off", "--reason", "disable", "--confirm", "USAGE ALERTS")
	if result.Settings.DailyBudgetTokens != nil || result.Settings.Rate15mTokens != nil {
		t.Fatal(result)
	}
}
