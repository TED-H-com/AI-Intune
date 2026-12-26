package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const machineCredentialUsage = "clawctl-hub machine credential --machine <name|id> [--rotate | --revoke] [--preview | --reason REASON [--confirm-name NAME]] [--json] [--hub-url URL]"

// runMachineCredentialSubcommand reads, rotates or revokes one machine's
// Agent credential through the operator API. It never prints a credential.
func runMachineCredentialSubcommand(ctx context.Context, argv []string, out, errOut io.Writer,
	deps machineCommandDeps,
) error {
	fs := flag.NewFlagSet("machine credential", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: "+machineCredentialUsage)
		fmt.Fprintln(errOut, "  Without --rotate or --revoke, shows the Agent credential state.")
		fmt.Fprintln(errOut, "  --rotate: the Agent gets a new credential at its next check-in; the current one stops working shortly after.")
		fmt.Fprintln(errOut, "  --revoke: the Agent is refused from now on; enrolling with a new ticket manages the device again. Needs --confirm-name.")
		fs.PrintDefaults()
	}
	machine := fs.String("machine", "", machineTargetHelp)
	rotate := fs.Bool("rotate", false, "Ask the Agent to rotate its credential")
	revoke := fs.Bool("revoke", false, "Revoke the Agent credential now")
	previewOnly := fs.Bool("preview", false, "Show the impact only, without applying")
	reason := fs.String("reason", "", "Reason for the change")
	confirm := fs.String("confirm-name", "", "Current display_name (required for --revoke)")
	key := fs.String("idempotency-key", "", "Request key to resend the original request")
	previewDigest := fs.String("preview-digest", "", "Preview digest to resend the original request")
	flags := addSettingsTransportFlags(fs)
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("machine credential: unexpected positional arguments: %q", strings.Join(fs.Args(), " "))
	}
	if strings.TrimSpace(*machine) == "" {
		return errors.New("machine credential: --machine is required")
	}
	if *rotate && *revoke {
		return errors.New("machine credential: choose either --rotate or --revoke")
	}
	action := ""
	switch {
	case *rotate:
		action = operator.AgentCredentialActionRotate
	case *revoke:
		action = operator.AgentCredentialActionRevoke
	}
	applyFlags := *reason != "" || *confirm != "" || *key != "" || *previewDigest != ""
	if action == "" && (*previewOnly || applyFlags) {
		return errors.New("machine credential: --preview, --reason, --confirm-name and replay flags need --rotate or --revoke")
	}
	if *previewOnly && applyFlags {
		return errors.New("machine credential: --preview does not accept --reason, --confirm-name or replay flags")
	}
	if action != "" && !*previewOnly {
		if strings.TrimSpace(*reason) == "" {
			return errors.New("machine credential: --reason is required when applying")
		}
		if action == operator.AgentCredentialActionRevoke && strings.TrimSpace(*confirm) == "" {
			return errors.New("machine credential: --revoke needs --confirm-name with the machine's current display name")
		}
		if action == operator.AgentCredentialActionRotate && *confirm != "" {
			return errors.New("machine credential: --rotate does not take --confirm-name")
		}
	}
	if (*key == "") != (*previewDigest == "") {
		return errors.New("machine credential: --idempotency-key and --preview-digest must be provided together")
	}
	explicit := false
	fs.Visit(func(item *flag.Flag) {
		if item.Name == "hub-url" {
			explicit = true
		}
	})
	client, err := machinesHTTPClient(*flags.hubURL, explicit, deps)
	if err != nil {
		return fmt.Errorf("machine credential: %w", err)
	}
	if action == "" {
		_, status, err := readMachineTarget(ctx, client, *machine, client.AgentCredential)
		if err != nil {
			return fmt.Errorf("failed to read the Agent credential: %w", err)
		}
		if *flags.json {
			return writeSettingsJSON(out, status)
		}
		writeMachineCredentialStatus(out, status)
		return nil
	}

	var id string
	var preview operatorclient.AgentCredentialPreview
	if *previewOnly || *previewDigest == "" {
		read := client.PreviewAgentCredentialRotation
		if action == operator.AgentCredentialActionRevoke {
			read = client.PreviewAgentCredentialRevocation
		}
		id, preview, err = readMachineTarget(ctx, client, *machine, read)
		if err != nil {
			return fmt.Errorf("failed to preview the credential %s: %w", action, err)
		}
	} else if id, err = machineReplayID(ctx, client, *machine); err != nil {
		return err
	}
	if *previewOnly {
		if *flags.json {
			return writeSettingsJSON(out, preview)
		}
		writeMachineCredentialStatus(out, preview.Credential)
		if action == operator.AgentCredentialActionRevoke {
			fmt.Fprintln(out, "Revoking refuses the Agent from now on. The registry entry and its history stay; enrolling with a new ticket manages the device again.")
		} else {
			fmt.Fprintf(out, "Rotating gives the Agent a new credential at its next check-in; the current one keeps working for %d minutes after the Agent first uses the new one.\n",
				int(store.AgentCredentialOverlap/time.Minute))
			if !preview.Credential.AgentSupportsRotation {
				fmt.Fprintln(out, "The latest check-in came from an Agent that cannot rotate yet; the rotation waits until the Agent is updated.")
			}
		}
		fmt.Fprintf(out, "preview digest %s\n", preview.PreviewDigest)
		return nil
	}

	requestKey, digest := *key, *previewDigest
	if digest == "" {
		digest = preview.PreviewDigest
		requestKey, err = operator.NewIdempotencyKey("cli-agent-credential-" + action)
		if err != nil {
			return fmt.Errorf("failed to create the request key: %w", err)
		}
	}
	var result operatorclient.AgentCredentialResult
	if action == operator.AgentCredentialActionRevoke {
		result, err = client.RevokeAgentCredential(ctx, id, requestKey, operatorclient.AgentCredentialRevocationRequest{
			ConfirmDisplayName: *confirm, PreviewDigest: digest, Reason: strings.TrimSpace(*reason),
		})
	} else {
		result, err = client.RotateAgentCredential(ctx, id, requestKey, operatorclient.AgentCredentialRotationRequest{
			PreviewDigest: digest, Reason: strings.TrimSpace(*reason),
		})
	}
	if err != nil {
		return fmt.Errorf("credential %s failed: %w", action, err)
	}
	if *flags.json {
		return writeSettingsJSON(out, result)
	}
	switch result.State {
	case store.AgentCredentialRevoked:
		fmt.Fprintf(out, "%s (machine %s): Agent credential revoked. To manage it again, enroll it with a new enrollment ticket.\n",
			result.DisplayName, result.MachineID)
	case store.AgentCredentialRotationWaitingAgent:
		fmt.Fprintf(out, "%s (machine %s): rotation requested. The latest check-in came from an Agent that cannot rotate yet; update the Agent on this device.\n",
			result.DisplayName, result.MachineID)
	default:
		fmt.Fprintf(out, "%s (machine %s): rotation requested. The Agent switches at its next check-in.\n",
			result.DisplayName, result.MachineID)
	}
	if result.Replayed {
		fmt.Fprintln(out, "This is a successful replay of the original request; nothing was changed again.")
	}
	fmt.Fprintf(out, "request key %s\n", requestKey)
	return nil
}

