package web

import (
	"html"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func usageForm() url.Values {
	return url.Values{"day_zone": {"Asia/Taipei"}, "daily_budget_tokens": {"250"}, "rate_15m_tokens": {"50"}, "stall_runs": {"5"}, "stall_failures": {"4"}, "stall_hours": {"9"}, "reason": {"Watch spend"}}
}

func TestUsageAlertPage(t *testing.T) {
	s, st := usageWebServer(t)
	for _, lang := range []string{"en", "zh-Hant"} {
		text := func(key string, args ...any) string {
			return mustText(t, navigationLocale(lang), "usage_alerts."+key, args...)
		}
		for _, role := range []string{"view", "operate", "admin"} {
			p := diskWebPrincipal(role == "admin", false, "")
			if role == "operate" {
				p.GrantedCapabilities.Operate = "example.com/cap/clawctl-operate"
			}
			rec := principalRequestInLanguage(t, s, "GET", usageAlertsBack, nil, p, lang)
			body := html.UnescapeString(rec.Body.String())
			if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || strings.Contains(body, `action="/tenant/usage-alerts/preview"`) != (role == "admin") {
				t.Fatal(lang, role, rec.Code)
			}
			usageContains(t, body, text("heading"), text("summary"), text("stall_value", 3, 3, 6), text("channels"), text("budget_rule"), text("rate_rule", "80%"), text("stall_rule"), `href="/tenant/usage-alerts"`)
			if strings.Index(body, `href="/tenant/offline-alerts"`) > strings.Index(body, `href="/tenant/usage-alerts"`) {
				t.Fatal("navigation order")
			}
		}
		if rec := adminGetInLanguage(t, s, usageAlertsBack+"?x=1", lang); rec.Code != 400 || !strings.Contains(rec.Body.String(), text("query")) {
			t.Fatal(rec.Code)
		}
		rec := postFormInLanguage(t, s, usageAlertsBack+"/preview", usageForm(), lang)
		if rec.Code != 200 {
			t.Fatal(rec.Code)
		}
		usageContains(t, html.UnescapeString(rec.Body.String()), text("change.zone", "UTC", "Asia/Taipei"),
			text("change.budget", text("off"), text("tokens", 250)), text("change.rate", text("off"), text("tokens", 50)),
			text("change.stall_runs", 3, 5), text("change.stall_failures", 3, 4), text("change.stall_hours", 6, 9),
			text("effect"), text("effect_zone"), text("reason", "Watch spend"), text("type_confirm"))
	}
	review := func() url.Values {
		form := usageForm()
		rec := postFormInLanguage(t, s, usageAlertsBack+"/preview", form, "en")
		for key, values := range form {
			if got := hiddenFormValue(t, rec.Body.String(), key); got != values[0] {
				t.Fatal(key, got)
			}
		}
		for _, key := range []string{"expected_revision", "preview_digest", "idempotency_key"} {
			form.Set(key, hiddenFormValue(t, rec.Body.String(), key))
		}
		form.Set("confirm", "USAGE ALERTS")
		return form
	}
	modified := review()
	modified.Set("stall_hours", "8")
	refused := postFormInLanguage(t, s, usageAlertsBack+"/apply", modified, "en")
	if refused.Code != 412 || !strings.Contains(refused.Body.String(), messages["usage_alerts.refusal.change"].en) {
		t.Fatal("stale preview", refused.Code)
	}
	apply, stale := review(), review()
	for range 2 {
		rec := postForm(t, s, usageAlertsBack+"/apply", apply)
		if rec.Code != 303 || rec.Header().Get("Location") != usageAlertsBack {
			t.Fatal(rec.Code)
		}
	}
	current, err := st.UsageAlertSettings()
	if err != nil || current.Revision != 1 || current.DayZone != "Asia/Taipei" || *current.DailyBudgetTokens != 250 {
		t.Fatal(current, err)
	}
	rec := postFormInLanguage(t, s, usageAlertsBack+"/apply", stale, "zh-Hant")
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), messages["usage_alerts.refusal.change"].zhHant) {
		t.Fatal(rec.Code)
	}
	rec = postFormInLanguage(t, s, usageAlertsBack+"/preview", usageForm(), "en")
	usageContains(t, rec.Body.String(), "No value changes. Applying keeps revision 1.", messages["usage_alerts.effect"].en)
	if strings.Contains(rec.Body.String(), messages["usage_alerts.effect_zone"].en) || strings.Contains(rec.Body.String(), "\u2192") {
		t.Fatal("unchanged fields")
	}
}

