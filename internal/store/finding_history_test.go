package store

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestFindingCheckinReceipt(t *testing.T) {
	s, id, at := findingFixture(t)
	diskTick(t, s, id, at, 10)
	receipt := at.Add(5*time.Minute + 7*time.Second)
	c := healthyCheckin(receipt.Add(-time.Second))
	c.DiskFreeBytes = 10 << 30
	if err := s.RecordCheckin(id, c, receipt); err != nil {
		t.Fatal(err)
	}
	observeAt(t, s, id, receipt.Add(time.Minute))
	findingTick(t, s, receipt.Add(time.Minute))
	items, _, _, err := s.ListFindings(s.Now(), FindingFilter{Code: "disk.space"})
	if err != nil || len(items) != 1 {
		t.Fatal("disk item", err)
	}
	raw, err := json.Marshal(items[0])
	var wire map[string]any
	if err != nil || json.Unmarshal(raw, &wire) != nil || wire["last_contact_at"] != fmtTime(receipt) || wire["evidence_at"] != nil || wire["device_state"] == nil {
		t.Errorf("want receipt %s, got last_contact_at=%v, evidence_at=%v", receipt, wire["last_contact_at"], wire["evidence_at"])
	}
}

func seedFindingSync(t *testing.T, s *Store, id, job string, revision int, at time.Time) {
	t.Helper()
	findingExec(t, s, `INSERT INTO desired_state VALUES(?,'machine',?,'device','sync',?,'{}',?,'operator')`, job, id, revision, fmtTime(at))
	findingExec(t, s, `INSERT INTO jobs(job_id,machine_id,desired_id,revision,state,created_at) VALUES(?,?,?,?,'queued',?)`, job, id, job, revision, fmtTime(at))
}

func TestFindingOpenSync(t *testing.T) {
	s, id, first := findingFixture(t)
	findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?1,'reachability|reachability.unreachable|','reachability','reachability.unreachable','',?2,3,?2)`, id, fmtTime(first))
	created := first.Add(-time.Minute)
	seedFindingSync(t, s, id, "earlier", 1, created)
	check := func(want *FindingSyncJob) {
		t.Helper()
		items, _, _, err := s.ListFindings(first.Add(time.Hour), FindingFilter{Machine: id})
		if err != nil || len(items) != 1 {
			t.Fatalf("got %d items, want one: %v", len(items), err)
		}
		if got := items[0].SyncJob; !reflect.DeepEqual(got, want) {
			t.Errorf("sync = %+v, want %+v", got, want)
		}
	}
	check(&FindingSyncJob{JobID: "earlier", State: "queued", CreatedAt: created})
	for _, end := range []time.Time{first.Add(time.Second), first, first.Add(-time.Second)} {
		findingExec(t, s, "UPDATE jobs SET state='succeeded',terminal_at=? WHERE job_id='earlier'", fmtTime(end))
		if end.Before(first) {
			check(nil)
		} else {
			check(&FindingSyncJob{JobID: "earlier", State: "succeeded", CreatedAt: created, FinishedAt: &end})
		}
	}
	later := first.Add(time.Minute)
	seedFindingSync(t, s, id, "later", 2, later)
	check(&FindingSyncJob{JobID: "later", State: "queued", CreatedAt: later})
}

// The sync rule only hides the job. The open item keeps its ended decision,
// which the operator reads when the item comes back.
func TestFindingOpenItemKeepsDecisionWithoutSync(t *testing.T) {
	s, id, first := findingFixture(t)
	findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?1,'reachability|reachability.unreachable|','reachability','reachability.unreachable','',?2,3,?2)`, id, fmtTime(first))
	seedFindingSync(t, s, id, "before", 1, first.Add(-2*time.Minute))
	findingExec(t, s, "UPDATE jobs SET state='succeeded',terminal_at=? WHERE job_id='before'", fmtTime(first.Add(-time.Minute)))
	seedFindingDecision(t, s, "reachability.unreachable", first.Add(time.Minute))
	findingExec(t, s, "UPDATE finding_decisions SET ended_at=?,end_reason='reopened'", fmtTime(first.Add(2*time.Minute)))
	items, _, _, err := s.ListFindings(first.Add(time.Hour), FindingFilter{Machine: id})
	if err != nil || len(items) != 1 {
		t.Fatalf("got %d items, want one: %v", len(items), err)
	}
	if items[0].SyncJob != nil {
		t.Errorf("sync = %+v, want none: the only sync ended before the item appeared", items[0].SyncJob)
	}
	if d := items[0].LastDecision; d == nil || d.Decision != "deferred" || d.EndReason != "reopened" {
		t.Errorf("decision = %+v, want the reopened deferral", d)
	}
}

