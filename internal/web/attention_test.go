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
		result := url.Values{}
		for _, m := range regexp.MustCompile(`type="hidden" name="(reason|until|decision|item_ids|idempotency_key|preview_digest)" value="([^"]*)"`).FindAllStringSubmatch(out, -1) {
			result.Add(m[1], html.UnescapeString(m[2]))
		}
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
	check(request("/attention/decisions", stale, true, "en", 412), "Preview again.", `href="/attention"`)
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
		{"many", "decision", "deferred:86400", long, "en", "51 items are selected. Select up to 50.", 51, false, false},
		{"reason", "decision", "deferred:86400", long, "en", "Enter a reason of 1 to 200 characters, without credentials.", 2, false, true},
		{"choice", "decision", "invalid", "review", "en", "Select 1 to 50 items and a valid decision.", 1, false, false},
		{"stale", "decision", "deferred:86400", "review", "en", "The items or deadline changed. Preview again.", 2, false, false},
		{"quiet reason", "reopen", "acknowledged:86400", long, "zh-TW", "請輸入 1 到 200 個字元的理由，不要包含憑證。", 1, true, true},
		{"replace reason", "decision", "acknowledged:86400", " review", "en", "Enter a reason of 1 to 200 characters, without credentials.", 1, true, true},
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
				if tc.name == "stale" && i == 2 {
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
			checked := tc.n
			if tc.name == "stale" {
				checked--
			}
			if strings.Count(section, " checked") != checked || strings.Contains(other, " checked") {
				t.Errorf("checked rows: want %d", checked)
			}
			for _, part := range []string{tc.message, `name="machine" value="` + machine + `"`, `value="` + tc.choice + `" selected`, `name="reason" value="` + tc.reason + `"`} {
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
			back, saved := "/attention", "/attention?saved=1"
			if scoped {
				back += "?machine=" + machine
				saved = back + "&saved=1"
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
					form := url.Values{}
					for _, m := range regexp.MustCompile(`type="hidden" name="(reason|until|decision|item_ids|machine|idempotency_key|preview_digest)" value="([^"]*)"`).FindAllStringSubmatch(body, -1) {
						form.Add(m[1], html.UnescapeString(m[2]))
					}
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
					if w.Code != 303 || w.Header().Get("Location") != saved+fragment || (w.Header().Get("Idempotency-Replayed") == "true") != (n == 1) {
						t.Fatalf("apply %d status=%d location=%q want %q", n, w.Code, w.Header().Get("Location"), saved+fragment)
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
						if w.Code != code || !strings.Contains(w.Body.String(), `href="`+back+`"`) || !strings.Contains(w.Body.String(), "Preview again.") {
							t.Error("lost refusal scope", code)
						}
					}
					body := settingsWriteRequest(t, s, "GET", back, nil, principal, "en").Body.String()
					for _, part := range []string{`name="table" value="quiet"`, `action="/attention/reopen-preview"`, `formaction="/attention/decision-preview"`, `type="checkbox"`, "Select up to 50 items.", "sample-operator"} {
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
		if strings.Contains(body, `<p role="status" data-reason-saved>已記錄決定。</p>`) != (value == "1") {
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
			_, row, ok := strings.Cut(body, `href="/audit?action=`+action+`&amp;machine_id=`+machine+`"`)
			row, _, _ = strings.Cut(row, "</tr>")
			if !ok || !strings.Contains(row, labels[i]) || !strings.Contains(row, fmt.Sprintf("review %d", i)) || !strings.Contains(row, "worker") || strings.Contains(row, old.Local().Format("2006-01-02 15:04:05")) || strings.Contains(row, deadline.Local().Format("2006-01-02 15:04:05")) != (i < 2) {
				t.Errorf("incorrect %s timeline row for %s", lang, action)
			}
		}
	}
}
