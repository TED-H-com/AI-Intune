package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// A check-in and a job of the same kind on another device, both between the
// confirmation page and the confirm, leave the device and the job unchanged,
// so the confirm still creates the job.
func TestJobConfirmationsOutliveACheckinAndOtherDevices(t *testing.T) {
	cases := []struct {
		action, name, timeout string
		edit                  func(*model.Checkin)
	}{
		{"device-sync", "sync-checkin", "60", func(c *model.Checkin) { c.DeviceSyncV1 = true }},
		{"collect-diagnostics", "collect-checkin", "60", func(c *model.Checkin) { c.CollectDiagnosticsV1 = true }},
		{"diagnostic-noop", "noop-checkin", "90", func(*model.Checkin) {}},
	}
	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			s, st := newServer(t)
			previewPage := func(id string) string {
				t.Helper()
				preview := postForm(t, s, "/machines/"+id+"/"+tc.action+"-preview", url.Values{
					"timeout": {tc.timeout}, "reason": {"walkthrough"},
				})
				body := preview.Body.String()
				if preview.Code != http.StatusOK || strings.Contains(body, "<th>Revision</th>") ||
					strings.Contains(body, "has not checked in since") || strings.Contains(body, "withholding jobs") {
					t.Fatalf("preview status=%d body=%s", preview.Code, body)
				}
				return body
			}
			confirm := func(id, name, body string) {
				t.Helper()
				created := postForm(t, s, "/machines/"+id+"/"+tc.action+"-jobs", url.Values{
					"timeout":         {tc.timeout},
					"confirm":         {name},
					"reason":          {"walkthrough"},
					"preview_digest":  {hiddenFormValue(t, body, "preview_digest")},
					"idempotency_key": {hiddenFormValue(t, body, "idempotency_key")},
				})
				if created.Code != http.StatusSeeOther || !strings.HasPrefix(created.Header().Get("Location"), "/jobs/") {
					t.Fatalf("confirm %s status=%d body=%s", name, created.Code, created.Body.String())
				}
			}
			report := func(id string, at time.Time) {
				t.Helper()
				latest := checkin(at)
				tc.edit(&latest)
				if err := st.RecordCheckin(id, latest, at); err != nil {
					t.Fatal(err)
				}
			}
			// Whole seconds in the past, so the second check-in is newer than the
			// first and older than the job.
			now := time.Now().UTC().Truncate(time.Second)
			id := enroll(t, st, tc.name, now.Add(-time.Hour))
			report(id, now.Add(-2*time.Second))
			body := previewPage(id)
			report(id, now.Add(-time.Second))
			otherID := enroll(t, st, tc.name+"-other", now.Add(-time.Hour))
			report(otherID, now.Add(-2*time.Second))
			confirm(otherID, tc.name+"-other", previewPage(otherID))
			confirm(id, tc.name, body)
		})
	}
}
