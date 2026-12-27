package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestTicketModeRefusals(t *testing.T) {
	for _, action := range []string{"preview", "create", "approve"} {
		t.Run(action, func(t *testing.T) {
			s, _, _ := configuredAgentBundleServer(t)
			s.SetHubBase("https://hub.example.test")
			const name = "sample-device"
			path, back := "/enrollments/preview", "/machines/enrollment"
			form := url.Values{"name": {name}}
			chinese := "請選擇「只監控」或「受管理」。"
			switch action {
			case "create":
				path = "/enrollments"
				_, form = previewEnrollForm(t, s, name, "test")
			case "approve":
				path, back = "/machines/join/decide", "/machines/join"
				form = joinDecisionForm(t, s, startWebJoin(t, s).Code, name, "approve")
				chinese = "請選擇「只監控」或「可管理」。"
			}
			for _, mode := range []string{"TRUE", "1", "異常", " false", "", "missing"} {
				form.Set("monitor_only", mode)
				if mode == "missing" {
					form.Del("monitor_only")
				}
				for lang, want := range map[string]string{"en": "Choose Monitor only or Managed.", "zh-Hant": chinese} {
					rec := postFormInLanguage(t, s, path, form, lang)
					if rec.Code != http.StatusBadRequest || !consoleRefusalMatches(rec, want) ||
						!strings.Contains(rec.Body.String(), `<a href="`+back+`">← `) {
						t.Errorf("%s mode %q: HTTP %d, want console refusal with %q and link to %s", lang, mode, rec.Code, want, back)
					}
				}
			}
			now := time.Now().UTC()
			if tickets, err := s.store.PendingEnrollmentTickets(now); err != nil || len(tickets) != 0 {
				t.Errorf("pending tickets = %d, err = %v", len(tickets), err)
			}
			if ov, err := s.store.Overview(now); err != nil || ov.Expected != 0 || len(ov.Machines) != 0 {
				t.Errorf("registered devices = %d, err = %v", ov.Expected, err)
			}
			// Like other malformed forms, these never reach an operator decision.
			if entries, err := s.store.Audit("", 10); err != nil || len(entries) != 0 {
				t.Errorf("audit entries = %d, err = %v", len(entries), err)
			}
		})
	}
}

func TestTicketModePreserved(t *testing.T) {
	for _, mode := range []string{"true", "false"} {
		for _, action := range []string{"create", "approve"} {
			t.Run(action+"/"+mode, func(t *testing.T) {
				s, _, _ := configuredAgentBundleServer(t)
				s.SetHubBase("https://hub.example.test")
				const name = "sample-device"
				if action == "create" {
					preview := postForm(t, s, "/enrollments/preview", url.Values{"name": {name}, "monitor_only": {mode}})
					if preview.Code != http.StatusOK || hiddenFormValue(t, preview.Body.String(), "monitor_only") != mode {
						t.Fatalf("preview HTTP %d, want mode %s", preview.Code, mode)
					}
					form := url.Values{"name": {name}}
					for _, field := range []string{"monitor_only", "preview_digest", "idempotency_key"} {
						form.Set(field, hiddenFormValue(t, preview.Body.String(), field))
					}
					if rec := postForm(t, s, "/enrollments", form); rec.Code != http.StatusOK {
						t.Fatalf("create HTTP %d", rec.Code)
					}
				} else {
					form := joinDecisionForm(t, s, startWebJoin(t, s).Code, name, "approve")
					form.Set("monitor_only", mode)
					if rec := postForm(t, s, "/machines/join/decide", form); rec.Code != http.StatusSeeOther {
						t.Fatalf("approve HTTP %d", rec.Code)
					}
				}
				tickets, err := s.store.PendingEnrollmentTickets(time.Now())
				if err != nil || len(tickets) != 1 {
					t.Fatalf("pending tickets = %d, err = %v", len(tickets), err)
				}
				monitorOnly, err := s.store.MonitorOnlyMachines()
				if err != nil {
					t.Fatal(err)
				}
				for id := range tickets {
					if monitorOnly[id] != (mode == "true") {
						t.Errorf("stored monitor-only = %t, want %s", monitorOnly[id], mode)
					}
				}
			})
		}
	}
}
