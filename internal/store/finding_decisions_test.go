package store

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

func decisionFixture(t *testing.T) (*Store, string, FindingRequest) {
	t.Helper()
	s, id, at := findingFixture(t)
	findingTick(t, s, at)
	findingTick(t, s, at.Add(5*time.Minute))
	until := s.Now().Add(24 * time.Hour)
	return s, id, FindingRequest{ItemIDs: []int64{1}, Decision: "acknowledged", Reason: "review", Until: &until}
}

func decideFinding(t *testing.T, s *Store, r FindingRequest, key string) FindingRequest {
	t.Helper()
	p, err := s.PreviewFindings(r)
	if err != nil {
		t.Fatal(err)
	}
	r.PreviewDigest = p.PreviewDigest
	out, err := s.ApplyFindings(r, key, AuditEntry{AuthSubject: "operator"})
	if err != nil || out.Replayed || out.AppliedAt == nil || out.PreviewDigest != p.PreviewDigest {
		t.Fatalf("apply: %+v %v", out, err)
	}
	return r
}

func TestFindingDecisionBounds(t *testing.T) {
	for _, tc := range []struct {
		name, decision string
		d              time.Duration
		reason         string
		ids            []int64
		ok             bool
	}{
		{"minimum", "acknowledged", time.Hour, "a", []int64{1}, true},
		{"maximum", "acknowledged", 7 * 24 * time.Hour, strings.Repeat("查", 200), []int64{1}, true},
		{"long", "deferred", 30 * 24 * time.Hour, "a", []int64{1}, true},
		{"absolute under an hour", "deferred", time.Hour - time.Second, "a", []int64{1}, true},
		{"too late", "acknowledged", 7*24*time.Hour + time.Second, "a", []int64{1}, false},
		{"too long", "deferred", 30*24*time.Hour + time.Second, "a", []int64{1}, false},
		{"reason", "acknowledged", time.Hour, " ", []int64{1}, false},
		{"over", "acknowledged", time.Hour, strings.Repeat("查", 201), []int64{1}, false},
		{"unknown", "ignored", time.Hour, "a", []int64{1}, false},
		{"missing", "deferred", time.Hour, "a", []int64{1, 999}, false},
		{"empty", "deferred", time.Hour, "a", nil, false},
		{"duplicate", "deferred", time.Hour, "a", []int64{1, 1}, false},
		{"many", "deferred", time.Hour, "a", make([]int64, 51), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, r := decisionFixture(t)
			until := s.Now().Add(tc.d)
			r.Decision, r.Reason, r.ItemIDs, r.Until = tc.decision, tc.reason, tc.ids, &until
			if _, err := s.PreviewFindings(r); (err == nil) != tc.ok {
				t.Fatalf("preview: %v", err)
			}
			r.PreviewDigest = "invalid"
			if _, err := s.ApplyFindings(r, "refused", AuditEntry{AuthSubject: "operator"}); err == nil {
				t.Fatal("invalid apply succeeded")
			}
			for _, table := range []string{"finding_decisions", "operator_idempotency", "audit_log"} {
				findingCount(t, s, 0, table)
			}
		})
	}
}

