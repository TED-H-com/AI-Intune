package operator

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

func stableExpeditePlan(sha256 string) DeploymentCreatePreviewRequest {
	return DeploymentCreatePreviewRequest{
		Channel: "stable", Version: deploymentTestVersion, ArtifactSHA256: sha256,
		BatchSize: 1, ExecutionTimeoutSeconds: 600,
	}
}

// A canary that finished two hours ago is still inside the one business day
// wait, whatever the Hub's zone and weekday. The plain create waits; the
// expedite preview skips only that wait, and the apply records who skipped
// it, why and until when.
func TestStableExpediteSkipsOnlyTheWaitAndRecordsIt(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	st, artifactDir, record, canaryID := stableReadyFixture(t, now.Add(-2*time.Hour), now)
	svc := NewWithArtifacts(st, artifactDir)
	plan := stableExpeditePlan(record.SHA256)

	plain, err := svc.PreviewDeploymentCreateContext(ctx, plan, now)
	if err != nil || plain.CreateAllowed || plain.Expedite != nil || plain.Promotion == nil || plain.Promotion.Allowed ||
		!slices.Contains(plain.Blockers, "stable_promotion_locked") {
		t.Fatalf("plain stable preview=%+v err=%v", plain, err)
	}
	preview, err := svc.PreviewDeploymentExpediteContext(ctx, plan, now)
	if err != nil || !preview.CreateAllowed || len(preview.Blockers) != 0 || preview.Promotion == nil ||
		!preview.Promotion.Allowed || preview.Expedite == nil || preview.PreviewDigest == plain.PreviewDigest {
		t.Fatalf("expedite preview=%+v err=%v", preview, err)
	}
	expedite := *preview.Expedite
	if expedite.CanaryDeploymentID == nil || *expedite.CanaryDeploymentID != canaryID || expedite.SoakBusinessDays != 1 ||
		expedite.SkippedUntil == nil || !expedite.SkippedUntil.After(now) || expedite.WaitAlreadyOver {
		t.Fatalf("expedite block=%+v canary=%s", expedite, canaryID)
	}
	canary := plan
	canary.Channel = "canary"
	if _, err := svc.PreviewDeploymentExpediteContext(ctx, canary, now); !errors.Is(err, ErrInvalidDeploymentPreview) {
		t.Fatalf("canary expedite preview err=%v", err)
	}

	const reason = "Security fix the vendor asked us to ship today"
	request := DeploymentCreateApplyRequest{
		DeploymentCreatePreviewRequest: plan, PreviewDigest: preview.PreviewDigest,
		ConfirmChannel: "stable", ConfirmVersion: deploymentTestVersion,
		Reason: reason, IdempotencyKey: "deployment-expedite-1", Actor: verifiedDeploymentActor(),
	}
	// The expedite digest never stands for a plain create.
	asCreate := request
	asCreate.IdempotencyKey = "deployment-expedite-as-create"
	_, err = svc.ApplyDeploymentCreateContext(ctx, asCreate)
	assertDeploymentOperatorCode(t, err, store.OperatorCodeDeploymentPreviewStale, false)
	noReason := request
	noReason.IdempotencyKey, noReason.Reason = "deployment-expedite-no-reason", " "
	_, err = svc.ApplyDeploymentExpediteContext(ctx, noReason)
	assertDeploymentOperatorCode(t, err, store.OperatorCodeReasonRequired, false)
	onCanary := request
	onCanary.IdempotencyKey, onCanary.Channel = "deployment-expedite-canary", "canary"
	if _, err := svc.ApplyDeploymentExpediteContext(ctx, onCanary); !errors.Is(err, ErrInvalidDeploymentAction) {
		t.Fatalf("canary expedite apply err=%v", err)
	}

	result, err := svc.ApplyDeploymentExpediteContext(ctx, request)
	if err != nil || result.Replayed || result.Action != "expedite" || result.Channel != "stable" ||
		result.OpenedBatch != 1 || len(result.Jobs) != 1 || result.Jobs[0].MachineID != "stable-machine" {
		t.Fatalf("expedite=%+v err=%v", result, err)
	}
	assertDeploymentJSONSafe(t, result)
	replayed, err := svc.ApplyDeploymentExpediteContext(ctx, request)
	if err != nil || !replayed.Replayed || replayed.DeploymentID != result.DeploymentID {
		t.Fatalf("replayed=%+v err=%v", replayed, err)
	}

	detail, err := svc.DeploymentDetail(result.DeploymentID, now)
	if err != nil || detail.Expedite == nil {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	got := *detail.Expedite
	if got.CanaryDeploymentID != canaryID || got.Reason != reason || got.ApprovedBy != request.Actor.AuthSubject ||
		got.ApprovedAt.IsZero() || got.SkippedBusinessDays != 1 || !got.SkippedUntil.Equal(*expedite.SkippedUntil) ||
		got.InheritedFrom != nil {
		t.Fatalf("detail expedite=%+v", got)
	}
	canaryDetail, err := svc.DeploymentDetail(canaryID, now)
	if err != nil || canaryDetail.Expedite != nil {
		t.Fatalf("canary detail expedite=%+v err=%v", canaryDetail.Expedite, err)
	}

	entries, err := st.Audit("", 20)
	if err != nil {
		t.Fatal(err)
	}
	fresh, replays := 0, 0
	for _, entry := range entries {
		if entry.Action == store.AuditDeploymentExpedite && entry.OK && entry.Reason == reason &&
			entry.Subject == result.DeploymentID {
			if strings.HasPrefix(entry.Detail, "idempotency replay") {
				replays++
			} else {
				fresh++
			}
		}
		if entry.Action == store.AuditDeploymentCreate && entry.OK {
			t.Fatalf("expedite wrote a successful create audit row: %+v", entry)
		}
	}
	if fresh != 1 || replays != 1 {
		t.Fatalf("expedite audit rows fresh=%d replays=%d entries=%+v", fresh, replays, entries)
	}
}

// A week after the canary the wait is over: the expedite preview says so
// and the apply refuses, because a plain create does the same thing without
// recording a skip.
func TestStableExpediteRefusesWhenTheWaitIsAlreadyOver(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	st, artifactDir, record, canaryID := stableReadyFixture(t, now.Add(-7*24*time.Hour), now)
	svc := NewWithArtifacts(st, artifactDir)
	plan := stableExpeditePlan(record.SHA256)

	plain, err := svc.PreviewDeploymentCreateContext(ctx, plan, now)
	if err != nil || !plain.CreateAllowed {
		t.Fatalf("plain stable preview=%+v err=%v", plain, err)
	}
	preview, err := svc.PreviewDeploymentExpediteContext(ctx, plan, now)
	if err != nil || preview.CreateAllowed || !slices.Equal(preview.Blockers, []string{"stable_wait_over"}) ||
		preview.Expedite == nil || !preview.Expedite.WaitAlreadyOver || preview.Expedite.SkippedUntil != nil ||
		preview.Expedite.CanaryDeploymentID == nil || *preview.Expedite.CanaryDeploymentID != canaryID {
		t.Fatalf("expedite preview=%+v err=%v", preview, err)
	}
	if label := DeploymentBlockerLabel("stable_wait_over"); label == "" || label == DeploymentBlockerLabel("unknown_blocker") {
		t.Fatalf("stable_wait_over label=%q", label)
	}
	_, err = svc.ApplyDeploymentExpediteContext(ctx, DeploymentCreateApplyRequest{
		DeploymentCreatePreviewRequest: plan, PreviewDigest: preview.PreviewDigest,
		ConfirmChannel: "stable", ConfirmVersion: deploymentTestVersion,
		Reason: "ship it now", IdempotencyKey: "deployment-expedite-over", Actor: verifiedDeploymentActor(),
	})
	assertDeploymentOperatorCode(t, err, store.OperatorCodeDeploymentExpediteNotNeeded, false)
	var deployments int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM deployments WHERE channel='stable'`).Scan(&deployments); err != nil ||
		deployments != 0 {
		t.Fatalf("stable deployments=%d err=%v", deployments, err)
	}
}
