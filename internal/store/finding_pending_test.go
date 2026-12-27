package store

import (
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
)

func reopenFindingStore(t *testing.T, s *Store) *Store {
	t.Helper()
	var path string
	if err := s.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func findingWrites(s *Store) uint64 {
	s.gate.stats.mu.Lock()
	defer s.gate.stats.mu.Unlock()
	if h := s.gate.stats.hold["track_findings"]; h != nil {
		_, _, n := h.snapshot()
		return n
	}
	return 0
}

func TestFindingPendingSchema(t *testing.T) {
	s := newTestStore(t)
	findingExec(t, s, "DROP TABLE IF EXISTS finding_pending")
	for range 2 {
		s = reopenFindingStore(t, s)
		findingCount(t, s, 0, "finding_pending")
	}
}

func TestFindingPendingRestart(t *testing.T) {
	s, id, start := findingFixture(t)
	observeAt(t, s, id, start)
	tick := func(min int, free int64) {
		t.Helper()
		diskTick(t, s, id, start.Add(time.Duration(min)*time.Minute), free)
	}
	tick(0, 10)
	tick(2, 10)
	if n := findingWrites(s); n != 1 {
		t.Fatalf("got %d writes for two identical observations", n)
	}
	s = reopenFindingStore(t, s)
	tick(3, 5)
	findingCount(t, s, 0, "finding_items")
	findingCount(t, s, 1, "finding_pending WHERE code='disk.space' AND since=? AND severity=2", fmtTime(start))
	if findingWrites(s) != 0 {
		t.Fatal("unchanged opening timer took writer")
	}
	tick(5, 5)
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND first_seen_at=? AND severity=3", fmtTime(start))
	tick(6, 10)
	s = reopenFindingStore(t, s)
	tick(11, 50)
	findingCount(t, s, 1, "finding_pending WHERE code='disk.space' AND since=? AND severity=0", fmtTime(start.Add(11*time.Minute)))
	findingCount(t, s, 1, "finding_items WHERE severity=3 AND resolved_at IS NULL")
}

func TestFindingPendingLongStop(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		clearing, blind, present bool
	}{
		{"present", false, false, true},
		{"gone", false, false, false},
		{"held-present", false, true, true},
		{"held-gone", false, true, false},
		{"held-clear", true, true, false},
		{"held-return", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, id, at := findingFixture(t)
			observeAt(t, s, id, at)
			diskTick(t, s, id, at, 10)
			if tc.clearing {
				diskTick(t, s, id, at.Add(5*time.Minute), 10)
				at = at.Add(6 * time.Minute)
				diskTick(t, s, id, at, 50)
			}
			s = reopenFindingStore(t, s)
			if tc.blind {
				findingTick(t, s, at.Add(7*time.Minute))
				before := findingWrites(s)
				findingTick(t, s, at.Add(8*time.Minute))
				if findingWrites(s) != before || len(*s.findings.absences.Load()) != 0 {
					t.Fatal("held timer wrote or published absence")
				}
				findingCount(t, s, 1, "finding_pending WHERE code='disk.space' AND since=?", fmtTime(at))
			}
			free := int64(50)
			if tc.present {
				free = 10
			}
			diskTick(t, s, id, at.Add(9*time.Minute), free)
			findingCount(t, s, 0, "finding_pending WHERE code='disk.space'")
			switch {
			case tc.clearing && !tc.present:
				findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND resolution='cleared' AND resolved_at=?", fmtTime(at))
			case tc.clearing:
				findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND resolved_at IS NULL")
			case tc.present:
				findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND first_seen_at=?", fmtTime(at))
			default:
				findingCount(t, s, 0, "finding_items WHERE code='disk.space'")
			}
		})
	}
}

func TestFindingPendingUnconfirmed(t *testing.T) {
	s, id, at := findingFixture(t)
	m := []MachineRow{{Machine: Machine{MachineID: id}, State: state.Degraded,
		Findings: []state.Finding{{Kind: "disk", Code: "disk.space", Severity: 2}}}}
	s.reconcileFindings(m, at)
	s = reopenFindingStore(t, s)
	blind := []MachineRow{{Machine: Machine{MachineID: id}, State: state.IdentityConflict}}
	s.reconcileFindings(blind, at.Add(time.Minute))
	if len(s.findings.pending) != 1 || findingWrites(s) != 0 {
		t.Fatal("unconfirmed timer lost or written")
	}
	s.reconcileFindings(m, at.Add(2*time.Minute))
	s.reconcileFindings(blind, at.Add(3*time.Minute))
	findingCount(t, s, 0, "finding_pending")
}

func TestFindingPendingRollback(t *testing.T) {
	s, id, at := findingFixture(t)
	observeAt(t, s, id, at)
	diskTick(t, s, id, at, 10)
	findingExec(t, s, "CREATE TRIGGER reject_pending BEFORE DELETE ON finding_pending BEGIN SELECT RAISE(ABORT,'constraint'); END")
	diskTick(t, s, id, at.Add(5*time.Minute), 10)
	if s.findings.failures.Load() != 1 || len(s.findings.pending) != 1 {
		t.Fatal("failed write changed mirror or was not counted")
	}
	for k, p := range s.findings.pending {
		findingCount(t, s, 1, "finding_pending WHERE machine_id=? AND finding_key=? AND severity=? AND since=?", k.machine, k.key, p.severity, fmtTime(p.since))
	}
	findingCount(t, s, 0, "finding_items")
	findingExec(t, s, "DROP TRIGGER reject_pending")
	diskTick(t, s, id, at.Add(6*time.Minute), 10)
	findingCount(t, s, 1, "finding_items WHERE first_seen_at=?", fmtTime(at))
	findingCount(t, s, 0, "finding_pending")
	if len(s.findings.pending) != 0 {
		t.Fatal("retry left a pending timer")
	}
}

