package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
)

// TestDiskAlertAcknowledgementReviewStatesItsEffect asks for the review an
// admin confirms and reads, in each language, what acknowledging changes: the
// alert is not sent again and leaves the count at the top of the page.
func TestDiskAlertAcknowledgementReviewStatesItsEffect(t *testing.T) {
	s, st := newServer(t)
	machine := onlineMachine(t, st, "example-device")
	at := time.Now().UTC().Format(time.RFC3339)
	if _, err := st.DB().Exec(`INSERT INTO disk_alerts(id,machine_id,condition_key,severity,opened_at,last_reading) VALUES('review-me',?,'mount:example:critical','critical',?,?)`, machine, at, at); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	effect := map[navigationLocale]string{
		navigationLocaleEnglish:            "This alert is not sent again while it is open and no longer counts at the top of the page. Its recovery is still announced.",
		navigationLocaleTraditionalChinese: "這則警示在解除前不會再通知，也不再計入頁面頂端的警示數；解除時仍會通知。",
	}
	for locale, sentence := range effect {
		form := url.Values{"id": {"review-me"}, "reason": {"Volume is being replaced on Friday"}}
		r := httptest.NewRequest("POST", "/tenant/disk-alerts/ack/preview", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept-Language", string(locale))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, operatorauth.WithPrincipal(r, diskWebPrincipal(true, false, "")))
		if w.Code != http.StatusOK {
			t.Fatalf("review in %s: status %d", locale, w.Code)
		}
		body := html.UnescapeString(w.Body.String())
		panel := body[strings.Index(body, mustText(t, locale, "disk.alerts.page.ack_heading", "review-me")):]
		confirm := strings.Index(panel, mustText(t, locale, "disk.alerts.page.ack_confirm"))
		if confirm < 0 {
			t.Fatalf("review in %s has no confirm control", locale)
		}
		if !strings.Contains(panel[:confirm], sentence) {
			t.Errorf("review in %s does not say what acknowledging changes before the confirm control", locale)
		}
	}
}

// TestDiskAlertsPageSaysWhatEndsTheRepeat reads the page's own description of
// the repeat: acknowledging is one of the two things that end it.
func TestDiskAlertsPageSaysWhatEndsTheRepeat(t *testing.T) {
	s, _ := newServer(t)
	for locale, sentence := range map[navigationLocale]string{
		navigationLocaleEnglish:            "A critical alert is sent again every six hours until it is acknowledged or cleared. An acknowledged alert stays open and is no longer counted at the top of the page.",
		navigationLocaleTraditionalChinese: "嚴重警示在確認或解除之前，每六小時會再通知一次。已確認的警示仍維持未解除，但不再計入頁面頂端的警示數。",
	} {
		body := html.UnescapeString(getWithLanguage(t, s, "/tenant/disk-alerts", nil, string(locale)).Body.String())
		if !strings.Contains(body, sentence) {
			t.Errorf("disk alerts page in %s does not say what ends the repeat", locale)
		}
	}
}

// TestDiskAlertBannerNamesWhatItCounts reads the banner in each language: it
// counts the alerts nobody has acknowledged and says so.
func TestDiskAlertBannerNamesWhatItCounts(t *testing.T) {
	for locale, label := range map[navigationLocale]string{
		navigationLocaleEnglish:            "Unacknowledged disk alerts · critical: 1 · warnings: 0",
		navigationLocaleTraditionalChinese: "未確認的磁碟警示：1 個重大 · 0 個警告",
	} {
		s, st := newServer(t)
		machine := onlineMachine(t, st, "example-device")
		at := time.Now().UTC().Format(time.RFC3339)
		if _, err := st.DB().Exec(`INSERT INTO disk_alerts(id,machine_id,condition_key,severity,opened_at,last_reading) VALUES('waiting',?,'mount:example:critical','critical',?,?)`, machine, at, at); err != nil {
			t.Fatal(err)
		}
		body := html.UnescapeString(getWithLanguage(t, s, "/tenant/disk-alerts", nil, string(locale)).Body.String())
		if !strings.Contains(body, "<strong>"+label+"</strong>") {
			t.Errorf("banner in %s does not read %q", locale, label)
		}
	}
}
