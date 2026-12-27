package web

import (
	"context"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestErrorReportPages(t *testing.T) {
	s, st := newServer(t)
	machine := onlineMachine(t, st, "sample-host-1")
	fp := "x/%?#測試\u202e"
	now := st.Now()
	var batch []errlog.Record
	for i := range errlog.MaxMachineRecordsPerHour + 1 {
		batch = append(batch, errlog.Record{TS: now.Add(time.Duration(i)), MachineID: machine, Component: "agent", Code: "sample.failure", Level: "warn", Version: "v1", Msg: "first\nsecond\x1b", Fingerprint: fp, Count: 5, Context: map[string]any{"a": "sample context"}})
	}
	if _, err := st.InsertErrors(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/reports/errors", "/reports/errors/records?fingerprint=test"} {
		w := getWithLanguage(t, s, path, nil, "en")
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("off %s %d cache %s", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}
	for _, path := range []string{"/reports", "/reports/software", "/machines/" + machine} {
		if strings.Contains(getInLanguage(t, s, path, "en"), "/reports/errors") {
			t.Errorf("off %s lists report", path)
		}
	}
	s.operator.SetErrorIngestEnabled(true)
	for _, lang := range []string{"en", "zh-TW"} {
		index := getInLanguage(t, s, "/reports", lang)
		if strings.Count(index, `href="/reports/errors"`) < 2 {
			t.Error("missing index or rail entry")
		}
		body := html.UnescapeString(getInLanguage(t, s, "/reports/errors?since=7d&component=agent&machine="+machine, lang))
		want := []string{"Most frequent", "By device and component", "Not stored", "Error records in 24 h: 240"}
		if lang == "zh-TW" {
			want = []string{"最常發生", "依機器與元件", "未儲存", "24 小時內的錯誤記錄：240"}
		}
		for _, text := range append(want[:3:3], "sample-host-1", "sample.failure", "first", "1200", "x/%?#測試�", `href="/machines/`+machine+`"`) {
			if !strings.Contains(body, text) {
				t.Errorf("%s missing %s", lang, text)
			}
		}
		if strings.Contains(body, "second�") || strings.ContainsAny(body, "\x1b\u202e") {
			t.Fatal("unsafe summary")
		}
		match := regexp.MustCompile(`href="(/reports/errors/records\?[^"]+)"`).FindStringSubmatch(body)
		if len(match) != 2 {
			t.Fatal("no records link")
		}
		link, err := url.Parse(match[1])
		if err != nil || link.Query().Get("fingerprint") != fp || link.Query().Get("machine") != machine || link.Query().Get("since") != "7d" || link.Query().Get("component") != "agent" {
			t.Fatal("incorrect records link")
		}
		detail := getInLanguage(t, s, match[1], lang)
		order := "Newest received first. Records received together are ordered by device time."
		empty := "No records were refused in this window."
		if lang == "zh-TW" {
			order = "依 Hub 收到的時間由新到舊；同時收到的記錄依裝置時間排序。"
			empty = "這段期間沒有被拒收的記錄。"
		}
		if strings.Count(detail, order) != 1 || strings.Index(detail, order) > strings.Index(detail, "<article") {
			t.Errorf("%s missing one ordering note above records", lang)
		}
		if !strings.Contains(getInLanguage(t, s, "/reports/errors?machine=absent", lang), empty) {
			t.Errorf("%s missing refusal empty state", lang)
		}
		if regexp.MustCompile(`[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:`).MatchString(body+detail) ||
			!strings.Contains(detail, batch[errlog.MaxMachineRecordsPerHour-1].TS.Local().Format("2006-01-02 15:04:05.000")) {
			t.Errorf("%s expected local times without RFC3339 timestamps", lang)
		}
		summary, _, err := st.ErrorSummary(t.Context(), store.ErrorReportFilter{From: now.Add(-time.Hour), Through: st.Now()})
		if err != nil || len(summary) != 1 {
			t.Fatal("receipt", err)
		}
		receipt, err := time.Parse(time.RFC3339, summary[0].LastReceipt)
		localReceipt := receipt.Local().Format("2006-01-02 15:04:05")
		if err != nil || strings.Count(body, localReceipt) < 3 || !strings.Contains(detail, "<dd>"+localReceipt+"</dd>") ||
			!strings.Contains(body, receipt.Truncate(time.Hour).Local().Format("2006-01-02 15:04:05")) {
			t.Errorf("%s expected local receipt times", lang)
		}
		assertRenderedInterfaceCopy(t, lang+" errors", body)
		assertRenderedInterfaceCopy(t, lang+" error records", detail)
		if !strings.Contains(detail, "second�") || !strings.Contains(detail, "sample context") || !strings.Contains(detail, "cursor=") || strings.ContainsAny(detail, "\x1b\u202e") {
			t.Fatal("record details or pagination")
		}
		device := getInLanguage(t, s, "/machines/"+machine, lang)
		if !strings.Contains(device, want[3]) || !strings.Contains(device, "/reports/errors?machine="+machine) {
			t.Error("device link missing")
		}
	}
}

func TestErrorReportEmptyAndFailure(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	s.operator.SetErrorIngestEnabled(true)
	if strings.Contains(getInLanguage(t, s, "/machines/"+id, "en"), "Error records in 24 h") {
		t.Fatal("zero count shown")
	}
	for _, path := range []string{"/reports/errors", "/reports/errors/records?fingerprint=x"} {
		w := getWithLanguage(t, s, path, nil, "en")
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "No error records in this window.") {
			t.Errorf("%s empty response %d", path, w.Code)
		}
	}
}

func TestErrorReportDeviceUnavailable(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	s.operator.SetErrorIngestEnabled(true)
	mux := http.NewServeMux()
	s.Routes(mux)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	req := verifiedWebRequest(httptest.NewRequestWithContext(ctx, http.MethodGet, "/machines/"+id, nil), "example.com/cap/clawctl-view")
	req.Header.Set("Accept-Language", "en")
	mux.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Error records: unavailable") || strings.Contains(w.Body.String(), "/reports/errors?machine=") {
		t.Fatalf("device with failed count %d", w.Code)
	}
}

