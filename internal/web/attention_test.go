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
