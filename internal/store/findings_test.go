package store

import (
	"fmt"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/expect"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

func findingFixture(t *testing.T) (*Store, string, time.Time) {
	t.Helper()
	s := newTestStore(t)
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	id := mustEnroll(t, s, "sample-host-1", at.Add(-time.Hour))
	s.nowFn = func() time.Time { return at }
	return s, id, at
}

func findingExec(t *testing.T, s *Store, q string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func findingCount(t *testing.T, s *Store, want int, tableWhere string, args ...any) {
	t.Helper()
	n := countRows(t, s, "SELECT count(*) FROM "+tableWhere, args...)
	if n != want {
		t.Fatalf("%s: got %d, want %d", tableWhere, n, want)
	}
}

func findingTick(t *testing.T, s *Store, at time.Time) {
	t.Helper()
	s.nowFn = func() time.Time { return at }
	if err := s.ReconcileFleet(at); err != nil {
		t.Fatal(err)
	}
}

func diskTick(t *testing.T, s *Store, id string, at time.Time, free int64) {
	t.Helper()
	c := healthyCheckin(at)
	c.DiskFreeBytes = free << 30
	if err := s.RecordCheckin(id, c, at); err != nil {
		t.Fatal(err)
	}
	findingTick(t, s, at)
}

func seedFindingDecision(t *testing.T, s *Store, code string, at time.Time) {
	t.Helper()
	findingExec(t, s, `INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision)
 SELECT machine_id,finding_key,'deferred','review','operator',?,?,severity FROM finding_items WHERE code=? AND resolved_at IS NULL`, fmtTime(at), fmtTime(at.Add(24*time.Hour)), code)
}

func TestFindingDamping(t *testing.T) {
	s, id, start := findingFixture(t)
	observeAt(t, s, id, start)
	at := func(min int) time.Time { return start.Add(time.Duration(min) * time.Minute) }
	tick := func(min int, free int64) { t.Helper(); diskTick(t, s, id, at(min), free) }
	tick(0, 10)
	findingCount(t, s, 0, "finding_items")
	tick(4, 50)
	tick(5, 10)
	tick(9, 10)
	findingCount(t, s, 0, "finding_items")
	tick(10, 10)
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND severity=2 AND first_seen_at=?", fmtTime(at(5)))
	seedFindingDecision(t, s, "disk.space", at(10))
	tick(11, 5)
	tick(15, 10)
	tick(16, 5)
	tick(20, 5)
	findingCount(t, s, 1, "finding_items WHERE severity=2 AND resolved_at IS NULL")
	findingCount(t, s, 1, "finding_decisions WHERE ended_at IS NULL")
	tick(21, 5)
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND severity=3 AND changed_at=?", fmtTime(at(21)))
	findingCount(t, s, 1, "finding_decisions WHERE end_reason='worsened' AND ended_at=?", fmtTime(at(21)))
	tick(22, 50)
	tick(26, 5)
	tick(27, 50)
	tick(31, 50)
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND resolved_at IS NULL")
	tick(32, 50)
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND resolution='cleared' AND resolved_at=?", fmtTime(at(27)))
}

func TestFindingBlindAndRetired(t *testing.T) {
	s, id, at := findingFixture(t)
	observeAt(t, s, id, at)
	diskTick(t, s, id, at, 10)
	diskTick(t, s, id, at.Add(5*time.Minute), 10)
	seedFindingDecision(t, s, "disk.space", at.Add(5*time.Minute))
	diskTick(t, s, id, at.Add(6*time.Minute), 50)
	findingTick(t, s, at.Add(10*time.Minute))
	findingTick(t, s, at.Add(15*time.Minute))
	findingCount(t, s, 1, "finding_items WHERE code='reachability.unreachable' AND resolved_at IS NULL")
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND resolved_at IS NULL AND severity=2")
	findingCount(t, s, 1, "finding_decisions WHERE ended_at IS NULL")
	diskTick(t, s, id, at.Add(16*time.Minute), 50)
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND resolved_at IS NULL")
	if err := s.RetireMachine(id, at.Add(17*time.Minute)); err != nil {
		t.Fatal(err)
	}
	findingCount(t, s, 2, "finding_items WHERE resolution='retired' AND resolved_at=? AND changed_at=resolved_at", fmtTime(at.Add(17*time.Minute)))
	findingCount(t, s, 1, "finding_decisions WHERE end_reason='retired' AND ended_at=?", fmtTime(at.Add(17*time.Minute)))
	findingTick(t, s, at.Add(18*time.Minute))
	findingCount(t, s, 2, "finding_items WHERE resolution='retired' AND resolved_at IS NOT NULL")
	findingCount(t, s, 1, "finding_decisions WHERE end_reason='retired' AND ended_at IS NOT NULL")
}

func TestFindingStartupAndIdle(t *testing.T) {
	s, id, at := findingFixture(t)
	for _, machine := range []string{id, mustEnroll(t, s, "sample-host-2", at.Add(-time.Hour))} {
		checkinAt(t, s, machine, at.Add(-time.Hour))
	}
	findingTick(t, s, at)
	findingTick(t, s, at.Add(4*time.Minute))
	findingCount(t, s, 0, "finding_items")
	findingTick(t, s, at.Add(5*time.Minute))
	findingCount(t, s, 2, "finding_items WHERE code='reachability.unreachable'")
	writes := func() uint64 {
		s.gate.stats.mu.Lock()
		defer s.gate.stats.mu.Unlock()
		h := s.gate.stats.hold["track_findings"]
		if h == nil {
			t.Fatal("missing tracker transaction")
		}
		_, _, n := h.snapshot()
		return n
	}
	before := writes()
	findingTick(t, s, at.Add(6*time.Minute))
	if writes() != before {
		t.Fatal("idle tracker took writer")
	}
}

func TestFindingTrackerFailurePreservesHistory(t *testing.T) {
	s, id, at := findingFixture(t)
	findingTick(t, s, at)
	findingExec(t, s, `CREATE TRIGGER reject_finding BEFORE INSERT ON finding_items BEGIN SELECT RAISE(ABORT,'constraint'); END`)
	// A second device changes verdict in the same reconcile that attempts the insert.
	other := mustEnroll(t, s, "sample-host-2", at)
	checkinAt(t, s, other, at.Add(5*time.Minute))
	findingTick(t, s, at.Add(5*time.Minute))
	findingCount(t, s, 1, "machine_state_history WHERE machine_id=? AND state='Degraded'", other)
	findingCount(t, s, 0, "finding_items")
	if s.findings.failures.Load() != 1 {
		t.Fatal("tracker failure was not counted")
	}
	findingExec(t, s, "DROP TRIGGER reject_finding")
	findingTick(t, s, at.Add(6*time.Minute))
	findingCount(t, s, 1, "finding_items WHERE machine_id=? AND first_seen_at=?", id, fmtTime(at))
	findingCount(t, s, 0, "finding_items WHERE machine_id=?", other)
}

func TestFindingRetention(t *testing.T) {
	s, id, at := findingFixture(t)
	for i, days := range []int{91, 90, 1, 0} {
		var stamp any
		if days > 0 {
			stamp = fmtTime(at.AddDate(0, 0, -days))
		}
		key := fmt.Sprintf("disk|disk.space|%d", i)
		findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at,resolved_at) VALUES(?,?,'disk','disk.space','',?,2,?,?)`, id, key, fmtTime(at), fmtTime(at), stamp)
		findingExec(t, s, `INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision,ended_at) VALUES(?,?,'deferred','review','operator',?,?,2,?)`, id, key, fmtTime(at), fmtTime(at), stamp)
	}
	findingExec(t, s, "UPDATE finding_items SET first_seen_at=? WHERE resolved_at IS NULL", fmtTime(at.AddDate(0, 0, -200)))
	if _, err := s.Prune(at, DefaultRetention(), false); err != nil {
		t.Fatal(err)
	}
	findingCount(t, s, 1, "finding_items WHERE resolved_at IS NULL AND first_seen_at=?", fmtTime(at.AddDate(0, 0, -200)))
	for _, table := range []string{"finding_items", "finding_decisions"} {
		findingCount(t, s, 3, table)
		findingCount(t, s, 0, table+" WHERE finding_key='disk|disk.space|0'")
		findingCount(t, s, 1, "retention_log WHERE table_name=? AND rows_deleted=1 AND older_than=?", table, fmtTime(at.AddDate(0, 0, -90)))
	}
}

func TestFindingDuplicateAndAdvisory(t *testing.T) {
	s, id, at := findingFixture(t)
	f := state.Facts{Now: at, EverCheckedIn: true, LastCheckinReceived: at, HasObservation: true, LastObservation: at,
		Artifacts: []state.ArtifactFact{{Unit: "worker", Artifact: "report", Checked: true}, {Unit: "worker", Artifact: "report", Checked: true, Err: "unreadable"}}}
	j := state.Derive(f)
	machines := []MachineRow{{Machine: Machine{MachineID: id}, State: j.State, Findings: j.Findings}}
	s.reconcileFindings(machines, at)
	s.reconcileFindings(machines, at.Add(5*time.Minute))
	findingCount(t, s, 1, "finding_items")
	findingCount(t, s, 1, "finding_items WHERE severity=3 AND finding_key=?", "workload|workload.artifact|worker\x1freport")
}

func TestFindingBlindSwitch(t *testing.T) {
	s, id, at := findingFixture(t)
	for i, code := range []string{"reachability.unreachable", "disk.space"} {
		kind := []string{"reachability", "disk"}[i]
		findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) VALUES(?,?,?,?,'',?,2,?)`, id, kind+"|"+code+"|", kind, code, fmtTime(at), fmtTime(at))
	}
	j := state.Derive(state.Facts{Conflict: true})
	m := []MachineRow{{Machine: Machine{MachineID: id}, State: j.State, Findings: j.Findings}}
	s.reconcileFindings(m, at)
	s.reconcileFindings(m, at.Add(5*time.Minute))
	findingCount(t, s, 1, "finding_items WHERE code='reachability.unreachable' AND resolution='cleared'")
	findingCount(t, s, 2, "finding_items WHERE code IN ('disk.space','identity.conflict') AND resolved_at IS NULL")
}