func TestFindingSyncAcrossOpenItems(t *testing.T) {
	s, id, at := findingFixture(t)
	findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?1,'credential|credential.health|sample','credential','credential.health','sample',?2,2,?2),
       (?1,'reachability|reachability.unreachable|','reachability','reachability.unreachable','',?3,3,?3)`,
		id, fmtTime(at.Add(-time.Minute)), fmtTime(at.Add(time.Minute)))
	seedFindingSync(t, s, id, "shared", 1, at)
	items, _, _, err := s.ListFindings(at.Add(time.Hour), FindingFilter{Machine: id, Status: "needs-action"})
	if err != nil || len(items) != 2 {
		t.Fatalf("got %d open items, want two: %v", len(items), err)
	}
	for _, item := range items {
		if j := item.SyncJob; j == nil || j.JobID != "shared" || j.State != "queued" {
			t.Errorf("%s sync = %+v, want shared queued job", item.Code, j)
		}
	}
}

// Jobs other than syncs do not add to the cost of an open item's sync.
func TestFindingSyncCostFollowsSyncRequests(t *testing.T) {
	s, id, first := findingFixture(t)
	const items = 20
	ids := make([]any, items)
	for n := range items {
		res, err := s.db.Exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?1,?2,'credential','credential.health',?3,?4,2,?4)`, id, fmt.Sprintf("credential|credential.health|p%d", n), fmt.Sprintf("p%d", n), fmtTime(first))
		if err != nil {
			t.Fatal(err)
		}
		if ids[n], err = res.LastInsertId(); err != nil {
			t.Fatal(err)
		}
	}
	seedFindingSync(t, s, id, "old", 1, first.Add(-2*time.Hour))
	findingExec(t, s, "UPDATE jobs SET state='succeeded',terminal_at=? WHERE job_id='old'", fmtTime(first.Add(-time.Hour)))
	query := strings.ReplaceAll(findingHistoryQuery(items), "AND j2.desired_id=ds.desired_id",
		"AND test_cred_report_visit(j2.rowid) AND j2.desired_id=ds.desired_id")
	measure := func() int64 {
		t.Helper()
		credReportVisits.Store(0)
		rows, err := s.db.Query(query, ids...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			n++
		}
		if err := rows.Err(); err != nil || n != items {
			t.Fatalf("history rows %d, want %d: %v", n, items, err)
		}
		return credReportVisits.Load()
	}
	before := measure()
	findingExec(t, s, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5000)
