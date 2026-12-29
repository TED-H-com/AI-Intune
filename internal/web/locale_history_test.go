package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// historyPages walks the audit log and the changes report in one language:
// empty and populated pages, a device-scoped audit log, filtered views and a
// later page of each.
func historyPages(t *testing.T, acceptLanguage string) (map[string]string, string) {
	t.Helper()
	empty, _ := newServer(t)
	s, st := newServer(t)
	id := onlineMachine(t, st, "history-device")
	for _, entry := range []store.AuditEntry{
		{Action: store.AuditMachineChannel, MachineID: id, Subject: "authorized-row", SourceAddr: "100.64.0.7",
			WhoNode: "operator-laptop", WhoUser: "owner@example.com", IdempotencyKey: "history-key",
			RequestDigest: "sha256:history", UserAgent: "clawctl-hub-operator/1", AuthDecision: "AUTHORIZED",
			AuthSubject: "tailscale-user:42", AuthNodeID: "node-1", AuthCapability: "example.com/cap/clawctl-admin",
			AuthMethod: "localapi", BoundaryDecision: "PASSED", SourceKind: "operator-api", Reason: "planned", OK: true},
		{Action: store.AuditMachineChannel, MachineID: id, Subject: "replay-row", SourceAddr: "local-test",
			IdempotencyKey: "replay-key", RequestDigest: "sha256:replay", OK: true,
			Detail: store.OperatorIdempotencyReplayPrefix + "no change"},
		{Action: store.AuditEnrollmentLimit, Subject: "transport-row", SourceAddr: "local-test", OK: false,
			IdempotencyKey: "transport-key", Detail: store.OperatorTransportRejectionPrefix + "FORM_INVALID"},
		{Action: store.AuditOperatorDenied, Subject: "rate-limited-row", SourceAddr: "100.64.0.8",
			BoundaryDecision: "OPERATOR_DENIALS_RATE_LIMITED", SourceKind: "operator-boundary"},
		{Action: store.AuditOperatorDenied, Subject: "boundary-row", SourceAddr: "100.64.0.9",
			BoundaryDecision: "HOST_REJECTED", SourceKind: "operator-boundary"},
		{Action: store.AuditRetire, Subject: "direct-db-row", SourceKind: "direct-db-cli", WhoUser: "cli@example.com", OK: true},
		{Action: store.AuditConnect, Subject: "unrecorded-row", OK: true},
	} {
		if err := st.RecordAudit(entry); err != nil {
			t.Fatal(err)
		}
	}
	for _, whoUser := range []any{nil, "legacy@example.com"} {
		if _, err := st.DB().Exec(`INSERT INTO audit_log (at,action,subject,reason,source_addr,who_user,outcome,detail) VALUES (?,?,?,?,?,?,?,?)`,
			"not-a-time", "future-action", "", "", "", whoUser, "maybe", "detail\x1b[31m"); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	for _, name := range []string{"history-ticket-a", "history-ticket-b"} {
		if _, _, err := st.CreateEnrollTokenFor(name, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	before := batch(now.Add(-2 * time.Minute))
	before.Identity.OS = "linux-before"
	before.Systemd = []model.Unit{{Name: "clawctl-agent.service", Present: true, Measured: true, ActiveState: "active", SubState: "running"}}
	after := batch(now.Add(-time.Minute))
	after.Identity.OS = "linux-after"
	after.Systemd = []model.Unit{{Name: "clawctl-agent.service", Reason: "bus unavailable"}}
	after.Credentials = append(after.Credentials, model.Credential{Provider: "private@example.com", Status: model.CredExpired})
	for _, observation := range []struct {
		batch model.ObservationBatch
		at    time.Time
	}{{before, now.Add(-2 * time.Minute)}, {after, now.Add(-time.Minute)}} {
		if err := st.RecordObservation(id, observation.batch, observation.at); err != nil {
			t.Fatal(err)
		}
	}

	pages := map[string]string{}
	add := func(name string, server *Server, path string) string {
		rec := getWithLanguage(t, server, path, nil, acceptLanguage)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "</html>") {
			t.Fatalf("%s = %d:\n%s", name, rec.Code, tail(rec.Body.String(), 400))
		}
		for label, got := range map[string]string{
			"Content-Language": rec.Header().Get("Content-Language"),
			"<html lang>":      submatch(htmlLangRE, rec.Body.String()),
			"<main lang>":      submatch(mainLangRE, rec.Body.String()),
		} {
			if want := string(acceptLanguageLocale([]string{acceptLanguage})); got != want {
				t.Errorf("%s declares %s %q, want %q", name, label, got, want)
			}
		}
		pages[name] = rec.Body.String()
		return rec.Body.String()
	}
	add("audit-empty", empty, "/audit")
	add("audit-empty-device", empty, "/audit?machine_id="+id)
	add("audit-empty-filtered", empty, "/audit?outcome=failed")
	add("audit", s, "/audit?denials=all")
	add("audit-device", s, "/audit?machine_id="+url.QueryEscape(id))
	first := add("audit-first", s, "/audit?denials=all&limit=1")
	if next := hrefAfter(t, first, "/audit?"); next != "" {
		add("audit-later", s, next)
	} else {
		t.Fatal("the audit log has no later page to walk")
	}
	add("changes-empty", empty, "/reports/changes")
	add("changes", s, "/reports/changes?limit=100")
	add("changes-filtered-empty", s, "/reports/changes?machine_id=nothing-matches")
	page := add("changes-first", s, "/reports/changes?kind=registry&limit=1")
	if later := hrefAfter(t, page, "/reports/changes?"); later != "" {
		add("changes-later", s, later)
	} else {
		t.Fatal("the changes report has no later page to walk")
	}
	return pages, id
}

// hrefAfter is the last link on the page that starts with prefix and carries a
// cursor: the next page.
func hrefAfter(t *testing.T, body, prefix string) string {
	t.Helper()
	found := ""
	for _, part := range strings.Split(body, `href="`)[1:] {
		href := html.UnescapeString(part[:strings.Index(part, `"`)])
		if strings.HasPrefix(href, prefix) && strings.Contains(href, "cursor=") {
			found = href
		}
	}
	return found
}

// TestHistoryPagesRenderInTheRequestLanguage walks the audit log and the
// changes report in each locale. Every page declares the request language;
// the English pages show no Chinese. Device names, codes and stored evidence
// are data.
func TestHistoryPagesRenderInTheRequestLanguage(t *testing.T) {
	for _, test := range []struct{ acceptLanguage, tag string }{
		{"en-US,en;q=0.9", "en"},
		{"zh-TW,zh;q=0.9", "zh-Hant"},
	} {
		t.Run(test.tag, func(t *testing.T) {
			locale := navigationLocale(test.tag)
			pages, id := historyPages(t, test.acceptLanguage)
			for name, body := range pages {
				if test.tag == "en" {
					assertOneLanguage(t, name, body, test.tag)
				}
				lower := strings.ToLower(body)
				for _, removed := range []string{
					"creation ceiling", "write order", "schema v", "consistency", "observations=", "hub_received_at",
					operator.AuditReadConsistency, operator.ChangeReadConsistency,
					"寫入者序號", "建立上限", "結構描述", "一致性", "觀測=",
				} {
					if strings.Contains(lower, removed) {
						t.Errorf("%s still shows %q", name, removed)
					}
				}
			}
			for _, code := range []string{"invalid_at", "unknown_action", "unknown_outcome", "empty_subject", "empty_source_addr"} {
				if strings.Contains(pages["audit"], code) {
					t.Errorf("audit shows issue code %q", code)
				}
			}
			for name, ids := range map[string][]localizedText{
				"audit-empty":          {localized("history.audit.heading"), localized("history.audit.empty")},
				"audit-empty-device":   {localized("history.audit.empty.device"), localized("history.audit.device_scope.lead")},
				"audit-empty-filtered": {localized("history.audit.empty.filtered"), localized("history.clear_filters")},
				"audit": {
					localized("history.audit.result.order"), localized("history.audit.issue.invalid_at"),
					localized("history.audit.issue.unknown_action"), localized("history.audit.issue.unknown_outcome"),
					localized("history.audit.issue.empty_subject"), localized("history.audit.issue.empty_source_addr"),
					localized("history.audit.result.replay_ok"), localized("history.audit.result.failed"),
					localized("history.audit.result.unknown"), localized("history.audit.time_unreadable"),
					localized("history.audit.target_unreadable"), localized("history.audit.denials_aggregated"),
					localized("history.audit.boundary_refused"), localized("history.audit.source_direct_db"),
					localized("history.audit.auth_not_recorded"), localized("history.audit.user_agent", "clawctl-hub-operator/1"),
					localized("history.audit.who.node_user", "operator-laptop", "owner@example.com"),
					localized("history.audit.who.node_user", localized("history.audit.who.direct"), "cli@example.com"),
					localized("history.audit.who.node_user", localized("history.audit.who.unknown_device"), "legacy@example.com"),
					localized("history.audit.who.no_source"), localized("history.audit.result.denials", 2, 2, 0),
				},
				"audit-device": {localized("history.audit.heading_device", id), localized("history.clear_filters")},
				"audit-first":  {localized("history.audit.next_page")},
				"audit-later":  {localized("history.first_page")},
				"changes-empty": {
					localized("history.changes.heading"), localized("history.changes.empty"),
					localized("history.changes.coverage.heading"),
				},
				"changes": {
					localized("history.changes.window.heading"), localized("history.changes.window.evaluated"),
					localized("history.changes.kind.registry"), localized("history.changes.field.os"),
					localized("history.changes.field.present"), localized("history.changes.evidence.not_measured"),
					localized("history.changes.ledger.redacted_fields"), localized("history.changes.semantics.window_comparison"),
				},
				"changes-filtered-empty": {localized("history.changes.empty.filtered")},
				"changes-first":          {localized("history.changes.ledger.hub_changed_at"), localized("history.changes.next_page")},
				"changes-later":          {localized("history.first_page")},
			} {
				text := html.UnescapeString(pages[name])
				for _, id := range ids {
					if want := strings.TrimSpace(mustTextOf(t, id, locale)); !strings.Contains(text, want) {
						t.Errorf("%s is missing the %s text of %s %q", name, test.tag, id.ID, want)
					}
				}
			}
		})
	}
}

func TestHistoryRefusalsAnswerInTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	for _, test := range []struct {
		path string
		text localizedText
	}{
		{"/audit?unknown=value", localized("link.key_refused", "unknown")},
		{"/reports/changes?unknown=value", localized("link.key_refused", "unknown")},
	} {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			rec := getWithLanguage(t, s, test.path, nil, string(locale))
			if want := mustTextOf(t, test.text, locale); rec.Code != http.StatusBadRequest || !refusalMatches(rec, test.path, want) {
				t.Errorf("%s in %s = %d, want 400 %q", test.path, locale, rec.Code, want)
			}
		}
	}
	for err, id := range map[error]string{
		operator.ErrInvalidChangeRead:       "history.changes.invalid_query",
		operator.ErrChangeReadTraversalGone: "history.changes.gone",
		operator.ErrChangeReadTooBroad:      "history.changes.too_broad",
		operator.ErrChangeReadBusy:          "history.changes.busy",
		operator.ErrChangeReadTimedOut:      "history.changes.timed_out",
	} {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/reports/changes", nil)
			req.Header.Set("Accept-Language", string(locale))
			if !s.writeChangePageReadError(rec, req, err) {
				t.Fatalf("unhandled error %v", err)
			}
			want := mustText(t, locale, id)
			matches := queryPageMatches(rec, "/reports/changes", want)
			if err == operator.ErrChangeReadBusy || err == operator.ErrChangeReadTimedOut {
				body := rec.Body.String()
				retry := "Try again"
				if locale == navigationLocaleTraditionalChinese {
					retry = "重試"
				}
				if err == operator.ErrChangeReadBusy {
					want = "Change history is busy. Try again in a few seconds."
					if locale == navigationLocaleTraditionalChinese {
						want = "變更紀錄忙碌中，請稍候幾秒再試。"
					}
				}
				matches = strings.Contains(body, want) && strings.Contains(body, `href="/reports/changes">`+retry+`</a>`) &&
					strings.Contains(body, "<nav aria-label=") && !strings.Contains(body, mustText(t, locale, "history.changes.empty"))
			}
			if !matches {
				t.Errorf("%v in %s: expected a console response with %q", err, locale, want)
			}
		}
	}
}

