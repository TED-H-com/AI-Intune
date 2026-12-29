package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/expect"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestAttentionFleetTiming(t *testing.T) {
	s, st := newServer(t)
	now := st.Now().UTC().Truncate(time.Second)
	const devices = 60
	rules := &expect.Set{Configured: true}
	for i := 1; i <= devices; i++ {
		name := fmt.Sprintf("sample-host-%d", i)
		for j := 1; j <= 3; j++ {
			unit, path := fmt.Sprintf("report-%d.service", j), fmt.Sprintf("/var/lib/sample/report-%d", j)
			rules.Rules = append(rules.Rules, model.Expectation{Machine: name, Unit: unit, Artifact: path, MaxAgeSeconds: 900, Why: "Check report"})
		}
	}
	st.SetExpectations(rules)
	if err := st.PublishExpectationsPolicy(now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= devices; i++ {
		name := fmt.Sprintf("sample-host-%d", i)
		id := enroll(t, st, name, now.Add(-time.Hour))
		first := now.Add(-5 * time.Minute)
		b := batch(first)
		b.Identity.Hostname = name
		policy, err := st.CurrentWorkloadPolicyToken(name)
		if err != nil {
			t.Fatal(err)
		}
		b.WorkloadPolicyToken = policy
		for _, rule := range rules.Rules[(i-1)*3 : i*3] {
			b.Artifacts = append(b.Artifacts, model.ArtifactCheck{Unit: rule.Unit, Artifact: rule.Artifact})
		}
		if err := st.RecordObservation(id, b, first); err != nil {
			t.Fatal(err)
		}
		for _, at := range []time.Time{first, now} {
			c := checkin(at)
			c.DeviceSyncV1 = true
			if err := st.RecordCheckin(id, c, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
		if err := st.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	p := diskWebPrincipal(true, true, "sample-admin")
	p.GrantedCapabilities.Operate = "operate"
	get := func() {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, operatorauth.WithPrincipal(httptest.NewRequest("GET", "/attention", nil), p))
		if n := strings.Count(w.Body.String(), `data-item="`); w.Code != 200 || n != 3*devices {
			t.Fatalf("status %d, %d items", w.Code, n)
		}
	}
	checks := attentionLinkChecks{}
	s.SetTerminalLinks(checks)
	get()
	if len(checks) != devices {
		t.Fatalf("catalogues built for %d devices", len(checks))
	}
	for _, count := range checks {
		if count != 1 {
			t.Fatalf("built %d catalogues for one device", count)
		}
	}
	start := time.Now()
	for range 10 {
		get()
	}
	t.Logf("GET /attention, %d devices, %d items: %s/request", devices, 3*devices, time.Since(start)/10)
	ctx := operator.FindingActionContext{Now: now, Granted: operator.MachineActionGrant{Admin: true, Operate: true}, OperatorTailnetUserID: p.TailnetUserID, Links: checks}
	start = time.Now()
	for id := range checks {
		if _, err := s.operator.FindingCatalogue(t.Context(), id, ctx, []operator.MachineActionKind{operator.MachineActionOpenTerminal, operator.MachineActionDeviceSync}); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("catalogue: %s/device", time.Since(start)/devices)
	clear(checks)
	// A page larger than the fleet always includes a repeated device.
	const pageSize = devices + 1
	page, err := s.operator.Findings(t.Context(), operator.FindingQuery{Limit: pageSize}, ctx)
	if err != nil || len(page.Items) != pageSize || page.NextCursor == "" {
		t.Fatalf("API items %d: %v", len(page.Items), err)
	}
	for _, item := range page.Items {
		if checks[item.MachineID] != 1 {
			t.Fatalf("API built %d catalogues for one device", checks[item.MachineID])
		}
	}
	for id := range checks {
		if !slices.ContainsFunc(page.Items, func(item operator.FindingItem) bool { return item.MachineID == id }) {
			t.Error("API built a catalogue outside the page")
		}
	}
}

type attentionLinkChecks map[string]int

func (checks attentionLinkChecks) HasLink(id string) bool { checks[id]++; return false }

func TestAttentionCatalogueReads(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	clock := now
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	id := enroll(t, st, "sample-host-1", now.Add(-time.Hour))
	c := checkin(now)
	c.DiskFreeBytes = 5 << 30
	if err := st.RecordCheckin(id, c, now); err != nil {
		t.Fatal(err)
	}
	stamp := now.Format(time.RFC3339)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := st.DB().Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
	VALUES(?,'disk|disk.space|','disk','disk.space','',?,2,?)`, id, stamp, stamp)
	mux := http.NewServeMux()
	s.Routes(mux)
	get := func() int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, operatorauth.WithPrincipal(httptest.NewRequest("GET", "/attention", nil), diskWebPrincipal(true, true, "sample-admin")))
		return w.Code
	}
	checks := attentionLinkChecks{}
	s.SetTerminalLinks(checks)
	ctx := operator.FindingActionContext{Now: now, Granted: operator.MachineActionGrant{Admin: true}, Links: checks}
	exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision)
	SELECT machine_id,finding_key,'deferred','review','sample-operator',?,?,severity FROM finding_items`, stamp, now.Add(time.Hour).Format(time.RFC3339))
	if status := get(); status != 200 || checks[id] != 1 {
		t.Fatalf("quiet console status %d, checks %v", status, checks)
	}
	clear(checks)
	if _, err := s.operator.Findings(t.Context(), operator.FindingQuery{}, ctx); err != nil || checks[id] != 1 {
		t.Fatalf("quiet API checks %v: %v", checks, err)
	}
	// Lifecycle refuses a registry timestamp ahead of the reader's clock.
	clock = now.Add(-time.Second)
	exec("UPDATE finding_decisions SET ended_at=?,end_reason='reopened'", stamp)
	if status := get(); status != 200 {
		t.Errorf("catalogue error returned status %d", status)
	}
	if page, err := s.operator.Findings(t.Context(), operator.FindingQuery{}, ctx); err != nil || len(page.Items) != 1 || !page.Items[0].ActionsUnavailable || len(page.Items[0].ActionKinds) != 0 {
		t.Errorf("API missing unavailable state: %v", err)
	}
	exec("UPDATE finding_items SET resolved_at=?,resolution='cleared'", stamp)
	clear(checks)
	if status := get(); status != 200 {
		t.Errorf("resolved console status %d", status)
	}
	if page, err := s.operator.Findings(t.Context(), operator.FindingQuery{}, ctx); err != nil || len(page.Items) != 1 || len(checks) != 0 || page.Items[0].ActionsUnavailable {
		t.Errorf("resolved API checks %v: %v", checks, err)
	}
}

func TestAttentionTrackingText(t *testing.T) {
	s, _ := newServer(t)
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	after := at.Add(5 * time.Minute)
	first := "2026-01-02 12:00 UTC"
	last := "2026-01-02 12:05 UTC"
	row := func(id int64, evidence string) attentionRow {
		return attentionRow{FindingItem: store.FindingItem{ItemID: id, MachineID: fmt.Sprint(id), DisplayName: fmt.Sprintf("sample-host-%d", id), Severity: 2, FirstSeenAt: at, ChangedAt: at, EvidenceState: evidence}, Group: true, What: verbatimText("sample output")}
	}
	finished := row(1, "clearing")
	finished.LastContactAt = &at
	finished.AbsentSince, finished.ClearsAfter = &at, &after
	finished.SyncJob = &store.FindingSyncJob{JobID: "sample-job-1", State: "succeeded", CreatedAt: at, FinishedAt: &after}
	finished.Job = jobStateText("succeeded")
	finished.Links = []attentionLink{{"/machines/1?section=actions#action-device-sync", "machine.action.device_sync"}}
	pending := row(2, "not-reporting")
	pending.SyncJob = &store.FindingSyncJob{JobID: "sample-job-2", State: "running", CreatedAt: at}
	pending.Job = jobStateText("running")
	absent := row(3, "clearing")
	blind := row(4, "not-reporting")
	blind.LastContactAt = &at
	conflict := row(5, "not-evaluated")
	for _, r := range []*attentionRow{&absent, &blind, &conflict} {
		r.Decision = &store.FindingDecision{Decision: "deferred", DecidedAt: at, Until: after}
	}
	cleared, legacy, retired := row(6, ""), row(7, ""), row(8, "")
	for _, r := range []*attentionRow{&cleared, &legacy, &retired} {
		r.Resolution = "cleared"
		r.ResolvedAt = &at
	}
	cleared.ChangedAt = after
	retired.Resolution = "retired"
	v := &attentionPage{Write: true, Needs: []attentionRow{finished, pending, row(9, "current"), row(10, "")}, Quiet: []attentionRow{absent, blind, conflict}, Resolved: []attentionRow{cleared, legacy, retired}}
	for _, tc := range []struct {
		lang, done, running, none, report, noReport string
		sentences                                   []string
	}{
		{"en", "Succeeded", "Running", "None", "(received by the Hub " + at.Local().Format("2006-01-02 15:04:05") + ")", "Last check-in received · never", []string{
			"Absent since " + first + ". Clears after " + last + " if it stays absent.", "The device is not reporting.", "Absent now. Clears after five minutes of absence.", "The device is not reporting. Last report: " + first + ".", "Not evaluated while the device has an identity conflict.", "Cleared at " + last + ". Absent since " + first + ".", "Cleared. Absent since " + first + ".", "Device retired at " + first + "."}},
		{"zh-TW", "成功", "執行中", "無", "（Hub 收到於 " + at.Local().Format("2006-01-02 15:04:05") + "）", "最後一次收到 · 從未", []string{
			"自 " + first + " 起已不存在。若持續不存在，會在 " + last + " 之後清除。", "裝置沒有回報。", "目前已不存在。持續五分鐘不存在就會清除。", "裝置沒有回報。最近一次回報：" + first + "。", "裝置有身分衝突，期間不評估這個問題。", "已於 " + last + " 清除。自 " + first + " 起不存在。", "已清除。自 " + first + " 起不存在。", "裝置已於 " + first + " 退役。"}},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/attention", nil)
		r.Header.Set("Accept-Language", tc.lang)
		s.render(w, r, "attention.html", page{Nav: "attention", TitleText: localized("nav.attention"), Attention: v})
		body := w.Body.String()
		getRow := func(i int) string {
			_, part, _ := strings.Cut(body, fmt.Sprintf(`data-item="%d"`, i))
			text, _, _ := strings.Cut(part, "</tr>")
			return text
		}
		for i, want := range tc.sentences {
			if !strings.Contains(getRow(i+1), want) {
				t.Errorf("row %d missing %q", i+1, want)
			}
		}
		for _, i := range []int{9, 10} {
			if !strings.Contains(getRow(i), "<td>sample output</td>") || !strings.Contains(getRow(i), "<td>"+tc.none+"</td>") {
				t.Errorf("unexpected evidence or empty sync in row %d", i)
			}
		}
		requested := "Requested " + first
		if tc.lang == "zh-TW" {
			requested = "已於 " + first + " 要求"
		}
		for _, want := range []string{`href="/jobs/sample-job-1">` + tc.done + "</a> · " + last, `href="/jobs/sample-job-2">` + tc.running + "</a> · " + requested, tc.report, tc.noReport, `colspan="5"`, "</html>"} {
			if !strings.Contains(body, want) {
				t.Errorf("missing %q", want)
			}
		}
		head, _, _ := strings.Cut(body, "</thead>")
		if strings.Count(head, "<th ") != 5 || strings.Contains(head, "Next steps") || strings.Contains(head, "後續步驟") {
			t.Error("expected five headers")
		}
		cells := strings.Split(getRow(1), "</td>")
		if len(cells) != 6 || !strings.Contains(cells[1], finished.Links[0].Href) || strings.Contains(cells[0], "action-device-sync") || strings.Index(cells[1], tc.sentences[0]) > strings.Index(cells[1], finished.Links[0].Href) {
			t.Error("steps must follow evidence inside the Finding cell")
		}
	}
}

func TestAttentionSentenceSubjects(t *testing.T) {
	const message = "worker.service should produce /var/lib/output, but that file does not exist — Check output"
	if _, ok := state.ParseSentence(message); !ok {
		t.Fatal("expected judge sentence")
	}
	for _, tc := range []struct{ msg, subject, want string }{
		{message, "worker.service\x1f/var/lib/output", message},
		{message, "worker.service\x1fother", message + " · other"},
		{message, "out\x1fsecond", message + " · out / second"},
		{message, "\x1fother", message + " · other"},
		{"sample output", "out\x1fsecond", "sample output · out / second"},
	} {
		got, err := attentionFinding(store.FindingItem{Message: tc.msg, Subject: tc.subject, Code: "workload.artifact"}).render(navigationLocaleEnglish)
		if err != nil || got != tc.want {
			t.Errorf("got %q want %q: %v", got, tc.want, err)
		}
	}
}

func TestAttentionCheckinMatchesDevice(t *testing.T) {
	s, st := newServer(t)
	now := st.Now().UTC().Truncate(time.Second)
	at := now.Add(-10*time.Minute - 30*time.Second)
	id := enroll(t, st, "sample-host-1", at.Add(-time.Hour))
	if err := st.RecordCheckin(id, checkin(at.Add(-time.Second)), at); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordObservation(id, batch(now), now); err != nil {
		t.Fatal(err)
	}
	for _, when := range []time.Time{now.Add(-5 * time.Minute), now} {
		if err := st.ReconcileFleet(when); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	for _, lang := range []navigationLocale{navigationLocaleEnglish, navigationLocaleTraditionalChinese} {
		label := mustText(t, lang, "machine.checkin.last_received")
		relative := mustTextOf(t, relativeTime(at), lang)
		stamp := mustText(t, lang, "machine.checkin.received_at", at.Local().Format("2006-01-02 15:04:05"))
		for _, path := range []string{"/machines/" + id, "/attention"} {
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("Accept-Language", string(lang))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, operatorauth.WithPrincipal(r, diskWebPrincipal(true, true, "sample-admin")))
			_, after, ok := strings.Cut(w.Body.String(), label)
			row, _, _ := strings.Cut(after, "</tr>")
			if w.Code != 200 || !ok || !strings.Contains(row, relative) || !strings.Contains(row, stamp) {
				t.Errorf("%s %s missing %s %s %s (status %d)", lang, path, label, relative, stamp, w.Code)
			}
		}
	}
}

func TestFindingCurrentStateEnglish(t *testing.T) {
	at := time.Date(2026, 1, 2, 13, 0, 0, 0, time.FixedZone("offset", 3600))
	decision := func(kind string) store.FindingItem {
		return store.FindingItem{Status: "quiet", Decision: &store.FindingDecision{
			Decision: kind, ActorName: "Sam", DecidedAt: at, Until: at.Add(time.Hour),
		}}
	}
	for _, tc := range []struct {
		item store.FindingItem
		want string
	}{
		{store.FindingItem{Status: "needs-action"}, "Needs action"},
		{store.FindingItem{Status: "resolved", Resolution: "retired"}, "Device retired"},
		{store.FindingItem{Status: "resolved", Resolution: "cleared"}, "Cleared"},
		{store.FindingItem{Status: "unavailable", ItemID: 8}, "Item 8 is unavailable."},
		{decision("acknowledged"), "Acknowledged until 2026-01-02 13:00 UTC by Sam on 2026-01-02 12:00 UTC"},
		{decision("deferred"), "Deferred until 2026-01-02 13:00 UTC by Sam on 2026-01-02 12:00 UTC"},
		{store.FindingItem{Status: "quiet", Decision: &store.FindingDecision{Decision: "acknowledged", Until: at}}, "Acknowledged until 2026-01-02 12:00 UTC"},
	} {
		if got := FindingCurrentStateEnglish(tc.item); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestFindingNameEnglish(t *testing.T) {
	const message = "worker.service should produce /var/lib/output, but that file does not exist — Check output"
	codes := []string{
		"identity.conflict", "reachability.never-reported", "reachability.unreachable",
		"agent.restart-loop", "machine.reboot-loop", "agent.observation-stale", operator.DiskSpaceFinding,
		"workload.openclaw", "workload.task-signal", "workload.artifact", "workload.events", "credential.health", "memory.oom",
		"config.ai-file-unsafe", "config.ai-file-unreadable", "config.ai-file-takeover", "config.ai-file-drifted",
		"config.ai-file-secret", "config.ai-policy-rejected",
	}
	for _, code := range codes {
		for _, subject := range []string{"", "worker.service\x1f/var/lib/output"} {
			for _, msg := range []string{"", message} {
				item := store.FindingItem{Code: code, Subject: subject, Message: msg}
				want := mustTextOf(t, attentionFinding(item), navigationLocaleEnglish)
				if got := FindingNameEnglish(item); got != want {
					t.Errorf("%s: got %q, want %q", code, got, want)
				}
			}
		}
	}
}

func attentionHistoryFixture(t testing.TB, devices, receipts int) (*store.Store, func()) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	st, err := store.OpenWithClock(filepath.Join(t.TempDir(), "hub.db"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s, err := New(st, "")
	if err != nil {
		t.Fatal(err)
	}
	stamp := now.Format(time.RFC3339)
	for i := 1; i <= devices; i++ {
		id := fmt.Sprintf("sample-host-%d", i)
		if err := st.UpsertMachine(store.Machine{MachineID: id, DisplayName: id, Expected: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB().Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?)
			INSERT INTO machine_checkins(machine_id,sent_at,received_at,jobs_enabled)
			SELECT ?, strftime('%Y-%m-%dT%H:%M:%SZ', ?-i*60,'unixepoch'), strftime('%Y-%m-%dT%H:%M:%SZ', ?-i*60,'unixepoch'), 1 FROM n`, receipts-1, id, now.Unix(), now.Unix()); err != nil {
			t.Fatal(err)
		}
		c := checkin(now)
		c.DeviceSyncV1, c.CollectDiagnosticsV1 = true, true
		c.DiskFreeBytes = 5 << 30
		if err := st.RecordCheckin(id, c, now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
			VALUES(?1,'disk|disk.space|','disk','disk.space','',?2,2,?2),
			(?1,'agent|agent.restart-loop|','agent','agent.restart-loop','',?2,2,?2)`, id, stamp); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	s.Routes(mux)
	p := diskWebPrincipal(true, true, "sample-admin")
	p.GrantedCapabilities.Operate = "operate"
	return st, func() {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, operatorauth.WithPrincipal(httptest.NewRequest("GET", "/attention", nil), p))
		if n := strings.Count(w.Body.String(), `data-item="`); w.Code != 200 || n != devices*2 || !strings.Contains(w.Body.String(), "</html>") {
			t.Fatalf("status %d, %d rows", w.Code, n)
		}
	}
}

func TestAttentionHistoryReads(t *testing.T) {
	st, get := attentionHistoryFixture(t, 2, 4)
	histories := map[string]int{}
	diagnostic := 0
	if err := st.TraceSQL(func(q string, args []any, _ time.Duration) {
		switch strings.Join(strings.Fields(q), " ") {
		case "SELECT received_at FROM machine_checkins WHERE machine_id=?":
			histories[args[0].(string)]++
		case "SELECT jobs_enabled,received_at,rowid FROM machine_checkins INDEXED BY ix_checkin_jobs_enabled WHERE machine_id=?":
			diagnostic++
		}
	}); err != nil {
		t.Fatal(err)
	}
	get()
	if histories["sample-host-1"] != 1 || histories["sample-host-2"] != 1 || diagnostic != 0 {
		t.Errorf("check-in history reads %v, latestMachineJobsEnabled %d", histories, diagnostic)
	}
}

func BenchmarkAttentionHistory(b *testing.B) {
	const devices = 22
	st, get := attentionHistoryFixture(b, devices, 1000)
	var statements, bound, history, diagnostic int
	if err := st.TraceSQL(func(q string, args []any, _ time.Duration) {
		statements++
		if slices.Contains(args, any("sample-host-1")) && !slices.Contains(args, any("sample-host-2")) {
			bound++
		}
		if strings.Contains(q, "SELECT received_at FROM machine_checkins WHERE machine_id=?") {
			history++
		}
		if strings.Contains(q, "SELECT jobs_enabled,received_at,rowid FROM machine_checkins") {
			diagnostic++
		}
	}); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		get()
	}
	b.ReportMetric(float64(statements)/float64(b.N), "SQL/page")
	b.ReportMetric(float64(bound)/float64(b.N), "bound/device")
	b.ReportMetric(float64(statements)/float64(b.N*devices), "SQL/device")
	b.ReportMetric(float64(history)/float64(b.N*devices), "history/device")
	b.ReportMetric(float64(diagnostic)/float64(b.N*devices), "diagnostic/device")
}

func TestDeferredAttentionSync(t *testing.T) {
	for _, state := range []string{"queued", "finished"} {
		t.Run(state, func(t *testing.T) {
			s, st := newServer(t)
			const name = "sample-host-1"
			id := syncCapableMachine(t, st, name)
			now := st.Now().UTC().Truncate(time.Second)
			first := now.Add(-3 * time.Minute).Format(time.RFC3339)
			second := now.Add(-time.Minute).Format(time.RFC3339)
			if _, err := st.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
				VALUES(?1,'disk|disk.space|','disk','disk.space','',?2,2,?2),
				(?1,'agent|agent.restart-loop|','agent','agent.restart-loop','',?3,2,?3)`, id, first, second); err != nil {
				t.Fatal(err)
			}
			if _, err := st.DB().Exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision)
				SELECT machine_id,finding_key,'deferred','review','sample-operator',?,?,severity FROM finding_items WHERE code='disk.space'`, first, now.Add(time.Hour).Format(time.RFC3339)); err != nil {
				t.Fatal(err)
			}
			p, err := s.operator.PreviewDeviceSync(operator.DeviceSyncPreviewRequest{MachineID: id, ExecutionTimeoutSeconds: 60})
			if err != nil {
				t.Fatal(err)
			}
			job, err := s.operator.CreateDeviceSync(operator.DeviceSyncRequest{MachineID: id, ExecutionTimeoutSeconds: 60, ConfirmDisplayName: name, PreviewDigest: p.PreviewDigest, IdempotencyKey: "sample-sync", Reason: "review", Actor: operator.Actor{AuthSubject: "sample-operator"}})
			if err != nil {
				t.Fatal(err)
			}
			// The request falls between the quiet and needs-action items' first sightings.
			requested := now.Add(-2 * time.Minute)
			if _, err := st.DB().Exec("UPDATE jobs SET created_at=? WHERE job_id=?", requested.Format(time.RFC3339), job.JobID); err != nil {
				t.Fatal(err)
			}
			if state == "finished" {
				if _, err := st.DB().Exec("UPDATE jobs SET state='succeeded',terminal_at=? WHERE job_id=?", now.Format(time.RFC3339), job.JobID); err != nil {
					t.Fatal(err)
				}
			}
			for _, lang := range []string{"en", "zh-Hant"} {
				body := getInLanguage(t, s, "/attention?machine="+id, lang)
				label, when := "Not started", "Requested "+requested.Format(attentionTime)
				if lang == "zh-Hant" {
					label, when = "尚未開始", "已於 "+requested.Format(attentionTime)+" 要求"
				}
				if state == "finished" {
					label, when = "Succeeded", now.Format(attentionTime)
					if lang == "zh-Hant" {
						label = "成功"
					}
				}
				line := `href="/jobs/` + job.JobID + `">` + label + "</a> · " + when
				for _, section := range []string{"needs", "quiet"} {
					_, part, _ := strings.Cut(body, `id="`+section+`"`)
					table, _, _ := strings.Cut(part, "</table>")
					if !strings.Contains(table, line) {
						t.Errorf("%s %s missing %s sync status", lang, section, state)
					}
					if strings.Contains(table, FindingActionPath(id, operator.MachineActionDeviceSync)) != (state == "finished") {
						t.Errorf("%s %s wrong sync link for %s job", lang, section, state)
					}
				}
			}
		})
	}
}