INSERT INTO desired_state SELECT 'other-' || i,'machine',?1,'package','sample',i,'{}',?2,'operator' FROM n`, id, fmtTime(first.Add(-30*time.Minute)))
	findingExec(t, s, `INSERT INTO jobs(job_id,machine_id,desired_id,revision,state,created_at)
 SELECT desired_id,?1,desired_id,revision,'succeeded',created_at FROM desired_state WHERE resource_kind='package'`, id)
	after := measure()
	t.Logf("job rows read before and after 5000 other jobs: %d, %d", before, after)
	if before != items || after != before {
		t.Fatalf("read %d job rows before adding other jobs, %d after; want %d", before, after, items)
	}
}

// The latest sync starts from the device's own sync requests. Walking the
// device's jobs would cost every job it ran since its last sync, for every
// open item on the page.
func TestFindingHistoryQueryPlan(t *testing.T) {
	plan := explainChangeReadPlan(t, newTestStore(t), findingHistoryQuery(2), 1, 2)
	for _, want := range []string{
		"SEARCH ds USING COVERING INDEX ix_desired_state_read_scope (resource_kind=? AND resource_id=? AND scope_type=? AND scope_id=?)",
		"SEARCH j2 USING INDEX ix_jobs_read_desired_created (desired_id=?)",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("plan lacks %q:\n%s", want, plan)
		}
	}
	if strings.Contains(plan, "ix_jobs_read_machine_created") {
		t.Errorf("latest sync walks the device's jobs:\n%s", plan)
	}
}

func TestFindingClosedItemStable(t *testing.T) {
	s, id, at := findingFixture(t)
	minute := func(n int) time.Time { return at.Add(time.Duration(n) * time.Minute) }
	observeAt(t, s, id, at)
	diskTick(t, s, id, at, 10)
	diskTick(t, s, id, minute(5), 10)
	diskTick(t, s, id, minute(6), 50)
	// A decision and a sync can both occur during the clearing period.
	findingExec(t, s, "INSERT INTO hub_accounts(account_id,username,password_hash,created_at) VALUES('sample-id','sample-operator','',?)", fmtTime(at))
	seedFindingDecision(t, s, "disk.space", minute(7))
	findingExec(t, s, "UPDATE finding_decisions SET actor='local-user:sample-id'")
	sync := func(n int, key string) string {
		t.Helper()
		stamp := minute(n)
		s.nowFn = func() time.Time { return stamp }
		c := healthyCheckin(stamp)
		c.DeviceSyncV1 = true
		if err := s.RecordCheckin(id, c, stamp); err != nil {
			t.Fatal(err)
		}
		p, err := s.PreviewOperatorDeviceSync(id, model.DeviceSyncDefaultTimeoutSeconds)
		if err != nil {
			t.Fatal(err)
		}
		job, err := s.ApplyOperatorDeviceSync(deviceSyncRequest(id, p, key))
		if err != nil {
			t.Fatal(err)
		}
		return job.JobID
	}
	first := sync(11, "first")
	findingTick(t, s, minute(11))
	read := func() FindingItem {
		t.Helper()
		items, _, _, err := s.ListFindings(s.Now(), FindingFilter{Status: "resolved", Code: "disk.space"})
		if err != nil || len(items) != 1 {
			t.Fatal("resolved item", err)
		}
		return items[0]
	}
	before := read()
	raw, err := json.Marshal(before)
	var wire map[string]any
	if err != nil || json.Unmarshal(raw, &wire) != nil {
		t.Fatal("invalid item")
	}
	for _, key := range []string{"device_state", "last_contact_at", "evidence_at", "evidence_state", "decision"} {
		if _, ok := wire[key]; ok {
			t.Errorf("resolved item includes %s", key)
		}
	}
	if before.LastDecision == nil || before.LastDecision.ActorName != "sample-operator" || before.SyncJob == nil || before.SyncJob.JobID != first || before.SyncJob.State != "not_started" {
		t.Error("missing decision or sync from clearing period")
	}
	check := func(stage string) {
		t.Helper()
		if !reflect.DeepEqual(before, read()) {
			t.Errorf("resolved item changed after %s", stage)
		}
	}
	// The sync that belongs to the item ends after the item closed: the item
	// keeps that job and shows how it ended.
	findingExec(t, s, "UPDATE jobs SET state='succeeded', terminal_at=?", fmtTime(minute(12)))
	finished := minute(12)
	before.SyncJob.State, before.SyncJob.FinishedAt = "succeeded", &finished
	check("sync completion")
	findingExec(t, s, "UPDATE hub_accounts SET username='sample-renamed'")
	check("account rename")
	sync(13, "later")
	check("check-in and another sync")
	if err := s.RetireMachine(id, minute(14)); err != nil {
		t.Fatal(err)
	}
	check("retirement")
	if err := s.UnretireMachine(id, minute(15)); err != nil {
		t.Fatal(err)
	}
	check("restoration")
	findingExec(t, s, "UPDATE machine_registry SET display_name='sample-host-2' WHERE machine_id=?", id)
	before.DisplayName = "sample-host-2"
	check("device rename")
}

func TestFindingClosureBackfill(t *testing.T) {
	s, id, at := findingFixture(t)
	// An existing registration has a closed item and requests on both sides of it.
	for i, job := range []string{"before", "during", "after"} {
		when := fmtTime(at.Add(time.Duration(i-1) * time.Hour))
		findingExec(t, s, "INSERT INTO desired_state VALUES(?,'machine',?,'device','sync',?,'{}',?,'operator')", job, id, i, when)
		findingExec(t, s, "INSERT INTO jobs(job_id,machine_id,desired_id,revision,state,created_at) VALUES(?,?,?,?,'not_started',?)", job, id, job, i, when)
	}
	findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at,resolved_at,resolution)
 VALUES(?,'disk|disk.space|','disk','disk.space','',?,2,?,?,'cleared')`, id, fmtTime(at), fmtTime(at.Add(10*time.Minute)), fmtTime(at.Add(5*time.Minute)))
	findingExec(t, s, "DELETE FROM finding_closures")
	findingExec(t, s, schemaSQL)
	items, _, _, err := s.ListFindings(at.Add(2*time.Hour), FindingFilter{Status: "resolved"})
	if err != nil || len(items) != 1 || items[0].SyncJob == nil || items[0].SyncJob.JobID != "during" {
		t.Fatal("expected the request at first sighting", err)
	}
	if _, err := s.Prune(at.AddDate(0, 0, 91), DefaultRetention(), false); err != nil {
		t.Fatal(err)
	}
	findingCount(t, s, 0, "finding_closures")
}

