package web

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestAttentionWorkflow(t *testing.T) {
	s, st := newServer(t)
	request := func(path string, v url.Values, admin bool, lang string, want int) string {
		t.Helper()
		method := "GET"
		if v != nil {
			method = "POST"
		}
		w := settingsWriteRequest(t, s, method, path, v, diskWebPrincipal(admin, true, "sample-operator"), lang)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s status %d cache %q", path, w.Code, w.Header().Get("Cache-Control"))
		}
		return w.Body.String()
	}
	check := func(body string, expected ...string) {
		t.Helper()
		for _, v := range expected {
			if !strings.Contains(body, v) {
				t.Errorf("missing %q", v)
			}
		}
	}
	check(request("/attention", nil, false, "en", 200), "Nothing needs action.", "No acknowledged or deferred items.", "Nothing cleared in the last 14 days.")
	check(request("/attention", nil, false, "zh-TW", 200), "目前沒有待處理事項。", "沒有已確認或延後處理的項目。", "過去 14 天沒有已排除的項目。")
	check(request("/", nil, false, "en", 200), `data-needs="0"`)
	a := enroll(t, st, "sample-host-1", time.Now().Add(-time.Hour))
	enroll(t, st, "sample-host-2", time.Now().Add(-time.Hour))
	now := st.Now()
	for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
		if err := st.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	var id string
	if err := st.DB().QueryRow("SELECT item_id FROM finding_items WHERE machine_id=?", a).Scan(&id); err != nil {
		t.Fatal(err)
	}
	path := "/attention?machine=" + a
	body := request(path, nil, false, "en", 200)
	check(body, "sample-host-1")
	if strings.Contains(body, "sample-host-2") || strings.Contains(body, "decision-preview") {
		t.Fatal("filter or grant")
	}
	check(request("/", nil, false, "en", 200), `id="kpi-needs-action"`, `data-needs="2"`)
	preview := func(route string, fields url.Values) url.Values {
		out := request("/attention/"+route+"-preview", fields, true, "en", 200)
		if strings.Contains(out, "reachability|") {
			t.Error("preview shows protocol key")
		}
		if route == "decision" {
			check(out, "No reminder until", "The device&#39;s health state does not change.")
		}
		result := attentionFields(out)
		if result.Get("preview_digest") == "" || result.Get("idempotency_key") == "" {
			t.Fatal("missing confirmation")
		}
		return result
	}
	fields := url.Values{"item_ids": {id}, "choice": {"acknowledged:3600"}, "reason": {"verify"}}
	first := preview("decision", fields)
	stale := preview("decision", fields)
	request("/attention/decisions", first, true, "en", 303)
	fields.Set("reason", "changed")
	conflict := preview("decision", fields)
	conflict.Set("idempotency_key", first.Get("idempotency_key"))
	check(request("/attention/decisions", conflict, true, "en", 409), "Preview again.")
	check(request("/attention/decisions", stale, true, "en", 412), ">Preview again</button>", `href="/attention"`)
	check(request(path, nil, true, "en", 200), "Nothing needs action.", "local-user:sample-operator", "verify", "reopen-preview")
	if strings.Contains(request(path, nil, false, "en", 200), "reopen-preview") {
		t.Error("viewer may reopen")
	}
	check(request(path, nil, true, "zh-TW", 200), "已確認", "verify")
	check(request("/machines/"+a, nil, true, "en", 200), "local-user:sample-operator", path)
	check(request("/", nil, false, "en", 200), `data-needs="1"`)
	request("/attention/reopens", preview("reopen", url.Values{"item_ids": {id}, "reason": {"retry"}}), true, "en", 303)
	check(request(path, nil, true, "en", 200), "No acknowledged or deferred items.", "decision-preview")
}
func TestAttentionOrderAndLimit(t *testing.T) {
	s, st := newServer(t)
	a := onlineMachine(t, st, "sample-host-1")
	b := onlineMachine(t, st, "sample-host-2")
	now := st.Now()
	for i := 1; i <= 204; i++ {
		machine, sev := a, 2
		if i == 2 {
			machine = b
			sev = 3
		}
		if i == 1 {
			sev = 4
		}
		stamp := now.Add(-time.Duration(i) * time.Minute).Format(time.RFC3339)
		var end any
		if i == 4 {
			end = stamp
		}
		_, err := st.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at,resolved_at,resolution) VALUES(?,?,'credential','credential.health',?,?,?,?,?,CASE WHEN ? IS NULL THEN NULL ELSE 'cleared' END)`, machine, fmt.Sprint(i), fmt.Sprint(i), stamp, sev, stamp, end, end)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, lang := range []string{"en", "zh-TW"} {
		w := settingsWriteRequest(t, s, "GET", "/attention", nil, diskWebPrincipal(true, false, ""), lang)
		body := w.Body.String()
		pos := func(i int) int { return strings.Index(body, fmt.Sprintf(`data-item="%d"`, i)) }
		if w.Code != 200 || strings.Count(body, `data-item="`) != 201 || pos(1) < 0 || pos(204) < pos(1) || pos(203) < pos(204) || pos(2) < pos(203) || pos(4) < 0 || !strings.Contains(body, `data-omitted="3"`) {
			t.Fatalf("order/limit %s status %d", lang, w.Code)
		}
	}
}