func TestFindingQuietLive(t *testing.T) {
	for _, name := range []string{"new", "higher", "unreachable", "covered", "advisory", "absent"} {
		t.Run(name, func(t *testing.T) {
			s, id, r := decisionFixture(t)
			disk := state.Finding{Kind: "disk", Code: "disk.space", Severity: 2}
			reach := state.Finding{Kind: "reachability", Code: "reachability.unreachable", Severity: 3}
			findingExec(t, s, "UPDATE finding_items SET kind=?,code=?,finding_key=?,severity=2", disk.Kind, disk.Code, disk.Key())
			decideFinding(t, s, r, "disk")
			check := func(want bool, live ...state.Finding) {
				t.Helper()
				q, _, _, err := s.QuietDevices(s.Now(), []MachineRow{{Machine: Machine{MachineID: id}, Findings: live}})
				if err != nil || (want && !q[id].Equal(*r.Until)) || (!want && len(q) != 0) {
					t.Fatalf("quiet=%v want %v err=%v", len(q), want, err)
				}
			}
			switch name {
			case "new":
				check(true, disk, state.Finding{Kind: "workload", Code: "workload.openclaw", Severity: 2})
			case "higher":
				higher := disk
				higher.Severity++
				check(false, higher, disk)
			case "advisory":
				reach.Advisory = true
				check(true, disk, reach)
			default:
				if name == "unreachable" {
					check(true, reach)
				}
				findingExec(t, s, "INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) SELECT machine_id,?,?,?,'',first_seen_at,3,changed_at FROM finding_items", reach.Key(), reach.Kind, reach.Code)
				if name == "absent" {
					check(false, disk)
					return
				}
				short := s.Now().Add(time.Hour)
				r.Until = &short
				r.ItemIDs = []int64{2}
				decideFinding(t, s, r, "reach")
				if name == "covered" {
					check(true, disk, reach)
				} else {
					check(true, reach)
				}
			}
		})
	}
}

