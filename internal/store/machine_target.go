package store

import (
	"database/sql"
	"errors"
)

// MachineTargetMatch is a registration that a device target names.
type MachineTargetMatch struct {
	MachineID   string
	DisplayName string
	// RetiredAt is empty while the registration is active.
	RetiredAt string
}

// MachineTarget reads the registration whose machine ID is target, or else
// every active registration whose display name is exactly target.
func (s *Store) MachineTarget(target string) ([]MachineTargetMatch, error) {
	if target == "" {
		return nil, nil
	}
	var m MachineTargetMatch
	var retired sql.NullString
	err := s.rdb.QueryRow(`SELECT machine_id,display_name,retired_at FROM machine_registry WHERE machine_id=?`, target).
		Scan(&m.MachineID, &m.DisplayName, &retired)
	if err == nil {
		m.RetiredAt = retired.String
		return []MachineTargetMatch{m}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rows, err := s.rdb.Query(`SELECT machine_id,display_name FROM machine_registry
	 WHERE display_name=? AND retired_at IS NULL ORDER BY machine_id`, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MachineTargetMatch
	for rows.Next() {
		var match MachineTargetMatch
		if err := rows.Scan(&match.MachineID, &match.DisplayName); err != nil {
			return nil, err
		}
		out = append(out, match)
	}
	return out, rows.Err()
}
