package main

import (
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestFindingDaily(t *testing.T) {
	f := findingsHub(t)
	h := hub{store: f.store}
	now := f.store.Now().Truncate(time.Second)
	report := func(at time.Time) string {
		v, err := h.buildReport(at, at.Add(-24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	ids := []int64{}
	for _, name := range []string{"sample-host-1", "sample-host-2"} {
		var id int64
		if err := f.store.DB().QueryRow("SELECT item_id FROM finding_items JOIN machine_registry USING(machine_id) WHERE display_name=?", name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		until := now.Add(2 * time.Hour)
		r := store.FindingRequest{ItemIDs: []int64{id}, Decision: "deferred", Reason: "review", Until: &until}
		p, err := f.store.PreviewFindings(r)
		if err != nil {
			t.Fatal(err)
		}
		r.PreviewDigest = p.PreviewDigest
		if _, err = f.store.ApplyFindings(r, name, store.AuditEntry{AuthSubject: "operator"}); err != nil {
			t.Fatal(err)
		}
		v := report(now)
		if strings.Count(v, "Acknowledged or deferred: ") != 1 || !strings.Contains(v, "Acknowledged or deferred: sample-host-1") || strings.Count(v, name) != 1 {
			t.Fatal("fold", v)
		}
	}
	if !strings.Contains(report(now), "Acknowledged or deferred: sample-host-1, sample-host-2") {
		t.Fatal("two devices")
	}
	if strings.Contains(report(now.Add(2*time.Hour)), "Acknowledged or deferred:") {
		t.Fatal("expired fold")
	}
	if _, err := f.store.DB().Exec("UPDATE finding_items SET severity=4 WHERE item_id=?", ids[0]); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report(now), "Acknowledged or deferred: sample-host-2") {
		t.Fatal("worsened fold")
	}
	if _, err := f.store.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) SELECT machine_id,'disk|disk.space|','disk','disk.space','',first_seen_at,2,changed_at FROM finding_items WHERE item_id=?`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(report(now), "Acknowledged or deferred:") {
		t.Fatal("partial fold")
	}
}

func TestFindingDailyBeforeTracker(t *testing.T) {
	f := newJobsFixture(t, "sample-host-1")
	now := f.store.Now()
	stamp := now.UTC().Add(-time.Hour).Format(time.RFC3339)
	if _, err := f.store.DB().Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 SELECT machine_id,'disk|disk.space|','disk','disk.space','',?,2,? FROM machine_registry`, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	until := now.Add(time.Hour)
	r := store.FindingRequest{ItemIDs: []int64{1}, Decision: "deferred", Reason: "review", Until: &until}
	p, err := f.store.PreviewFindings(r)
	if err != nil {
		t.Fatal(err)
	}
	r.PreviewDigest = p.PreviewDigest
	if _, err = f.store.ApplyFindings(r, "disk", store.AuditEntry{AuthSubject: "operator"}); err != nil {
		t.Fatal(err)
	}
	v, err := (&hub{store: f.store}).buildReport(now, now.Add(-24*time.Hour))
	if err != nil || !strings.Contains(v, "Acknowledged or deferred: sample-host-1\n") ||
		!strings.Contains(v, "sample-host-1 on the roster but never checked in\n") {
		t.Fatalf("expected both the decision and the new problem: %s %v", v, err)
	}
}