func TestFindingRetirementBeforeTrackerWrite(t *testing.T) {
	s, id, at := findingFixture(t)
	m := []MachineRow{{Machine: Machine{MachineID: id}, State: state.Degraded,
		Findings: []state.Finding{{Kind: "disk", Code: "disk.space", Severity: 2}}}}
	s.reconcileFindings(m, at)
	// The fleet read sees a second finding just as the first becomes due.
	m[0].Findings = append(m[0].Findings, state.Finding{Kind: "workload", Code: "workload.artifact", Severity: 2})
	if err := s.RetireMachine(id, at.Add(findingDelay)); err != nil {
		t.Fatal(err)
	}
	s.reconcileFindings(m, at.Add(findingDelay))
	if len(s.findings.pending) != 0 || s.findings.failures.Load() != 0 {
		t.Errorf("stale fleet produced %d timers and %d failures", len(s.findings.pending), s.findings.failures.Load())
	}
	findingCount(t, s, 0, "finding_items")
	findingCount(t, s, 0, "finding_pending")
	if err := s.UnretireMachine(id, at.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	s.reconcileFindings(m, at.Add(10*time.Minute))
	findingCount(t, s, 0, "finding_items")
	findingCount(t, s, 2, "finding_pending WHERE since=?", fmtTime(at.Add(10*time.Minute)))
	if err := s.RetireMachine(id, at.Add(11*time.Minute)); err != nil {
		t.Fatal(err)
	}
	findingTick(t, s, at.Add(12*time.Minute))
	findingCount(t, s, 0, "finding_pending")
}

func TestFindingPendingPrecision(t *testing.T) {
	s, id, start := findingFixture(t)
	observeAt(t, s, id, start)
	at := start.Add(750 * time.Millisecond)
	diskTick(t, s, id, at, 10)
	_, c, err := s.AttentionItems(at, "")
	if err != nil {
		t.Fatal(err)
	}
	checkConfirming(t, c, 1, start)
	diskTick(t, s, id, at.Add(findingDelay), 10)
	diskTick(t, s, id, at.Add(6*time.Minute), 50)
	items, _, err := s.AttentionItems(s.Now(), "")
	if err != nil || len(items) != 1 || items[0].AbsentSince == nil || !items[0].AbsentSince.Equal(start.Add(6*time.Minute)) {
		t.Fatalf("absence and ledger precision differ: %+v %v", items, err)
	}
}

func TestFindingPendingSeverityRestart(t *testing.T) {
	s, id, start := findingFixture(t)
	tick := func(min, severity int) {
		t.Helper()
		s.reconcileFindings([]MachineRow{{Machine: Machine{MachineID: id}, State: state.Degraded,
			Findings: []state.Finding{{Kind: "disk", Code: "disk.space", Severity: severity}}}},
			start.Add(time.Duration(min)*time.Minute))
	}
	tick(0, 2)
	tick(5, 2)
	tick(6, 3)
	s = reopenFindingStore(t, s)
	tick(11, 4)
	findingCount(t, s, 1, "finding_items WHERE severity=2 AND resolved_at IS NULL")
	findingCount(t, s, 1, "finding_pending WHERE severity=4 AND since=?", fmtTime(start.Add(11*time.Minute)))
	s = reopenFindingStore(t, s)
	tick(16, 4)
	findingCount(t, s, 1, "finding_items WHERE severity=4 AND changed_at=?", fmtTime(start.Add(16*time.Minute)))
	findingCount(t, s, 0, "finding_pending")
}

// A Hub stop keeps a device reachable past its last check-in. Its saved timers
// wait for its next check-in; reachability follows the Hub on the first pass.
func TestFindingPendingWaitsForCheckinAfterStop(t *testing.T) {
	s, id, at := findingFixture(t)
	after := func(seconds int) time.Time { return at.Add(time.Duration(seconds) * time.Second) }
	restart := func(downFrom, listening time.Time) {
		t.Helper()
		s = reopenFindingStore(t, s)
		if err := s.RecordHubStart(listening, downFrom); err != nil {
			t.Fatal(err)
		}
		findingTick(t, s, listening)
	}
	observeAt(t, s, id, at)
	diskTick(t, s, id, at, 50)
	findingTick(t, s, after(240))
	findingTick(t, s, after(540))
	findingCount(t, s, 1, "finding_items WHERE code='reachability.unreachable' AND resolved_at IS NULL")
	diskTick(t, s, id, after(600), 10)
	restart(after(630), after(1020))
	findingCount(t, s, 1, "finding_items WHERE code='reachability.unreachable' AND resolution='cleared' AND resolved_at=?", fmtTime(after(600)))
	findingCount(t, s, 0, "finding_items WHERE code='disk.space'")
	findingCount(t, s, 1, "finding_pending WHERE code='disk.space' AND since=? AND severity=2", fmtTime(after(600)))
	_, c, err := s.AttentionItems(after(1020), "")
	if err != nil {
		t.Fatal(err)
	}
	checkConfirming(t, c, 0, time.Time{})
	diskTick(t, s, id, after(1050), 10)
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND first_seen_at=? AND resolved_at IS NULL", fmtTime(after(600)))

	observeAt(t, s, id, after(1080))
	diskTick(t, s, id, after(1080), 50)
	restart(after(1110), after(1500))
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND resolved_at IS NULL")
	findingCount(t, s, 1, "finding_pending WHERE code='disk.space' AND since=? AND severity=0", fmtTime(after(1080)))
	diskTick(t, s, id, after(1530), 50)
	findingCount(t, s, 1, "finding_items WHERE code='disk.space' AND resolution='cleared' AND resolved_at=?", fmtTime(after(1080)))
}