func TestFindingDecisionLifecycle(t *testing.T) {
	s, id, r := decisionFixture(t)
	first := decideFinding(t, s, r, "ack")
	replay, err := s.ApplyFindings(first, "ack", AuditEntry{AuthSubject: "operator"})
	if err != nil || !replay.Replayed {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	if _, err := s.ApplyFindings(first, "stale", AuditEntry{AuthSubject: "operator"}); err == nil {
		t.Fatal("stale preview accepted")
	}
	first.Reason = "changed"
	if _, err := s.ApplyFindings(first, "ack", AuditEntry{AuthSubject: "operator"}); err == nil {
		t.Fatal("request conflict accepted")
	}
	findingCount(t, s, 1, "operator_idempotency")
	findingCount(t, s, 1, "audit_log")
	findingCount(t, s, 1, "finding_decisions")
	quiet, err := s.QuietDevices(s.Now(), nil)
	if err != nil || !quiet[id].Equal(*r.Until) {
		t.Fatalf("quiet: %v %v", quiet, err)
	}
	r.Decision = "deferred"
	decideFinding(t, s, r, "defer")
	findingCount(t, s, 1, "finding_decisions WHERE end_reason='replaced'")
	reopen := FindingRequest{ItemIDs: r.ItemIDs, Reopen: true, Reason: "check again"}
	decideFinding(t, s, reopen, "reopen")
	if _, err := s.PreviewFindings(reopen); err == nil {
		t.Fatal("reopen without a decision")
	}
	findingCount(t, s, 1, "finding_decisions WHERE end_reason='reopened'")
	findingCount(t, s, 0, "finding_decisions WHERE ended_at IS NULL")
	for _, action := range []string{"finding-acknowledge", "finding-defer", "finding-reopen"} {
		findingCount(t, s, 1, `audit_log WHERE action=? AND machine_id=? AND subject='reachability|reachability.never-reported|' AND reason IS NOT NULL AND idempotency_key IS NOT NULL AND length(request_digest)=71 AND instr(detail,?)>0`, action, id, fmtTime(*r.Until))
	}
	decideFinding(t, s, r, "later")
	quiet, err = s.QuietDevices(*r.Until, nil)
	if err != nil || len(quiet) != 0 {
		t.Fatalf("expired device: %v %v", quiet, err)
	}
	items, counts, _, err := s.ListFindings(*r.Until, FindingFilter{Limit: 10})
	if err != nil || len(items) != 1 || items[0].Decision != nil || items[0].LastDecision == nil || items[0].LastDecision.EndReason != "expired" || counts.NeedsAction != 1 {
		t.Fatalf("expired: %+v %+v %v", items, counts, err)
	}
	findingCount(t, s, 1, "finding_decisions WHERE ended_at IS NULL")
	findingTick(t, s, *r.Until)
	findingCount(t, s, 1, "finding_decisions WHERE end_reason='expired'")
}

func TestFindingAtomicAndStale(t *testing.T) {
	s, id, r := decisionFixture(t)
	findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at) VALUES(?,'disk|disk.space|','disk','disk.space','',?,2,?)`, id, fmtTime(s.Now()), fmtTime(s.Now()))
	r.ItemIDs = []int64{1, 2}
	p, err := s.PreviewFindings(r)
	if err != nil {
		t.Fatal(err)
	}
	r.PreviewDigest = p.PreviewDigest
	audit := AuditEntry{AuthSubject: "operator"}
	if _, err := s.ApplyFindings(r, "", audit); err == nil {
		t.Fatal("no idempotency key")
	}
	findingExec(t, s, `CREATE TRIGGER reject_second BEFORE INSERT ON audit_log WHEN NEW.subject='disk|disk.space|' BEGIN SELECT RAISE(ABORT,'constraint'); END`)
	if _, err := s.ApplyFindings(r, "both", audit); err == nil {
		t.Fatal("partial write")
	}
	findingExec(t, s, "DROP TRIGGER reject_second")
	findingExec(t, s, "UPDATE finding_items SET severity=3 WHERE item_id=2")
	if _, err := s.ApplyFindings(r, "stale", audit); err == nil {
		t.Fatal("stale severity")
	}
	for _, table := range []string{"finding_decisions", "operator_idempotency", "audit_log"} {
		findingCount(t, s, 0, table)
	}
	r.PreviewDigest = ""
	decideFinding(t, s, r, "both")
	findingCount(t, s, 2, "audit_log WHERE idempotency_key='both'")
	findingCount(t, s, 2, "finding_decisions WHERE actor='operator'")
	r.ItemIDs = []int64{2}
	sooner := s.Now().Add(2 * time.Hour)
	r.Until = &sooner
	decideFinding(t, s, r, "sooner")
	quiet, err := s.QuietDevices(s.Now(), nil)
	if err != nil || !quiet[id].Equal(sooner) {
		t.Fatalf("earliest deadline: %v %v", quiet, err)
	}
	findingExec(t, s, "UPDATE finding_items SET severity=4 WHERE item_id=2")
	if quiet, err = s.QuietDevices(s.Now(), nil); err != nil || len(quiet) > 0 {
		t.Fatalf("one worsened: %v %v", quiet, err)
	}
	items, counts, _, err := s.ListFindings(s.Now(), FindingFilter{Limit: 10})
	if err != nil || counts.Quiet != 1 || counts.NeedsAction != 1 || items[0].LastDecision == nil || items[0].LastDecision.EndReason != "worsened" {
		t.Fatalf("worsened: %+v %v", items, err)
	}
	findingExec(t, s, "UPDATE finding_items SET resolved_at=?,resolution='cleared' WHERE item_id=2", fmtTime(s.Now()))
	if _, err := s.PreviewFindings(r); err == nil {
		t.Fatal("accepted resolved item")
	}
}

func TestFindingReturnAndEvidence(t *testing.T) {
	s, id, at := findingFixture(t)
	observeAt(t, s, id, at)
	tick := func(min int, free int64) {
		t.Helper()
		diskTick(t, s, id, at.Add(time.Duration(min)*time.Minute), free)
	}
	tick(0, 10)
	tick(5, 10)
	until := at.Add(24 * time.Hour)
	decideFinding(t, s, FindingRequest{Decision: "deferred", Until: &until, ItemIDs: []int64{1}, Reason: "review"}, "disk")
	tick(6, 50)
	tick(11, 50)
	if quiet, err := s.QuietDevices(s.Now(), nil); err != nil || len(quiet) != 0 {
		t.Fatalf("no open items: %v %v", quiet, err)
	}
	for i, kind := range []string{"sync", "sync", "other"} {
		job := []string{"early", "current", "unrelated"}[i]
		when := fmtTime(at.Add(time.Duration(i+11) * time.Minute))
		findingExec(t, s, `INSERT INTO desired_state VALUES(?,'machine',?,'device',?,?,'{}',?,'operator')`, job, id, kind, i, when)
		findingExec(t, s, `INSERT INTO jobs(job_id,machine_id,desired_id,revision,state,created_at) VALUES(?,?,?,?, 'queued',?)`, job, id, job, i, when)
	}
	tick(12, 10)
	tick(17, 10)
	items, c, _, err := s.ListFindings(s.Now(), FindingFilter{Limit: 10})
	if err != nil || c.Resolved != 1 || c.Quiet != 1 || len(items) != 2 || items[0].Decision == nil || items[1].Message != "" || items[0].SyncJob == nil || items[0].SyncJob.JobID != "current" || items[0].Message == "" || items[0].EvidenceAt == nil || !items[0].EvidenceAt.Equal(s.Now()) {
		t.Fatalf("returned: %+v %+v %v", items, c, err)
	}
	tick(18, 50)
	items, _, _, err = s.ListFindings(s.Now(), FindingFilter{Limit: 10})
	if err != nil || len(items) == 0 || items[0].Message != "" {
		t.Fatalf("absent live key: %+v %v", items, err)
	}
	_, c, _, err = s.ListFindings(s.Now().AddDate(0, 0, 15), FindingFilter{Limit: 10})
	if err != nil || c.Resolved != 0 {
		t.Fatalf("old resolved item: %+v %v", c, err)
	}
}

func TestFindingBatchLimitAndAuditKey(t *testing.T) {
	s, id, r := decisionFixture(t)
	subject := "worker\x1f" + strings.Repeat("folder/", 75) + "output"
	key := "workload|workload.artifact|" + subject
	findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,?,'workload','workload.artifact',?,?,2,?)`, id, key, subject, fmtTime(s.Now()), fmtTime(s.Now()))
	for i := 3; i <= 51; i++ {
		provider := strconv.Itoa(i)
		findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,?,'credential','credential.health',?,?,2,?)`, id, "credential|credential.health|"+provider, provider, fmtTime(s.Now()), fmtTime(s.Now()))
	}
	for i := int64(2); i <= 51; i++ {
		r.ItemIDs = append(r.ItemIDs, i)
	}
	if _, err := s.PreviewFindings(r); err == nil {
		t.Fatal("accepted 51 unique items")
	}
	r.ItemIDs = r.ItemIDs[:50]
	decideFinding(t, s, r, "batch")
	findingCount(t, s, 50, "finding_decisions WHERE ended_at IS NULL")
	findingCount(t, s, 50, "audit_log WHERE action='finding-acknowledge'")
	findingCount(t, s, 1, "audit_log WHERE subject=?", key)
	if quiet, err := s.QuietDevices(s.Now(), nil); err != nil || len(quiet) != 0 {
		t.Fatalf("partially quiet: %v %v", quiet, err)
	}
}

func TestFindingReopenPreviewExpires(t *testing.T) {
	s, _, r := decisionFixture(t)
	decideFinding(t, s, r, "ack")
	reopen := FindingRequest{ItemIDs: r.ItemIDs, Reason: "verify", Reopen: true}
	p, err := s.PreviewFindings(reopen)
	if err != nil {
		t.Fatal(err)
	}
	reopen.PreviewDigest = p.PreviewDigest
	expired := *r.Until
	s.nowFn = func() time.Time { return expired }
	if _, err := s.ApplyFindings(reopen, "late", AuditEntry{AuthSubject: "operator"}); err == nil {
		t.Fatal("expired reopen succeeded")
	}
	findingCount(t, s, 1, "finding_decisions WHERE ended_at IS NULL")
	findingCount(t, s, 1, "audit_log")
	findingCount(t, s, 1, "operator_idempotency")
	until := s.Now().Add(24 * time.Hour)
	r.Until = &until
	decideFinding(t, s, r, "renew")
	findingCount(t, s, 1, "finding_decisions WHERE end_reason='expired'")
}

func TestFindingDeadlines(t *testing.T) {
	s, _, r := decisionFixture(t)
	now := s.Now()
	r.Until = nil
	for _, n := range []int64{3599, 604801, 2592001} {
		if n > 604801 {
			r.Decision = "deferred"
		}
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"for_seconds":%d}`, n)), &r); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PreviewFindings(r); err == nil {
			t.Fatal(n)
		}
	}
	r.Decision = "acknowledged"
	seconds := int64(3600)
	r.ForSeconds = &seconds
	both := r
	future := now.Add(2 * time.Hour)
	both.Until = &future
	if _, err := s.PreviewFindings(both); err == nil {
		t.Error("both accepted")
	}
	p, err := s.PreviewFindings(r)
	if err != nil || p.Until == nil || !p.Until.Equal(now.Add(time.Hour)) {
		t.Fatal("duration", err)
	}
	s.nowFn = func() time.Time { return now.Add(10 * time.Minute) }
	a := FindingRequest{Decision: r.Decision, ItemIDs: r.ItemIDs, Reason: r.Reason, PreviewDigest: p.PreviewDigest, Until: p.Until}
	if _, err := s.ApplyFindings(a, "deadline", AuditEntry{AuthSubject: "operator"}); err != nil {
		t.Fatal(err)
	}
	findingCount(t, s, 1, "finding_decisions WHERE until=?", fmtTime(*p.Until))
	a.PreviewDigest = ""
	frac := now.Add(11*time.Minute + time.Millisecond)
	a.Until = &frac
	if p, err := s.PreviewFindings(a); err != nil || p.Until.Nanosecond() != 0 {
		t.Fatal("fraction", err)
	}
	a.Until = &now
	if _, err := s.PreviewFindings(a); err == nil {
		t.Fatal("past accepted")
	}
}
func TestFindingActorRequired(t *testing.T) {
	s, _, r := decisionFixture(t)
	p, err := s.PreviewFindings(r)
	if err != nil {
		t.Fatal(err)
	}
	r.PreviewDigest = p.PreviewDigest
	if _, err := s.ApplyFindings(r, "anonymous", AuditEntry{}); err == nil {
		t.Fatal("empty actor stored")
	}
}
