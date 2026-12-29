package web

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
)

// A preview can still refuse the requested operation (for example, a missing
// job). A reason at the limit must get just as far as a short reason.
func TestPreviewReasonLimits(t *testing.T) {
	const (
		bounded    = "flows.refusal.reason_bounded"
		action     = "action.refusal.reason"
		deployment = "deployment.refusal.reason_long"
		plan       = "channel=stable&version=1.0.0&artifact_sha256=sample&batch_size=1&execution_timeout_seconds=300&irreversible=false"
	)
	for _, tc := range []struct{ path, fields, refusal string }{
		{"/enrollments/preview", "name=sample-host-2&monitor_only=false", bounded},
		{"/machines/{pending}/revoke-token/preview", "", bounded},
		{"/machines/{id}/notes-preview", "notes=sample", bounded},
		{"/machines/{id}/display-name-preview", "display_name=sample-host-2", bounded},
		{"/machines/{id}/lifecycle-preview", "desired_state=retired&expected_revision=1", bounded},
		{"/machines/{id}/execution-policy/preview", "revision=1&mode=monitor_only", bounded},
		{"/machines/{id}/device-sync-preview", "timeout=300", action},
		{"/machines/{id}/diagnostic-noop-preview", "timeout=30", action},
		{"/machines/{id}/collect-diagnostics-preview", "timeout=300", action},
		{"/machines/{id}/identity-preview", "", action},
		{"/machines/{id}/credential-rotation-preview", "", action},
		{"/machines/{id}/credential-revocation-preview", "", action},
		{"/machines/enrollment/limit-preview", "limit=15", action},
		{"/jobs/sample-job/verifier-assignment-preview", "verifier_id=sample", bounded},
		{"/settings/tailnet/peer-ignore-preview", "peer_id=sample&action=ignore&days=1", bounded},
		{"/tenant/maintenance/restore-drill-preview", "", bounded},
		{"/tenant/maintenance/retention/prune-preview", "", bounded},
		{"/tenant/verifiers/preview", "display_name=sample", action},
		{"/tenant/verifiers/sample/revocation-preview", "", action},
		{"/tenant/offline-alerts/preview", "minutes=60", bounded},
		{"/tenant/schedules/preview", "expected_revision=0&name=sample&script_id=fleet-probe-v1&targets={id}&cron=0+0+*+*+*&tz=UTC", bounded},
		{"/tenant/schedules/preview", "operation=set-enabled&id=sample&expected_revision=1", bounded},
		{"/machines/configuration/policy-preview", "policy_id=sample&checkin_interval_seconds=300&observation_interval_seconds=300", bounded},
		{"/machines/configuration/assignment-preview", "scope_id={id}&scope_type=machine&policy_id=sample&policy_revision=1", bounded},
		{"/machines/compliance/policy-preview", "policy_id=sample&rule_checkin_max_age=on&max_age_seconds=900", bounded},
		{"/machines/compliance/assignment-preview", "scope_id={id}&scope_type=machine&policy_id=sample&policy_revision=1", bounded},
		{"/apps/artifact-fetches/preview", "name=sample&version=1.0.0", bounded},
		{"/apps/store/packages/preview", "artifact_sha256=sample", bounded},
		{"/apps/profiles/preview", "profile_id=sample&revision=1&package=sample", bounded},
		{"/apps/profiles/default-preview", "", bounded},
		{"/apps/profile-assignments/preview", "machine_id={id}&profile=sample@1", bounded},
		{"/apps/packages/sample/removal-preview", "", action},
		{"/tenant/disk-clean/profile-preview", "", action},
		{"/tenant/disk-clean/dry-run-preview", "", action},
		{"/tenant/disk-clean/canary-preview", "", action},
		{"/tenant/disk-clean/rollouts/sample/continuation-preview", "", action},
		{"/tenant/disk-clean/rollouts/sample/abandonment-preview", "", action},
		{"/tenant/disk-policies/preview", "", bounded},
		{"/tenant/approvals/preview", "id=sample&decision=approved", bounded},
		{"/tenant/disk-alerts/ack/preview", "id=sample", bounded},
		{"/disk-reports/sample/actions", "action=quarantine&item_ids=sample", bounded},
		{"/machines/{id}/quarantine/restore", "quarantine_id=sample&item_ids=sample", bounded},
		{"/machines/{id}/disk/ownership", "revision=0&scope=user&action=handoff", bounded},
		{"/machines/{id}/disk/ownership", "revision=0&scope=user&action=rollback", bounded},
		{"/machines/{id}/disk/actions", "action=preview&policy_id=disk-default", bounded},
		{"/machines/{id}/disk/actions", "action=deep&policy_id=disk-default", bounded},
		{"/machines/{id}/disk/actions", "action=cleanup&policy_id=disk-default", bounded},
		{"/machines/{id}/disk/actions", "action=schedule&policy_id=disk-default", bounded},
		{"/machines/{id}/disk/actions", "action=toggle&schedule_id=sample", bounded},
		{"/deployments/preview", plan, deployment},
		{"/deployments/expedite-preview", plan, deployment},
		{"/deployments/sample/continue-preview", "", deployment},
		{"/deployments/sample/retry-preview", "", deployment},
		{"/deployments/sample/pause-preview", "", deployment},
		{"/deployments/sample/skip-failed-batch-preview", "", deployment},
		{"/deployments/sample/abandon-preview", "", deployment},
		{"/updates/rings/stable/pause-preview", "", deployment},
		{"/updates/rings/stable/soak-preview", "business_days=2", deployment},
	} {
		t.Run(tc.path, func(t *testing.T) {
			s, st := newServer(t)
			s.SetHubBase("https://hub.example.test/")
			id := onlineMachine(t, st, "sample-host-1")
			path := strings.ReplaceAll(tc.path, "{id}", id)
			if strings.Contains(path, "{pending}") {
				pending, _, err := st.CreateEnrollTokenFor("sample-host-3", time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				path = strings.ReplaceAll(path, "{pending}", pending)
			}
			form, err := url.ParseQuery(strings.ReplaceAll(tc.fields, "{id}", id))
			if err != nil {
				t.Fatal(err)
			}
			if path == "/tenant/disk-policies/preview" {
				form = diskWebEditForm()
			}
			if strings.HasSuffix(path, "/disk/actions") {
				createDiskWebPolicy(t, s, st)
			}
			for _, lang := range []string{"en", "zh-Hant"} {
				actor := diskWebPrincipal(true, false, "")
				if path == schedulesBack+"/preview" {
					actor = scheduleWebPrincipal()
				}
				post := func(reason string) *httptest.ResponseRecorder {
					form.Set("reason", reason)
					return principalRequestInLanguage(t, s, "POST", path, form, actor, lang)
				}
				limit := strings.Repeat("a", boundedtext.MaxReasonRunes)
				want := catalogText(t, lang, tc.refusal)
				long := post(limit + "a")
				if long.Code != 400 || !strings.HasPrefix(long.Header().Get("Content-Type"), "text/html") || !strings.Contains(long.Body.String(), want) || strings.Contains(long.Body.String(), limit) {
					t.Errorf("%s 501 characters: HTTP %d %s, want localized reason refusal without echo", lang, long.Code, long.Header().Get("Content-Type"))
				}
				invalid := post("first\nsecond")
				if invalid.Code != 400 || !(strings.Contains(invalid.Body.String(), want) || strings.Contains(invalid.Body.String(), catalogText(t, lang, action))) {
					t.Errorf("%s control character: HTTP %d, want localized reason refusal", lang, invalid.Code)
				}
				if strings.HasPrefix(path, "/machines/configuration/") || strings.HasPrefix(path, "/machines/compliance/") {
					if strings.Contains(post(strings.Repeat("字", boundedtext.MaxReasonRunes)).Body.String(), want) {
						t.Errorf("%s reason counted in bytes", lang)
					}
				}
				if path == "/settings/tailnet/peer-ignore-preview" || (strings.HasPrefix(path, "/apps/") && tc.refusal == bounded) {
					// These confirmations count bytes, and a preview
					// refuses what its confirmation would refuse.
					if wide := post(strings.Repeat("字", 167)); wide.Code != 400 || !strings.Contains(wide.Body.String(), want) {
						t.Errorf("%s 501 bytes: HTTP %d, want the reason refusal", lang, wide.Code)
					}
				}
				short, at := post("review"), post(limit)
				if at.Code != short.Code || strings.Contains(at.Body.String(), want) || !strings.HasPrefix(at.Header().Get("Content-Type"), "text/html") {
					t.Errorf("%s 500 characters: HTTP %d, short reason HTTP %d", lang, at.Code, short.Code)
				}
				if path == "/enrollments/preview" || strings.Contains(path, "/revoke-token/preview") || strings.HasSuffix(path, "/notes-preview") {
					if at.Code != 200 || !strings.Contains(at.Body.String(), limit) {
						t.Errorf("%s valid reason did not reach review", lang)
					}
					if strings.HasSuffix(path, "/notes-preview") {
						continue
					}
					for _, reason := range []string{"", "   ", strings.Repeat("字", boundedtext.MaxReasonRunes)} {
						if got := post(reason); got.Code != 200 {
							t.Errorf("%s optional reason refused: HTTP %d", lang, got.Code)
						}
					}
				}
			}
		})
	}
}
