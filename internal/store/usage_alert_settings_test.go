package store

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestUsageAlertSettings(t *testing.T) {
	f := newUsageFixture(t)
	v := UsageAlertValues{DayZone: "UTC", StallRuns: 3, StallFailures: 3, StallHours: 6}
	current, err := f.s.UsageAlertSettings()
	if err != nil || current.Revision != 0 || current.UsageAlertValues != v {
		t.Fatal(current, err)
	}
	f.count("SELECT count(*) FROM ai_usage_alert_settings", 0)
	check := func(candidate UsageAlertValues, field string) {
		t.Helper()
		if got := InvalidUsageAlertField(candidate); got != field {
			t.Fatalf("%+v: %q want %q", candidate, got, field)
		}
		p, err := f.s.PreviewUsageAlertSettings(candidate)
		if field != "" {
			aiRefusal(t, err, "USAGE_ALERT_INVALID")
			if !strings.Contains(err.(*OperatorRequestError).Detail, field) {
				t.Fatal(err)
			}
			return
		}
		a, _ := json.Marshal(current)
		b, _ := json.Marshal(candidate)
		if err != nil || p.PreviewDigest != digestOf("usage-alert-settings:v1:"+string(a)+":"+string(b)) ||
			(p.PreviewDigest == usageSettingsDigest(current, v)) != candidate.Equal(v) {
			t.Fatal(p, err)
		}
	}
	for _, zone := range []string{"", "Local", strings.Repeat("x", 65), "Not/AZone", "UTC", "America/New_York", "Etc/GMT+5", "UTC "} {
		c := v
		c.DayZone = zone
		valid := zone == "UTC" || zone == "America/New_York" || zone == "Etc/GMT+5"
		if ValidUsageDayZone(zone) != valid {
			t.Error(zone)
		}
		if valid {
			check(c, "")
		} else {
			check(c, "day_zone")
		}
	}
	for _, n := range []int64{0, 1, 1_000_000_000_000, 1_000_000_000_001} {
		for _, field := range []string{"daily_budget_tokens", "rate_15m_tokens"} {
			c := v
			if field == "daily_budget_tokens" {
				c.DailyBudgetTokens = &n
			} else {
				c.Rate15mTokens = &n
			}
			if n == 0 || n > 1_000_000_000_000 {
				check(c, field)
			} else {
				check(c, "")
			}
		}
	}
	for field, limit := range map[string]int{"stall_runs": 20, "stall_failures": 20, "stall_hours": 168} {
		for _, n := range []int{0, 1, limit, limit + 1} {
			c := v
			*map[string]*int{"stall_runs": &c.StallRuns, "stall_failures": &c.StallFailures, "stall_hours": &c.StallHours}[field] = n
			if n < 1 || n > limit {
				check(c, field)
			} else {
				check(c, "")
			}
		}
	}
	v.DailyBudgetTokens = new(int64(200))
	p, err := f.s.PreviewUsageAlertSettings(v)
	if err != nil {
		t.Fatal(err)
	}
	req := UsageAlertSettingsRequest{UsageAlertValues: v, Reason: "Reduce spend", Confirm: "USAGE ALERTS", ExpectedRevision: &p.Current.Revision, PreviewDigest: p.PreviewDigest}
	reject := func(r UsageAlertSettingsRequest, key, code string) {
		t.Helper()
		_, err := f.s.ApplyUsageAlertSettings(r, key, AuditEntry{})
		aiRefusal(t, err, code)
	}
	bad := req
	bad.Reason = ""
	reject(bad, "reason", OperatorCodeReasonRequired)
	reject(req, "", OperatorCodeIdempotencyKeyRequired)
	bad = req
	bad.Confirm = "usage alerts"
	reject(bad, "confirm", OperatorCodeConfirmationMismatch)
	bad = req
	bad.ExpectedRevision = nil
	reject(bad, "missing", OperatorCodePreconditionRequired)
	bad = req
	bad.StallRuns = 0
	reject(bad, "invalid", "USAGE_ALERT_INVALID")
	bad = req
	bad.StallHours = 10
	reject(bad, "stale", OperatorCodePreviewStale)
	result, err := f.s.ApplyUsageAlertSettings(req, "apply", AuditEntry{})
	if err != nil || result.Replayed || result.Settings.Revision != 1 || !result.Settings.UsageAlertValues.Equal(v) {
		t.Fatal(result, err)
	}
	f.count("SELECT count(*) FROM audit_log WHERE action='usage-alert-settings' AND subject='usage-alerts' AND reason='Reduce spend' AND outcome='ok'", 1)
	replay, err := f.s.ApplyUsageAlertSettings(req, "apply", AuditEntry{})
	if err != nil || !replay.Replayed || !reflect.DeepEqual(replay.Settings, result.Settings) {
		t.Fatal(replay, err)
	}
	reject(bad, "apply", OperatorCodeIdempotencyConflict)
	reject(req, "conflict", OperatorCodeSettingPolicyConflict)
	p, err = f.s.PreviewUsageAlertSettings(v)
	if err != nil || p.PreviewDigest == req.PreviewDigest {
		t.Fatal(p, err)
	}
	req.PreviewDigest = p.PreviewDigest
	req.ExpectedRevision = &p.Current.Revision
	result, err = f.s.ApplyUsageAlertSettings(req, "unchanged", AuditEntry{})
	if err != nil || result.Settings.Revision != 1 {
		t.Fatal(result, err)
	}
}