func TestAttentionQueuesAndOrdering(t *testing.T) {
	s, st := newServer(t)
	id := onlineMachine(t, st, "sample-host-1")
	now := st.Now().UTC().Truncate(time.Second)
	stamp := now.Format(time.RFC3339)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := st.DB().Exec(sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO disk_alerts(id,machine_id,condition_key,severity,opened_at,last_reading) VALUES('sample',?,'space','warn',?,'{}')`, id, stamp)
	exec(`INSERT INTO loop_episodes(machine_id,process,signature,started_at,last_seen_at,calls,rate) VALUES(?,'worker','sample',?,?,10,1)`, id, stamp, stamp)
	exec(`INSERT INTO join_requests VALUES('sample',randomblob(32),'sample-host-2','linux','amd64','','',?,?,'pending')`, stamp, now.Add(time.Hour).Format(time.RFC3339))
	// An expired approval whose installer is not asking is listed on the join
	// page but not counted there, so Attention does not count it either.
	exec(`INSERT INTO join_requests VALUES('sample-2',randomblob(32),'sample-host-3','linux','amd64','','',?,?,'approval_expired')`, stamp, now.Add(time.Hour).Format(time.RFC3339))
	for i := 1; i <= 2; i++ {
		key := fmt.Sprintf("credential|credential.health|provider-%d", i)
		exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) VALUES(?,?,'credential','credential.health','',?,2,?)`, id, key, stamp, stamp)
		exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision) VALUES(?,?,'deferred','review','sample-operator',?,?,2)`, id, key, stamp, now.Add(time.Duration(i)*time.Hour).Format(time.RFC3339))
	}
	body := getInLanguage(t, s, "/attention", "en")
	for _, label := range []string{"Disk alerts awaiting acknowledgement (1)", "Loops (1)", "Join requests waiting for approval (1)"} {
		if !strings.Contains(body, label) {
			t.Error(label)
		}
	}
	if strings.Contains(body, "Failed scheduled checks (0)") || strings.Index(body, `data-item="1"`) < 0 || strings.Index(body, `data-item="2"`) < strings.Index(body, `data-item="1"`) {
		t.Fatal("queue or deadline order")
	}
}

func TestAttentionSubjects(t *testing.T) {
	s, st := newServer(t)
	id := enroll(t, st, "sample-host-1", time.Now().Add(-time.Hour))
	now := st.Now().UTC().Format(time.RFC3339)
	for i, name := range []string{"active", "closed", "other"} {
		var end any
		if i > 0 {
			end = now
		}
		subject := "worker\x1f" + name
		if _, err := st.DB().Exec("INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at,resolved_at) VALUES(?,?,'workload','workload.artifact',?,?,2,?,?)", id, "workload|workload.artifact|"+subject, subject, now, now, end); err != nil {
			t.Fatal(err)
		}
	}
	body := settingsWriteRequest(t, s, "GET", "/attention", nil, diskWebPrincipal(false, true, "sample-operator"), "en").Body.String()
	for _, name := range []string{"active", "closed", "other"} {
		if !strings.Contains(body, "worker / "+name) {
			t.Error("missing target", name)
		}
	}
	if strings.Contains(body, "\x1f") {
		t.Error("raw separator")
	}
}
func TestAttentionAuditSource(t *testing.T) {
	subject := "local-user:sample-operator"
	if v, ok := auditWho(operator.AuditEvent{AuthSubject: &subject}).(localizedText); !ok || v.ID != "history.audit.who.no_source" {
		t.Error("missing no_source")
	}
}

func TestAttentionRefusedPreview(t *testing.T) {
	long := strings.Repeat("查", 201)
	for _, tc := range []struct {
		name, route, choice, reason, lang, message string
		n                                          int
		quiet, focus                               bool
	}{
		{"empty", "decision", "deferred:86400", "review", "en", "Select at least one item.", 0, false, false},
		{"selection first", "decision", "invalid", "", "zh-TW", "請至少選取一個項目。", 0, false, false},
		{"many", "decision", "deferred:86400", long, "en", "201 items are selected. Select up to 200.", 201, false, false},
		{"reason", "decision", "deferred:86400", long, "en", "Enter a reason of 1 to 200 characters, without credentials.", 2, false, true},
		{"choice", "decision", "invalid", "review", "en", "Select 1 to 200 items and a valid decision.", 1, false, false},
		{"unavailable", "decision", "deferred:86400", "review", "en", "Nothing changed. Item 2 is unavailable.", 2, false, false},
		{"quiet reason", "reopen", "acknowledged:86400", long, "zh-TW", "請輸入 1 到 200 個字元的理由，不要包含憑證。", 1, true, true},
		{"replace reason", "decision", "acknowledged:86400", "  ", "en", "Enter a reason of 1 to 200 characters, without credentials.", 1, true, true},
		{"empty replacement", "decision", "acknowledged:86400", "review", "en", "Select at least one item.", 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, st := newServer(t)
			machine := onlineMachine(t, st, "sample-host-1")
			stamp := st.Now().UTC().Format(time.RFC3339)
			fields := url.Values{"machine": {machine}, "choice": {tc.choice}, "reason": {tc.reason}}
			if tc.quiet && tc.route == "decision" {
				fields.Set("table", "quiet")
			}
			for i := 1; i <= max(tc.n, 1)+1; i++ {
				if i <= tc.n {
					fields.Add("item_ids", fmt.Sprint(i))
				}
				if tc.name == "unavailable" && i == 2 {
					continue
				}
				key := fmt.Sprint(i)
				if _, err := st.DB().Exec("INSERT INTO finding_items(item_id,machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) VALUES(?,?,?,'credential','credential.health','',?,2,?)", i, machine, key, stamp, stamp); err != nil {
					t.Fatal(err)
				}
				if tc.quiet && i == 1 || !tc.quiet && i == max(tc.n, 1)+1 {
					if _, err := st.DB().Exec("INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision) VALUES(?,?,'deferred','existing','sample-operator',?,?,2)", machine, key, stamp, st.Now().Add(time.Hour).UTC().Format(time.RFC3339)); err != nil {
						t.Fatal(err)
					}
				}
			}
			w := settingsWriteRequest(t, s, "POST", "/attention/"+tc.route+"-preview", fields, diskWebPrincipal(true, true, "sample-id"), tc.lang)
			_, body, _ := strings.Cut(w.Body.String(), `id="needs"`)
			if w.Code != 400 || w.Header().Get("Cache-Control") != "no-store" || strings.Count(body, `role="alert"`) != 1 || !strings.Contains(body, tc.message) {
				t.Fatalf("status %d, expected one alert %q", w.Code, tc.message)
			}
			needs, quiet, _ := strings.Cut(body, `id="quiet"`)
			section, other := needs, quiet
			if tc.quiet {
				section, other = other, section
			}
			checked := min(tc.n, store.AttentionLimit)
			if tc.name == "unavailable" {
				checked--
			}
			if strings.Count(section, " checked") != checked || strings.Contains(other, " checked") {
				t.Errorf("checked rows: want %d", checked)
			}
			for _, part := range []string{tc.message, `name="machine" value="` + machine + `"`, `value="` + tc.choice + `" selected`, `name="reason" value="` + strings.TrimSpace(tc.reason) + `"`} {
				if !strings.Contains(section, part) {
					t.Errorf("missing kept field or alert %q", part)
				}
			}
			if strings.Contains(section, " autofocus") != tc.focus || strings.Contains(other, " autofocus") || strings.Contains(other, " selected") {
				t.Error("focus or choice on wrong form")
			}
		})
	}
}

// TestAttentionReasonLineBreakFocusesReason keeps a reason the Hub refuses
// for a line break on the reason field of the same form.
func TestAttentionReasonLineBreakFocusesReason(t *testing.T) {
	s, _, _ := attentionFixture(t, "sample-host")
	for _, lang := range []string{"en", "zh-TW"} {
		fields := url.Values{"item_ids": {"1"}, "choice": {"deferred:86400"}, "reason": {"first line\nsecond line"}}
		w := settingsWriteRequest(t, s, "POST", "/attention/decision-preview", fields, diskWebPrincipal(true, true, "sample-id"), lang)
		_, needs, _ := strings.Cut(w.Body.String(), `id="needs"`)
		needs, _, _ = strings.Cut(needs, `id="quiet"`)
		alert := map[string]string{"en": "Enter a reason of 1 to 200 characters, without credentials.", "zh-TW": "請輸入 1 到 200 個字元的理由，不要包含憑證。"}[lang]
		if w.Code != 400 || !strings.Contains(needs, `<p role="alert">`+alert+`</p>`) || !regexp.MustCompile(`<input name="reason" value="[^"]*"[^>]* autofocus>`).MatchString(needs) {
			t.Errorf("%s: status %d, reason refusal not on the reason field", lang, w.Code)
		}
	}
}

