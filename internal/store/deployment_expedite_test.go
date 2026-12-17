package store

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
)

// expediteFixture is a canary that finished on a Friday afternoon at the
// Hub, read on the Monday afternoon after: everything but the wait is met
// unless coverage is false, which leaves no healthy evidence received
// after the canary finished. Business days are counted in the Hub host's
// own zone, as every Stable write does.
func expediteFixture(t *testing.T, s *Store, coverage bool, stableTargets ...NewDeploymentTarget) (NewDeployment, time.Time) {
	t.Helper()
	zoneData, err := os.ReadFile("/etc/localtime")
	if err != nil {
		t.Fatal(err)
	}
	hubLocal, err := time.LoadLocationFromTZData("Hub local", zoneData)
	if err != nil {
		t.Fatal(err)
	}
	finished := time.Date(2026, 9, 4, 16, 0, 0, 0, hubLocal) // Friday afternoon at the Hub.
	now := time.Date(2026, 9, 7, 16, 0, 0, 0, hubLocal)      // Monday afternoon at the Hub.
	if _, err := s.DB().Exec(`UPDATE canary_evidence_epoch SET started_at=? WHERE singleton=1`,
		fmtTime(finished.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	s.nowFn = func() time.Time { return finished }
	addRolloutMachine(t, s, "cnode", "samplehub1", false)
	if !coverage {
		// Reported before the canary, never after it.
		observePromoteMachine(t, s, "cnode", "2026.9.2", finished.Add(-30*time.Minute))
	}
	digest := strings.Repeat("a", 64)
	canary, jobs := createPromoteDeployment(t, s, "canary", "2026.9.2", digest, "",
		[]NewDeploymentTarget{{MachineID: "cnode", BatchNo: 1}})
	setPromoteJobState(t, s, jobs["cnode"], deploy.Succeeded, finished)
	finishPromoteDeployment(t, s, canary.DeploymentID, DeploymentRunning, finished)
	s.nowFn = func() time.Time { return now }
	if coverage {
		establishPromoteCoverage(t, s, "cnode", "samplehub1", "2026.9.2", finished, now)
	}
	if len(stableTargets) == 0 {
		stableTargets = []NewDeploymentTarget{{MachineID: "cnode", BatchNo: 1}}
	}
	for _, target := range stableTargets {
		if target.MachineID != "cnode" {
			continue
		}
		// The canary machine joins Stable only when the Stable plan names it;
		// a plan must cover every machine in the channel.
		if err := s.SetMachineChannel("cnode", "stable"); err != nil {
			t.Fatal(err)
		}
	}
	return NewDeployment{
		Channel: "stable", ResourceKind: "openclaw", ResourceID: "openclaw",
		Spec:      `{"kind":"openclaw","version":"2026.9.2","artifact":{"sha256":"` + digest + `"}}`,
		BatchSize: 1, CreatedBy: "admin-subject",
		Targets: stableTargets,
		Job:     NewJob{ArtifactDigest: "sha256:" + digest, ExecutionTimeout: 600},
	}, now
}

// addStableOnlyMachine is a Stable target that was not in the canary, so
// its own job never touches the canary's evidence.
func addStableOnlyMachine(t *testing.T, s *Store, id string, at time.Time) {
	t.Helper()
	addRolloutMachine(t, s, id, "sample-"+id, false)
	observePromoteMachine(t, s, id, "2026.9.2", at)
	if err := s.SetMachineChannel(id, "stable"); err != nil {
		t.Fatal(err)
	}
}

func expediteRequest(key, reason string) OperatorDeploymentRequest {
	return OperatorDeploymentRequest{
		PreviewDigest: operatorDeploymentTestPreviewDigest, IdempotencyKey: key,
		ConfirmChannel: "stable", ConfirmVersion: "2026.9.2",
		RequestDigest: "sha256:" + key, Audit: AuditEntry{SourceAddr: "test", Reason: reason},
	}
}

func preparedExpedite(n NewDeployment) OperatorDeploymentPrepare {
	return func() (OperatorDeploymentPrepared, error) {
		return OperatorDeploymentPrepared{CurrentPreviewDigest: operatorDeploymentTestPreviewDigest, Deployment: n}, nil
	}
}

func requireDeploymentRejection(t *testing.T, err error, code string) {
	t.Helper()
	var rejection *OperatorRequestError
	if !errors.As(err, &rejection) || rejection.Code != code || !rejection.Audited {
		t.Fatalf("err=%v, want audited %s", err, code)
	}
}

func TestOperatorExpediteSkipsOnlyTheWaitAndRecordsWhoAndWhy(t *testing.T) {
	s := rolloutStore(t)
	n, now := expediteFixture(t, s, true)
	decisions, err := s.PreviewStableOpenClawExpedite("2026.9.2", n.Job.ArtifactDigest, now)
	if err != nil || decisions.Plain.Allowed || decisions.Plain.EarliestAt.IsZero() ||
		!decisions.Expedite.Allowed || !decisions.Expedite.SoakSkipped ||
		!decisions.Expedite.SkippedUntil.Equal(decisions.Plain.EarliestAt) {
		t.Fatalf("plain=%s expedite=%s err=%v", decisions.Plain.Summary(), decisions.Expedite.Summary(), err)
	}

	// The plain create still waits.
	before := deploymentWriteCounts(t, s)
	createReq := expediteRequest("plain-create", "")
	createReq.Audit.Reason = "roll out"
	_, err = s.ApplyOperatorDeploymentCreate(createReq, preparedExpedite(n))
	requireDeploymentRejection(t, err, OperatorCodeDeploymentPromotionBlocked)
	assertDeploymentWriteCounts(t, s, before)

	const reason = "Security fix the vendor asked us to ship today"
	req := expediteRequest("expedite-key", reason)
	calls := 0
	prepare := func() (OperatorDeploymentPrepared, error) {
		calls++
		return preparedExpedite(n)()
	}
	result, err := s.ApplyOperatorDeploymentExpedite(req, prepare)
	if err != nil || result.Replayed || !result.Audited || result.Deployment.Channel != "stable" ||
		result.OpenedBatch != 1 || len(result.Jobs) != 1 || result.Jobs[0].MachineID != "cnode" {
		t.Fatalf("expedite result=%+v err=%v", result, err)
	}
	expedite, found, err := s.DeploymentExpediteByID(result.Deployment.DeploymentID)
	if err != nil || !found {
		t.Fatalf("expedite record found=%v err=%v", found, err)
	}
	if expedite.CanaryDeploymentID != decisions.Expedite.CanaryDeploymentID() || expedite.Reason != reason ||
		expedite.ApprovedBy != "admin-subject" || !expedite.ApprovedAt.Equal(now.UTC().Truncate(time.Second)) ||
		expedite.SkippedBusinessDays != decisions.Expedite.SoakBusinessDays() ||
		!expedite.SkippedUntil.Equal(decisions.Plain.EarliestAt) || expedite.InheritedFrom != "" {
		t.Fatalf("expedite record=%+v", expedite)
	}
	var audits int
	if err := s.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action=? AND outcome='ok'
 AND subject=? AND reason=?`, string(AuditDeploymentExpedite), result.Deployment.DeploymentID, reason).
		Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("expedite audits=%d err=%v", audits, err)
	}

	replayed, err := s.ApplyOperatorDeploymentExpedite(req, prepare)
	if err != nil || !replayed.Replayed || replayed.Deployment.DeploymentID != result.Deployment.DeploymentID || calls != 1 {
		t.Fatalf("replay=%+v calls=%d err=%v", replayed, calls, err)
	}
	// The same key on plain create is another operation.
	conflict := req
	_, err = s.ApplyOperatorDeploymentCreate(conflict, prepare)
	requireDeploymentRejection(t, err, OperatorCodeIdempotencyConflict)

	// A receipt whose expedite record is gone is not replayed.
	if _, err := s.DB().Exec(`DELETE FROM deployment_expedites WHERE deployment_id=?`,
		result.Deployment.DeploymentID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyOperatorDeploymentExpedite(req, prepare); err == nil ||
		!strings.Contains(err.Error(), "idempotency cache is invalid") {
		t.Fatalf("replay without its expedite record err=%v", err)
	}
}

func TestOperatorExpediteRefusesWithoutReasonOrWhenTheWaitIsOver(t *testing.T) {
	t.Run("reason", func(t *testing.T) {
		s := rolloutStore(t)
		n, _ := expediteFixture(t, s, true)
		for i, reason := range []string{"", "   ", " padded reason", strings.Repeat("x", 501)} {
			before := deploymentWriteCounts(t, s)
			calls := 0
			_, err := s.ApplyOperatorDeploymentExpedite(expediteRequest("no-reason-"+string(rune('a'+i)), reason),
				func() (OperatorDeploymentPrepared, error) {
					calls++
					return preparedExpedite(n)()
				})
			requireDeploymentRejection(t, err, OperatorCodeReasonRequired)
			if calls != 0 {
				t.Fatalf("reason %q reached prepare", reason)
			}
			assertDeploymentWriteCounts(t, s, before)
		}
	})
	t.Run("wait over", func(t *testing.T) {
		s := rolloutStore(t)
		n, now := expediteFixture(t, s, true)
		decisions, err := s.PreviewStableOpenClawExpedite("2026.9.2", n.Job.ArtifactDigest, now)
		if err != nil {
			t.Fatal(err)
		}
		later := decisions.Plain.EarliestAt.Add(time.Hour)
		s.nowFn = func() time.Time { return later }
		establishPromoteCoverage(t, s, "cnode", "samplehub1", "2026.9.2", now.Add(-72*time.Hour), later)
		before := deploymentWriteCounts(t, s)
		_, err = s.ApplyOperatorDeploymentExpedite(expediteRequest("not-needed", "urgent fix"), preparedExpedite(n))
		requireDeploymentRejection(t, err, OperatorCodeDeploymentExpediteNotNeeded)
		assertDeploymentWriteCounts(t, s, before)
	})
}

// The expedite skips the wait and nothing else. No healthy evidence after
// the canary, or a silent failure since, still refuses it.
func TestOperatorExpediteKeepsEveryOtherGateCondition(t *testing.T) {
	for _, tc := range []struct {
		name     string
		coverage bool
		silent   bool
		want     string
	}{
		// The canary machine last reported before the canary finished.
		{name: "no evidence after the canary", want: "samplehub1"},
		{name: "silent failure", coverage: true, silent: true, want: "seen after the canary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := rolloutStore(t)
			n, now := expediteFixture(t, s, tc.coverage)
			if tc.silent {
				if recorded, err := s.RecordCanarySilentFailure("cnode", "seen after the canary", now.Add(-time.Hour)); err != nil || !recorded {
					t.Fatalf("record silent failure=%v err=%v", recorded, err)
				}
			}
			decisions, err := s.PreviewStableOpenClawExpedite("2026.9.2", n.Job.ArtifactDigest, now)
			if err != nil || decisions.Expedite.Allowed ||
				!strings.Contains(decisions.Expedite.Summary(), tc.want) ||
				strings.Contains(decisions.Expedite.Summary(), "business day") {
				t.Fatalf("expedite=%s err=%v", decisions.Expedite.Summary(), err)
			}
			before := deploymentWriteCounts(t, s)
			_, err = s.ApplyOperatorDeploymentExpedite(expediteRequest("floor", "urgent fix"), preparedExpedite(n))
			requireDeploymentRejection(t, err, OperatorCodeDeploymentPromotionBlocked)
			assertDeploymentWriteCounts(t, s, before)
		})
	}
}

func TestExpeditedDeploymentOpensLaterBatchesOnlyForItsCanary(t *testing.T) {
	for _, tc := range []struct {
		name        string
		otherCanary bool
	}{
		{name: "same canary opens the next batch"},
		{name: "a different canary brings the wait back", otherCanary: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := rolloutStore(t)
			n, now := expediteFixture(t, s, true,
				NewDeploymentTarget{MachineID: "onode", BatchNo: 1},
				NewDeploymentTarget{MachineID: "cnode", BatchNo: 2})
			addStableOnlyMachine(t, s, "onode", now)
			result, err := s.ApplyOperatorDeploymentExpedite(expediteRequest("two-batch", "urgent fix"), preparedExpedite(n))
			if err != nil || len(result.Jobs) != 1 || result.Jobs[0].MachineID != "onode" {
				t.Fatalf("expedite result=%+v err=%v", result, err)
			}
			setPromoteJobState(t, s, result.Jobs[0], deploy.Succeeded, now)
			if tc.otherCanary {
				// Stand-in for a newer canary: the record no longer names the
				// canary the gate judges.
				if _, err := s.DB().Exec(`UPDATE deployment_expedites SET canary_deployment_id=deployment_id
 WHERE deployment_id=?`, result.Deployment.DeploymentID); err != nil {
					t.Fatal(err)
				}
			}
			before := deploymentWriteCounts(t, s)
			jobs, err := s.OpenDeploymentBatch(result.Deployment.DeploymentID, 2, now)
			if tc.otherCanary {
				if !errors.Is(err, ErrPromoteLocked) {
					t.Fatalf("batch 2 jobs=%+v err=%v, want the wait", jobs, err)
				}
				assertDeploymentWriteCounts(t, s, before)
				return
			}
			if err != nil || len(jobs) != 1 || jobs[0].MachineID != "cnode" {
				t.Fatalf("batch 2 jobs=%+v err=%v", jobs, err)
			}
		})
	}
}

func TestRetryOfExpeditedDeploymentInheritsTheExpedite(t *testing.T) {
	for _, tc := range []struct {
		name       string
		dropParent bool
	}{
		{name: "inherits"},
		{name: "parent without an expedite waits", dropParent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := rolloutStore(t)
			n, now := expediteFixture(t, s, true, NewDeploymentTarget{MachineID: "onode", BatchNo: 1})
			addStableOnlyMachine(t, s, "onode", now)
			parent, err := s.ApplyOperatorDeploymentExpedite(expediteRequest("parent", "urgent fix"), preparedExpedite(n))
			if err != nil {
				t.Fatal(err)
			}
			setRolloutJobTerminal(t, s, parent.Jobs[0], deploy.Failed)
			if changed, err := s.SetDeploymentState(parent.Deployment.DeploymentID, DeploymentRunning, DeploymentPaused, now); err != nil || !changed {
				t.Fatalf("pause parent changed=%v err=%v", changed, err)
			}
			if tc.dropParent {
				if _, err := s.DB().Exec(`DELETE FROM deployment_expedites WHERE deployment_id=?`,
					parent.Deployment.DeploymentID); err != nil {
					t.Fatal(err)
				}
			}
			stored, err := s.Deployment(parent.Deployment.DeploymentID)
			if err != nil {
				t.Fatal(err)
			}
			revision, opened := stored.ControlRevision, 1
			retry := n
			retry.CreatedBy = "operator-subject"
			retry.RetryOf = stored.DeploymentID
			req := OperatorDeploymentRequest{
				DeploymentID: stored.DeploymentID, PreviewDigest: operatorDeploymentTestPreviewDigest,
				ExpectedControlRevision: &revision, ExpectedOpenedBatch: &opened,
				ConfirmChannel: "stable", ConfirmVersion: "2026.9.2",
				IdempotencyKey: "retry", RequestDigest: "sha256:retry",
				Audit: AuditEntry{SourceAddr: "test", Reason: "retry failures"},
			}
			before := deploymentWriteCounts(t, s)
			child, err := s.ApplyOperatorDeploymentRetry(req, func() (OperatorDeploymentPrepared, error) {
				return OperatorDeploymentPrepared{
					CurrentPreviewDigest: req.PreviewDigest, Deployment: retry,
					TerminalFailureMachineIDs: []string{"onode"},
				}, nil
			})
			if tc.dropParent {
				requireDeploymentRejection(t, err, OperatorCodeDeploymentPromotionBlocked)
				assertDeploymentWriteCounts(t, s, before)
				return
			}
			if err != nil || child.Deployment.RetryOf != stored.DeploymentID {
				t.Fatalf("retry=%+v err=%v", child, err)
			}
			inherited, found, err := s.DeploymentExpediteByID(child.Deployment.DeploymentID)
			if err != nil || !found || inherited.InheritedFrom != stored.DeploymentID ||
				inherited.Reason != "urgent fix" || inherited.ApprovedBy != "admin-subject" {
				t.Fatalf("inherited=%+v found=%v err=%v", inherited, found, err)
			}
		})
	}
}
