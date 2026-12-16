package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
)

func ringPauseCode(err error) string {
	var opErr *OperatorRequestError
	if errors.As(err, &opErr) {
		return opErr.Code
	}
	return ""
}

func applyRingPause(t *testing.T, s *Store, preview UpdateRingPausePreview, key, by string) (UpdateRingPauseResult, error) {
	t.Helper()
	revision := preview.Revision
	return s.ApplyUpdateRingPause(UpdateRingPauseRequest{
		Ring: preview.Ring, Action: preview.Action, Reason: preview.Reason,
		ExpectedRevision: &revision, PreviewDigest: preview.PreviewDigest, PausedBy: by,
		IdempotencyKey: key, RequestDigest: digestOf(key + "\n" + preview.Action + "\n" + preview.Reason + "\n" + preview.PreviewDigest),
		Audit: AuditEntry{SourceAddr: "127.0.0.1", AuthSubject: by},
	})
}

func TestRingPauseStopsTheNextBatchAndResumeLeavesTheDeploymentPaused(t *testing.T) {
	s := rolloutStore(t)
	d, first := createBatchGuardFixture(t, s, 2)
	reason := "waiting on the OpenClaw 2026.9.3 fix"

	if _, err := s.PreviewUpdateRingPause("canary", UpdateRingActionPause, " "); ringPauseCode(err) != OperatorCodeReasonRequired {
		t.Fatalf("pause preview without a reason err=%v", err)
	}
	if _, err := s.PreviewUpdateRingPause("beta", UpdateRingActionPause, reason); !errors.Is(err, ErrUnknownUpdateRing) {
		t.Fatalf("unknown ring preview err=%v", err)
	}
	preview, err := s.PreviewUpdateRingPause("canary", UpdateRingActionPause, reason)
	if err != nil || !preview.Allowed || len(preview.Blockers) != 0 || preview.Paused || preview.Revision != 1 ||
		preview.Reason != reason || preview.PreviewDigest == "" {
		t.Fatalf("pause preview=%+v err=%v", preview, err)
	}
	if len(preview.Deployments) != 1 || preview.Deployments[0].DeploymentID != d.DeploymentID ||
		preview.Deployments[0].OpenedBatch != 1 || preview.Deployments[0].TotalBatches != 2 ||
		preview.Deployments[0].JobsRunning != 1 {
		t.Fatalf("pause preview deployments=%+v", preview.Deployments)
	}

	stale := preview
	stale.PreviewDigest = "sha256:" + strings.Repeat("0", 64)
	if _, err := applyRingPause(t, s, stale, "ring-pause-stale", "admin:ted"); ringPauseCode(err) != OperatorCodeUpdateRingPreviewStale {
		t.Fatalf("stale digest apply err=%v", err)
	}
	paused, err := applyRingPause(t, s, preview, "ring-pause-1", "admin:ted")
	if err != nil || !paused.Paused || paused.Revision != 2 || paused.PausedBy != "admin:ted" ||
		paused.Reason != reason || paused.PausedAt == nil || paused.Replayed || !paused.Audited ||
		len(paused.Deployments) != 1 || paused.Deployments[0].JobsRunning != 1 {
		t.Fatalf("pause result=%+v err=%v", paused, err)
	}
	replay, err := applyRingPause(t, s, preview, "ring-pause-1", "admin:ted")
	if err != nil || !replay.Replayed || replay.Revision != 2 {
		t.Fatalf("pause replay=%+v err=%v", replay, err)
	}
	other := preview
	other.Reason = reason + " and the docs"
	if _, err := applyRingPause(t, s, other, "ring-pause-1", "admin:ted"); ringPauseCode(err) != OperatorCodeIdempotencyConflict {
		t.Fatalf("reused key with another body err=%v", err)
	}
	ring, err := s.UpdateRingByID("canary")
	if err != nil || !ring.Paused || ring.Revision != 2 || ring.PauseReason != reason || ring.PausedBy != "admin:ted" {
		t.Fatalf("canary ring after pause=%+v err=%v", ring, err)
	}
	again, err := s.PreviewUpdateRingPause("canary", UpdateRingActionPause, "another reason")
	if err != nil || again.Allowed || len(again.Blockers) != 1 || again.Blockers[0] != "ring_already_paused" ||
		again.PauseReason != reason {
		t.Fatalf("second pause preview=%+v err=%v", again, err)
	}
	if _, err := applyRingPause(t, s, again, "ring-pause-2", "admin:ted"); ringPauseCode(err) != OperatorCodeUpdateRingAlreadyPaused {
		t.Fatalf("second pause apply err=%v", err)
	}

	// The job already sent keeps running and finishes; the next batch does
	// not open, and the driver's boundary pause carries the ring's reason.
	now := time.Now().UTC().Truncate(time.Second)
	setRolloutJobTerminal(t, s, first[0], deploy.Succeeded)
	_, openErr := s.OpenDeploymentBatch(d.DeploymentID, 2, now)
	if !errors.Is(openErr, ErrRingPaused) {
		t.Fatalf("open batch in a paused ring err=%v", openErr)
	}
	var ringErr *RingPausedError
	if !errors.As(openErr, &ringErr) || ringErr.RingID != "canary" || ringErr.Reason != reason || ringErr.PausedBy != "admin:ted" {
		t.Fatalf("ring paused error=%#v", openErr)
	}
	kind, deterministic := DeploymentBoundaryPauseKind(openErr)
	if !deterministic || kind != DeploymentPauseRing {
		t.Fatalf("boundary kind=%q deterministic=%v", kind, deterministic)
	}
	changed, err := s.PauseDeploymentAtBoundary(d.DeploymentID, 1, kind, openErr.Error(), now)
	if err != nil || !changed {
		t.Fatalf("ring boundary pause changed=%v err=%v", changed, err)
	}
	view, err := s.DeploymentView(d.DeploymentID, now)
	if err != nil || view.State != DeploymentPaused || view.BoundaryPause == nil ||
		view.BoundaryPause.Kind != DeploymentPauseRing || view.BoundaryPause.Reason != reason {
		t.Fatalf("deployment after ring boundary=%+v err=%v", view, err)
	}
	if _, _, err := s.ContinueDeployment(d.DeploymentID, now); !errors.Is(err, ErrRingPaused) {
		t.Fatalf("continue in a paused ring err=%v", err)
	}
	digest := strings.Repeat("6", 64)
	if _, _, err := s.CreateDeployment(NewDeployment{
		Channel: "canary", ResourceKind: "openclaw", ResourceID: "openclaw-other",
		Spec:      `{"kind":"openclaw","version":"2026.9.2","artifact":{"sha256":"` + digest + `"}}`,
		BatchSize: 1, CreatedBy: "ring-test", Targets: []NewDeploymentTarget{{MachineID: "machine-1", BatchNo: 1}},
		Job: NewJob{ArtifactDigest: "sha256:" + digest, ExecutionTimeout: 600},
	}); !errors.Is(err, ErrRingPaused) {
		t.Fatalf("create in a paused ring err=%v", err)
	}

	resumePreview, err := s.PreviewUpdateRingPause("canary", UpdateRingActionResume, "ignored")
	if err != nil || !resumePreview.Allowed || resumePreview.Reason != "" || resumePreview.Revision != 2 ||
		len(resumePreview.Deployments) != 1 || resumePreview.Deployments[0].DeploymentID != d.DeploymentID ||
		resumePreview.Deployments[0].State != DeploymentPaused {
		t.Fatalf("resume preview=%+v err=%v", resumePreview, err)
	}
	resumed, err := applyRingPause(t, s, resumePreview, "ring-resume-1", "")
	if err != nil || resumed.Paused || resumed.Revision != 3 || resumed.PausedAt != nil || resumed.Reason != "" ||
		len(resumed.Deployments) != 1 || resumed.Deployments[0].DeploymentID != d.DeploymentID {
		t.Fatalf("resume result=%+v err=%v", resumed, err)
	}
	notPaused, err := s.PreviewUpdateRingPause("canary", UpdateRingActionResume, "")
	if err != nil || notPaused.Allowed || len(notPaused.Blockers) != 1 || notPaused.Blockers[0] != "ring_not_paused" {
		t.Fatalf("resume preview on a running ring=%+v err=%v", notPaused, err)
	}
	if _, err := applyRingPause(t, s, notPaused, "ring-resume-2", ""); ringPauseCode(err) != OperatorCodeUpdateRingNotPaused {
		t.Fatalf("resume apply on a running ring err=%v", err)
	}

	// Resume does not restart anything by itself.
	view, err = s.DeploymentView(d.DeploymentID, now)
	if err != nil || view.State != DeploymentPaused || view.BoundaryPause == nil || view.BoundaryPause.Kind != DeploymentPauseRing {
		t.Fatalf("deployment after ring resume=%+v err=%v", view, err)
	}
	continued, jobs, err := s.ContinueDeployment(d.DeploymentID, now.Add(time.Minute))
	if err != nil || continued.State != DeploymentRunning || len(jobs) != 1 {
		t.Fatalf("continue after resume=%+v jobs=%+v err=%v", continued, jobs, err)
	}

	entries, err := s.Audit("", 50)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, entry := range entries {
		if entry.Action == AuditRingPause || entry.Action == AuditRingResume {
			outcome := "rejected"
			if entry.OK {
				outcome = "ok"
			}
			counts[string(entry.Action)+":"+outcome]++
			if entry.Subject != "canary" {
				t.Fatalf("ring audit subject=%q", entry.Subject)
			}
		}
	}
	// pause: stale, applied, replay, conflict, already paused; resume: applied, not paused.
	if counts["ring-pause:ok"] != 2 || counts["ring-pause:rejected"] != 3 ||
		counts["ring-resume:ok"] != 1 || counts["ring-resume:rejected"] != 1 {
		t.Fatalf("ring audit counts=%v", counts)
	}
	events, err := s.HubEventsBetween(time.Time{}, time.Now().UTC().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, event := range events {
		kinds[event.Kind]++
	}
	if kinds[HubUpdateRingPaused] != 1 || kinds[HubUpdateRingResumed] != 1 {
		t.Fatalf("ring hub events=%v", kinds)
	}
}

func TestRingBoundaryPauseIsANoOpOnceTheRingIsResumedAndOtherRingsKeepGoing(t *testing.T) {
	s := rolloutStore(t)
	d, first := createBatchGuardFixture(t, s, 2)
	setRolloutJobTerminal(t, s, first[0], deploy.Succeeded)

	// A paused Stable ring does not hold a Canary deployment.
	stablePreview, err := s.PreviewUpdateRingPause("stable", UpdateRingActionPause, "release freeze")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyRingPause(t, s, stablePreview, "stable-pause", "admin:ted"); err != nil {
		t.Fatal(err)
	}
	canaryPreview, err := s.PreviewUpdateRingPause("canary", UpdateRingActionPause, "short hold")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyRingPause(t, s, canaryPreview, "canary-pause", "admin:ted"); err != nil {
		t.Fatal(err)
	}
	_, openErr := s.OpenDeploymentBatch(d.DeploymentID, 2, time.Now().UTC())
	if !errors.Is(openErr, ErrRingPaused) {
		t.Fatalf("open batch err=%v", openErr)
	}
	resumePreview, err := s.PreviewUpdateRingPause("canary", UpdateRingActionResume, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyRingPause(t, s, resumePreview, "canary-resume", ""); err != nil {
		t.Fatal(err)
	}
	// The driver read the refusal before the resume; writing it now would
	// stop a deployment in a ring that is no longer paused.
	changed, err := s.PauseDeploymentAtBoundary(d.DeploymentID, 1, DeploymentPauseRing, openErr.Error(), time.Now().UTC())
	if err != nil || changed {
		t.Fatalf("stale ring boundary pause changed=%v err=%v", changed, err)
	}
	jobs, err := s.OpenDeploymentBatch(d.DeploymentID, 2, time.Now().UTC())
	if err != nil || len(jobs) != 1 {
		t.Fatalf("open batch after resume jobs=%+v err=%v", jobs, err)
	}
	resumeStable, err := s.PreviewUpdateRingPause("stable", UpdateRingActionResume, "")
	if err != nil || len(resumeStable.Deployments) != 0 {
		t.Fatalf("stable resume preview=%+v err=%v", resumeStable, err)
	}
}