func TestAttentionScopedDecision(t *testing.T) {
	for _, scoped := range []bool{false, true} {
		t.Run(fmt.Sprint(scoped), func(t *testing.T) {
			s, st := newServer(t)
			machine := enroll(t, st, "sample-host-1", time.Now().Add(-time.Hour))
			now := st.Now()
			for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
				if err := st.ReconcileFleet(at); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := st.DB().Exec("INSERT INTO hub_accounts(account_id,username,password_hash,created_at,disabled_at) VALUES('sample-id','sample-operator','',?,?)", now.Format(time.RFC3339), now.Format(time.RFC3339)); err != nil {
				t.Fatal(err)
			}
			principal := diskWebPrincipal(true, true, "sample-id")
			back, saved := "/attention", "/attention?receipt="
			if scoped {
				back += "?machine=" + machine
				saved = back + "&receipt="
			}
			for i, choice := range []string{"acknowledged:3600", "deferred:86400", "reopen"} {
				route, fragment := "decision", "#quiet"
				fields := url.Values{"choice": {choice}, "reason": {fmt.Sprintf("review %d", i)}, "item_ids": {"1"}}
				if scoped {
					fields.Set("machine", machine)
				}
				if i == 2 {
					route, fragment = "reopen", "#needs"
					fields.Set("choice", "ignored")
				}
				preview := func() url.Values {
					t.Helper()
					w := settingsWriteRequest(t, s, "POST", "/attention/"+route+"-preview", fields, principal, "en")
					body := w.Body.String()
					if w.Code != 200 {
						t.Fatalf("preview %d", w.Code)
					}
					form := attentionFields(body)
					if form.Get("machine") != fields.Get("machine") || !strings.Contains(body, `href="`+back+`"`) {
						t.Error("lost preview scope")
					}
					for _, part := range []string{"<th>Current decision</th>", "<th>New decision</th>"} {
						if !strings.Contains(body, part) {
							t.Error("missing comparison", part)
						}
					}
					if i == 0 && !strings.Contains(body, "<td>None</td>") || i > 0 && (!strings.Contains(body, "sample-operator") || !strings.Contains(body, fmt.Sprintf("review %d", i-1))) || i == 2 && !strings.Contains(body, "<td>Reopen</td>") {
						t.Error("incorrect comparison")
					}
					if i < 2 {
						until, err := time.Parse(time.RFC3339, form.Get("until"))
						if err != nil || strings.Count(body, form.Get("until")) != 1 || !strings.Contains(body, until.Format("2006-01-02 15:04 MST")) {
							t.Error("machine and display deadlines")
						}
					}
					return form
				}
				form := preview()
				for n := range 2 {
					w := settingsWriteRequest(t, s, "POST", "/attention/"+route+"s", form, principal, "en")
					if w.Code != 303 || w.Header().Get("Location") != saved+form.Get("idempotency_key")+fragment || (w.Header().Get("Idempotency-Replayed") == "true") != (n == 1) {
						t.Fatalf("apply %d status=%d, wrong redirect or replay header", n, w.Code)
					}
				}
				var count int
				if err := st.DB().QueryRow("SELECT count(*) FROM audit_log WHERE action LIKE 'finding-%'").Scan(&count); err != nil || count != i+1 {
					t.Fatal("duplicate write", err)
				}
				if i == 0 {
					for _, code := range []int{412, 409} {
						refusal := url.Values{}
						for field, values := range form {
							refusal[field] = values
						}
						if code == 412 {
							refusal.Set("idempotency_key", "sample-stale")
						} else {
							refusal.Set("reason", "changed")
						}
						w := settingsWriteRequest(t, s, "POST", "/attention/decisions", refusal, principal, "en")
						retry := "Preview again."
						if code == 412 {
							retry = ">Preview again</button>"
						}
						if w.Code != code || !strings.Contains(w.Body.String(), `href="`+back+`"`) || !strings.Contains(w.Body.String(), retry) {
							t.Error("lost refusal scope", code)
						}
					}
					body := settingsWriteRequest(t, s, "GET", back, nil, principal, "en").Body.String()
					for _, part := range []string{`name="table" value="quiet"`, `action="/attention/reopen-preview"`, `formaction="/attention/decision-preview"`, `type="checkbox"`, "Select up to 200 items.", "sample-operator"} {
						if !strings.Contains(body, part) {
							t.Error("missing quiet control", part)
						}
					}
					if strings.Count(body, `<input name="reason"`) != 1 || strings.Contains(body, form.Get("until")) {
						t.Error("quiet form or date")
					}
					if !strings.Contains(settingsWriteRequest(t, s, "GET", "/machines/"+machine, nil, principal, "en").Body.String(), "sample-operator") {
						t.Error("missing device decision name")
					}
				}
			}
		})
	}
}

func TestAttentionSaved(t *testing.T) {
	for _, value := range []string{"", "0", "true", "1", "1&saved=0"} {
		s, _ := newServer(t)
		body := getInLanguage(t, s, "/attention?saved="+value, "zh-TW")
		if strings.Contains(body, `data-reason-saved>`) || strings.Contains(body, "已記錄決定。") {
			t.Errorf("saved=%s", value)
		}
	}
}

