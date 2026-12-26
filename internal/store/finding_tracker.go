package store

import (
	"context"
	"database/sql"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
)

const findingDelay = 5 * time.Minute

type findingIdentity struct{ machine, key string }
type findingPending struct {
	since    time.Time
	severity int // zero means absent
}
type findingTracker struct {
	mu       sync.Mutex
	pending  map[findingIdentity]findingPending
	failures atomic.Uint64
	// Published only after a successful pass. Readers never wait for the writer.
	absences atomic.Pointer[map[int64]time.Time]
}

type trackedFinding struct {
	id       int64
	severity int
	code     string
	retired  bool
}

type findingChange struct {
	findingIdentity
	id         int64
	finding    state.Finding
	first      time.Time
	resolution string
}

// Collect the strongest evidence once, for both tracking and live sentences.
func currentFindings(machines []MachineRow) map[findingIdentity]state.Finding {
	out := make(map[findingIdentity]state.Finding)
	for _, m := range machines {
		for _, f := range m.Findings {
			if f.Advisory {
				continue
			}
			k := findingIdentity{m.MachineID, f.Key()}
			if prev, ok := out[k]; !ok || f.Severity > prev.Severity {
				out[k] = f
			}
		}
	}
	return out
}

func (s *Store) reconcileFindings(machines []MachineRow, now time.Time) {
	s.findings.mu.Lock()
	defer s.findings.mu.Unlock()
	if err := s.trackFindings(machines, now); err != nil {
		s.findings.failures.Add(1)
		log.Printf("store: finding tracker failed: %v", err)
	}
}

func (s *Store) trackFindings(machines []MachineRow, now time.Time) error {
	tx, err := s.rdb.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	open, err := readOpenFindings(tx)
	if err != nil {
		return err
	}
	ends, err := readDecisionEnds(tx, open, now)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	states := map[string]state.State{}
	for _, m := range machines {
		states[m.MachineID] = m.State
	}
	next := make(map[findingIdentity]findingPending)
	absences := make(map[int64]time.Time)
	var changes []findingChange
	live := currentFindings(machines)
	// Pending entries survive only another matching observation. Opening depends
	// on continuous presence, even when the severity fluctuates.
	for k, item := range open {
		f, present := live[k]
		delete(live, k)
		switch {
		case item.retired:
			changes = append(changes, findingChange{findingIdentity: k, id: item.id, resolution: "retired", first: now})
		case !present && absentEvidence(item.code, states[k.machine]) != "clearing":
			continue
		case present && f.Severity == item.severity:
			continue
		default:
			p, ok := s.findings.pending[k]
			if !ok || p.severity != f.Severity {
				p = findingPending{now, f.Severity}
			}
			if now.Sub(p.since) < findingDelay {
				if !present {
					absences[item.id] = p.since
				}
				next[k] = p
				continue
			}
			change := findingChange{findingIdentity: k, id: item.id, finding: f, first: p.since}
			if !present {
				change.resolution = "cleared"
			}
			changes = append(changes, change)
		}
	}
	for k, f := range live {
		p, ok := s.findings.pending[k]
		if !ok || p.severity == 0 {
			p = findingPending{now, f.Severity}
		}
		if now.Sub(p.since) < findingDelay {
			next[k] = p
			continue
		}
		changes = append(changes, findingChange{findingIdentity: k, finding: f, first: p.since})
	}
	if len(changes) > 0 || len(ends) > 0 {
		if err := s.writeFindingChanges(changes, ends, now); err != nil {
			return err
		}
	}
	s.findings.pending = next
	s.findings.absences.Store(&absences)
	return nil
}

// State findings can clear even while the device cannot supply other evidence.
func absentEvidence(code string, device state.State) string {
	switch code {
	case "identity.conflict", "reachability.never-reported", "reachability.unreachable":
		return "clearing"
	}
	switch device {
	case state.Unreachable, state.NeverReported:
		return "not-reporting"
	case state.IdentityConflict:
		return "not-evaluated"
	case "":
		return ""
	default:
		return "clearing"
	}
}

