package store

import (
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// identityRowsQueryer is implemented by both *sql.DB and *sql.Tx. Keeping the
// projection reader shared is important: Facts and the in-transaction workload
// recovery check must use exactly the same identity-conflict evidence.
type identityRowsQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// recordIdentityHintTx preserves every reported identity across operator decisions.
func recordIdentityHintTx(tx dbTx, machineID, hint string, receivedAt time.Time) error {
	if hint == "" {
		return nil
	}
	at := fmtTime(receivedAt)
	_, err := tx.Exec(`INSERT INTO machine_identity_hints
 (machine_id,hint,first_seen_at,last_seen_at,observation_count)
 VALUES (?,?,?,?,1)
 ON CONFLICT(machine_id,hint) DO UPDATE SET
   first_seen_at=MIN(machine_identity_hints.first_seen_at,excluded.first_seen_at),
   last_seen_at=MAX(machine_identity_hints.last_seen_at,excluded.last_seen_at),
   observation_count=machine_identity_hints.observation_count+1`,
		machineID, hint, at, at)
	if err != nil {
		return fmt.Errorf("store: identity hint projection: %w", err)
	}
	// The writer lock orders observations and decisions. Receipt times may
	// predate a decision even when its transaction committed first.
	_, err = tx.Exec(`INSERT OR IGNORE INTO machine_identity_reappearances
 (decision_id,machine_id,hint,seen_at)
 SELECT decision_id,machine_id,?,? FROM (
   SELECT decision_id,machine_id,kept_hint FROM machine_identity_decisions
   WHERE machine_id=? ORDER BY decision_id DESC LIMIT 1
 ) WHERE kept_hint<>?`, hint, at, machineID, hint)
	if err != nil {
		return fmt.Errorf("store: identity reappearance: %w", err)
	}
	return nil
}

type identityHintAggregate struct {
	machineID string
	hint      string
	first     time.Time
	last      time.Time
	count     int
}

// backfillIdentityHints migrates the identity observations retained by an old
// Hub into the non-expiring conflict latch. It is safe to run on every Open:
// MAX(existing count, retained-raw count) avoids double-counting, while MIN/MAX
// preserve evidence that is older than the raw-observation retention window.
func backfillIdentityHints(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin identity hint backfill: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT machine_id,payload,received_at
 FROM observed_state WHERE kind=?`, KindIdentity)
	if err != nil {
		return fmt.Errorf("read identity hint backfill: %w", err)
	}
	aggregates := make(map[string]*identityHintAggregate)
	for rows.Next() {
		var machineID, payload, received string
		if err := rows.Scan(&machineID, &payload, &received); err != nil {
			rows.Close()
			return fmt.Errorf("scan identity hint backfill: %w", err)
		}
		identity, ok := unmarshalInto[model.Identity](payload)
		if !ok || identity.MachineIDHint == "" {
			continue
		}
		at := parseTime(received)
		key := machineID + "\x00" + identity.MachineIDHint
		a := aggregates[key]
		if a == nil {
			a = &identityHintAggregate{
				machineID: machineID,
				hint:      identity.MachineIDHint,
				first:     at,
				last:      at,
			}
			aggregates[key] = a
		}
		a.count++
		if at.Before(a.first) {
			a.first = at
		}
		if at.After(a.last) {
			a.last = at
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("read identity hint backfill: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close identity hint backfill: %w", err)
	}

	keys := make([]string, 0, len(aggregates))
	for key := range aggregates {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		a := aggregates[key]
		if _, err := tx.Exec(`INSERT INTO machine_identity_hints
 (machine_id,hint,first_seen_at,last_seen_at,observation_count)
 VALUES (?,?,?,?,?)
 ON CONFLICT(machine_id,hint) DO UPDATE SET
   first_seen_at=MIN(machine_identity_hints.first_seen_at,excluded.first_seen_at),
   last_seen_at=MAX(machine_identity_hints.last_seen_at,excluded.last_seen_at),
   observation_count=MAX(machine_identity_hints.observation_count,excluded.observation_count)`,
			a.machineID, a.hint, fmtTime(a.first), fmtTime(a.last), a.count); err != nil {
			return fmt.Errorf("write identity hint backfill: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit identity hint backfill: %w", err)
	}
	return nil
}

type IdentityDecision struct {
	KeptHint  string    `json:"kept_hint"`
	DecidedAt time.Time `json:"decided_at"`
	Actor     string    `json:"actor"`
	ActorName string    `json:"-"`
}

type identityEvidence struct {
	hints    []IdentityHint
	decision *IdentityDecision
}

func (e identityEvidence) conflict() bool {
	active := 0
	for _, h := range e.hints {
		if h.Active {
			active++
		}
	}
	return active > 1
}

// identityHintsFromAt keeps the complete latch visible. Only a decision can
// set a hint aside. A report written under that decision reactivates it.
// A zero cutoff reads current writer order, including the pending transaction.
func identityHintsFromAt(q identityRowsQueryer, machineID, registryHint string, evaluatedAt time.Time) (identityEvidence, error) {
	var cutoff any
	if !evaluatedAt.IsZero() {
		cutoff = fmtTime(evaluatedAt)
	}
	rows, err := q.Query(`WITH latest AS (
 SELECT decision_id,kept_hint,decided_at,actor FROM machine_identity_decisions
 WHERE machine_id=?1 AND (?2 IS NULL OR decided_at<=?2)
 ORDER BY decision_id DESC LIMIT 1
 )
 SELECT COALESCE(h.hint,''),COALESCE(h.first_seen_at,''),COALESCE(h.last_seen_at,''),
 COALESCE(h.observation_count,0),d.kept_hint,d.decided_at,d.actor,COALESCE(a.username,d.actor),r.hint IS NOT NULL,
 ?2 IS NOT NULL AND EXISTS (SELECT 1 FROM machine_identity_decisions
   WHERE machine_id=?1 AND decision_id>COALESCE(d.decision_id,0))
 FROM (SELECT 1) LEFT JOIN latest d ON 1
 `+findingActorJoin+`
 LEFT JOIN machine_identity_hints h ON h.machine_id=?1 AND (?2 IS NULL OR h.first_seen_at<=?2)
 LEFT JOIN machine_identity_reappearances r ON r.decision_id=d.decision_id
 AND r.hint=h.hint AND (?2 IS NULL OR r.seen_at<=?2)
 ORDER BY h.last_seen_at DESC,h.hint`, machineID, cutoff)
	if err != nil {
		return identityEvidence{}, fmt.Errorf("store: identity hints: %w", err)
	}
	defer rows.Close()
	out := identityEvidence{hints: []IdentityHint{}}
	registrySeen, keptSeen := false, false
	for rows.Next() {
		var row IdentityHint
		var first, last string
		var kept, decided, actor, actorName sql.NullString
		var returned, laterDecision bool
		if err := rows.Scan(&row.Hint, &first, &last, &row.Count, &kept, &decided, &actor, &actorName, &returned, &laterDecision); err != nil {
			return identityEvidence{}, fmt.Errorf("store: scan identity hints: %w", err)
		}
		// A later acceptance rewrote the live declaration. At the cutoff use
		// the earlier decision, or just the observed hints before the first.
		if laterDecision {
			registryHint = kept.String
		}
		if kept.Valid && out.decision == nil {
			out.decision = &IdentityDecision{KeptHint: kept.String, DecidedAt: parseTime(decided.String), Actor: actor.String, ActorName: actorName.String}
		}
		if row.Hint == "" {
			continue
		}
		row.FirstSeen, row.LastSeen = parseTime(first), parseTime(last)
		row.FromRegistry = row.Hint == registryHint
		if row.FromRegistry {
			row.Count++
			registrySeen = true
		}
		if row.Hint == kept.String {
			keptSeen = true
		}
		row.Active = !kept.Valid || row.FromRegistry || row.Hint == kept.String || returned
		out.hints = append(out.hints, row)
	}
	if err := rows.Err(); err != nil {
		return identityEvidence{}, fmt.Errorf("store: identity hints: %w", err)
	}
	if registryHint != "" && !registrySeen {
		out.hints = append(out.hints, IdentityHint{Hint: registryHint, Count: 1, FromRegistry: true, Active: true})
	}
	if d := out.decision; d != nil && !keptSeen && d.KeptHint != registryHint {
		out.hints = append(out.hints, IdentityHint{Hint: d.KeptHint, Active: true})
	}
	return out, nil
}

func identityConflictFrom(q identityRowsQueryer, machineID, registryHint string) (bool, error) {
	hints, err := identityHintsFromAt(q, machineID, registryHint, time.Time{})
	return hints.conflict(), err
}