func TestAttentionHistory(t *testing.T) {
	s, st := newServer(t)
	machine := onlineMachine(t, st, "sample-host-1")
	now := st.Now().UTC().Truncate(time.Second)
	deadline := now.Add(4 * time.Hour)
	old := now.Add(24 * time.Hour)
	for i, action := range []store.AuditAction{store.AuditFindingAcknowledge, store.AuditFindingDefer, store.AuditFindingReopen} {
		detail := []string{"until=" + deadline.Format(time.RFC3339), "item=2 decision=deferred until=" + deadline.Format(time.RFC3339) + " replaces=acknowledged replaced_until=" + old.Format(time.RFC3339), "item=2 reopened=deferred ended_until=" + old.Format(time.RFC3339)}[i]
		subject := "workload.artifact / worker / output"
		if i == 0 {
			subject = "workload|workload.artifact|worker\x1flegacy"
		}
		if err := st.RecordAudit(store.AuditEntry{Action: action, Subject: subject, Detail: detail, Reason: fmt.Sprintf("review %d", i), At: now.Add(-time.Minute), MachineID: machine, OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	body := getInLanguage(t, s, "/audit?machine_id="+machine+"&action=finding-defer", "en")
	if !strings.Contains(body, "workload.artifact / worker / output") || strings.Contains(body, "Replaced or shortened for safe display") {
		t.Error("audit subject altered")
	}
	for _, lang := range []string{"en", "zh-TW"} {
		body := getInLanguage(t, s, "/machines/"+machine+"/timeline", lang)
		labels := []string{"Acknowledge finding", "Defer finding", "Reopen finding"}
		if lang == "zh-TW" {
			labels = []string{"確認健康問題", "延後處理健康問題", "重新開啟健康問題"}
		}
		for i, action := range []string{"finding-acknowledge", "finding-defer", "finding-reopen"} {
			_, row, ok := strings.Cut(body, `href="/audit?action=`+action+`&amp;audit_id=`)
			row, _, _ = strings.Cut(row, "</tr>")
			if !ok || !strings.Contains(row, "&amp;machine_id="+machine+"&amp;") || !strings.Contains(row, labels[i]) || !strings.Contains(row, fmt.Sprintf("review %d", i)) || !strings.Contains(row, "worker") || strings.Contains(row, old.Local().Format("2006-01-02 15:04:05")) || strings.Contains(row, deadline.Local().Format("2006-01-02 15:04:05")) != (i < 2) {
				t.Errorf("incorrect %s timeline row for %s", lang, action)
			}
		}
	}
}

func attentionFields(body string) url.Values {
	form := url.Values{}
	for _, m := range regexp.MustCompile(`type="hidden" name="(reason|choice|until|decision|item_ids|machine|idempotency_key|preview_digest)" value="([^"]*)"`).FindAllStringSubmatch(body, -1) {
		form.Add(m[1], html.UnescapeString(m[2]))
	}
	return form
}

func attentionFixture(t *testing.T, names ...string) (*Server, *store.Store, []string) {
	t.Helper()
	s, st := newServer(t)
	var machines []string
	now := st.Now().UTC().Truncate(time.Second)
	for i, name := range names {
		id := enroll(t, st, name, now.Add(-time.Hour))
		machines = append(machines, id)
		subject := fmt.Sprintf("provider-%d", i+1)
		stamp := now.Format(time.RFC3339)
		if _, err := st.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,?,'credential','credential.health',?,?,2,?)`, id, "credential|credential.health|"+subject, subject, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	return s, st, machines
}

func TestAttentionTrimReason(t *testing.T) {
	s, st, _ := attentionFixture(t, "sample-host-1")
	p := diskWebPrincipal(true, true, "sample-operator")
	for i, choice := range []string{"acknowledged:3600", "deferred:86400"} {
		fields := url.Values{"item_ids": {"1"}, "choice": {choice}, "reason": {" \u3000review "}}
		if i == 1 {
			fields.Set("table", "quiet")
		}
		preview := settingsWriteRequest(t, s, "POST", "/attention/decision-preview", fields, p, "en")
		form := attentionFields(preview.Body.String())
		if preview.Code != 200 || form.Get("reason") != "review" {
			t.Fatalf("preview status %d, expected trimmed reason", preview.Code)
		}
		form.Set("reason", " review\t")
		if w := settingsWriteRequest(t, s, "POST", "/attention/decisions", form, p, "en"); w.Code != 303 {
			t.Fatalf("confirm status %d", w.Code)
		}
	}
	for _, table := range []string{"finding_decisions", "audit_log"} {
		var n int
		if err := st.DB().QueryRow("SELECT count(*) FROM " + table + " WHERE reason='review'").Scan(&n); err != nil || n != 2 {
			t.Fatalf("%s trimmed reasons %d, error %v", table, n, err)
		}
	}
}

func TestAttentionScope(t *testing.T) {
	for _, lang := range []string{"en", "zh-TW"} {
		t.Run(lang, func(t *testing.T) {
			s, st, ids := attentionFixture(t, "sample-host-1", "sample-host-2", "sample-host-2")
			empty := enroll(t, st, "sample-host-3", st.Now())
			if err := st.RetireMachine(ids[2], st.Now()); err != nil {
				t.Fatal(err)
			}
			if _, err := st.DB().Exec(`INSERT INTO disk_alerts(id,machine_id,condition_key,severity,opened_at,last_reading)
 VALUES('sample',?,'space','warn',?,'{}')`, ids[1], st.Now().UTC().Format(time.RFC3339)); err != nil {
				t.Fatal(err)
			}
			device, shared, fleet, queues := "Device · ", "2 registrations", "View whole fleet", "Fleet-wide queues"
			invalid, unknown := "Invalid device filter.", "No device matches this ID or name."
			if lang == "zh-TW" {
				device, shared, fleet, queues = "裝置 · ", "2 筆註冊記錄", "查看所有裝置", "所有裝置的佇列"
				invalid, unknown = "裝置篩選條件無效。", "找不到符合此識別碼或名稱的裝置。"
			}
			principal := diskWebPrincipal(true, true, "sample-operator")
			get := func(filter string, want int, parts ...string) string {
				t.Helper()
				w := settingsWriteRequest(t, s, "GET", "/attention?machine="+filter, nil, principal, lang)
				body := w.Body.String()
				if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("scope status %d, want %d with no-store", w.Code, want)
				}
				for _, part := range append(parts, `href="/attention"`, `class="sidebar"`) {
					if !strings.Contains(body, part) {
						t.Errorf("missing %q", part)
					}
				}
				return body
			}
			for _, value := range []string{ids[0], "sample-host-1"} {
				body := get(value, 200, device+"sample-host-1", fleet, queues, `href="/tenant/disk-alerts"`, "(1)", "provider-1",
					`name="machine" value="`+value+`"`, `href="/attention?machine=`+value+`"`)
				if strings.Count(body, `data-item="`) != 1 {
					t.Error("wrong device selection")
				}
			}
			get("sample-host-2", 200, device+"sample-host-2", shared, "provider-2", "provider-3")
			if body := get(empty, 200, device+"sample-host-3", fleet, queues); strings.Contains(body, `data-item="`) {
				t.Error("empty scope showed fleet items")
			}
			get("unknown", 404, unknown)
			get(strings.Repeat("a", 256), 404, unknown)
			for _, bad := range []string{"%20sample", "sample%20", "a%0Ab", "a%C2%85b", "%FF", "%ZZ", strings.Repeat("a", 257), "x&machine=y"} {
				get(bad, 400, invalid)
			}
			fields := url.Values{"machine": {"sample-host-1"}, "choice": {"acknowledged:3600"}, "reason": {"review"}, "item_ids": {"1"}}
			w := settingsWriteRequest(t, s, "POST", "/attention/decision-preview", fields, principal, lang)
			if w.Code != 200 || !strings.Contains(w.Body.String(), device+"sample-host-1") || !strings.Contains(w.Body.String(), `name="return_to" value="/attention?machine=sample-host-1"`) {
				t.Error("preview or language switch lost scope")
			}
			form := attentionFields(w.Body.String())
			if form.Get("machine") != "sample-host-1" {
				t.Error("confirmation lost scope")
			}
			applied := settingsWriteRequest(t, s, "POST", "/attention/decisions", form, principal, lang)
			if applied.Code != 303 || !strings.Contains(applied.Header().Get("Location"), "machine=sample-host-1") {
				t.Error("redirect lost scope")
			}
		})
	}
}

