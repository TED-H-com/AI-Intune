package store

import (
	"encoding/json"
	"fmt"
	"reflect"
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
		{"zero", "deferred", time.Hour, "a", []int64{0}, false},
		{"negative", "deferred", time.Hour, "a", []int64{-1}, false},
		{"duplicate", "deferred", time.Hour, "a", []int64{1, 1}, false},
		{"many", "deferred", time.Hour, "a", make([]int64, AttentionLimit+1), false},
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
	quiet, _, _, err := s.QuietDevices(s.Now(), nil)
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
		findingCount(t, s, 1, `audit_log WHERE action=? AND machine_id=? AND subject='reachability.never-reported' AND reason IS NOT NULL AND idempotency_key IS NOT NULL AND length(request_digest)=71 AND instr(detail,?)>0`, action, id, fmtTime(*r.Until))
	}
	decideFinding(t, s, r, "later")
	quiet, _, _, err = s.QuietDevices(*r.Until, nil)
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
	findingExec(t, s, `CREATE TRIGGER reject_second BEFORE INSERT ON audit_log WHEN NEW.subject='disk.space' BEGIN SELECT RAISE(ABORT,'constraint'); END`)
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
	quiet, _, _, err := s.QuietDevices(s.Now(), nil)
	if err != nil || !quiet[id].Equal(sooner) {
		t.Fatalf("earliest deadline: %v %v", quiet, err)
	}
	findingExec(t, s, "UPDATE finding_items SET severity=4 WHERE item_id=2")
	if quiet, _, _, err = s.QuietDevices(s.Now(), nil); err != nil || len(quiet) > 0 {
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
	if quiet, _, _, err := s.QuietDevices(s.Now(), nil); err != nil || len(quiet) != 0 {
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
	if err != nil || c.Resolved != 1 || c.Quiet != 1 || len(items) != 2 || items[0].Decision == nil || items[1].Message != "" || items[0].SyncJob == nil || items[0].SyncJob.JobID != "current" || items[0].Message == "" || items[0].LastContactAt == nil || !items[0].LastContactAt.Equal(s.Now()) {
		t.Fatalf("returned: %+v %+v %v", items, c, err)
	}
	if items[0].SyncJob.FinishedAt != nil {
		t.Error("queued sync has finish time")
	}
	findingExec(t, s, "UPDATE jobs SET state='succeeded',terminal_at=? WHERE job_id='current'", fmtTime(s.Now()))
	tick(18, 50)
	items, _, _, err = s.ListFindings(s.Now(), FindingFilter{Limit: 10})
	if err != nil || len(items) == 0 || items[0].Message != "" {
		t.Fatalf("absent live key: %+v %v", items, err)
	}
	if j := items[0].SyncJob; j == nil || j.FinishedAt == nil || !j.FinishedAt.Equal(at.Add(17*time.Minute)) {
		t.Errorf("finished sync: %+v", j)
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
	for i := 3; i <= AttentionLimit+1; i++ {
		provider := strconv.Itoa(i)
		findingExec(t, s, `INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?,?,'credential','credential.health',?,?,2,?)`, id, "credential|credential.health|"+provider, provider, fmtTime(s.Now()), fmtTime(s.Now()))
	}
	for i := int64(2); i <= AttentionLimit+1; i++ {
		r.ItemIDs = append(r.ItemIDs, i)
	}
	if _, err := s.PreviewFindings(r); err == nil {
		t.Fatal("accepted more than one section")
	}
	r.ItemIDs = r.ItemIDs[:AttentionLimit]
	decideFinding(t, s, r, "batch")
	findingCount(t, s, AttentionLimit, "finding_decisions WHERE ended_at IS NULL")
	findingCount(t, s, AttentionLimit, "audit_log WHERE action='finding-acknowledge'")
	findingCount(t, s, 1, "audit_log WHERE subject=?", "workload.artifact / "+strings.ReplaceAll(subject, "\x1f", " / "))
	if quiet, _, _, err := s.QuietDevices(s.Now(), nil); err != nil || len(quiet) != 0 {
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

func TestFindingAppliedReceipt(t *testing.T) {
	s, _, ack := decisionFixture(t)
	audit := AuditEntry{AuthSubject: "operator"}
	until := s.Now().Add(2 * time.Hour)
	requests := []FindingRequest{
		{ItemIDs: ack.ItemIDs, Decision: "deferred", Reason: "waiting", Until: &until},
		ack,
		{ItemIDs: ack.ItemIDs, Reopen: true, Reason: "verify"},
	}
	var previous *FindingDecision
	var lastID int64
	var receipts []string
	for i, r := range requests {
		p, err := s.PreviewFindings(r)
		if err != nil || len(p.Items) != 1 {
			t.Fatalf("%s preview: %+v %v", r.Reason, p, err)
		}
		raw, err := json.Marshal(p)
		if err != nil || strings.Contains(string(raw), "replaced_decision") || !reflect.DeepEqual(p.Items[0].CurrentDecision, previous) {
			t.Fatalf("%s preview: %s %v", r.Reason, raw, err)
		}
		r.PreviewDigest = p.PreviewDigest
		requests[i] = r
		out, err := s.ApplyFindings(r, r.Reason, audit)
		if err != nil || len(out.Items) != 1 || out.Replayed || out.PreviewDigest != p.PreviewDigest {
			t.Fatalf("%s apply: %+v %v", r.Reason, out, err)
		}
		var current *FindingDecision
		if !r.Reopen {
			var decision, deadline string
			if err := s.db.QueryRow("SELECT decision_id,decision,until FROM finding_decisions WHERE ended_at IS NULL").Scan(&lastID, &decision, &deadline); err != nil {
				t.Fatal(err)
			}
			if decision != r.Decision || deadline != fmtTime(*r.Until) {
				t.Fatalf("%s row: %s until %s", r.Reason, decision, deadline)
			}
			current = &FindingDecision{
				DecisionID: lastID, Decision: decision, Reason: r.Reason, Actor: audit.AuthSubject, ActorName: audit.AuthSubject,
				DecidedAt: s.Now(), Until: *r.Until, SeverityAtDecision: p.Items[0].Severity,
			}
		}
		item := out.Items[0]
		if item.LastDecisionID != lastID || !reflect.DeepEqual(item.ActiveUntil, r.Until) ||
			!reflect.DeepEqual(item.CurrentDecision, current) || !reflect.DeepEqual(item.ReplacedDecision, previous) {
			t.Errorf("%s: last ID %d, active until %v, current %+v, replaced %+v", r.Reason, item.LastDecisionID, item.ActiveUntil, item.CurrentDecision, item.ReplacedDecision)
		}
		previous = current
		raw, err = json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		receipts = append(receipts, string(raw))
	}
	// Retry all three after reopening, when neither decision is active.
	for i, r := range requests {
		replay, err := s.ApplyFindings(r, r.Reason, audit)
		if err != nil || !replay.Replayed {
			t.Fatalf("%s replay: %+v %v", r.Reason, replay, err)
		}
		replay.Replayed = false
		raw, err := json.Marshal(replay)
		if err != nil || string(raw) != receipts[i] {
			t.Errorf("%s replay changed the receipt: %s %v", r.Reason, raw, err)
		}
	}
}

func TestFindingReplacementReceipt(t *testing.T) {
	s := newTestStore(t)
	const machine = "sample-device"
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	findingExec(t, s, "INSERT INTO machine_registry(machine_id,display_name,created_at) VALUES(?,?,?)", machine, "Dune", fmtTime(at.Add(-time.Hour)))
	findingTick(t, s, at)
	findingTick(t, s, at.Add(5*time.Minute))
	until := s.Now().Add(24 * time.Hour)
	r := FindingRequest{ItemIDs: []int64{1}, Decision: "acknowledged", Reason: "review", Until: &until}
	const actor = "local-user:sample-id"
	findingExec(t, s, "INSERT INTO hub_accounts(account_id,username,password_hash,created_at) VALUES('sample-id','sample-operator','',?)", fmtTime(s.Now()))
	preview := func() FindingReceipt {
		t.Helper()
		p, err := s.PreviewFindings(r)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	apply := func(p FindingReceipt, key string) FindingReceipt {
		t.Helper()
		req := r
		req.PreviewDigest = p.PreviewDigest
		out, err := s.ApplyFindings(req, key, AuditEntry{AuthSubject: actor})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	type decision struct {
		FindingDecision
		Name string `json:"actor_name"`
	}
	check := func(p FindingReceipt, name string) {
		t.Helper()
		var body struct {
			Items []struct {
				Current *decision `json:"current_decision"`
			} `json:"items"`
		}
		raw, err := json.Marshal(p)
		if err != nil || json.Unmarshal(raw, &body) != nil || len(body.Items) != 1 {
			t.Fatal("invalid receipt")
		}
		if name == "" {
			if strings.Contains(string(raw), "current_decision") {
				t.Fatal("unexpected current decision")
			}
			return
		}
		d := body.Items[0].Current
		if d == nil || d.Actor != actor || d.Name != name || d.Reason != r.Reason || d.Decision != r.Decision || !d.Until.Equal(*r.Until) || !d.DecidedAt.Equal(s.Now()) {
			t.Error("missing or incorrect replacement decision for", name)
		}
	}
	initial := preview()
	check(initial, "")
	check(apply(initial, "first"), "sample-operator")
	p := preview()
	check(p, "sample-operator")
	findingExec(t, s, "UPDATE hub_accounts SET username='sample-renamed', disabled_at=?", fmtTime(s.Now()))
	renamed := preview()
	check(renamed, "sample-renamed")
	if renamed.PreviewDigest != p.PreviewDigest {
		t.Fatal("renaming an account changed the digest")
	}
	// The digest must match the original receipt with display fields omitted.
	var legacy struct {
		Action AuditAction `json:"action"`
		Items  []struct {
			ItemID         int64      `json:"item_id"`
			MachineID      string     `json:"machine_id"`
			DisplayName    string     `json:"display_name"`
			FindingKey     string     `json:"finding_key"`
			Severity       int        `json:"severity"`
			ChangedAt      time.Time  `json:"changed_at"`
			LastDecisionID int64      `json:"last_decision_id,omitempty"`
			ActiveUntil    *time.Time `json:"active_until,omitempty"`
		} `json:"items"`
		Until         *time.Time `json:"until,omitempty"`
		PreviewDigest string     `json:"preview_digest"`
		Replayed      bool       `json:"replayed"`
	}
	raw, err := json.Marshal(p)
	if err != nil || json.Unmarshal(raw, &legacy) != nil {
		t.Fatal("invalid preview")
	}
	legacy.PreviewDigest = ""
	raw, err = json.Marshal(struct {
		Receipt any
		Reason  string
	}{legacy, r.Reason})
	if err != nil || digestOf(string(raw)) != p.PreviewDigest {
		t.Fatal("digest inputs changed")
	}
	check(apply(p, "same"), "sample-renamed")
	findingCount(t, s, 1, "finding_decisions WHERE end_reason='replaced'")
	checkNames := func(name string) {
		t.Helper()
		items, _, _, err := s.ListFindings(s.Now(), FindingFilter{})
		if err != nil || len(items) != 1 {
			t.Fatal("list", err)
		}
		_, summary, err := s.OpenFindingSummary(s.Now(), machine)
		if err != nil || len(summary) != 1 {
			t.Fatal("summary", err)
		}
		for _, d := range []any{items[0].Decision, items[0].LastDecision, summary[p.Items[0].FindingKey]} {
			var got decision
			raw, err := json.Marshal(d)
			if err != nil || json.Unmarshal(raw, &got) != nil || got.Name != name || got.Actor != actor {
				t.Error("decision name or stable actor missing", name)
			}
		}
	}
	checkNames("sample-renamed")
	findingExec(t, s, "DELETE FROM hub_accounts WHERE account_id='sample-id'")
	checkNames(actor)
	check(preview(), actor)
}

func TestFindingAuditHistory(t *testing.T) {
	s, _, r := decisionFixture(t)
	findingExec(t, s, "UPDATE finding_items SET code='workload.artifact',subject=?", "worker\x1fout\nput\x7f")
	decideFinding(t, s, r, "first")
	first := fmtTime(*r.Until)
	next := r.Until.Add(time.Hour)
	r.Decision, r.Until = "deferred", &next
	decideFinding(t, s, r, "second")
	decideFinding(t, s, FindingRequest{ItemIDs: r.ItemIDs, Reopen: true, Reason: "resume"}, "third")
	for action, detail := range map[string]string{
		"finding-acknowledge": "item=1 decision=acknowledged until=" + first,
		"finding-defer":       "item=1 decision=deferred until=" + fmtTime(next) + " replaces=acknowledged replaced_until=" + first,
		"finding-reopen":      "item=1 reopened=deferred ended_until=" + fmtTime(next),
	} {
		findingCount(t, s, 1, "audit_log WHERE action=? AND subject='workload.artifact / worker / output' AND detail=?", action, detail)
	}
}

func TestFindingRangeMessages(t *testing.T) {
	for _, tc := range []struct {
		decision string
		days     int
	}{{"acknowledged", 7}, {"deferred", 30}} {
		t.Run(tc.decision, func(t *testing.T) {
			s, _, r := decisionFixture(t)
			r.Decision = tc.decision
			for _, duration := range []bool{true, false} {
				code, msg := "FINDING_UNTIL_INVALID", fmt.Sprintf("Choose a future deadline within %d days.", tc.days)
				if duration {
					n := int64(3599)
					r.Until, r.ForSeconds = nil, &n
					code, msg = "FINDING_DURATION_INVALID", fmt.Sprintf("Choose a duration from 1 hour to %d days.", tc.days)
				} else {
					late := s.Now().AddDate(0, 0, tc.days+1)
					r.Until, r.ForSeconds = &late, nil
				}
				_, err := s.PreviewFindings(r)
				if e, ok := err.(*OperatorRequestError); !ok || e.Code != code || e.Detail != msg {
					t.Errorf("want %s %q, got %v", code, msg, err)
				}
			}
		})
	}
}

func TestFindingScope(t *testing.T) {
	s, first, at := findingFixture(t)
	second := mustEnroll(t, s, "sample-host-2", at.Add(-time.Hour))
	twin := mustEnroll(t, s, "sample-host-2", at.Add(-time.Hour))
	gone := mustEnroll(t, s, "sample-host-3", at.Add(-time.Hour))
	findingTick(t, s, at)
	findingTick(t, s, at.Add(5*time.Minute))
	if err := s.RetireMachine(gone, at.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	now := at.Add(7 * time.Minute)
	s.nowFn = func() time.Time { return now }
	shared := []string{second, twin}
	if twin < second {
		shared = []string{twin, second}
	}
	for _, c := range []struct {
		value   string
		want    []string
		retired bool
	}{
		{first, []string{first}, false},
		{"sample-host-1", []string{first}, false},
		{"sample-host-2", shared, false},
		{"sample-host-3", []string{gone}, true},
		{gone, []string{gone}, true},
		{"sample-host", nil, false},
		{"", nil, false},
	} {
		got, err := s.FindingScope(c.value)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, m := range got {
			ids = append(ids, m.MachineID)
			if m.Retired != c.retired || (m.DisplayName != c.value && m.MachineID != c.value) {
				t.Errorf("scope %q: %+v", c.value, m)
			}
		}
		if strings.Join(ids, ",") != strings.Join(c.want, ",") {
			t.Errorf("scope %q: got %v, want %v", c.value, ids, c.want)
		}
		// The Attention read and the list filter select the same registrations.
		items, totals, err := s.AttentionItems(now, c.value)
		if err != nil {
			t.Fatal(err)
		}
		listed, counts, _, err := s.ListFindings(now, FindingFilter{Machine: c.value})
		if err != nil {
			t.Fatal(err)
		}
		if c.value == "" {
			if len(items) != 4 || len(listed) != 4 {
				t.Errorf("unscoped: %d attention items, %d listed", len(items), len(listed))
			}
			continue
		}
		if len(items) != len(c.want) || len(listed) != len(c.want) || totals != counts.FindingCounts {
			t.Errorf("scope %q: %d attention items %+v, %d listed %+v, want %d", c.value, len(items), totals, len(listed), counts.FindingCounts, len(c.want))
		}
		for _, item := range items {
			if !strings.Contains(strings.Join(c.want, ","), item.MachineID) {
				t.Errorf("scope %q returned %s", c.value, item.MachineID)
			}
		}
	}
}