func TestErrorReportLegacy(t *testing.T) {
	s, st := newServer(t)
	s.operator.SetErrorIngestEnabled(true)
	_, err := st.InsertErrors(t.Context(), []errlog.Record{{MachineID: "sample", TS: st.Now(), Component: "agent", Count: 1, Fingerprint: strings.Repeat("x", 129), Msg: "hidden preview"}})
	if err != nil {
		t.Fatal(err)
	}
	body := getInLanguage(t, s, "/reports/errors", "en")
	if !strings.Contains(body, "xxxxxxxx") || strings.Contains(body, "/reports/errors/records?") || strings.Contains(body, "hidden preview") || !strings.Contains(body, "UTC hours that overlap") {
		t.Fatal("legacy link, preview or hour description")
	}
}

func TestErrorReportBusyDevice(t *testing.T) {
	v := deviceErrorResult("sample", 0, store.ErrErrorReadBusy)
	if v == nil || !v.Unavailable || v.Href != "" {
		t.Fatal("busy device state")
	}
}

func TestErrorReportRefusals(t *testing.T) {
	for _, tc := range []struct {
		path   string
		status int
		en, zh string
	}{
		{"/reports/errors", 200, "Error records are off on this Hub.", "這個 Hub 的錯誤記錄已關閉。"},
		{"/reports/errors/records", 200, "Error records are off on this Hub.", "這個 Hub 的錯誤記錄已關閉。"},
		{"/reports/errors?since=1d", 400, "Choose a period of 24 hours, 7 days or 30 days.", "請選擇 24 小時、7 天或 30 天。"},
		{"/reports/errors?other=x", 400, "This link is not valid. Open Error records again.", "這個連結無效，請重新開啟「錯誤記錄」。"},
		{"/reports/errors?fingerprint=x", 400, "This link is not valid. Open Error records again.", "這個連結無效，請重新開啟「錯誤記錄」。"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			s, _ := newServer(t)
			s.operator.SetErrorIngestEnabled(tc.status != http.StatusOK)
			for lang, detail := range map[string]string{"en": tc.en, "zh-TW": tc.zh} {
				w := getWithLanguage(t, s, tc.path, nil, lang)
				body := html.UnescapeString(w.Body.String())
				assertRenderedInterfaceCopy(t, lang+" error report refusal", body)
				back := "/reports/errors"
				if tc.status == http.StatusOK {
					back = "/reports"
					title, step := "Error records", "Set ERROR_INGEST_ENABLED=1 in the Hub's environment and restart the Hub. Devices send records they kept while error records were off at their next check-in."
					if lang == "zh-TW" {
						title, step = "錯誤記錄", "在 Hub 的環境變數設定 ERROR_INGEST_ENABLED=1，然後重新啟動 Hub。裝置會在下次回報時，傳送停用期間保留的錯誤記錄。"
					}
					if !strings.Contains(body, "<h1>"+title+"</h1>") || !strings.Contains(body, step) {
						t.Errorf("%s missing off heading or enablement step", lang)
					}
				}
				if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(body, detail) || !strings.Contains(body, `href="`+back+`"`) {
					t.Errorf("%s got %d, want %d with %q and %s", lang, w.Code, tc.status, detail, back)
				}
			}
		})
	}
}

