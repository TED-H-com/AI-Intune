package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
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
			if test.tag == "en" {
				for name, body := range pages {
					assertOneLanguage(t, name, body, test.tag)
				}
			}
			for name, ids := range map[string][]localizedText{
				"audit-empty":          {localized("history.audit.heading"), localized("history.audit.empty")},
				"audit-empty-device":   {localized("history.audit.empty.device"), localized("history.audit.device_scope.lead")},
				"audit-empty-filtered": {localized("history.audit.empty.filtered"), localized("history.clear_filters")},
				"audit": {
					localized("history.audit.result.replay_ok"), localized("history.audit.result.failed"),
					localized("history.audit.result.unknown"), localized("history.audit.time_unreadable"),
					localized("history.audit.target_unreadable"), localized("history.audit.denials_aggregated"),
					localized("history.audit.boundary_refused"), localized("history.audit.source_direct_db"),
					localized("history.audit.auth_not_recorded"), localized("history.audit.user_agent", "clawctl-hub-operator/1"),
					localized("history.audit.who.node_user", "operator-laptop", "owner@example.com"),
					localized("history.audit.who.node_user", localized("history.audit.who.missing_source"), "cli@example.com"),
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

// TestHistoryRefusalsAnswerInTheRequestLanguage reads the plain-text answers
// to a bad audit or changes query in each locale.
func TestHistoryRefusalsAnswerInTheRequestLanguage(t *testing.T) {
	s, _ := newServer(t)
	for _, test := range []struct{ path, id string }{
		{"/audit?unknown=value", "history.audit.invalid_query"},
		{"/reports/changes?unknown=value", "history.changes.invalid_query"},
	} {
		for _, locale := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
			rec := getWithLanguage(t, s, test.path, nil, string(locale))
			if want := mustText(t, locale, test.id); rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != want {
				t.Errorf("%s in %s = %d %q, want 400 %q", test.path, locale, rec.Code, rec.Body.String(), want)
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
			if !writeChangePageReadError(rec, req, err) || strings.TrimSpace(rec.Body.String()) != mustText(t, locale, id) {
				t.Errorf("%v in %s answered %q, want %q", err, locale, rec.Body.String(), mustText(t, locale, id))
			}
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
