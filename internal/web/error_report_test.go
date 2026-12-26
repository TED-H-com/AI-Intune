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
		if w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" {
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