func TestFindingClosureDecision(t *testing.T) {
	for _, stage := range []string{"same-second retirement", "decision pruning"} {
		t.Run(stage, func(t *testing.T) {
			s, id, at := findingFixture(t)
			first := at.Add(-10 * time.Minute)
			if stage == "decision pruning" {
				first = at.AddDate(0, 0, -91)
			}
			findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,'disk|disk.space|','disk','disk.space','',?,2,?)`, id, fmtTime(first), fmtTime(first))
			seedFindingDecision(t, s, "disk.space", first)
			if stage == "decision pruning" {
				findingExec(t, s, "UPDATE finding_decisions SET ended_at=until,end_reason='expired'")
			}
			findingExec(t, s, "UPDATE finding_items SET resolved_at=?,resolution='cleared',changed_at=?", fmtTime(at.Add(-5*time.Minute)), fmtTime(at))
			read := func() *FindingDecision {
				t.Helper()
				items, _, _, err := s.ListFindings(at, FindingFilter{Status: "resolved"})
				if err != nil || len(items) != 1 || items[0].LastDecision == nil {
					t.Fatal("missing last decision", err)
				}
				return items[0].LastDecision
			}
			before := read()
			if stage == "same-second retirement" {
				if err := s.RetireMachine(id, at); err != nil {
					t.Fatal(err)
				}
			} else if _, err := s.Prune(at.AddDate(0, 0, 1), DefaultRetention(), false); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, read()) {
				t.Error("last decision changed after closure")
			}
		})
	}
}

func TestFindingClosureAtRetirement(t *testing.T) {
	for _, reason := range []string{"retired", "expired"} {
		t.Run(reason, func(t *testing.T) {
			s, id, at := findingFixture(t)
			diskTick(t, s, id, at, 10)
			diskTick(t, s, id, at.Add(5*time.Minute), 10)
			seedFindingDecision(t, s, "disk.space", at.Add(6*time.Minute))
			retired := at.Add(10 * time.Minute)
			ended := retired
			if reason == "expired" {
				ended = at.Add(24*time.Hour + 6*time.Minute)
				retired = ended.Add(time.Minute)
			}
			if err := s.RetireMachine(id, retired); err != nil {
				t.Fatal(err)
			}
			items, _, _, err := s.ListFindings(retired, FindingFilter{Status: "resolved", Code: "disk.space"})
			if err != nil || len(items) != 1 || items[0].Resolution != "retired" {
				t.Fatal("missing retired item", err)
			}
			d := items[0].LastDecision
			if d == nil || d.EndReason != reason || d.EndedAt == nil || !d.EndedAt.Equal(ended) {
				t.Error("wrong decision end at retirement")
			}
		})
	}
}
