package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const catalogRemoveUsage = "clawctl-hub catalog remove <package-id> (--machine ID | --channel NAME) [--preview | --reason REASON] [--json] [--hub-url URL]"

// runCatalogRemove removes AI-Intune's copy of an app from one device or
// every device in a channel, through the operator API. It previews first and
// prints what happens on each device, then confirms with that preview.
func runCatalogRemove(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("catalog remove", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: "+catalogRemoveUsage)
		fmt.Fprintln(errOut, "  Removes only the copy AI-Intune installed. Sign-in state, tokens and settings stay.")
		fmt.Fprintln(errOut, "  BAT Server: its service is stopped and disabled first, and the token and data in its folder go with it.")
		fmt.Fprintln(errOut, "  Node runtime: kept while OpenClaw, or any user service, still runs on AI-Intune's Node.")
		fmt.Fprintln(errOut, "  OpenClaw: only when it runs from the installer's unit; it is stopped first and ~/.openclaw stays. A unit of your own keeps it.")
		fmt.Fprintln(errOut, "  Hermes Agent: it is stopped first, then its image and settings are deleted; its data in ~/.local/share/clawctl/hermes/data stays.")
		fmt.Fprintln(errOut, "  The removal is done when the device's next measurement no longer finds the copy; `report install` shows it.")
		fs.PrintDefaults()
	}
	machine := fs.String("machine", "", "machine_id of one device")
	channel := fs.String("channel", "", "every device in this channel")
	previewOnly := fs.Bool("preview", false, "Show what would happen on each device, without changing anything")
	reason := fs.String("reason", "", "Reason for the removal (required unless --preview)")
	key := fs.String("idempotency-key", "", "Request key to resend the original request")
	previewDigest := fs.String("preview-digest", "", "Preview digest to resend the original request")
	flags := addCatalogTransportFlags(fs)
	positional, flagArgs := splitLeadingPositional(argv)
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if positional == "" && fs.NArg() == 1 {
		positional = fs.Arg(0)
	} else if fs.NArg() != 0 {
		return fmt.Errorf("catalog remove: unexpected positional arguments: %q", strings.Join(fs.Args(), " "))
	}
	packageID := strings.TrimSpace(positional)
	if packageID == "" {
		return errors.New("catalog remove: name the package ID, for example `catalog remove claude-code --machine ID`")
	}
	scopeType, scopeID := "", ""
	switch {
	case *machine != "" && *channel != "":
		return errors.New("catalog remove: choose either --machine or --channel")
	case *machine != "":
		scopeType, scopeID = "machine", *machine
	case *channel != "":
		scopeType, scopeID = "channel", *channel
	default:
		return errors.New("catalog remove: --machine or --channel is required")
	}
	replay := *key != "" || *previewDigest != ""
	if *previewOnly && (*reason != "" || replay) {
		return errors.New("catalog remove: --preview does not accept --reason or replay flags")
	}
	if !*previewOnly && strings.TrimSpace(*reason) == "" {
		return errors.New("catalog remove: --reason is required when removing; use --preview to only look")
	}
	if (*key == "") != (*previewDigest == "") {
		return errors.New("catalog remove: --idempotency-key and --preview-digest must be provided together")
	}
	client, _, err := catalogHTTPClient(flags, fs, deps)
	if err != nil {
		return err
	}

	var preview operatorclient.PackageRemovalPreview
	if !replay {
		preview, err = client.PreviewPackageRemoval(ctx, packageID, scopeType, scopeID)
		if err != nil {
			return fmt.Errorf("failed to preview the removal: %w", err)
		}
		if *previewOnly && *flags.json {
			return writeSettingsJSON(out, preview)
		}
		if !*flags.json {
			writePackageRemovalPreview(out, preview)
		}
		if *previewOnly {
			fmt.Fprintf(out, "preview digest %s\n", preview.PreviewDigest)
			return nil
		}
		if preview.Removing+preview.AlreadyAbsent == 0 {
			return errors.New("catalog remove: no device in this scope can take the removal; nothing was changed")
		}
	}

	requestKey, digest := *key, *previewDigest
	if !replay {
		digest = preview.PreviewDigest
		requestKey, err = operator.NewIdempotencyKey("cli-package-removal")
		if err != nil {
			return fmt.Errorf("failed to create the request key: %w", err)
		}
	}
	result, err := client.RemovePackage(ctx, packageID, requestKey, operatorclient.PackageRemovalRequest{
		ScopeType: scopeType, ScopeID: scopeID, PreviewDigest: digest, Reason: strings.TrimSpace(*reason),
	})
	if err != nil {
		return fmt.Errorf("removal failed: %w", err)
	}
	if *flags.json {
		return writeSettingsJSON(out, result)
	}
	jobs := 0
	for _, d := range result.Devices {
		if d.Outcome == store.PackageRemovalRemove {
			jobs++
			fmt.Fprintf(out, "%s (machine %s): removal job %s\n", terminalSafe(d.DisplayName), terminalSafe(d.MachineID), terminalSafe(d.JobID))
		} else {
			fmt.Fprintf(out, "%s (machine %s): already gone; the removal is recorded\n", terminalSafe(d.DisplayName), terminalSafe(d.MachineID))
		}
	}
	fmt.Fprintf(out, "%s: %d removal job(s) sent, %d device(s) already without it, %d not changed.\n",
		terminalSafe(result.PackageTitle), jobs, len(result.Devices)-jobs, result.Refused)
	if jobs > 0 {
		fmt.Fprintln(out, "A removal is done when the device's next measurement no longer finds the copy; `clawctl-hub report install` shows the progress.")
	}
	if result.Replayed {
		fmt.Fprintln(out, "This is a successful replay of the original request; nothing was changed again.")
	}
	fmt.Fprintf(out, "request key %s\npreview digest %s\n", requestKey, result.PreviewDigest)
	return nil
}

var packageRemovalOutcomeText = map[store.PackageRemovalOutcome]string{
	store.PackageRemovalRemove:        "removes",
	store.PackageRemovalAlreadyAbsent: "already gone",
	store.PackageRemovalRefused:       "not changed",
}

func writePackageRemovalPreview(out io.Writer, p operatorclient.PackageRemovalPreview) {
	scope := "device " + terminalSafe(p.ScopeID)
	if p.ScopeType == "channel" {
		scope = "every device in channel " + terminalSafe(p.ScopeID)
	}
	fmt.Fprintf(out, "Remove %s from %s: %d to remove, %d already gone, %d not changed\n",
		terminalSafe(p.PackageTitle), scope, p.Removing, p.AlreadyAbsent, p.Refused)
	for _, d := range p.Devices {
		fmt.Fprintf(out, "  %s (machine %s): %s. %s\n", terminalSafe(d.DisplayName), terminalSafe(d.MachineID),
			packageRemovalOutcomeText[d.Outcome], terminalSafe(d.Detail))
	}
}

// splitLeadingPositional takes a leading argument that is not a flag, so the
// package ID can come before the flags.
func splitLeadingPositional(argv []string) (string, []string) {
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		return argv[0], argv[1:]
	}
	return "", argv
}