var machineCredentialStateText = map[string]string{
	store.AgentCredentialNone:                 "No Agent credential",
	store.AgentCredentialActive:               "Active",
	store.AgentCredentialRotationWaitingAgent: "Rotation waiting for an Agent update",
	store.AgentCredentialRotationRequested:    "Rotation requested; waiting for the Agent's next check-in",
	store.AgentCredentialRotationIssued:       "Rotation in progress; new credential handed to the Agent, not used yet",
	store.AgentCredentialRevoked:              "Credential revoked",
}

func writeMachineCredentialStatus(out io.Writer, status operatorclient.AgentCredentialStatus) {
	fmt.Fprintf(out, "%s (machine %s)\nstate: %s\n", status.DisplayName, status.MachineID, machineCredentialStateText[status.State])
	writeTime := func(label string, at *time.Time) {
		if at != nil {
			fmt.Fprintf(out, "%s: %s\n", label, at.UTC().Format(time.RFC3339))
		}
	}
	writeTime("issued", status.IssuedAt)
	writeTime("last rotated", status.RotatedAt)
	writeTime("rotation requested", status.RotationRequestedAt)
	writeTime("previous credential works until", status.PreviousValidUntil)
	writeTime("revoked", status.RevokedAt)
	if status.Retired {
		fmt.Fprintln(out, "This device is retired.")
	}
}
