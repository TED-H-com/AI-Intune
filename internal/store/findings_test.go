package store

import (
	"fmt"
	"testing"
	"time"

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
				q, err := s.QuietDevices(s.Now(), []MachineRow{{Machine: Machine{MachineID: id}, Findings: live}})
				if err != nil || (want && !q[id].Equal(*r.Until)) || (!want && len(q) != 0) {
					t.Fatalf("quiet=%v want %v err=%v", len(q), want, err)
				}
			}
			switch name {
			case "new":
				check(false, disk, state.Finding{Kind: "workload", Code: "workload.openclaw", Severity: 2})
			case "higher":
				higher := disk
				higher.Severity++
				check(false, higher, disk)
			case "advisory":
				reach.Advisory = true
				check(true, disk, reach)
			default:
				if name == "unreachable" {
					check(false, reach)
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
