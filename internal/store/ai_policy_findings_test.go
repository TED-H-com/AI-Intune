package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/state"
)

func newAIFindingsFixture(t *testing.T) (*aiFixture, *aipolicy.Verified) {
	t.Helper()
	f := newAIFixture(t)
	f.sign()
	f.publish(aiTestDraft)
	f.assign(f.id, "role", 1)
	return f, f.issue("client", "managed", "machine", nil)
}

func aiSecretCheck(v *aipolicy.Verified) *model.AIFileCheck {
	c := aiTestFileCheck(v.Envelope.IssueRevision, v.Digest)
	c.Files[0].Secret = model.AIFileSecret{Status: "found", Categories: []string{"token_prefix"}, Count: 1}
	return c
}

const aiSecretKey = "config|config.ai-file-secret|claude-code/managed-settings@0123456789ab"

func (f *aiFixture) checkFindings(want ...string) *state.AIPolicyFacts {
	f.t.Helper()
	facts, err := f.s.Facts(f.id, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	var got []string
	for _, finding := range state.Derive(facts).Findings {
		if strings.HasPrefix(finding.Code, "config.ai-") {
			got = append(got, finding.Key())
		}
	}
	if !slices.Equal(got, want) {
		f.t.Fatalf("AI findings = %v, want %v", got, want)
	}
	return facts.AIPolicy
}

func TestAIFileDriftFindingLifecycle(t *testing.T) {
	f, issue := newAIFindingsFixture(t)
	apply := aiTestApply(issue.Envelope.IssueRevision, issue.Digest)
	apply.Status.State, apply.Status.Files[1].Result = "partial", "drifted"
	apply.Status.Files[1].Version = restoreVersion
	f.observe(apply, nil)
	f.checkFindings("config|config.ai-file-drifted|claude-code/managed-settings")

	tick := func(after time.Duration) {
		t.Helper()
		f.now = f.now.Add(after)
		f.check(true, acceptedAI(issue))
		if err := f.s.ReconcileFleet(f.now); err != nil {
			t.Fatal(err)
		}
	}
	read := func() FindingItem {
		t.Helper()
		items, _, _, err := f.s.ListFindings(f.now, FindingFilter{Machine: f.id, Code: "config.ai-file-drifted"})
		if err != nil || len(items) != 1 || items[0].Subject != "claude-code/managed-settings" {
			t.Fatalf("drift items = %+v, err = %v", items, err)
		}
		return items[0]
	}
	tick(time.Second)
	tick(findingDelay)
	open := read()
	if open.Status != "needs-action" || open.EvidenceState != "current" {
		t.Fatalf("expected current drift, got %+v", open)
	}

	f.now = f.now.Add(time.Second)
	apply.Status.State, apply.Status.Files[1].Result = "applied", "applied"
	f.observe(apply, aiTestFileCheck(issue.Envelope.IssueRevision, issue.Digest))
	f.checkFindings()
	absent := f.now
	tick(0)
	tick(findingDelay - time.Second)
	if item := read(); item.Status != "needs-action" || item.EvidenceState != "clearing" ||
		item.AbsentSince == nil || !item.AbsentSince.Equal(absent) || item.ClearsAfter == nil || !item.ClearsAfter.Equal(absent.Add(findingDelay)) {
		t.Fatalf("expected drift to be clearing, got %+v", item)
	}
	tick(time.Second)
	if item := read(); item.ItemID != open.ItemID || item.Status != "resolved" || item.Resolution != "cleared" ||
		item.ResolvedAt == nil || !item.ResolvedAt.Equal(absent) || !item.ChangedAt.Equal(f.now) {
		t.Fatalf("expected drift to clear after the delay, got %+v", item)
	}
}

func TestAIPolicyFactsRefresh(t *testing.T) {
	f, first := newAIFindingsFixture(t)
	f.now = f.now.Add(time.Second)
	f.check(true, acceptedAI(first))
	f.observe(aiTestApply(first.Envelope.IssueRevision, first.Digest), aiSecretCheck(first))
	facts := f.checkFindings(aiSecretKey)
	if !facts.Managed || len(facts.Files) != len(model.AIFileIDs) {
		t.Fatal("expected one entry per managed file")
	}
	for i, id := range model.AIFileIDs {
		if facts.Files[i].FileID != id {
			t.Fatalf("file %d = %q, want %q", i, facts.Files[i].FileID, id)
		}
	}
	if facts.Files[0].Result != "applied" || facts.Files[1].Result != "" || facts.Files[2].Result != "adopted" {
		t.Fatal("helper results do not match the file IDs")
	}

	f.now = f.now.Add(24 * time.Hour)
	second := f.issue("client", "managed", "machine", acceptedAI(first))
	if f.checkFindings(aiSecretKey).Files[2].Result != "adopted" {
		t.Fatal("refresh discarded the earlier helper status")
	}
	f.now = f.now.Add(time.Second)
	f.observe(nil, aiTestFileCheck(second.Envelope.IssueRevision, second.Digest))
	if file := f.checkFindings().Files[0]; file.Secret != "none" || file.Token != "" {
		t.Fatal("clean check did not clear the credential evidence")
	}
}

func TestAIPolicyFactsRoleChange(t *testing.T) {
	f, first := newAIFindingsFixture(t)
	apply := aiTestApply(first.Envelope.IssueRevision, first.Digest)
	apply.Status.State = "partial"
	apply.Status.Files[0].Result = "symlink"
	f.observe(apply, aiSecretCheck(first))
	f.checkFindings(aiSecretKey, "config|config.ai-file-unsafe|clawctl/ai-role")

	f.publish(`{"schema":"ai-role/v1","role":"client"}`)
	f.assign(f.id, "role", 2)
	if f.checkFindings() != nil {
		t.Fatal("outdated issue supplied facts before the next check-in")
	}
	f.now = f.now.Add(time.Second)
	second := f.issue("client", "managed", "machine", acceptedAI(first))
	if second.Envelope.RoleRevision != 2 || f.checkFindings() == nil {
		t.Fatal("missing facts for the new role revision")
	}
}

func TestAIPolicyFactsRejections(t *testing.T) {
	f, issue := newAIFindingsFixture(t)
	report := &model.AIPolicyReport{State: "rejected", Error: "key_mismatch", RejectedDigest: issue.Digest}
	f.now = f.now.Add(time.Second)
	f.check(true, report)
	const agent = "config|config.ai-policy-rejected|envelope"
	if f.checkFindings(agent).EnvelopeRejected != "key_mismatch" {
		t.Fatal("missing agent rejection code")
	}
	f.now = f.now.Add(24 * time.Hour)
	f.issue("client", "managed", "machine", report)
	f.checkFindings(agent)
	f.now = f.now.Add(time.Second)
	report.RejectedDigest = digestOf("unknown")
	f.check(true, report)
	if facts := f.checkFindings(); facts == nil || facts.EnvelopeRejected != "" {
		t.Fatal("unknown rejection digest affected the current issue")
	}

	const helper = "config|config.ai-policy-rejected|helper"
	apply := aiTestApply(0, "")
	apply.Status.State, apply.Status.Error, apply.Status.Files = "rejected", "machine_mismatch", nil
	apply.Helper = model.AIHelperConfigUnusable
	f.observe(apply, nil)
	if f.checkFindings(helper).HelperRejected != "config_invalid" {
		t.Fatal("unusable configuration must take precedence")
	}
	f.now = f.now.Add(time.Second)
	apply.Helper = model.AIHelperInstalled
	f.observe(apply, nil)
	if f.checkFindings(helper).HelperRejected != "machine_mismatch" {
		t.Fatal("missing helper rejection code")
	}
	f.now = f.now.Add(time.Second)
	f.check(false, nil)
	if f.checkFindings() != nil {
		t.Fatal("agent without AI policy support supplied facts")
	}
}

func TestAIPolicyFactsExecution(t *testing.T) {
	f, managed := newAIFindingsFixture(t)
	f.observe(nil, aiSecretCheck(managed))
	f.checkFindings(aiSecretKey)
	f.exec("UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id=?", f.id)
	f.now = f.now.Add(time.Second)
	monitor := f.issue("client", "monitor_only", "machine", acceptedAI(managed))
	if facts := f.checkFindings(); facts == nil || facts.Managed {
		t.Fatal("expected monitor-only facts")
	}
	f.observe(nil, aiSecretCheck(monitor))
	f.checkFindings(aiSecretKey)
}

func TestAIPolicyFactsRevocation(t *testing.T) {
	f, role := newAIFindingsFixture(t)
	f.assign(f.id, "none", 0)
	f.now = f.now.Add(time.Second)
	revoked := f.issue("", "managed", "machine", acceptedAI(role))
	apply := aiTestApply(revoked.Envelope.IssueRevision, revoked.Digest)
	apply.Status.State, apply.Status.Files[0].Result = "partial", "write_failed"
	f.observe(apply, aiSecretCheck(revoked))
	facts := f.checkFindings()
	if facts == nil || facts.Files[0].PathState != "" || facts.Files[2].Result != "" {
		t.Fatal("pending revocation must have facts without file evidence")
	}
	f.now = f.now.Add(time.Second)
	f.check(true, acceptedAI(revoked))
	f.observe(aiTestApply(revoked.Envelope.IssueRevision, revoked.Digest), nil)
	if f.checkFindings() != nil {
		t.Fatal("completed revocation supplied facts")
	}
}

func TestAIPolicyFactsLookupErrors(t *testing.T) {
	failure := errors.New("issue lookup failed")
	lookup := func(string) (bool, error) { return false, failure }
	latest := AIPolicyIssue{Revision: 2, RoleDigest: "current", Execution: "managed"}
	e := EffectiveAIRole{Digest: latest.RoleDigest}
	older := digestOf("older")
	for _, m := range []aiMachine{
		{report: model.AIPolicyReport{State: "rejected", RejectedDigest: older, Error: "expired"}},
		{check: aiTestFileCheck(1, older)},
		{apply: aiTestApply(1, older)},
	} {
		m.latest, m.execution, m.capable = latest, latest.Execution, true
		if _, err := m.policyFacts(e, lookup); !errors.Is(err, failure) {
			t.Errorf("lookup error = %v, want %v", err, failure)
		}
	}
}

func TestAIPolicyFactsReadError(t *testing.T) {
	f, issue := newAIFindingsFixture(t)
	f.now = f.now.Add(time.Second)
	f.check(true, acceptedAI(issue))
	f.exec("ALTER TABLE ai_policy_machine_state RENAME TO test_ai_state_moved")
	if _, err := f.s.Facts(f.id, f.now); err == nil || !strings.Contains(err.Error(), "store: ai policy facts") {
		t.Fatalf("Facts error = %v, want the AI policy facts error", err)
	}
}

func TestAIPolicyFactsPlan(t *testing.T) {
	f := newAIFixture(t)
	rows, err := f.s.rdb.Query("EXPLAIN QUERY PLAN "+aiIssueRoleQuery, f.id, digestOf("issue"))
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
		if strings.Contains(detail, "ai_policy_issues_digest") {
			indexed = true
		}
	}
	if err := rows.Err(); err != nil || !indexed {
		t.Fatal("expected an indexed lookup by machine and envelope digest", err)
	}
}