func TestAttentionStaleConfirmation(t *testing.T) {
	for _, lang := range []string{"en", "zh-TW"} {
		for _, cause := range []string{"decision", "cleared", "retired", "reopened", "reason", "deadline", "none left"} {
			t.Run(lang+"/"+cause, func(t *testing.T) {
				const name = "sample-host-1"
				s, st, ids := attentionFixture(t, name, name)
				a := diskWebPrincipal(true, true, "sample-first")
				b := diskWebPrincipal(true, true, "sample-second")
				other := func(items ...string) url.Values {
					t.Helper()
					fields := url.Values{"item_ids": items, "reason": {"inspection"}, "choice": {"acknowledged:3600"}}
					w := settingsWriteRequest(t, s, "POST", "/attention/decision-preview", fields, b, lang)
					form := attentionFields(w.Body.String())
					if w.Code != 200 || settingsWriteRequest(t, s, "POST", "/attention/decisions", form, b, lang).Code != 303 {
						t.Fatal("second session could not acknowledge")
					}
					return form
				}
				route, choice := "decision", "deferred:86400"
				if cause == "reopened" {
					other("1", "2")
					route, choice = "reopen", ""
				}
				fields := url.Values{"machine": {name}, "item_ids": {"1", "2"}, "reason": {"review"}, "choice": {choice}}
				if cause == "none left" {
					fields.Set("item_ids", "1")
				}
				previewPath := "/attention/" + route + "-preview"
				preview := settingsWriteRequest(t, s, "POST", previewPath, fields, a, lang)
				form := attentionFields(preview.Body.String())
				if preview.Code != 200 || form.Get("choice") != choice {
					t.Errorf("preview status %d or lost duration", preview.Code)
				}
				status, retryIDs, state, reason := 412, "1,2", "Needs action", "review"
				message, button := "This submission made no changes.", "Preview again"
				if lang == "zh-TW" {
					message, button, state = "本次提交未變更任何項目。", "重新預覽", "需要處理"
				}
				switch cause {
				case "decision":
					applied := other("1")
					until, err := time.Parse(time.RFC3339, applied.Get("until"))
					if err != nil {
						t.Fatal(err)
					}
					state = "Acknowledged until " + until.Format(attentionTime) + " by local-user:sample-second"
					if lang == "zh-TW" {
						state = "已確認至 " + until.Format(attentionTime) + "，操作人員為 local-user:sample-second"
					}
				case "cleared", "none left":
					if _, err := st.DB().Exec("UPDATE finding_items SET resolved_at=?,resolution='cleared' WHERE item_id=1", st.Now().Add(-15*24*time.Hour).UTC().Format(time.RFC3339)); err != nil {
						t.Fatal(err)
					}
					status, retryIDs, state = 400, "2", "Cleared"
					if lang == "zh-TW" {
						state = "已清除"
					}
					if cause == "none left" {
						retryIDs = ""
					}
				case "retired":
					if err := st.RetireMachine(ids[0], st.Now()); err != nil {
						t.Fatal(err)
					}
					status, retryIDs, state = 400, "2", "Device retired"
					if lang == "zh-TW" {
						state = "裝置已退役"
					}
				case "reopened":
					w := settingsWriteRequest(t, s, "POST", previewPath, url.Values{"item_ids": {"1"}, "reason": {"resume"}}, b, lang)
					if w.Code != 200 || settingsWriteRequest(t, s, "POST", "/attention/reopens", attentionFields(w.Body.String()), b, lang).Code != 303 {
						t.Fatal("second session could not reopen")
					}
					status, retryIDs = 400, "2"
				case "reason":
					reason = "updated reason"
					form.Set("reason", reason)
				case "deadline":
					form.Set("until", st.Now().Add(-time.Hour).UTC().Format(time.RFC3339))
					status = 400
				}
				w := settingsWriteRequest(t, s, "POST", "/attention/"+route+"s", form, a, lang)
				body := w.Body.String()
				if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(body, message) {
					t.Errorf("refusal status %d, want %d and %q", w.Code, status, message)
				}
				for _, part := range []string{state, "provider-1", `href="/attention?machine=` + name + `"`} {
					if !strings.Contains(body, part) {
						t.Errorf("missing %q", part)
					}
				}
				if strings.Contains(body, "provider-2") != (cause != "none left") {
					t.Error("refusal did not match the selected items")
				}
				var count int
				if err := st.DB().QueryRow("SELECT count(*) FROM audit_log WHERE auth_subject=?", a.StableSubject()).Scan(&count); err != nil || count != 0 {
					t.Fatalf("refused submission wrote %d audit rows, error %v", count, err)
				}
				retry := attentionFields(body)
				if retryIDs == "" {
					if strings.Contains(body, previewPath) || len(retry["item_ids"]) != 0 {
						t.Error("offered an empty preview")
					}
					return
				}
				if strings.Count(body, `action="`+previewPath+`"`) != 1 || !strings.Contains(body, ">"+button+"</button>") ||
					strings.Join(retry["item_ids"], ",") != retryIDs || retry.Get("choice") != choice || retry.Get("reason") != reason || retry.Get("machine") != name ||
					retry.Has("until") || retry.Has("preview_digest") || retry.Has("idempotency_key") {
					t.Fatal("missing or incorrect retry draft")
				}
				before := st.Now().UTC().Truncate(time.Second)
				again := settingsWriteRequest(t, s, "POST", previewPath, retry, a, lang)
				fresh := attentionFields(again.Body.String())
				if again.Code != 200 || fresh.Get("idempotency_key") == form.Get("idempotency_key") || fresh.Get("preview_digest") == "" {
					t.Fatalf("fresh preview status %d", again.Code)
				}
				if choice != "" {
					until, err := time.Parse(time.RFC3339, fresh.Get("until"))
					if err != nil || until.Before(before.Add(24*time.Hour)) || until.After(st.Now().Add(24*time.Hour)) {
						t.Error("deadline was not recomputed")
					}
				}
			})
		}
	}
}

func TestAttentionReceipt(t *testing.T) {
	for _, lang := range []string{"en", "zh-TW"} {
		t.Run(lang, func(t *testing.T) {
			s, _, _ := attentionFixture(t, "sample-host-1", "sample-host-2")
			p := diskWebPrincipal(true, true, "sample-first")
			other := diskWebPrincipal(true, true, "sample-second")
			summaries := []string{"Acknowledged", "Deferred", "Reopened"}
			finding, count, resumed := "Credential needs review", "2 items", "Back under Needs action."
			effect := "No reminder until %s. Reminders resume earlier if it gets worse."
			if lang == "zh-TW" {
				summaries = []string{"已確認", "已延後處理", "已重新開啟"}
				finding, count, resumed = "憑證需要檢查", "2 個項目", "已回到「需要處理」。"
				effect = "在 %s 前暫停提醒。若問題惡化，將提早恢復提醒。"
			}
			for i, choice := range []string{"acknowledged:3600", "deferred:86400", "reopen"} {
				route := "decision"
				if choice == "reopen" {
					route = "reopen"
				}
				ids := []string{"1"}
				if i == 1 {
					ids = append(ids, "2")
				}
				fields := url.Values{"item_ids": ids, "reason": {"inspection"}, "choice": {choice}}
				preview := settingsWriteRequest(t, s, "POST", "/attention/"+route+"-preview", fields, p, lang)
				form := attentionFields(preview.Body.String())
				w := settingsWriteRequest(t, s, "POST", "/attention/"+route+"s", form, p, lang)
				if w.Code != 303 {
					t.Fatalf("apply status %d", w.Code)
				}
				path := "/attention?receipt=" + url.QueryEscape(form.Get("idempotency_key"))
				if strings.Split(w.Header().Get("Location"), "#")[0] != path {
					t.Error("redirect must carry only the receipt key")
				}
				body := settingsWriteRequest(t, s, "GET", path, nil, p, lang).Body.String()
				if strings.Count(body, "data-reason-saved>") != 1 {
					t.Error("expected one saved receipt")
					continue
				}
				_, receipt, _ := strings.Cut(body, "data-reason-saved>")
				receipt, _, _ = strings.Cut(receipt, "</p>")
				parts := []string{summaries[i]}
				if len(ids) == 1 {
					parts = append(parts, "sample-host-1", finding, "provider-1")
				} else {
					parts = append(parts, count)
				}
				if route == "reopen" {
					parts = append(parts, resumed)
				} else {
					until, err := time.Parse(time.RFC3339, form.Get("until"))
					if err != nil {
						t.Fatal(err)
					}
					parts = append(parts, fmt.Sprintf(effect, until.Format(attentionTime)))
				}
				for _, part := range parts {
					if !strings.Contains(receipt, part) {
						t.Errorf("receipt missing %q", part)
					}
				}
				if strings.Contains(receipt, "inspection") || strings.Contains(receipt, "credential|") {
					t.Error("unexpected receipt details")
				}
				for _, invalid := range []string{path + "&receipt=other", "/attention?receipt=unknown"} {
					if strings.Contains(settingsWriteRequest(t, s, "GET", invalid, nil, p, lang).Body.String(), "data-reason-saved>") {
						t.Error("invalid key rendered a receipt")
					}
				}
				if strings.Contains(settingsWriteRequest(t, s, "GET", path, nil, other, lang).Body.String(), "data-reason-saved>") {
					t.Error("another operator saw the receipt")
				}
			}
		})
	}
}

