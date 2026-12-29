package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
)

// runCollectDiagnosticsCreateHTTP is `job create --kind collect-diagnostics` over the operator
// API: preview, print what the preview found, then create with the same
// digest. The printed command uses the reviewed digest directly.
func runCollectDiagnosticsCreateHTTP(ctx context.Context, client *operatorclient.Client, inputs jobCreateInputs, out, errOut io.Writer) error {
	if inputs.PreviewDigest == "" {
		preview, err := client.PreviewCollectDiagnostics(ctx, inputs.Machine, operatorclient.CollectDiagnosticsPreviewRequest{
			ExecutionTimeoutSeconds: inputs.Timeout,
		})
		if err != nil {
			return fmt.Errorf("job create preview (HTTP operator API) failed: %w", err)
		}
		if next, err := inputs.previewStep(out, errOut, preview); err != nil || !next {
			return err
		}
	}
	result, err := client.CreateCollectDiagnostics(ctx, inputs.Machine, inputs.IdempotencyKey, operatorclient.CollectDiagnosticsRequest{
		ExecutionTimeoutSeconds: inputs.Timeout, ConfirmDisplayName: inputs.ConfirmName,
		PreviewDigest: inputs.PreviewDigest, Reason: inputs.Reason,
	})
	if err != nil {
		return inputs.createError(err)
	}
	if inputs.JSON {
		return json.NewEncoder(out).Encode(result.OperatorCollectDiagnosticsResult)
	}
	return inputs.writeReceipt(out, result.JobID, result.DisplayName, result.MachineID, result.Replayed)
}

// runCollectDiagnosticsCreateDirect is the same flow against a stopped Hub's ledger.
func runCollectDiagnosticsCreateDirect(service *operator.Service, machineID string, inputs jobCreateInputs, out, errOut io.Writer) error {
	if inputs.PreviewDigest == "" {
		preview, err := service.PreviewCollectDiagnostics(operator.CollectDiagnosticsPreviewRequest{
			MachineID: machineID, ExecutionTimeoutSeconds: inputs.Timeout,
		})
		if err != nil {
			return fmt.Errorf("job create preview (direct DB operator service) failed: %w", err)
		}
		if next, err := inputs.previewStep(out, errOut, preview); err != nil || !next {
			return err
		}
	}
	result, err := service.CreateCollectDiagnostics(operator.CollectDiagnosticsRequest{
		MachineID: machineID, ExecutionTimeoutSeconds: inputs.Timeout,
		ConfirmDisplayName: inputs.ConfirmName, PreviewDigest: inputs.PreviewDigest, Reason: inputs.Reason,
		IdempotencyKey: inputs.IdempotencyKey, Actor: operator.Actor{
			SourceAddr: "local-cli", WhoUnavailable: "direct-db-cli",
			UserAgent: "clawctl-hub job create", SourceKind: operator.SourceKindDirectDBCLI,
		},
	})
	if err != nil {
		return inputs.createError(err)
	}
	if inputs.JSON {
		return json.NewEncoder(out).Encode(result)
	}
	return inputs.writeReceipt(out, result.JobID, result.DisplayName, result.MachineID, result.Replayed)
}