func TestAuditServiceTokenListTarget(t *testing.T) {
	s, st := newServer(t)
	for _, action := range []store.AuditAction{store.AuditServiceTokenList, store.AuditServiceTokenRevoke} {
		if err := st.RecordAudit(store.AuditEntry{Action: action, OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ lang, all, unreadable, issues, missing string }{
		{"en", "All service tokens", "Target unreadable", "Ledger issues", "Target missing"},
		{"zh-Hant", "所有服務權杖", "對象無法判讀", "紀錄問題", "缺少對象"},
	} {
		list := getInLanguage(t, s, "/audit?action=service-token-list", c.lang)
		if !strings.Contains(list, c.all) || strings.Contains(list, c.unreadable) || strings.Contains(list, c.issues) || strings.Contains(list, "empty_subject") {
			t.Errorf("%s: expected a collection target without issues", c.lang)
		}
		revoke := getInLanguage(t, s, "/audit?action=service-token-revoke", c.lang)
		if !strings.Contains(revoke, c.unreadable) || !strings.Contains(revoke, c.issues) || !strings.Contains(revoke, c.missing) ||
			strings.Contains(revoke, c.all) || strings.Contains(revoke, "empty_subject") {
			t.Errorf("%s: expected an unreadable target and a missing target issue", c.lang)
		}
	}
}

// Audit rows written before the Store's markers were English keep the earlier
// missing-source marker; both read as the typed state, never as an address.
func TestAuditWhoReadsTheMissingSourceMarkerInEitherForm(t *testing.T) {
	user := "cli@example.com"
	for _, addr := range []string{store.AuditMissingSourceAddr, "(呼叫端沒有傳來源位址)"} {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			got, err := auditWho(operator.AuditEvent{SourceAddr: addr, WhoUser: &user}).render(locale)
			want, _ := localized("history.audit.who.node_user", localized("history.audit.who.missing_source"), user).render(locale)
			if err != nil || got != want {
				t.Errorf("%s %q: got %q, want %q (err %v)", locale, addr, got, want, err)
			}
		}
	}
}

func TestHistoryActionLabelsAndSubjects(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	for _, row := range []store.AuditEntry{
		{Action: store.AuditJoinApprove, Subject: "join", WhoNode: "browser", WhoUser: "sample-operator", AuthMethod: "local-account-session"},
		{Action: store.AuditFindingDefer, Subject: "workload.artifact / /sample/output / part", Detail: "Stored detail", SourceKind: "chat", WhoNode: "chat", WhoUser: "sample-reviewer"},
		{Action: store.AuditFindingReopen, Subject: "identity.conflict / sample-id", WhoNode: "browser", WhoUser: "sample-owner", AuthMethod: "tailscale-localapi-app-cap"},
		{Action: "disk_setup_result", Subject: "sample-job", AuthMethod: "machine_checkin"},
	} {
		row.MachineID, row.OK = id, true
		if err := st.RecordAudit(row); err != nil {
			t.Fatal(err)
		}
	}
	for lang, labels := range map[string][]string{
		"en":      {"Approve join request", "Console (sample-operator)", "Chat (sample-reviewer)", "browser (sample-owner)", "Workload output problem · /sample/output / part", "Device identity conflict · sample-id", "Disk setup result", "Device check-in"},
		"zh-Hant": {"核准加入申請", "主控台（sample-operator）", "聊天（sample-reviewer）", "browser（sample-owner）", "工作負載產出異常 · /sample/output / part", "裝置身分衝突 · sample-id", "磁碟設定結果", "裝置回報"},
	} {
		for _, path := range []string{"/audit?machine_id=" + id, "/machines/" + id + "/timeline"} {
			body := getInLanguage(t, s, path, lang)
			for _, label := range labels {
				if !strings.Contains(body, label) {
					t.Errorf("%s %s missing %q", lang, path, label)
				}
			}
			if strings.HasPrefix(path, "/audit") && (!strings.Contains(body, "Stored detail") || !strings.Contains(body, "workload.artifact / /sample/output / part") || strings.Contains(body, "unknown_action")) {
				t.Errorf("%s missing original evidence or unknown action", lang)
			}
		}
	}
}

// TestHistorySuccessSaysSucceeded names a successful action the same way on
// the audit page and in the device timeline.
func TestHistorySuccessSaysSucceeded(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	if err := st.RecordAudit(store.AuditEntry{
		Action: store.AuditJoinApprove, Subject: "join-success-row", MachineID: id, OK: true,
		WhoNode: "browser", WhoUser: "sample-operator", AuthMethod: "local-account-session",
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ lang, result, detail string }{
		{"en", "Succeeded", "Succeeded, Console (sample-operator)"},
		{"zh-Hant", "成功", "成功，主控台（sample-operator）"},
	} {
		body := getInLanguage(t, s, "/audit?machine_id="+id, tc.lang)
		at := strings.Index(body, "join-success-row")
		start := strings.LastIndex(body[:max(at, 0)], `<tr id="audit-`)
		if at < 0 || start < 0 {
			t.Fatalf("%s: audit row missing", tc.lang)
		}
		row, _, _ := strings.Cut(body[start:], "</tr>")
		if !regexp.MustCompile(`<td class="small">\s*` + tc.result + `\s*</td>`).MatchString(row) {
			t.Errorf("%s audit result: want %q in %s", tc.lang, tc.result, row)
		}
		timeline := getInLanguage(t, s, "/machines/"+id+"/timeline", tc.lang)
		if !strings.Contains(timeline, `<div class="sub">`+tc.detail+`</div>`) {
			t.Errorf("%s timeline: want %q", tc.lang, tc.detail)
		}
		if strings.Contains(row, "做了") || strings.Contains(timeline, "做了") {
			t.Errorf("%s: success still reads 做了", tc.lang)
		}
	}
}

func TestTimelineUsesEveryAuditLabel(t *testing.T) {
	for _, action := range store.AuditActions() {
		row := timelineEntry(operator.MachineTimelineEntry{Action: &operator.AuditEvent{Action: string(action)}})
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			got, err := row.Summary.render(locale)
			if want := mustText(t, locale, auditActionIDs[string(action)]); err != nil || got != want {
				t.Fatalf("%s action %q = %q, want %q (%v)", locale, action, got, want, err)
			}
		}
	}
}

func TestFindingAuditDeviceNames(t *testing.T) {
	s, st := newServer(t)
	targets := map[string]string{}
	for _, name := range []string{"sample-host-1", "sample-host-2"} {
		id := onlineMachine(t, st, name)
		targets[id] = name
		if err := st.RecordAudit(store.AuditEntry{Action: store.AuditFindingAcknowledge, MachineID: id, Subject: "credential.health / sample-provider", OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	for lang, title := range map[string]string{"en": "Credential needs review", "zh-Hant": "憑證需要檢查"} {
		body := getInLanguage(t, s, "/audit?action=finding-acknowledge", lang)
		for id, name := range targets {
			_, row, ok := strings.Cut(body, `href="/machines/`+id+`">`+name+`</a>`)
			row, _, _ = strings.Cut(row, "</tr>")
			if !ok || !strings.Contains(row, title+" · sample-provider") || !strings.Contains(row, "credential.health / sample-provider") {
				t.Errorf("%s missing linked target and evidence for %s", lang, name)
			}
		}
	}
}

func TestTimelineSameSecondAuditLinks(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	at := time.Now().UTC().Truncate(time.Second)
	for _, subject := range []string{"sample-a", "sample-b"} {
		if err := st.RecordAudit(store.AuditEntry{At: at, MachineID: id, Action: store.AuditFindingReopen, Subject: "credential.health / " + subject, OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	for _, lang := range []string{"en", "zh-Hant"} {
		body := getInLanguage(t, s, "/machines/"+id+"/timeline?days=3", lang)
		seen := map[string]bool{}
		for _, row := range strings.Split(body, "</tr>") {
			_, href, ok := strings.Cut(row, `href="/audit?`)
			if !ok {
				continue
			}
			href, _, _ = strings.Cut(href, `"`)
			path := "/audit?" + html.UnescapeString(href)
			u, err := url.Parse(path)
			if err != nil {
				t.Fatal(err)
			}
			q := u.Query()
			key := q.Get("audit_id")
			if u.Fragment != "audit-"+key {
				t.Fatalf("%s: wrong audit fragment %q", lang, u.Fragment)
			}
			from, err1 := time.Parse(time.RFC3339, q.Get("from"))
			to, err2 := time.Parse(time.RFC3339, q.Get("to"))
			if key == "" || seen[key] || q.Get("machine_id") != id || err1 != nil || err2 != nil || to.Sub(from) != 72*time.Hour {
				t.Fatalf("%s: missing unique audit ID, device or period: %s", lang, path)
			}
			seen[key] = true
			byID := getInLanguage(t, s, "/audit?audit_id="+key, lang)
			wantScope := auditWebURL(operator.AuditListRequest{MachineID: id, Limit: auditWebPageLimit, Denials: operator.AuditDenialsSampled}, "")
			if !strings.Contains(html.UnescapeString(byID), `href="`+wantScope+`"`) {
				t.Errorf("%s: audit ID alone lost the surrounding device", lang)
			}
			single := getInLanguage(t, s, u.RequestURI(), lang)
			before, form, found := strings.Cut(single, `<form method="get" action="/audit"`)
			if !found || !strings.Contains(before, `<tr id="`+u.Fragment+`">`) {
				t.Fatalf("%s: missing audit row %q before filters", lang, u.Fragment)
			}
			_, actions, found := strings.Cut(form, "<details><summary>"+mustText(t, navigationLocale(lang), "history.audit.actions")+"</summary>")
			actions, _, closed := strings.Cut(actions, "</details>")
			if !found || !closed || strings.Count(actions, `type="checkbox" name="action"`) != len(store.AuditActions()) ||
				!strings.Contains(actions, `value="finding-reopen" checked`) {
				t.Fatalf("%s: expected all actions in a closed disclosure with the linked action checked", lang)
			}
			if !strings.Contains(single, `name="audit_id"`) || !strings.Contains(single, `value="`+key+`"`) {
				t.Fatal("missing audit ID filter")
			}
			for _, name := range []string{"sample-a", "sample-b"} {
				if strings.Contains(row, name) != strings.Contains(single, name) {
					t.Errorf("%s: wrong entry for %s", lang, name)
				}
			}
			surrounding := false
			for _, part := range strings.Split(single, `href="/audit?`)[1:] {
				link, _, _ := strings.Cut(part, `"`)
				link = html.UnescapeString(link)
				scope, err := url.ParseQuery(link)
				if err != nil || scope.Get("machine_id") != id || scope.Get("from") != q.Get("from") || scope.Get("to") != q.Get("to") || scope.Has("audit_id") || scope.Has("action") {
					continue
				}
				all := getInLanguage(t, s, "/audit?"+link, lang)
				_, filters, ok := strings.Cut(all, `<form method="get" action="/audit"`)
				filters, _, _ = strings.Cut(filters, "</form>")
				if !ok || strings.Contains(filters, "<details") || strings.Count(filters, `type="checkbox" name="action"`) != len(store.AuditActions()) {
					t.Fatalf("%s: expected visible action filters in surrounding history", lang)
				}
				surrounding = strings.Contains(all, "sample-a") && strings.Contains(all, "sample-b")
			}
			if !surrounding {
				t.Errorf("%s: missing surrounding audit rows", lang)
			}
		}
		if len(seen) != 2 {
			t.Fatalf("%s: %d links", lang, len(seen))
		}
		empty := getWithLanguage(t, s, "/audit?audit_id=9223372036854775807", nil, lang)
		if empty.Code != 200 || !strings.Contains(empty.Body.String(), mustText(t, navigationLocale(lang), "history.audit.empty.filtered")) {
			t.Errorf("%s: missing empty state for unknown ID", lang)
		}
	}
}