func TestAttentionReasonScopes(t *testing.T) {
	s, _, machines := attentionFixture(t, "Cedar", "Birch")
	p := diskWebPrincipal(true, true, "sample-operator")
	reason := regexp.MustCompile(`<input [^>]*name="reason"[^>]*>`)
	for _, route := range []string{"decision", "reopen"} {
		action := "/attention/" + route + "-preview"
		for _, scope := range append(machines, "") {
			path := "/attention"
			if scope != "" {
				path += "?machine=" + url.QueryEscape(scope)
			}
			w := settingsWriteRequest(t, s, "GET", path, nil, p, "en")
			_, form, found := strings.Cut(w.Body.String(), `action="`+action+`"`)
			form, _, _ = strings.Cut(form, "</form>")
			if w.Code != 200 || !found || !strings.Contains(reason.FindString(form), `data-reason-scope="`+scope+`"`) {
				t.Errorf("%s: %s reason missing scope %q (status %d)", path, route, scope, w.Code)
			}
		}
		fields := url.Values{"item_ids": {"1", "2"}, "choice": {"acknowledged:3600"}, "reason": {"review"}}
		preview := settingsWriteRequest(t, s, "POST", action, fields, p, "en")
		form := attentionFields(preview.Body.String())
		save := settingsWriteRequest(t, s, "POST", "/attention/"+route+"s", form, p, "en")
		if preview.Code != 200 || save.Code != 303 {
			t.Fatalf("%s preview status %d, save status %d", route, preview.Code, save.Code)
		}
		path, _, _ := strings.Cut(save.Header().Get("Location"), "#")
		receipt := settingsWriteRequest(t, s, "GET", path, nil, p, "en")
		if receipt.Code != 200 || !strings.Contains(receipt.Body.String(), `data-reason-saved>`) {
			t.Errorf("%s receipt missing saved marker (status %d)", route, receipt.Code)
		}
	}
}

func TestAttentionReasonCounter(t *testing.T) {
	s, _, _ := attentionFixture(t, "sample-host-1")
	body := settingsWriteRequest(t, s, "GET", "/attention", nil, diskWebPrincipal(true, true, "sample-operator"), "en").Body.String()
	if !strings.Contains(body, `maxlength="200" data-trim-reason`) ||
		!strings.Contains(ReasonScript, "Array.from(input.hasAttribute('data-trim-reason') ? input.value.trim() : input.value).length") {
		t.Fatal("the browser must count only the trimmed reason toward the 200-character limit")
	}
}

