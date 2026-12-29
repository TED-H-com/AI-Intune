package operatorclient

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

var aiRestoreVersion = regexp.MustCompile(`^ver:[0-9a-f]{32}$`)

func validRestoreOperation(op, version string) bool {
	switch op {
	case aipolicy.RestoreOperationRecreate:
		return version == aipolicy.VersionAbsent
	case aipolicy.RestoreOperationRestore, aipolicy.RestoreOperationTakeover:
		return aiRestoreVersion.MatchString(version)
	}
	return false
}

func (c *Client) PreviewAIFileRestore(ctx context.Context, req store.AIFileRestoreRequest) (store.AIFileRestorePlan, error) {
	var p store.AIFileRestorePlan
	if err := c.aiRead(ctx, "ai-file-restores/preview", req, &p); err != nil {
		return p, err
	}
	target, ok := aipolicy.TargetByID(p.FileID)
	if !ok || !target.Writable() || p.MachineID != req.MachineID || !aipolicy.ValidMachineID(p.MachineID) || p.FileID != req.FileID ||
		!validRestoreOperation(p.Operation, p.Precondition) || !validSHA256Digest(p.TargetDigest) || p.IssueRevision <= 0 ||
		p.Role == "" || p.RoleRevision <= 0 || p.Drift == nil || !validSHA256Digest(p.TupleDigest) ||
		p.PreviewDigest != aipolicy.Digest([]byte("ai-file-restore:v1:"+p.TupleDigest)) {
		return p, errAIResponse
	}
	for _, category := range p.Drift {
		if !slices.Contains(model.AIDriftCategories, category) {
			return p, errAIResponse
		}
	}
	return p, nil
}

func (c *Client) ApplyAIFileRestore(ctx context.Context, key string, req store.AIFileRestoreRequest) (store.AIFileRestoreResult, error) {
	var out store.AIFileRestoreResult
	created, replayed, err := c.aiApply(ctx, "ai-file-restores", key, req.PreviewDigest, req, &out)
	if err != nil {
		return out, err
	}
	if created == replayed || out.Replayed != replayed || !aipolicy.ValidRestoreID(out.JobID) || !aipolicy.ValidRestoreID(out.RestoreID) {
		return out, errAIResponse
	}
	return out, nil
}

func (c *Client) AIFileRestores(ctx context.Context, machine string) (store.AIFileRestoreList, error) {
	var out store.AIFileRestoreList
	if err := c.aiRead(ctx, "ai-file-restores?machine="+url.QueryEscape(machine), nil, &out); err != nil {
		return out, err
	}
	if out.Restores == nil || len(out.Restores) > 20 {
		return out, errAIResponse
	}
	for i, r := range out.Restores {
		tuple := aipolicy.RestoreTuple{MachineID: r.MachineID, FileID: r.FileID, Operation: r.Operation, Precondition: r.Precondition,
			TargetDigest: r.TargetDigest, IssueRevision: r.IssueRevision, RoleDigest: r.RoleDigest}
		created, err := time.Parse(time.RFC3339, r.CreatedAt)
		if err != nil || r.MachineID != machine || !tuple.Valid() || r.TupleDigest != tuple.Digest() || !validRestoreOperation(r.Operation, r.Precondition) ||
			r.Role == "" || r.RoleRevision < 1 || !aipolicy.ValidRestoreID(r.JobID) || !aipolicy.ValidRestoreID(r.RestoreID) ||
			!deploy.IsKnownJobState(r.JobState) || r.Deadline != aipolicy.FormatTime(created.Add(30*time.Minute)) ||
			(i > 0 && r.CreatedAt > out.Restores[i-1].CreatedAt) {
			return out, errAIResponse
		}
		if r.Outcome == "" {
			if r.FinishedAt != "" || deploy.IsTerminal(r.JobState) {
				return out, errAIResponse
			}
			continue
		}
		if _, err := time.Parse(time.RFC3339, r.FinishedAt); err != nil {
			return out, errAIResponse
		}
		switch r.Outcome {
		case "invalid_report", "job_failed", "job_rejected", "lease_expired", "expired":
		default:
			if !slices.Contains(aipolicy.RestoreOutcomes(), r.Outcome) {
				return out, errAIResponse
			}
		}
	}
	return out, nil
}