func checkErrorRecordRefusal(t *testing.T, rec *httptest.ResponseRecorder, back, label, detail string) {
	t.Helper()
	body := html.UnescapeString(rec.Body.String())
	_, rest, _ := strings.Cut(body, `<div class="panel">`)
	panel, _, ok := strings.Cut(rest, "</div>")
	if rec.Code != http.StatusBadRequest || rec.Header().Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(body, "<nav aria-label=") ||
		strings.Contains(body, "Nothing changed.") || strings.Contains(body, "狀態未變更。") ||
		!ok || !strings.Contains(panel, `<p class="status-detail">`+detail) ||
		!strings.Contains(panel, `<a href="`+back+`">← `+label+`</a>`) {
		t.Errorf("got %d, want refusal panel with %q and %q linking to %s", rec.Code, detail, label, back)
	}
}

func TestErrorRecordRefusalLinks(t *testing.T) {
	s, _ := newServer(t)
	s.operator.SetErrorIngestEnabled(true)
	const summary = "/reports/errors"
	const filters = "component=a%26b&fingerprint=x%2F%3F%23%E6%B8%AC&machine=sample&since=7d"
	const first = errorRecordsPath + "?" + filters
	for _, tc := range []struct {
		name, query, back, en, zh string
	}{
		{"missing", "", summary, "Open a record list from Error records.", "請從「錯誤記錄」開啟記錄清單。"},
		{"blank", "?fingerprint=%20", summary, "Open a record list from Error records.", "請從「錯誤記錄」開啟記錄清單。"},
		{"blank and cursor", "?fingerprint=+&cursor=", summary, "Open a record list from Error records.", "請從「錯誤記錄」開啟記錄清單。"},
		{"malformed", "?fingerprint=x&cursor=%zz", summary, "This link is not valid. Open Error records again.", "這個連結無效，請重新開啟「錯誤記錄」。"},
		{"duplicate", "?fingerprint=x&cursor=&cursor=bad", summary, "This link is not valid. Open Error records again.", "這個連結無效，請重新開啟「錯誤記錄」。"},
		{"long", "?fingerprint=" + strings.Repeat("x", errlog.MaxFingerprintBytes+1), summary, "Choose a fingerprint of at most 128 bytes.", "請選擇長度不超過 128 位元組的指紋。"},
		{"cursor", "?cursor=bad&" + filters, first, "This page link is not valid for these filters. Start from the first page.", "這個分頁連結不適用於目前的篩選條件。請從第一頁開始。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for lang, detail := range map[string]string{"en": tc.en, "zh-TW": tc.zh} {
				label := map[string]string{"en": "Back to error records", "zh-TW": "返回錯誤記錄"}[lang]
				if tc.back == first {
					label = map[string]string{"en": "Open the first page", "zh-TW": "開啟第一頁"}[lang]
				}
				w := getWithLanguage(t, s, errorRecordsPath+tc.query, nil, lang)
				checkErrorRecordRefusal(t, w, tc.back, label, detail)
				body := html.UnescapeString(w.Body.String())
				assertRenderedInterfaceCopy(t, lang+" records refusal", body)
				if strings.Contains(body, "cursor=") {
					t.Errorf("%s kept the refused cursor", lang)
				}
				getInLanguage(t, s, tc.back, lang)
			}
		})
	}
}

func TestErrorReportMissingFields(t *testing.T) {
	s, st := newServer(t)
	s.operator.SetErrorIngestEnabled(true)
	machine := onlineMachine(t, st, "sample-host")
	if _, err := st.InsertErrors(t.Context(), []errlog.Record{{
		TS: st.Now(), MachineID: machine, Component: "agent", Fingerprint: "sample",
		Msg: "example", Code: "sample.failure", Level: "error", Count: 1,
	}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ lang, version, context string }{
		{"en", "Version not reported", "No context supplied"},
		{"zh-TW", "未回報版本", "未提供相關資訊"},
	} {
		body := getInLanguage(t, s, "/reports/errors/records?fingerprint=sample", tc.lang)
		if !strings.Contains(body, "<dd>"+tc.version+"</dd>") || !strings.Contains(body, "<dd>"+tc.context+"</dd>") {
			t.Errorf("%s missing version or context state", tc.lang)
		}
		assertRenderedInterfaceCopy(t, tc.lang+" missing error fields", body)
	}
}