func TestFindingQuietWhileConfirming(t *testing.T) {
	s, id, r := decisionFixture(t)
	decideFinding(t, s, r, "never-reported")
	// The first check-in starts clearing the acknowledged item and confirming low disk.
	at := s.Now().Add(time.Minute)
	observeAt(t, s, id, at)
	diskTick(t, s, id, at, 10)
	ov, err := s.Overview(at)
	if err != nil {
		t.Fatal(err)
	}
	counts, byMachine, _, err := s.DashboardFindingCounts(at, ov.Machines)
	if err != nil || counts.NeedsAction != 0 || len(byMachine) != 0 {
		t.Fatal(counts, byMachine, err)
	}
	checkConfirming(t, counts, 1, at)
	quiet, decided, absent, err := s.QuietDevices(at, ov.Machines)
	want := map[string]bool{"reachability|reachability.never-reported|": true}
	if err != nil || !quiet[id].Equal(*r.Until) || len(absent[id]) != 0 || !maps.Equal(decided[id], want) {
		t.Errorf("quiet=%v decided=%v absent=%v: %v", quiet, decided, absent, err)
	}
}

func TestFindingLiveDecisions(t *testing.T) {
	s, id, r := decisionFixture(t)
	disk := state.Finding{Kind: "disk", Code: "disk.space", Severity: 2}
	findingExec(t, s, "UPDATE finding_items SET kind=?,code=?,finding_key=?,severity=2", disk.Kind, disk.Code, disk.Key())
	decideFinding(t, s, r, "disk")
	check := func(at time.Time, wantQuiet, wantCovered bool, live ...state.Finding) {
		t.Helper()
		quiet, decided, _, err := s.QuietDevices(at, []MachineRow{{Machine: Machine{MachineID: id}, Findings: live}})
		_, isQuiet := quiet[id]
		covered, exists := decided[id][disk.Key()]
		if err != nil || isQuiet != wantQuiet || exists != wantCovered || covered != wantCovered {
			t.Errorf("quiet=%v decided=%v want quiet %t covered %t: %v", quiet, decided, wantQuiet, wantCovered, err)
		}
	}
	check(s.Now(), true, true, disk)
	// An absent finding still counts toward the decision total while its item is open.
	check(s.Now(), true, true)
	check(*r.Until, false, false, disk)
	higher := disk
	higher.Severity++
	check(s.Now(), false, false, higher)
	findingExec(t, s, "UPDATE finding_items SET resolved_at=?,resolution='cleared'", fmtTime(s.Now()))
	check(s.Now(), false, false)
	// An active decision still covers a recurrence before a new item opens.
	check(s.Now(), false, true, disk)
	check(s.Now(), false, false, higher)
	check(*r.Until, false, false, disk)
	findingCount(t, s, 1, "finding_decisions WHERE ended_at IS NULL")
}

