package store

import (
	"testing"
	"time"
)

func TestIdentityDecisionEvidenceRevisions(t *testing.T) {
	s := newTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	id := mustEnroll(t, s, "sample-host-1", now.Add(-time.Hour))
	recordIdentityLatchObservation(t, s, id, identityLatchA, now.Add(-2*time.Minute))
	recordIdentityLatchObservation(t, s, id, identityLatchB, now.Add(-time.Minute))
	revision := func() int64 {
		r, err := s.reconcileRevisions()
		if err != nil {
			t.Fatal(err)
		}
		return r[id]
	}
	before := revision()
	result, err := s.DB().Exec("INSERT INTO machine_identity_decisions(machine_id,kept_hint,decided_at,actor,reason) VALUES(?,?,?,?,?)", id, identityLatchA, fmtTime(now), "sample-operator", "Rebuilt")
	if err != nil {
		t.Fatal(err)
	}
	after := revision()
	if after <= before {
		t.Fatal("decision did not change the evidence revision")
	}
	facts, err := s.Facts(id, now)
	if err != nil || facts.Conflict {
		t.Fatalf("decision alone must clear conflict when registry already matches: %v", err)
	}
	decision, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec("INSERT INTO machine_identity_reappearances(decision_id,machine_id,hint,seen_at) VALUES(?,?,?,?)", decision, id, identityLatchB, fmtTime(now)); err != nil {
		t.Fatal(err)
	}
	if revision() <= after {
		t.Fatal("reappearance did not change the evidence revision")
	}
	facts, err = s.Facts(id, now)
	if err != nil || !facts.Conflict {
		t.Fatalf("same-second reappearance missing: %v", err)
	}
}
