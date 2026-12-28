package store

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// What the Hub last received from a retired machine is read through the
// machine's range of one index, never by scanning a table.
func TestLastReceiptQueriesReadOneMachineThroughAnIndex(t *testing.T) {
	s := newTestStore(t)
	for name, query := range map[string]string{
		"check-in": lastCheckinReceivedSQL, "observation": lastObservationReceivedSQL,
	} {
		rows, err := s.DB().Query(`EXPLAIN QUERY PLAN `+query, "machine", fmtTime(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		var details []string
		for rows.Next() {
			var node, parent, unused int
			var detail string
			if err := rows.Scan(&node, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			details = append(details, detail)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if len(details) == 0 {
			t.Fatalf("%s: no plan", name)
		}
		for _, detail := range details {
			if !strings.HasPrefix(detail, "SEARCH ") || !strings.Contains(detail, "INDEX") ||
				!strings.Contains(detail, "machine_id=?") {
				t.Fatalf("%s plan %q, want a search of one machine through an index", name, details)
			}
		}
	}
}

// Overview keeps, for each retired machine, the last check-in and the last
// observation the Hub received, and nothing for a machine that never sent one.
func TestOverviewKeepsWhatARetiredMachineLastSent(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	reported, token, err := s.CreateEnrollTokenFor("retired-reported", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: token,
		Hostname: "retired-host", UnixUser: "retired-user", OS: "linux", Arch: "amd64",
	}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	checkinAt, observedAt := now.Add(-30*time.Minute), now.Add(-20*time.Minute)
	if err := s.RecordCheckin(reported, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: checkinAt,
		AgentVersion: "v-test", AgentStartedAt: now.Add(-time.Hour), AgentSeq: 1,
	}, checkinAt); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordObservation(reported, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: observedAt,
		OpenClaw: model.OpenClaw{Present: true},
	}, observedAt); err != nil {
		t.Fatal(err)
	}
	silent, _, err := s.CreateEnrollTokenFor("retired-silent", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{reported, silent} {
		if err := s.RetireMachine(id, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	ov, err := s.Overview(time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Retired) != 2 || len(ov.Machines) != 0 {
		t.Fatalf("retired=%d machines=%d", len(ov.Retired), len(ov.Machines))
	}
	got := ov.RetiredReceipts[reported]
	if !got.LastCheckin.Equal(checkinAt) || !got.LastObservation.Equal(observedAt) {
		t.Fatalf("retired receipts=%+v, want check-in %v observation %v", got, checkinAt, observedAt)
	}
	if got, ok := ov.RetiredReceipts[silent]; !ok || !got.LastCheckin.IsZero() || !got.LastObservation.IsZero() {
		t.Fatalf("silent retired receipts=%+v ok=%v", got, ok)
	}
}
