package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// runCollectDiagnosticsCreateHTTP is `job create --kind collect-diagnostics` over the operator
// API: preview, print what the preview found, then create with the same
// digest. A retry with --idempotency-key and --preview-digest skips the preview.
func runCollectDiagnosticsCreateHTTP(ctx context.Context, client *operatorclient.Client, inputs jobCreateInputs, out, errOut io.Writer) error {
	digest := inputs.PreviewDigest
	if digest == "" {
		preview, err := client.PreviewCollectDiagnostics(ctx, inputs.Machine, operatorclient.CollectDiagnosticsPreviewRequest{
			ExecutionTimeoutSeconds: inputs.Timeout,
		})
		if err != nil {
			return fmt.Errorf("job create preview (HTTP operator API) failed: %w", err)
		}
		if next, err := collectDiagnosticsPreviewStep(out, errOut, inputs, preview); err != nil || !next {
			return err
		}
		digest = preview.PreviewDigest
	}
	key, err := collectDiagnosticsRequestKey(inputs.IdempotencyKey)
	if err != nil {
		return err
	}
	result, err := client.CreateCollectDiagnostics(ctx, inputs.Machine, key, operatorclient.CollectDiagnosticsRequest{
		ExecutionTimeoutSeconds: inputs.Timeout, ConfirmDisplayName: inputs.ConfirmName,
		PreviewDigest: digest, Reason: inputs.Reason,
	})
	if err != nil {
		return fmt.Errorf("job create (HTTP operator API; idempotency-key=%q preview-digest=%q%s) failed: %w",
			key, digest, operatorRejectionReplayNote(err), err)
	}
	if inputs.JSON {
		return json.NewEncoder(out).Encode(result.OperatorCollectDiagnosticsResult)
	}
	return writeJobCreateReceipt(out, result.MachineID, result.DisplayName,
		result.DesiredID, result.JobID, int64(result.Revision), result.ExecutionTimeoutSeconds,
		result.Replayed, key, digest, result.Meta.ETag)
}

// runCollectDiagnosticsCreateDirect is the same flow against a stopped Hub's ledger.
func runCollectDiagnosticsCreateDirect(service *operator.Service, machineID string, inputs jobCreateInputs, out, errOut io.Writer) error {
	digest := inputs.PreviewDigest
	if digest == "" {
		preview, err := service.PreviewCollectDiagnostics(operator.CollectDiagnosticsPreviewRequest{
			MachineID: machineID, ExecutionTimeoutSeconds: inputs.Timeout,
		})
		if err != nil {
			return fmt.Errorf("job create preview (direct DB operator service) failed: %w", err)
		}
		if next, err := collectDiagnosticsPreviewStep(out, errOut, inputs, preview); err != nil || !next {
			return err
		}
		digest = preview.PreviewDigest
	}
	key, err := collectDiagnosticsRequestKey(inputs.IdempotencyKey)
	if err != nil {
		return err
	}
	result, err := service.CreateCollectDiagnostics(operator.CollectDiagnosticsRequest{
		MachineID: machineID, ExecutionTimeoutSeconds: inputs.Timeout,
		ConfirmDisplayName: inputs.ConfirmName, PreviewDigest: digest, Reason: inputs.Reason,
		IdempotencyKey: key, Actor: operator.Actor{
			SourceAddr: "local-cli", WhoUnavailable: "direct-db-cli",
			UserAgent: "clawctl-hub job create", SourceKind: operator.SourceKindDirectDBCLI,
		},
	})
	if err != nil {
		return fmt.Errorf("job create (direct DB operator service; idempotency-key=%q preview-digest=%q%s) failed: %w",
			key, digest, operatorRejectionReplayNote(err), err)
	}
	if inputs.JSON {
		return json.NewEncoder(out).Encode(result)
	}
	return writeJobCreateReceipt(out, result.MachineID, result.DisplayName,
		result.DesiredID, result.JobID, int64(result.Revision), result.ExecutionTimeoutSeconds,
		result.Replayed, key, digest, "")
}

// collectDiagnosticsPreviewStep prints the preview. It reports false when the command
// ends here: --preview was asked for, or the preview found a blocker.
func collectDiagnosticsPreviewStep(out, errOut io.Writer, inputs jobCreateInputs, preview store.OperatorCollectDiagnosticsPreviewResult) (bool, error) {
	if inputs.Preview {
		if inputs.JSON {
			return false, json.NewEncoder(out).Encode(preview)
		}
		return false, writeCollectDiagnosticsPreview(out, preview)
	}
	if err := writeCollectDiagnosticsPreview(errOut, preview); err != nil {
		return false, err
	}
	if len(preview.Blockers) != 0 {
		return false, fmt.Errorf("job create blocked: %v", preview.Blockers)
	}
	return true, nil
}

func writeCollectDiagnosticsPreview(w io.Writer, preview store.OperatorCollectDiagnosticsPreviewResult) error {
	checkin := "none"
	if preview.LatestCheckinReceivedAt != nil {
		checkin = preview.LatestCheckinReceivedAt.UTC().Format(time.RFC3339)
	}
	capability := "unknown"
	if preview.CollectDiagnosticsV1 != nil {
		capability = strconv.FormatBool(*preview.CollectDiagnosticsV1)
	}
	_, err := fmt.Fprintf(w,
		"preview kind=collect-diagnostics machine=%s machine_id=%s timeout=%ds revision=%d→%d config_changed=false collect_diagnostics_v1=%s jobs_enabled=%s latest_checkin=%s active_jobs=%d blockers=%v preview_digest=%s\n",
		preview.DisplayName, preview.MachineID, preview.ExecutionTimeoutSeconds,
		int64(preview.CurrentResourceRevision), int64(preview.PlannedRevision), capability,
		diagnosticJobsEnabled(preview.JobsEnabled), checkin, preview.ActiveJobCount, preview.Blockers, preview.PreviewDigest)
	return err
}

func collectDiagnosticsRequestKey(supplied string) (string, error) {
	if supplied != "" {
		return supplied, nil
	}
	return operator.NewIdempotencyKey("cli-collect-diagnostics")
}
