package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestJobConfirmationsSayWhenTheDeviceIsNotReporting(t *testing.T) {
	cases := []struct {
		action, name, timeout string
		edit                  func(*model.Checkin)
	}{
		{"device-sync", "sync-silent", "60", func(c *model.Checkin) { c.DeviceSyncV1 = true }},
		{"collect-diagnostics", "collect-silent", "60", func(c *model.Checkin) { c.CollectDiagnosticsV1 = true }},
		{"diagnostic-noop", "noop-silent", "90", func(*model.Checkin) {}},
	}
	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			s, st := newServer(t)
			last := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
			id := enroll(t, st, tc.name, last.Add(-time.Hour))
			latest := checkin(last)
			tc.edit(&latest)
			if err := st.RecordCheckin(id, latest, last); err != nil {
				t.Fatal(err)
			}
			stamp := last.Local().Format("2006-01-02 15:04")
			form := url.Values{"timeout": {tc.timeout}, "reason": {"walkthrough"}}
			en := postForm(t, s, "/machines/"+id+"/"+tc.action+"-preview", form)
			zh := postFormInLanguage(t, s, "/machines/"+id+"/"+tc.action+"-preview", form, "zh-Hant")
			if en.Code != http.StatusOK || !strings.Contains(en.Body.String(), "The device has not checked in since "+stamp+
				". The job starts when the device next asks the Hub for work; its timeout counts from that start.") ||
				!strings.Contains(en.Body.String(), `action="/machines/`+id+`/`+tc.action+`-jobs"`) {
				t.Fatalf("en status=%d body=%s", en.Code, en.Body.String())
			}
			if zh.Code != http.StatusOK || !strings.Contains(zh.Body.String(), "裝置自 "+stamp+" 起沒有報到。") {
				t.Fatalf("zh status=%d body=%s", zh.Code, zh.Body.String())
			}
		})
	}
}