func TestFindingDisclosure(t *testing.T) {
	s, id, r := decisionFixture(t)
	decideFinding(t, s, r, "one")
	rows, err := s.MachineDataHoldings(id)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, v := range rows {
		if v.Table == "finding_items" || v.Table == "finding_decisions" {
			seen++
			if v.Dated != 1 {
				t.Errorf("%s dated %d", v.Table, v.Dated)
			}
		}
	}
	if seen != 2 {
		t.Fatal(seen)
	}
}

func TestFindingExpiredApply(t *testing.T) {
	s, _, r := decisionFixture(t)
	decideFinding(t, s, r, "one")
	now := r.Until.Add(time.Hour)
	s.nowFn = func() time.Time { return now }
	next := now.Add(time.Hour)
	old := *r.Until
	r.Until = &next
	decideFinding(t, s, r, "two")
	findingCount(t, s, 1, "finding_decisions WHERE end_reason='expired' AND ended_at=?", fmtTime(old))
}

func TestFindingResolvedHistory(t *testing.T) {
	for _, prior := range []bool{false, true} {
		s, _, r := decisionFixture(t)
		if prior {
			decideFinding(t, s, r, "old")
		}
		now := s.Now()
		findingExec(t, s, "UPDATE finding_items SET resolved_at=?,resolution='cleared'", fmtTime(now))
		now = now.Add(time.Minute)
		s.nowFn = func() time.Time { return now }
		findingExec(t, s, "INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) SELECT machine_id,finding_key,kind,code,subject,?,severity,? FROM finding_items", fmtTime(now), fmtTime(now))
		r.ItemIDs = []int64{2}
		decideFinding(t, s, r, "new")
		// A decision made before this item began belongs to the earlier item.
		open, _, _, err := s.ListFindings(now, FindingFilter{Limit: 10})
		if err != nil || len(open) != 2 || open[0].ItemID != 2 {
			t.Fatalf("open items: %+v %v", open, err)
		}
		if open[0].Decision == nil || open[0].LastDecision != nil {
			t.Errorf("open item history prior=%v active=%v last=%+v", prior, open[0].Decision != nil, open[0].LastDecision)
		}
		for _, key := range []string{"second", "third"} {
			items, _, _, err := s.ListFindings(now, FindingFilter{Limit: 10, Status: "resolved"})
			if err != nil || len(items) != 1 {
				t.Fatal(err)
			}
			d := items[0].LastDecision
			if items[0].Decision != nil || prior != (d != nil) || d != nil && d.DecisionID != 1 {
				t.Errorf("wrong resolved history prior=%v active=%v", prior, items[0].Decision != nil)
			}
			decideFinding(t, s, r, key)
		}
	}
}