func TestUsageAlertRefusals(t *testing.T) {
	s, st := usageWebServer(t)
	for _, lang := range []string{"en", "zh-Hant"} {
		for field, bad := range map[string]string{"day_zone": "Local", "daily_budget_tokens": "0", "rate_15m_tokens": "1.2", "stall_runs": "21", "stall_failures": "no", "stall_hours": "169", "form": "extra"} {
			form := usageForm()
			form.Set(field, bad)
			rec := postFormInLanguage(t, s, usageAlertsBack+"/preview", form, lang)
			if rec.Code != 400 || !strings.Contains(rec.Body.String(), mustText(t, navigationLocale(lang), "usage_alerts.refusal."+field)) {
				t.Errorf("%s %s: %d", lang, field, rec.Code)
			}
		}
		form := usageForm()
		preview := postFormInLanguage(t, s, usageAlertsBack+"/preview", form, lang)
		for _, key := range []string{"expected_revision", "preview_digest", "idempotency_key"} {
			form.Set(key, hiddenFormValue(t, preview.Body.String(), key))
		}
		rec := postFormInLanguage(t, s, usageAlertsBack+"/apply", form, lang)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), mustText(t, navigationLocale(lang), "usage_alerts.refusal.confirm")) {
			t.Fatal(rec.Code)
		}
		form.Del("expected_revision")
		rec = postFormInLanguage(t, s, usageAlertsBack+"/apply", form, lang)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), mustText(t, navigationLocale(lang), "usage_alerts.refusal.form")) {
			t.Fatal(rec.Code)
		}
	}
	var count int
	if err := st.DB().QueryRow(`SELECT count(*) FROM audit_log WHERE action='usage-alert-settings' AND subject='usage-alerts' AND outcome='failed' AND detail LIKE '%invalid usage alert settings form%'`).Scan(&count); err != nil || count != 16 {
		t.Fatal(count, err)
	}
}

func TestUsageLightsWeb(t *testing.T) {
	s, st := usageWebServer(t)
	id := enroll(t, st, "Lab", st.Now())
	usageWindow(t, st, id)
	usageExec(t, st, "INSERT INTO ai_usage_alert_settings VALUES (1,'Asia/Taipei',175,10,1,1,6,1)")
	for _, lang := range []string{"en", "zh-Hant"} {
		text := func(key string, args ...any) string {
			return mustText(t, navigationLocale(lang), "usage.light."+key, args...)
		}
		body := html.UnescapeString(getInLanguage(t, s, "/machines/"+id, lang))
		usageContains(t, body, text("budget"), text("over")+" \u00b7 "+text("budget_detail", 175, 175), text("not_enough_data")+" \u00b7 "+text("rate_data", 0), text("stall"), text("settings"), `href="/tenant/usage-alerts"`)
	}
	for i := 1; i <= 3; i++ {
		at := st.Now().Add(-time.Duration(i) * time.Minute).Format(time.RFC3339)
		usageExec(t, st, `INSERT INTO ticket_occupancy_observation(observation_id,machine_id,provider,measured_at,received_at,occupant_evidence,job_id,run_status,total_tokens,source)
 VALUES(?,?,'p',?,?,'','nightly','error',10,'cron_run_logs')`, at, id, at, at)
	}
	for _, lang := range []string{"en", "zh-Hant"} {
		text := func(key string, args ...any) string {
			return mustText(t, navigationLocale(lang), "usage.light."+key, args...)
		}
		body := html.UnescapeString(getInLanguage(t, s, "/machines/"+id, lang))
		usageContains(t, body, text("high")+" \u00b7 "+text("rate_detail", 30), text("suspected"), "<li>"+text("job", store.UsageJobRef(id, "nightly"))+"</li>")
		if strings.Contains(body, "nightly") {
			t.Error("machine page contains the raw job ID")
		}
		fleet := getInLanguage(t, s, "/reports/usage", lang)
		usageContains(t, fleet, "Asia/Taipei", text("budget"), text("rate"), text("stall"), "<td>"+text("over")+"</td>", "<td>"+text("high")+"</td>", "<td>"+text("suspected")+"</td>", "<td></td><td></td><td></td>")
	}
}
