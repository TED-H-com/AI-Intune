package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestUpdateRingsAreSeededInOrderAndSurviveReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hub.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	rings, err := s.UpdateRings()
	if err != nil {
		t.Fatal(err)
	}
	if len(rings) != 2 || rings[0].RingID != "canary" || rings[1].RingID != "stable" {
		t.Fatalf("rings = %+v, want canary then stable", rings)
	}
	for i, ring := range rings {
		if ring.Ordinal != i || ring.SoakBusinessDays != 1 || ring.Paused || ring.PausedAt != nil ||
			ring.PausedBy != "" || ring.PauseReason != "" || ring.Revision != 1 || ring.UpdatedAt.IsZero() {
			t.Fatalf("seeded ring %d = %+v, want soak 1, not paused, revision 1", i, ring)
		}
	}
	// A Hub that reopens its database keeps the rows it has; the seed never
	// overwrites a setting.
	if _, err := s.DB().Exec(`UPDATE update_rings SET soak_business_days=3, revision=2 WHERE ring_id='stable'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	stable, err := s.UpdateRingByID("stable")
	if err != nil {
		t.Fatal(err)
	}
	if stable.SoakBusinessDays != 3 || stable.Revision != 2 {
		t.Fatalf("reopen reset the stable ring: %+v", stable)
	}
	if _, err := s.UpdateRingByID("beta"); !errors.Is(err, ErrUnknownUpdateRing) {
		t.Fatalf("unknown ring error = %v", err)
	}
}

func TestUpdateRingRowsRefuseInconsistentPauseAndOutOfRangeSoak(t *testing.T) {
	s := newTestStore(t)
	for name, statement := range map[string]string{
		"paused without who":      `UPDATE update_rings SET paused=1, paused_at='2026-12-16T00:00:00Z', pause_reason='wait' WHERE ring_id='stable'`,
		"reason while not paused": `UPDATE update_rings SET pause_reason='wait' WHERE ring_id='stable'`,
		"soak zero":               `UPDATE update_rings SET soak_business_days=0 WHERE ring_id='stable'`,
		"soak eleven":             `UPDATE update_rings SET soak_business_days=11 WHERE ring_id='stable'`,
		"third ring":              `INSERT INTO update_rings (ring_id, ordinal, updated_at) VALUES ('beta', 2, '2026-12-16T00:00:00Z')`,
		"revision zero":           `UPDATE update_rings SET revision=0 WHERE ring_id='canary'`,
	} {
		if _, err := s.DB().Exec(statement); err == nil {
			t.Fatalf("%s: the database accepted %s", name, statement)
		}
	}
	if _, err := s.DB().Exec(`UPDATE update_rings SET paused=1, paused_at='2026-12-16T08:00:00Z', paused_by='admin:ted',
	 pause_reason='waiting on the OpenClaw fix' WHERE ring_id='stable'`); err != nil {
		t.Fatal(err)
	}
	stable, err := s.UpdateRingByID("stable")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)
	if !stable.Paused || stable.PausedAt == nil || !stable.PausedAt.Equal(want) ||
		stable.PausedBy != "admin:ted" || stable.PauseReason != "waiting on the OpenClaw fix" {
		t.Fatalf("paused stable ring = %+v", stable)
	}
}
