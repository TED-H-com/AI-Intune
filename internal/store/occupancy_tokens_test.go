package store

import (
	"database/sql"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestRecordObservationOccupancyTokens(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC()
	id := mustEnroll(t, s, "samplehub1", now.Add(-time.Hour))
	b := healthyBatch(now)
	cases := []struct {
		tokens *int
		want   sql.NullInt64
	}{
		{new(0), sql.NullInt64{Int64: 0, Valid: true}},
		{nil, sql.NullInt64{}},
		{new(20901), sql.NullInt64{Int64: 20901, Valid: true}},
		{new(-5), sql.NullInt64{}},
	}
	db := b.OpenClaw.DB
	db.OccupancyRowsSeen = len(cases)
	for i, tc := range cases {
		db.Occupancy = append(db.Occupancy, model.OccupancyEvidence{
			Source: "cron_run_logs", JobID: "j1", At: now.Add(-time.Duration(i+1) * time.Minute),
			Provider: "openai", Status: "ok", TotalTokens: tc.tokens,
		})
	}
	if err := s.RecordObservation(id, b, now); err != nil {
		t.Fatal(err)
	}

	for i, tc := range cases {
		at := fmtTime(db.Occupancy[i].At)
		var got sql.NullInt64
		err := s.DB().QueryRow(`SELECT total_tokens FROM ticket_occupancy_observation
			WHERE machine_id = ? AND job_id = ? AND measured_at = ?`, id, "j1", at).Scan(&got)
		if err != nil {
			t.Fatalf("run at %s: %v", at, err)
		}
		if got != tc.want {
			t.Errorf("run at %s: total_tokens = %+v, want %+v", at, got, tc.want)
		}
	}
}
