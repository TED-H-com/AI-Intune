package store

import (
	"testing"
	"time"
)

func seedLifecycleAttentionItem(t *testing.T, st *Store, machineID, key string, severity int, decision string, until time.Time, atDecision int) {
	t.Helper()
	at := fmtTime(st.nowFn().Add(-time.Hour))
	if _, err := st.db.Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,?,'credential','credential.health',?,?,?,?)`, machineID, key, key, at, severity, at); err != nil {
		t.Fatal(err)
	}
	if decision == "" {
		return
	}
	if _, err := st.db.Exec(`INSERT INTO finding_decisions(machine_id,finding_key,decision,reason,actor,decided_at,until,severity_at_decision)
 VALUES(?,?,?,'review','sample-operator',?,?,?)`, machineID, key, decision, at, fmtTime(until), atDecision); err != nil {
		t.Fatal(err)
	}
}

// The retire preview counts the device's open Attention items by the
// Attention page's rule; the retirement closes them and ends their decisions
// at once, and the restore reopens none.
func TestRetirePreviewCountsTheAttentionItemsItCloses(t *testing.T) {
	st, machineID, _, _, createdAt := newOperatorLifecycleFixture(t, "lifecycle-attention")
	now := st.nowFn()
	seedLifecycleAttentionItem(t, st, machineID, "open", 2, "", time.Time{}, 0)
	seedLifecycleAttentionItem(t, st, machineID, "deferred", 2, "deferred", now.Add(time.Hour), 2)
	seedLifecycleAttentionItem(t, st, machineID, "acknowledged", 1, "acknowledged", now.Add(time.Hour), 2)
	seedLifecycleAttentionItem(t, st, machineID, "expired", 2, "deferred", now.Add(-time.Minute), 2)
	seedLifecycleAttentionItem(t, st, machineID, "worsened", 3, "acknowledged", now.Add(time.Hour), 2)
	if _, err := st.db.Exec(`UPDATE finding_items SET resolved_at=?,resolution='cleared' WHERE machine_id=? AND finding_key='open'`,
		fmtTime(now.Add(-time.Minute)), machineID); err != nil {
		t.Fatal(err)
	}
	seedLifecycleAttentionItem(t, st, machineID, "open", 2, "", time.Time{}, 0)
	other := mustEnroll(t, st, "lifecycle-attention-other", createdAt)
	seedLifecycleAttentionItem(t, st, other, "other", 2, "", time.Time{}, 0)

	preview := lifecyclePreview(t, st, machineID, MachineLifecycleRetired)
	if preview.AttentionItemsClosed != 5 || preview.AttentionItemsQuiet != 2 {
		t.Fatalf("retire preview attention closed=%d quiet=%d, want 5 and 2", preview.AttentionItemsClosed, preview.AttentionItemsQuiet)
	}
	if _, err := st.ApplyOperatorMachineLifecycle(operatorLifecycleRequest(machineID, preview, "lifecycle-attention-retire")); err != nil {
		t.Fatal(err)
	}
	stamp := fmtTime(st.nowFn())
	for query, want := range map[string]int{
		`SELECT COUNT(*) FROM finding_items WHERE machine_id=? AND resolved_at IS NULL`:                                      0,
		`SELECT COUNT(*) FROM finding_items WHERE machine_id=? AND resolution='retired' AND resolved_at=` + quoteSQL(stamp):  5,
		`SELECT COUNT(*) FROM finding_decisions WHERE machine_id=? AND ended_at IS NULL`:                                     0,
		`SELECT COUNT(*) FROM finding_decisions WHERE machine_id=? AND end_reason='retired' AND ended_at=` + quoteSQL(stamp): 3,
		`SELECT COUNT(*) FROM finding_decisions WHERE machine_id=? AND end_reason='expired' AND ended_at<` + quoteSQL(stamp): 1,
	} {
		if got := countRows(t, st, query, machineID); got != want {
			t.Fatalf("after retire %q got=%d want=%d", query, got, want)
		}
	}
	if got := countRows(t, st, `SELECT COUNT(*) FROM finding_items WHERE machine_id=? AND resolved_at IS NULL`, other); got != 1 {
		t.Fatalf("other device open items=%d, want 1", got)
	}

	restore := lifecyclePreview(t, st, machineID, MachineLifecycleActive)
	if restore.AttentionItemsClosed != 0 || restore.AttentionItemsQuiet != 0 {
		t.Fatalf("restore preview attention closed=%d quiet=%d", restore.AttentionItemsClosed, restore.AttentionItemsQuiet)
	}
	if _, err := st.ApplyOperatorMachineLifecycle(operatorLifecycleRequest(machineID, restore, "lifecycle-attention-restore")); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, st, `SELECT COUNT(*) FROM finding_items WHERE machine_id=? AND resolved_at IS NULL`, machineID); got != 0 {
		t.Fatalf("restore reopened %d items", got)
	}
	if got := countRows(t, st, `SELECT COUNT(*) FROM finding_decisions WHERE machine_id=? AND ended_at IS NULL`, machineID); got != 0 {
		t.Fatalf("restore resumed %d decisions", got)
	}
}

func quoteSQL(s string) string { return "'" + s + "'" }
