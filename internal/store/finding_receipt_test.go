package store

import (
	"strings"
	"testing"
)

func TestFindingReceiptFor(t *testing.T) {
	s, _, r := decisionFixture(t)
	decideFinding(t, s, r, "sample-request")
	got, err := s.FindingReceiptFor("sample-request", "operator")
	if err != nil || got == nil || got.Action != AuditFindingAcknowledge || len(got.Items) != 1 || got.Items[0].ItemID != 1 || !got.Until.Equal(*r.Until) {
		t.Fatal("missing applied receipt", err)
	}
	absent := func(key, actor string) {
		t.Helper()
		if got, err := s.FindingReceiptFor(key, actor); err != nil || got != nil {
			t.Error("unexpected receipt or lookup error", err)
		}
	}
	absent("unknown", "operator")
	absent("sample-request", "another-operator")
	absent("sample-request", "")
	findingExec(t, s, "UPDATE audit_log SET request_digest='other' WHERE idempotency_key='sample-request'")
	absent("sample-request", "operator")
}

func TestFindingReceiptQueryPlan(t *testing.T) {
	s := newTestStore(t)
	rows, err := s.rdb.Query("EXPLAIN QUERY PLAN "+findingReceiptQuery, "sample-request", findingOperation, "operator")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	indexed := false
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		t.Log(detail)
		if strings.Contains(detail, "idx_audit_auth_action_at") && strings.Contains(detail, "auth_subject=? AND action=? AND at=?") {
			indexed = true
		}
	}
	if err := rows.Err(); err != nil || !indexed {
		t.Fatal("expected an indexed audit lookup by actor, action and timestamp", err)
	}
}
