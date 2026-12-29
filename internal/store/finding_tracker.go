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

// ReconcileInterval sets the Hub tick and the window for opening a confirmed finding.
const ReconcileInterval = 30 * time.Second

const findingDelay = 5 * time.Minute

type findingIdentity struct{ machine, key string }
type findingPending struct {
	since       time.Time
	severity    int // zero means absent
	code        string
	unconfirmed bool // loaded from disk, awaiting the first observation in this process
}
type findingTracker struct {
	mu       sync.Mutex
	pending  map[findingIdentity]findingPending
	failures atomic.Uint64
	// Published only after a successful pass. Readers never wait for the writer.
	absences   atomic.Pointer[map[int64]time.Time]
	confirming atomic.Pointer[confirmingFindings]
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
	previous := s.findings.pending
	if previous == nil {
		previous, err = readPendingFindings(tx)
		if err != nil {
			return err
		}
	}
	ends, covered, err := readFindingDecisions(tx, open, now)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	s.findings.pending = previous
	states := map[string]state.State{}
	overdue := map[string]bool{}
	for _, m := range machines {
		states[m.MachineID] = m.State
		overdue[m.MachineID] = checkinRunOut(m.Facts, now)
	}
	// Use the ledger's timestamp precision before publishing either clock.
	since := now.UTC().Truncate(time.Second)
	next := make(map[findingIdentity]findingPending)
	var changes []findingChange
	live := currentFindings(machines)
	// After a restart the first check-in may arrive after the first pass.
	// Only carry timers that still await evidence from a registered device.
	held := make(map[findingIdentity]bool)
	for k, p := range previous {
		if !p.unconfirmed || open[k].retired {
			continue
		}
		// A device whose last check-in has run out waits for its next one, also
		// while a Hub stop keeps it reachable. The Hub's own findings do not wait.
		if overdue[k.machine] && !hubJudged(p.code) {
			held[k] = true
			next[k] = p
			continue
		}
		if _, present := live[k]; present {
			continue
		}
		switch absentEvidence(p.code, states[k.machine]) {
		case "not-reporting", "not-evaluated":
			next[k] = p
		}
	}
	// Pending entries survive only another matching observation. Opening depends
	// on continuous presence, even when the severity fluctuates.
	for k, item := range open {
		f, present := live[k]
		delete(live, k)
		switch {
		case item.retired:
			changes = append(changes, findingChange{findingIdentity: k, id: item.id, resolution: "retired", first: now})
		case held[k]:
			continue
		case !present && absentEvidence(item.code, states[k.machine]) != "clearing":
			continue
		case present && f.Severity == item.severity:
			continue
		default:
			p, ok := previous[k]
			if !ok || p.severity != f.Severity {
				p = findingPending{since: since, severity: f.Severity, code: item.code}
			}
			if now.Sub(p.since) < findingDelay {
				p.unconfirmed = false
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
		if held[k] {
			continue
		}
		p, ok := previous[k]
		if !ok || p.severity == 0 {
			p = findingPending{since: since, severity: f.Severity, code: f.Code}
		}
		if now.Sub(p.since) < findingDelay {
			p.unconfirmed = false
			next[k] = p
			continue
		}
		changes = append(changes, findingChange{findingIdentity: k, finding: f, first: p.since})
	}
	delta := pendingDifference(previous, next)
	if len(changes) > 0 || len(ends) > 0 || len(delta.remove)+len(delta.upsert) > 0 {
		if err := s.writeFindingChanges(changes, ends, delta, next, now); err != nil {
			return err
		}
	}
	absences := make(map[int64]time.Time)
	confirming := make(confirmingFindings)
	for k, p := range next {
		if p.unconfirmed {
			continue
		}
		if p.severity == 0 {
			absences[open[k].id] = p.since
		} else if f, present := live[k]; present && f.Severity > covered[k] {
			// live now contains only findings without open items.
			confirming[k] = confirmingFinding{code: p.code, since: p.since}
		}
	}
	s.findings.pending = next
	s.findings.absences.Store(&absences)
	s.findings.confirming.Store(&confirming)
	return nil
}

// The Hub judges reachability and identity conflicts itself on every pass.
func hubJudged(code string) bool {
	switch code {
	case "identity.conflict", "reachability.never-reported", "reachability.unreachable":
		return true
	}
	return false
}

// checkinRunOut says whether a device's last check-in has run out on its own
// interval, before the Hub carries the deadline past its own stops.
func checkinRunOut(f state.Facts, now time.Time) bool {
	f.HubStops = nil
	return f.EverCheckedIn && now.After(state.CheckinDeadline(f))
}

// State findings can clear even while the device cannot supply other evidence.
func absentEvidence(code string, device state.State) string {
	if hubJudged(code) {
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

func readFindingDecisions(tx *sql.Tx, open map[findingIdentity]trackedFinding, now time.Time) (map[int64]string, map[findingIdentity]int, error) {
	rows, err := tx.Query(`SELECT d.machine_id,d.finding_key,d.decision_id,d.until,d.severity_at_decision,m.retired_at IS NOT NULL
 FROM finding_decisions d JOIN machine_registry m USING(machine_id) WHERE d.ended_at IS NULL`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ends := make(map[int64]string)
	covered := make(map[findingIdentity]int)
	for rows.Next() {
		var k findingIdentity
		var id int64
		var until string
		var severity int
		var retired bool
		if err := rows.Scan(&k.machine, &k.key, &id, &until, &severity, &retired); err != nil {
			return nil, nil, err
		}
		if reason := decisionEnd(now, parseTime(until), open[k].severity, severity, retired); reason != "" {
			ends[id] = reason
		} else if _, exists := open[k]; !exists {
			// A decision may still cover a recurrence after clearance.
			covered[k] = severity
		}
	}
	return ends, covered, rows.Err()
}

func (s *Store) writeFindingChanges(changes []findingChange, ends map[int64]string, delta pendingDelta, next map[findingIdentity]findingPending, now time.Time) error {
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
   SELECT machine_id,?,?,?,?,?,?,? FROM machine_registry WHERE machine_id=? AND retired_at IS NULL`,
				c.key, f.Kind, f.Code, f.Subject, fmtTime(c.first), f.Severity, stamp, c.machine)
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
	if err := delta.write(tx, next); err != nil {
		return err
	}
	return tx.Commit()
}

func endFindingDecision(tx *writeTx, stamp, reason string, id int64) error {
	_, err := tx.Exec(`UPDATE finding_decisions SET ended_at=CASE WHEN ?='expired' THEN until ELSE ? END,
 end_reason=? WHERE decision_id=? AND ended_at IS NULL`, reason, stamp, reason, id)
	return err
}
