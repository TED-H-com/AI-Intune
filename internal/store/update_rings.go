package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// UpdateRing is one update ring's own settings. Membership is not here: a
// machine's ring is its machine_registry.channel, read by MachinesInChannel.
type UpdateRing struct {
	RingID  string `json:"ring_id"`
	Ordinal int    `json:"ordinal"`
	// SoakBusinessDays is read on the Stable row only: how many business days
	// Stable waits after the Canary deployment for the same version finished.
	SoakBusinessDays int        `json:"soak_business_days"`
	Paused           bool       `json:"paused"`
	PausedAt         *time.Time `json:"paused_at,omitempty"`
	PausedBy         string     `json:"paused_by,omitempty"`
	PauseReason      string     `json:"pause_reason,omitempty"`
	Revision         int64      `json:"revision"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// ErrUnknownUpdateRing is a ring name other than canary or stable.
var ErrUnknownUpdateRing = errors.New("store: update ring must be canary or stable")

// UpdateRingIDs are the two rings in their order: Canary first, then Stable.
var UpdateRingIDs = []string{"canary", "stable"}

// UpdateRings returns both rings in their order. The rows are seeded when the
// Hub opens its database, so a missing row is a damaged database, not an
// unset setting.
func (s *Store) UpdateRings() ([]UpdateRing, error) {
	rows, err := s.rdb.Query(`SELECT ring_id,ordinal,soak_business_days,paused,paused_at,paused_by,pause_reason,revision,updated_at
	 FROM update_rings ORDER BY ordinal`)
	if err != nil {
		return nil, fmt.Errorf("store: read update rings: %w", err)
	}
	defer rows.Close()
	out := make([]UpdateRing, 0, len(UpdateRingIDs))
	for rows.Next() {
		ring, err := scanUpdateRing(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ring)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read update rings: %w", err)
	}
	if len(out) != len(UpdateRingIDs) {
		return nil, fmt.Errorf("store: update_rings has %d rows, want %d", len(out), len(UpdateRingIDs))
	}
	for i, ring := range out {
		if ring.RingID != UpdateRingIDs[i] {
			return nil, fmt.Errorf("store: update ring %d is %q, want %q", i, ring.RingID, UpdateRingIDs[i])
		}
	}
	return out, nil
}

// UpdateRingByID returns one ring's settings.
func (s *Store) UpdateRingByID(ringID string) (UpdateRing, error) {
	if ringID != "canary" && ringID != "stable" {
		return UpdateRing{}, ErrUnknownUpdateRing
	}
	ring, err := scanUpdateRing(s.rdb.QueryRow(`SELECT ring_id,ordinal,soak_business_days,paused,paused_at,paused_by,pause_reason,revision,updated_at
	 FROM update_rings WHERE ring_id=?`, ringID))
	if errors.Is(err, sql.ErrNoRows) {
		return UpdateRing{}, fmt.Errorf("store: update ring %q has no row", ringID)
	}
	return ring, err
}

type updateRingScanner interface {
	Scan(dest ...any) error
}

func scanUpdateRing(row updateRingScanner) (UpdateRing, error) {
	var ring UpdateRing
	var paused int
	var pausedAt, pausedBy, reason sql.NullString
	var updatedAt string
	if err := row.Scan(&ring.RingID, &ring.Ordinal, &ring.SoakBusinessDays, &paused,
		&pausedAt, &pausedBy, &reason, &ring.Revision, &updatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return UpdateRing{}, err
		}
		return UpdateRing{}, fmt.Errorf("store: scan update ring: %w", err)
	}
	ring.Paused, ring.UpdatedAt = paused == 1, parseTime(updatedAt)
	if ring.Paused {
		ring.PausedAt, ring.PausedBy, ring.PauseReason = parseTimePtr(pausedAt), pausedBy.String, reason.String
	}
	return ring, nil
}