func TestAttentionConfirming(t *testing.T) {
	s, st := newServer(t)
	now := st.Now().UTC().Truncate(time.Second)
	a := enroll(t, st, "sample-host-1", now.Add(-time.Hour))
	enroll(t, st, "sample-host-2", now.Add(-time.Hour))
	at := now.Add(5 * time.Minute)
	start := at.Format("15:04:05 MST")
	end := at.Add(store.ReconcileInterval).Format("15:04:05 MST")
	if err := st.ReconcileFleet(now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ lang, many, one, empty string }{
		{"en", "2 findings are being confirmed. If the first is still present, it joins Needs action between " + start + " and " + end + ".", "1 finding is being confirmed. If it is still present, it joins Needs action between " + start + " and " + end + ".", "Nothing needs action."},
		{"zh-TW", "正在確認 2 個問題。最早的一個若仍存在，將於 " + start + " 至 " + end + " 之間列入「需要處理」。", "正在確認 1 個問題。若問題仍存在，將於 " + start + " 至 " + end + " 之間列入「需要處理」。", "目前沒有待處理事項。"},
	} {
		for _, path := range []string{"/", "/attention", "/attention?machine=" + a, "/attention?machine=sample-host-2"} {
			want := tc.many
			if strings.Contains(path, "?") {
				want = tc.one
			}
			body := getInLanguage(t, s, path, tc.lang)
			if strings.Count(body, want) != 1 || strings.Contains(body, tc.empty) || path == "/" && !strings.Contains(body, `data-needs="0"`) {
				t.Errorf("%s %s missing %q or unexpected empty state", tc.lang, path, want)
			}
		}
	}
	if err := st.ReconcileFleet(now.Add(5 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/", "/attention"} {
		if strings.Contains(getInLanguage(t, s, path, "en"), "being confirmed") {
			t.Errorf("%s still shows confirmation", path)
		}
	}
}

func TestAttentionDeviceNames(t *testing.T) {
	const shared, unique = "sample-pair", "sample-single"
	s, st, ids := attentionFixture(t, shared, shared, unique)
	principal := diskWebPrincipal(true, true, "sample-operator")
	request := func(path string, form url.Values, status int) string {
		t.Helper()
		method := "GET"
		if form != nil {
			method = "POST"
		}
		w := settingsWriteRequest(t, s, method, path, form, principal, "en")
		if w.Code != status {
			t.Fatalf("%s returned %d, want %d", path, w.Code, status)
		}
		return w.Body.String()
	}
	label := func(i int) string { return shared + ` · <span class="mono">` + ids[i][:8] + `</span>` }
	check := func(page, body string, first, second int) {
		t.Helper()
		if strings.Count(body, label(0)) != first || strings.Count(body, label(1)) != second ||
			strings.Contains(body, unique+` · <span class="mono">`) {
			t.Errorf("%s should identify only the two shared names (%d, %d)", page, first, second)
		}
	}
	check("groups", request("/attention", nil, 200), 1, 1)
	fields := url.Values{"item_ids": {"1", "2", "3"}, "choice": {"acknowledged:3600"}, "reason": {"review"}}
	preview := request("/attention/decision-preview", fields, 200)
	check("preview", preview, 1, 1)
	if !strings.Contains(preview, "<td>"+unique+"</td>") {
		t.Error("unique device missing from preview")
	}
	fields.Set("item_ids", "1")
	form := attentionFields(request("/attention/decision-preview", fields, 200))
	request("/attention/decisions", form, 303)
	check("stale", request("/attention/decisions", attentionFields(preview), 412), 1, 1)
	path := "/attention?receipt=" + form.Get("idempotency_key")
	body := request(path, nil, 200)
	check("receipt, quiet and needs", body, 2, 1)
	_, receipt, _ := strings.Cut(body, "data-reason-saved>")
	receipt, _, _ = strings.Cut(receipt, "</p>")
	if !strings.Contains(receipt, label(0)) {
		t.Error("missing short ID on the receipt")
	}
	if err := st.RetireMachine(ids[1], st.Now()); err != nil {
		t.Fatal(err)
	}
	check("quiet and resolved", request("/attention", nil, 200), 1, 1)
	// The receipt alone supplies one of the two registrations on this page.
	check("receipt and resolved", request(path+"&machine="+ids[1], nil, 200), 1, 1)
	if strings.Contains(request(path+"&machine="+ids[0], nil, 200), label(0)) {
		t.Error("the same registration on a receipt and in the queue is unambiguous")
	}
}

func TestAttentionReceiptChanges(t *testing.T) {
	s, st, machines := attentionFixture(t, "pair", "pair", "retiring", "extended", "replacement", "unchanged")
	principal := diskWebPrincipal(true, true, "sample-operator")
	until := st.Now().UTC().Truncate(time.Second).Add(time.Hour)
	apply := func(key, decision string, deadline *time.Time, ids ...int64) string {
		t.Helper()
		r := store.FindingRequest{Decision: decision, Reopen: decision == "", Until: deadline, ItemIDs: ids, Reason: "review"}
		preview, err := st.PreviewFindings(r)
		if err != nil {
			t.Fatal(err)
		}
		r.PreviewDigest = preview.PreviewDigest
		result, err := st.ApplyFindings(r, key, store.AuditEntry{AuthSubject: principal.StableSubject()})
		if err != nil {
			t.Fatal(err)
		}
		return result.AppliedAt.UTC().Format(attentionTime)
	}
	receipts := func(key, lang string) []string {
		t.Helper()
		w := settingsWriteRequest(t, s, "GET", "/attention?receipt="+key, nil, principal, lang)
		if w.Code != 200 {
			t.Fatalf("receipt %s: %d", key, w.Code)
		}
		var lines []string
		for _, part := range strings.Split(w.Body.String(), "data-reason-saved>")[1:] {
			line, _, _ := strings.Cut(part, "</p>")
			lines = append(lines, line)
		}
		return lines
	}
	ack := apply("ack", "acknowledged", &until, 1, 2, 3, 4, 5, 6)
	for lang, want := range map[string]string{"en": "No reminder until " + until.Format(attentionTime), "zh-TW": "在 " + until.Format(attentionTime) + " 前暫停提醒"} {
		lines := receipts("ack", lang)
		if len(lines) != 1 || !strings.Contains(lines[0], want) {
			t.Errorf("%s: active batch missing %q", lang, want)
			continue
		}
		for i, id := range machines {
			if strings.Contains(lines[0], `<span class="mono">`+id[:8]+"</span>") != (i < 2) {
				t.Errorf("%s: wrong device label in batch receipt for item %d", lang, i+1)
			}
		}
	}
	reopened := apply("reopened", "", nil, 1)
	if _, err := st.DB().Exec("UPDATE finding_items SET resolved_at=?,resolution='cleared' WHERE item_id=2", st.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if err := st.RetireMachine(machines[2], st.Now()); err != nil {
		t.Fatal(err)
	}
	later := until.Add(time.Hour)
	apply("extended", "acknowledged", &later, 4)
	deferred := apply("defer", "deferred", &until, 5)
	cases := []struct {
		lang, ack, reopen, deferAt, now, link, effect, resume string
		states                                                []string
	}{
		{
			"en", "Acknowledged at " + ack + ".", "Reopened at " + reopened + ".", "Deferred at " + deferred + ".",
			"Now: ", "Open in the queue", "No reminder until", "Back under Needs action.",
			[]string{"Needs action", "Cleared", "Device retired", "Acknowledged until " + later.Format(attentionTime), "Deferred until " + until.Format(attentionTime)},
		},
		{
			"zh-TW", "已於 " + ack + " 確認。", "已於 " + reopened + " 重新開啟。", "已於 " + deferred + " 延後處理。",
			"目前：", "在佇列中開啟", "前暫停提醒", "已回到「需要處理」。",
			[]string{"需要處理", "已清除", "裝置已退役", "已確認至 " + later.Format(attentionTime), "延後處理至 " + until.Format(attentionTime)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.lang, func(t *testing.T) {
			lines := receipts("ack", tc.lang)
			if len(lines) != 5 {
				t.Fatalf("want only the five changed targets, got %d", len(lines))
			}
			for i, section := range []string{"needs", "resolved", "resolved", "quiet", "quiet"} {
				line := lines[i]
				for _, want := range []string{
					fmt.Sprintf("provider-%d", i+1), tc.ack + " " + tc.now + tc.states[i],
					`href="/attention?machine=` + machines[i] + "#" + section + `">` + tc.link + "</a>",
				} {
					if !strings.Contains(line, want) {
						t.Errorf("item %d missing %q", i+1, want)
					}
				}
				if strings.Contains(line, tc.effect) || strings.Contains(line, tc.resume) {
					t.Error("receipt reports an ended effect")
				}
			}
			if !strings.Contains(strings.Join(receipts("reopened", tc.lang), ""), tc.resume) {
				t.Error("missing active reopening")
			}
		})
	}
	apply("again", "deferred", &until, 1)
	apply("resume", "", nil, 5)
	for _, tc := range cases {
		if !strings.Contains(strings.Join(receipts("reopened", tc.lang), ""), tc.reopen+" "+tc.now+tc.states[4]) ||
			!strings.Contains(strings.Join(receipts("defer", tc.lang), ""), tc.deferAt+" "+tc.now+tc.states[0]) {
			t.Errorf("%s: incorrect state after replacing a reopen or ending a deferral", tc.lang)
		}
	}
}

func TestAttentionEnrollment(t *testing.T) {
	s, st := newServer(t)
	check := func(empty bool) {
		t.Helper()
		for _, tc := range []struct{ lang, summary, enroll string }{
			{"en", "Health findings that last five minutes appear here. Acknowledge or defer them for a set time; they return when the time ends or the finding gets worse.", "Join a device"},
			{"zh-TW", "持續五分鐘的健康問題會列在這裡。可在限定時間內確認或延後處理；時間到或問題惡化時會重新列出。", "加入裝置"},
		} {
			body := getInLanguage(t, s, "/attention", tc.lang)
			_, heading, _ := strings.Cut(body, "</h1>")
			heading, _, _ = strings.Cut(heading, `class="panel-stack"`)
			if strings.Count(heading, tc.summary) != 1 || strings.Contains(heading, `href="/machines/join">`+tc.enroll+"</a>") != empty {
				t.Errorf("%s: wrong guidance with empty fleet=%v", tc.lang, empty)
			}
		}
	}
	check(true)
	id := enroll(t, st, "sample-host", st.Now())
	check(false)
	if err := st.RetireMachine(id, st.Now()); err != nil {
		t.Fatal(err)
	}
	check(true)
}

// TestAttentionIntroMatchesDecisionControls tells only an operator with the
// decision form that findings can be acknowledged or deferred.
func TestAttentionIntroMatchesDecisionControls(t *testing.T) {
	s, _, _ := attentionFixture(t, "sample-host")
	operate := diskWebPrincipal(false, true, "sample-operator")
	operate.GrantedCapabilities.Operate = "operate"
	decide := map[string]string{
		"en":    "Health findings that last five minutes appear here. Acknowledge or defer them for a set time; they return when the time ends or the finding gets worse.",
		"zh-TW": "持續五分鐘的健康問題會列在這裡。可在限定時間內確認或延後處理；時間到或問題惡化時會重新列出。",
	}
	view := map[string]string{
		"en":    "Health findings that last five minutes appear here with their next steps.",
		"zh-TW": "持續五分鐘的健康問題會列在這裡，並附上下一步。",
	}
	for _, tc := range []struct {
		role  string
		p     operatorauth.Principal
		write bool
	}{
		{"admin", diskWebPrincipal(true, true, "sample-admin"), true},
		{"operator", operate, false},
	} {
		for _, lang := range []string{"en", "zh-TW"} {
			w := settingsWriteRequest(t, s, "GET", "/attention", nil, tc.p, lang)
			body := w.Body.String()
			want, other := view[lang], decide[lang]
			if tc.write {
				want, other = other, want
			}
			if w.Code != 200 || !strings.Contains(body, "</h1>\n<p>"+want+"</p>") || strings.Contains(body, other) {
				t.Errorf("%s %s: status %d, wrong intro", tc.role, lang, w.Code)
			}
			if strings.Contains(body, `action="/attention/decision-preview"`) != tc.write {
				t.Errorf("%s %s: decision form shown=%v", tc.role, lang, !tc.write)
			}
		}
	}
}

// TestAttentionChineseSaysDeferWithOneWord keeps every Chinese Attention view
// of a deferral on 延後處理: the review, the receipt while it lasts and after
// it ends, and both tables.
func TestAttentionChineseSaysDeferWithOneWord(t *testing.T) {
	s, _, machines := attentionFixture(t, "sample-a")
	p := diskWebPrincipal(true, true, "sample-operator")
	page := func(path string) string {
		t.Helper()
		w := settingsWriteRequest(t, s, "GET", path, nil, p, "zh-TW")
		if w.Code != 200 {
			t.Fatalf("%s: status %d", path, w.Code)
		}
		return w.Body.String()
	}
	decide := func(route string, fields url.Values) (string, string) {
		t.Helper()
		preview := settingsWriteRequest(t, s, "POST", "/attention/"+route+"-preview", fields, p, "zh-TW")
		if preview.Code != 200 {
			t.Fatalf("%s preview status %d", route, preview.Code)
		}
		w := settingsWriteRequest(t, s, "POST", "/attention/"+route+"s", attentionFields(preview.Body.String()), p, "zh-TW")
		if w.Code != 303 {
			t.Fatalf("%s confirm status %d", route, w.Code)
		}
		// A browser leaves the fragment out of the request.
		location, _, _ := strings.Cut(w.Header().Get("Location"), "#")
		return preview.Body.String(), location
	}
	review, receipt := decide("decision", url.Values{"item_ids": {"1"}, "choice": {"deferred:86400"}, "reason": {"review"}})
	bodies := map[string]string{"review": review, "receipt": page(receipt), "queue": page("/attention"), "device": page("/attention?machine=" + machines[0])}
	decide("reopen", url.Values{"item_ids": {"1"}, "reason": {"review"}, "choice": {"deferred:86400"}})
	bodies["ended receipt"] = page(receipt)
	for name, want := range map[string]string{
		"review": "延後處理至 ", "receipt": "已延後處理", "queue": "延後處理至 ", "device": "延後處理至 ", "ended receipt": " 延後處理。",
	} {
		if !strings.Contains(bodies[name], want) || strings.Contains(bodies[name], "暫緩") {
			t.Errorf("%s: want %q and no 暫緩", name, want)
		}
	}
	if !regexp.MustCompile(`data-reason-saved>[^<]*已於 \d{4}-\d{2}-\d{2} \d{2}:\d{2} UTC 延後處理。`).MatchString(bodies["ended receipt"]) {
		t.Error("ended deferral receipt does not say when it was deferred")
	}
}

func TestAttentionPreviewStateRefusals(t *testing.T) {
	s, _, _ := attentionFixture(t, "sample-a", "sample-b")
	for _, tc := range []struct{ lang, route, id, want string }{
		{"en", "decision", "999999", "Nothing changed. Item 999999 is unavailable.</"},
		{"zh-TW", "decision", "999999", "狀態未變更。項目 999999 無法取得。</"},
		{"en", "reopen", "2", "Nothing changed. Only acknowledged or deferred items can be reopened. Item 2 needs action.</"},
		{"zh-TW", "reopen", "2", "狀態未變更。只有已確認或延後處理的項目才能重新開啟。項目 2 需要處理。</"},
	} {
		fields := url.Values{"choice": {"acknowledged:3600"}, "reason": {"audit"}, "item_ids": {tc.id}}
		w := settingsWriteRequest(t, s, "POST", "/attention/"+tc.route+"-preview", fields, diskWebPrincipal(true, true, "sample-operator"), tc.lang)
		body := w.Body.String()
		if tc.route == "reopen" && (!strings.Contains(body, `href="/attention#quiet"`) || strings.Contains(body, `id="choose-quiet"`)) {
			t.Error("expected a link to acknowledged or deferred items and no empty reopen form")
		}
		if tc.route == "decision" && !strings.Contains(body, `<a href="/attention">`) || strings.Contains(body, "clawctl-hub findings") {
			t.Errorf("%s %s: want a link to the list and no CLI command on the console", tc.lang, tc.route)
		}
		if w.Code != 400 || !strings.Contains(body, `role="alert">`+tc.want) || strings.Contains(body, "since the preview") || strings.Contains(body, "The items or deadline changed") || strings.Contains(body, "項目或期限已變更") {
			t.Errorf("%s %s: HTTP %d, want %q without a stale warning", tc.lang, tc.route, w.Code, tc.want)
		}
	}
}

// An expired approval whose installer is asking again can be approved now, so
// Attention counts it like the join page does.
func TestAttentionCountsAnExpiredApprovalWhoseInstallerAsks(t *testing.T) {
	s, st := newServer(t)
	started, err := s.operator.StartJoin(operator.JoinStart{Hostname: "sample-host-2", OS: "linux", Arch: "amd64", User: "operator"}, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE join_requests SET state='approval_expired' WHERE code=?`, started.Code); err != nil {
		t.Fatal(err)
	}
	// The installer asks again; the Hub answers that the approval expired.
	if _, status, err := s.operator.PollJoin(started.Secret); err != nil || status != 410 {
		t.Fatal(status, err)
	}
	if body := getInLanguage(t, s, "/attention", "en"); !strings.Contains(body, "Join requests waiting for approval (1)") {
		t.Fatal("an expired approval whose installer asks again is not counted")
	}
}