func TestFindingRetiredLateInsert(t *testing.T) {
	s, id, at := findingFixture(t)
	if err := s.RetireMachine(id, at); err != nil {
		t.Fatal(err)
	}
	findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) VALUES(?,'reachability|reachability.never-reported|','reachability','reachability.never-reported','',?,3,?)`, id, fmtTime(at), fmtTime(at))
	items, c, _, err := s.ListFindings(at, FindingFilter{Machine: id})
	if err != nil || len(items) != 0 || c != (FindingPageCounts{}) {
		t.Fatalf("retired item visible: %d counts %+v err %v", len(items), c, err)
	}
	if rows, counts, err := s.AttentionItems(at, ""); err != nil || len(rows) > 0 || counts != (FindingCounts{}) {
		t.Fatalf("attention: %+v %v", counts, err)
	}
	if n, _, err := s.OpenFindingSummary(at, ""); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	pass := at.Add(time.Minute)
	findingTick(t, s, pass)
	findingCount(t, s, 1, "finding_items WHERE resolution='retired' AND resolved_at=? AND changed_at=resolved_at", fmtTime(pass))
	if err := s.UnretireMachine(id, pass); err != nil {
		t.Fatal(err)
	}
	findingTick(t, s, pass)
	findingCount(t, s, 0, "finding_items WHERE resolved_at IS NULL")
	findingTick(t, s, pass.Add(findingDelay))
	findingCount(t, s, 1, "finding_items WHERE resolved_at IS NULL AND item_id<>1 AND first_seen_at=?", fmtTime(pass))
	findingCount(t, s, 1, "finding_items WHERE resolution='retired' AND item_id=1")
}

func TestFindingEvidenceClock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	start := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	at := func(min int) time.Time { return start.Add(time.Duration(min) * time.Minute) }
	const name = "sample-host-1"
	rule := model.Expectation{Machine: name, Unit: "sample.service", Artifact: "/var/lib/sample/out", MaxAgeSeconds: 3600, Why: "Check output"}
	open := func() *Store {
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		st.SetExpectations(&expect.Set{Configured: true, Rules: []model.Expectation{rule}})
		if err := st.PublishExpectationsPolicy(at(-60)); err != nil {
			t.Fatal(err)
		}
		return st
	}
	s := open()
	id := mustEnroll(t, s, name, at(-30))
	observe := func(min int, exists bool) {
		t.Helper()
		when := at(min)
		checkinAt(t, s, id, when)
		b := healthyBatch(when)
		policy, err := s.CurrentWorkloadPolicyToken(name)
		if err != nil {
			t.Fatal(err)
		}
		b.WorkloadPolicyToken = policy
		b.Artifacts = []model.ArtifactCheck{{Unit: rule.Unit, Artifact: rule.Artifact, Exists: exists, ModTime: &when}}
		if err := s.RecordObservation(id, b, when); err != nil {
			t.Fatal(err)
		}
	}
	const code = "workload.artifact"
	read := func(min int, want, status string, since int) {
		t.Helper()
		items, c, _, err := s.ListFindings(at(min), FindingFilter{Code: code})
		if err != nil || len(items) != 1 {
			t.Fatalf("items %d, err %v", len(items), err)
		}
		item := items[0]
		var counts FindingCounts
		counts.count(status)
		if item.Status != status || item.EvidenceState != want || c.FindingCounts != counts {
			t.Errorf("minute %d: %q %s counts %+v, want %q %s", min, item.EvidenceState, item.Status, c, want, status)
		}
		if since == 0 {
			if item.AbsentSince != nil || item.ClearsAfter != nil {
				t.Error("unexpected absence clock", min)
			}
		} else if item.AbsentSince == nil || !item.AbsentSince.Equal(at(since)) || item.ClearsAfter == nil || !item.ClearsAfter.Equal(at(since+5)) {
			t.Errorf("minute %d: absent %v clears %v, want %v and %v", min, item.AbsentSince, item.ClearsAfter, at(since), at(since+5))
		}
		if status == "resolved" && (item.ResolvedAt == nil || !item.ResolvedAt.Equal(at(7)) || !item.ChangedAt.Equal(at(12))) {
			t.Errorf("resolved %v changed %v", item.ResolvedAt, item.ChangedAt)
		}
	}
	for _, m := range []int{0, 5} {
		observe(m, false)
		findingTick(t, s, at(m))
	}
	read(5, "current", "needs-action", 0)
	observe(6, true)
	read(6, "clearing", "needs-action", 0)
	seedFindingDecision(t, s, code, at(6))
	findingTick(t, s, at(7))
	read(8, "clearing", "quiet", 7)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	read(8, "clearing", "quiet", 0)
	observe(9, true)
	findingTick(t, s, at(9))
	read(10, "clearing", "quiet", 7)
	observe(12, true)
	findingTick(t, s, at(12))
	read(12, "", "resolved", 0)
}

func TestFindingEvidenceBlind(t *testing.T) {
	s, id, at := findingFixture(t)
	step := func(min int) time.Time { return at.Add(time.Duration(min) * time.Minute) }
	findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) VALUES(?,'workload|workload.artifact|out','workload','workload.artifact','out',?,2,?)`, id, fmtTime(at), fmtTime(at))
	check := func(min int, code, want string) {
		t.Helper()
		rows, _, _, err := s.ListFindings(step(min), FindingFilter{Code: code})
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: %d items, %v", code, len(rows), err)
		}
		if row := rows[0]; row.EvidenceState != want || want != "clearing" && (row.AbsentSince != nil || row.ClearsAfter != nil) {
			t.Errorf("%s at %d: got %q want %q", code, min, row.EvidenceState, want)
		}
	}
	const work = "workload.artifact"
	check(0, work, "not-reporting")
	checkinAt(t, s, id, at)
	observeAt(t, s, id, at)
	findingTick(t, s, at)
	check(1, work, "clearing")
	findingTick(t, s, step(5))
	findingTick(t, s, step(10))
	check(10, work, "not-reporting")
	check(10, "reachability.unreachable", "current")
	checkinAt(t, s, id, step(11))
	check(11, "reachability.unreachable", "clearing")
	recordIdentityLatchObservation(t, s, id, identityLatchB, step(11))
	findingTick(t, s, step(11))
	check(11, work, "not-evaluated")
	checkinAt(t, s, id, step(16))
	findingTick(t, s, step(16))
	check(16, "identity.conflict", "current")
	if _, err := s.ApplyOperatorMachineIdentity(identityRequest(t, s, id, identityLatchB)); err != nil {
		t.Fatal(err)
	}
	check(16, "identity.conflict", "clearing")
	check(16, work, "clearing")
}