// Retirement also ends decisions that survived an earlier clearance.
func retireFindings(tx *writeTx, machineID string, now time.Time) error {
	stamp := fmtTime(now)
	if _, err := tx.Exec(`UPDATE finding_items SET resolved_at=?,resolution='retired',changed_at=?
 WHERE machine_id=? AND resolved_at IS NULL`, stamp, stamp, machineID); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE finding_decisions SET ended_at=MIN(until,?),
 end_reason=CASE WHEN until<=? THEN 'expired' ELSE 'retired' END
 WHERE machine_id=? AND ended_at IS NULL`, stamp, stamp, machineID)
	return err
}

func readOpenFindings(tx *sql.Tx) (map[findingIdentity]trackedFinding, error) {
	rows, err := tx.Query(`SELECT i.machine_id,i.finding_key,i.item_id,i.severity,i.code,m.retired_at IS NOT NULL
 FROM finding_items i JOIN machine_registry m USING(machine_id) WHERE i.resolved_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[findingIdentity]trackedFinding)
	for rows.Next() {
		var k findingIdentity
		var item trackedFinding
		if err := rows.Scan(&k.machine, &k.key, &item.id, &item.severity, &item.code, &item.retired); err != nil {
			return nil, err
		}
		out[k] = item
	}
	return out, rows.Err()
}

func decisionEnd(now, until time.Time, severity, atDecision int, retired bool) string {
	switch {
	case retired:
		return "retired"
	case !until.After(now):
		return "expired"
	case severity > atDecision:
		return "worsened"
	default:
		return ""
	}
}

func readDecisionEnds(tx *sql.Tx, open map[findingIdentity]trackedFinding, now time.Time) (map[int64]string, error) {
	rows, err := tx.Query(`SELECT d.machine_id,d.finding_key,d.decision_id,d.until,d.severity_at_decision,m.retired_at IS NOT NULL
 FROM finding_decisions d JOIN machine_registry m USING(machine_id) WHERE d.ended_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ends := make(map[int64]string)
	for rows.Next() {
		var k findingIdentity
		var id int64
		var until string
		var severity int
		var retired bool
		if err := rows.Scan(&k.machine, &k.key, &id, &until, &severity, &retired); err != nil {
			return nil, err
		}
		if reason := decisionEnd(now, parseTime(until), open[k].severity, severity, retired); reason != "" {
			ends[id] = reason
		}
	}
	return ends, rows.Err()
}

func (s *Store) writeFindingChanges(changes []findingChange, ends map[int64]string, now time.Time) error {
	tx, err := s.beginWrite(context.Background(), "track_findings")
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stamp := fmtTime(now)
	for id, reason := range ends {
		if err := endFindingDecision(tx, stamp, reason, id); err != nil {
			return err
		}
	}
	for _, c := range changes {
		f := c.finding
		switch {
		case c.resolution != "":
			_, err = tx.Exec(`UPDATE finding_items SET resolved_at=?,resolution=?,changed_at=? WHERE item_id=? AND resolved_at IS NULL`, fmtTime(c.first), c.resolution, stamp, c.id)
		case c.id == 0:
			_, err = tx.Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
   VALUES(?,?,?,?,?,?,?,?)`, c.machine, c.key, f.Kind, f.Code, f.Subject, fmtTime(c.first), f.Severity, stamp)
		default:
			_, err = tx.Exec(`UPDATE finding_items SET severity=?,changed_at=? WHERE item_id=? AND resolved_at IS NULL`, f.Severity, stamp, c.id)
		}
		if err != nil {
			return err
		}
		if c.resolution == "" {
			// Includes decisions made between the snapshot and writer acquisition.
			if _, err := tx.Exec(`UPDATE finding_decisions SET ended_at=?,end_reason='worsened'
    WHERE machine_id=? AND finding_key=? AND ended_at IS NULL AND severity_at_decision<?`, stamp, c.machine, c.key, f.Severity); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func endFindingDecision(tx *writeTx, stamp, reason string, id int64) error {
	_, err := tx.Exec(`UPDATE finding_decisions SET ended_at=CASE WHEN ?='expired' THEN until ELSE ? END,
 end_reason=? WHERE decision_id=? AND ended_at IS NULL`, reason, stamp, reason, id)
	return err
}
