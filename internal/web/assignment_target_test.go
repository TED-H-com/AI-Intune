package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Both device assignment forms read the Target ID by the rule the assignment
// uses: a machine ID, or the exact name of one active device.
func TestAssignmentPreviewResolvesTheTargetTheAssignmentUses(t *testing.T) {
	s, st := newServer(t)
	named := onlineMachine(t, st, "Target-Host")
	if err := st.RetireMachine(onlineMachine(t, st, "Target-Host"), time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	onlineMachine(t, st, "Twin")
	onlineMachine(t, st, "Twin")
	publishConfigurationPolicy(t, s, "fast-fleet", 60, 300, "assignment target")
	publishCompliancePolicyWeb(t, s, "fleet-floor", url.Values{
		"rule_checkin_max_age": {"on"}, "max_age_seconds": {"900"}}, "assignment target")
	for _, form := range []struct{ preview, apply, policy string }{
		{"/machines/compliance/assignment-preview", "/machines/compliance/assignments", "fleet-floor"},
		{"/machines/configuration/assignment-preview", "/machines/configuration/assignments", "fast-fleet"},
	} {
		preview := func(target, lang string) *httptest.ResponseRecorder {
			return postFormInLanguage(t, s, form.preview, url.Values{
				"scope": {"machine"}, "scope_id": {target}, "policy_id": {form.policy},
				"policy_revision": {"1"}, "reason": {"assignment target"},
			}, lang)
		}
		for _, target := range []string{named, "Target-Host"} {
			rec := preview(target, "en")
			body := rec.Body.String()
			if rec.Code != http.StatusOK || hiddenFormValue(t, body, "scope_id") != named ||
				!strings.Contains(body, `Target-Host · <span class="mono">`+named+`</span>`) {
				t.Fatalf("%s %q = %d：%s", form.preview, target, rec.Code, tail(body, 2500))
			}
			apply := postForm(t, s, form.apply, url.Values{
				"scope": {"machine"}, "scope_id": {hiddenFormValue(t, body, "scope_id")},
				"policy_id": {form.policy}, "policy_revision": {"1"},
				"preview_digest":   {hiddenFormValue(t, body, "preview_digest")},
				"idempotency_key":  {hiddenFormValue(t, body, "idempotency_key")},
				"reason":           {"assignment target"},
				"confirm_scope_id": {named},
			})
			if apply.Code != http.StatusSeeOther {
				t.Fatalf("%s %q = %d：%s", form.apply, target, apply.Code, tail(apply.Body.String(), 2500))
			}
		}
		for _, tc := range []struct {
			target, lang, detail string
			status               int
		}{
			{"Unknown-Host", "en", "Unknown-Host is not the machine ID or name of an active device. Enter the machine ID shown on the device page.", http.StatusNotFound},
			{"Unknown-Host", "zh-Hant", "Unknown-Host 不是使用中裝置的機器 ID 或名稱。請輸入裝置頁面上顯示的機器 ID。", http.StatusNotFound},
			{"Twin", "en", "Twin is the name of 2 active devices. Enter the machine ID shown on the device page.", http.StatusBadRequest},
			{"Twin", "zh-Hant", "Twin 是 2 台使用中裝置的名稱。請輸入裝置頁面上顯示的機器 ID。", http.StatusBadRequest},
			{"Bad\x1b[2J", "en", "Bad�[2J is not the machine ID or name of an active device. Enter the machine ID shown on the device page.", http.StatusNotFound},
		} {
			if rec := preview(tc.target, tc.lang); rec.Code != tc.status || !consoleRefusalMatches(rec, tc.detail) {
				t.Errorf("%s %q (%s) = %d：%s", form.preview, tc.target, tc.lang, rec.Code, tail(rec.Body.String(), 2500))
			}
		}
	}
}