func TestFindingReadWithoutTrackerLock(t *testing.T) {
	s, _, _ := decisionFixture(t)
	s.findings.mu.Lock()
	defer s.findings.mu.Unlock()
	done := make(chan error, 1)
	go func() { _, _, err := s.AttentionItems(s.Now(), ""); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("attention waited for the tracker")
	}
}

func TestFindingUndecidedAbsence(t *testing.T) {
	for _, tc := range []struct {
		device   state.State
		evidence string
	}{
		{state.Degraded, "clearing"}, {state.Unreachable, "not-reporting"}, {state.IdentityConflict, "not-evaluated"}, {state.Online, ""},
	} {
		t.Run(string(tc.device), func(t *testing.T) {
			s, id, r := decisionFixture(t)
			present := state.Finding{Kind: "reachability", Code: "reachability.never-reported", Severity: 3}
			decideFinding(t, s, r, "first")
			if tc.evidence != "" {
				findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,'credential|credential.health|sample-cli','credential','credential.health','sample-cli',?,2,?)`, id, fmtTime(s.Now()), fmtTime(s.Now()))
			}
			quiet, decided, absent, err := s.QuietDevices(s.Now(), []MachineRow{{Machine: Machine{MachineID: id}, State: tc.device, Findings: []state.Finding{present}}})
			if err != nil || !decided[id][present.Key()] || (len(quiet) == 1) != (tc.evidence == "") {
				t.Errorf("quiet %v decided %v: %v", quiet, decided, err)
			}
			if tc.evidence == "" {
				if len(absent) != 0 {
					t.Errorf("unexpected open items %v", absent)
				}
				return
			}
			want := AbsentFinding{Code: "credential.health", Subject: "sample-cli", Severity: 2, EvidenceState: tc.evidence}
			if len(absent[id]) != 1 || absent[id][0] != want {
				t.Errorf("got %v, want %+v", absent[id], want)
			}
		})
	}
}
