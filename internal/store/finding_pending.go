package store

import "database/sql"

func readPendingFindings(tx *sql.Tx) (map[findingIdentity]findingPending, error) {
	rows, err := tx.Query(`SELECT machine_id,finding_key,code,since,severity FROM finding_pending`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pending := make(map[findingIdentity]findingPending)
	for rows.Next() {
		var k findingIdentity
		var p findingPending
		var since string
		if err := rows.Scan(&k.machine, &k.key, &p.code, &since, &p.severity); err != nil {
			return nil, err
		}
		p.since, p.unconfirmed = parseTime(since), true
		pending[k] = p
	}
	return pending, rows.Err()
}

type pendingDelta struct {
	remove, upsert []findingIdentity
}

func pendingDifference(previous, next map[findingIdentity]findingPending) pendingDelta {
	var d pendingDelta
	for k := range previous {
		if _, ok := next[k]; !ok {
			d.remove = append(d.remove, k)
		}
	}
	for k, p := range next {
		old, ok := previous[k]
		// Confirmation never changes the persisted timer.
		if !ok || old.code != p.code || old.severity != p.severity || !old.since.Equal(p.since) {
			d.upsert = append(d.upsert, k)
		}
	}
	return d
}

func (d pendingDelta) write(tx *writeTx, next map[findingIdentity]findingPending) error {
	for _, k := range d.remove {
		if _, err := tx.Exec(`DELETE FROM finding_pending WHERE machine_id=? AND finding_key=?`, k.machine, k.key); err != nil {
			return err
		}
	}
	for _, k := range d.upsert {
		p := next[k]
		result, err := tx.Exec(`INSERT INTO finding_pending(machine_id,finding_key,code,since,severity)
 SELECT machine_id,?,?,?,? FROM machine_registry WHERE machine_id=? AND retired_at IS NULL
 ON CONFLICT(machine_id,finding_key) DO UPDATE SET
 code=excluded.code,since=excluded.since,severity=excluded.severity`,
			k.key, p.code, fmtTime(p.since), p.severity, k.machine)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			// Retirement may have won the writer after the fleet read. Remove
			// any timer this change would have replaced as well.
			delete(next, k)
			if _, err := tx.Exec(`DELETE FROM finding_pending WHERE machine_id=? AND finding_key=?`, k.machine, k.key); err != nil {
				return err
			}
		}
	}
	return nil
}
