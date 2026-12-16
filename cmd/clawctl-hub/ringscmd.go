package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func cmdRings(argv []string) {
	if err := runRingsCommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func runRingsCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runRingsCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

func ringsUsage(errOut io.Writer) {
	fmt.Fprintln(errOut, "Usage: clawctl-hub rings list [--json] [--hub-url URL]")
	fmt.Fprintln(errOut, "       clawctl-hub rings show canary|stable [--json] [--hub-url URL]")
	fmt.Fprintln(errOut, "       clawctl-hub rings pause canary|stable --reason TEXT [--preview] [--json] [--hub-url URL]")
	fmt.Fprintln(errOut, "       clawctl-hub rings resume canary|stable [--preview] [--json] [--hub-url URL]")
	fmt.Fprintln(errOut, "       clawctl-hub rings soak stable --business-days N --reason TEXT [--preview] [--json] [--hub-url URL]")
	fmt.Fprintln(errOut, "  Shows the update rings in the order a version reaches them: each ring's machines, whether it is paused,")
	fmt.Fprintln(errOut, "  how long Stable waits after Canary, and what is rolling out to it. list also names the machines in no ring.")
	fmt.Fprintln(errOut, "  pause stops every deployment in the ring before its next batch and refuses new deployments there; jobs")
	fmt.Fprintln(errOut, "  already sent finish. resume lets new deployments start again; deployments the pause stopped stay paused")
	fmt.Fprintln(errOut, "  until you continue each one. soak sets how many full business days (1 to 10) Stable waits after Canary")
	fmt.Fprintln(errOut, "  finishes before a promotion; its preview names the version the change would hold back or let through.")
	fmt.Fprintln(errOut, "  Each previews first, then applies what the preview showed.")
	fmt.Fprintln(errOut, "  To retry an apply whose answer was lost, pass --idempotency-key, --preview-digest and --expected-revision together.")
}

// runRingsCommandWithDeps reads the same rings as the console's Updates >
// Rings page and its ring pages.
func runRingsCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	if len(argv) == 0 {
		ringsUsage(errOut)
		return errors.New("rings: choose list or show")
	}
	switch argv[0] {
	case "-h", "-help", "--help", "help":
		ringsUsage(errOut)
		return flag.ErrHelp
	case "list":
		return runRingsRead(ctx, "list", argv[1:], out, errOut, deps)
	case "show":
		return runRingsRead(ctx, "show", argv[1:], out, errOut, deps)
	case store.UpdateRingActionPause, store.UpdateRingActionResume:
		return runRingsPause(ctx, argv[0], argv[1:], out, errOut, deps)
	case "soak":
		return runRingsSoak(ctx, argv[1:], out, errOut, deps)
	default:
		ringsUsage(errOut)
		return fmt.Errorf("rings: unknown subcommand %q; choose list, show, pause, resume or soak", argv[0])
	}
}

// runRingsPause previews a ring pause or resume, then applies what the
// preview showed with a fresh idempotency key, the same two steps as the
// console's ring page.
func runRingsPause(ctx context.Context, action string, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("rings "+action, flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		ringsUsage(errOut)
		fs.PrintDefaults()
	}
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	previewOnly := fs.Bool("preview", false, "show what would change without applying it")
	reason := fs.String("reason", "", "why the ring is paused (required for pause, at most 500 bytes); shown on the ring page")
	key := fs.String("idempotency-key", "", "original request key, to retry an apply whose answer was lost")
	previewDigest := fs.String("preview-digest", "", "original preview digest, to retry an apply whose answer was lost")
	expectedRevision := fs.Int64("expected-revision", 0, "ring revision the original preview read, to retry an apply whose answer was lost")
	ring := ""
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		ring, argv = argv[0], argv[1:]
	}
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if ring == "" && fs.NArg() == 1 {
		ring = fs.Arg(0)
	} else if fs.NArg() != 0 {
		return fmt.Errorf("rings %s: unexpected arguments %q", action, strings.Join(fs.Args(), " "))
	}
	if ring != "canary" && ring != "stable" {
		return fmt.Errorf("rings %s: name the ring, canary or stable", action)
	}
	seen := map[string]bool{}
	fs.Visit(func(item *flag.Flag) { seen[item.Name] = true })
	if action == store.UpdateRingActionPause {
		if !seen["reason"] || *reason == "" || *reason != strings.TrimSpace(*reason) || len(*reason) > 500 || containsDeploymentControl(*reason) {
			return errors.New("rings pause: --reason is required, at most 500 bytes, with no leading or trailing spaces or control characters; the ring page shows it")
		}
	} else if seen["reason"] {
		return errors.New("rings resume: --reason is not accepted; resume clears the pause and its reason")
	}
	replay := 0
	for _, name := range []string{"idempotency-key", "preview-digest", "expected-revision"} {
		if seen[name] {
			replay++
		}
	}
	if replay != 0 && replay != 3 {
		return fmt.Errorf("rings %s: --idempotency-key, --preview-digest and --expected-revision go together", action)
	}
	if *previewOnly && replay != 0 {
		return fmt.Errorf("rings %s: --preview does not take the retry flags", action)
	}
	if replay == 3 {
		if err := validateDeploymentIdempotencyKey(*key); err != nil {
			return fmt.Errorf("rings %s: %w", action, err)
		}
		if !validDeploymentPreviewDigest(*previewDigest) || *expectedRevision < 1 {
			return fmt.Errorf("rings %s: --preview-digest must be sha256: and 64 lowercase hex characters, and --expected-revision at least 1", action)
		}
	}
	client, err := reportHTTPClient("rings", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	requestKey, digest, revision := *key, *previewDigest, *expectedRevision
	if replay == 0 {
		preview, err := client.PreviewUpdateRingPause(ctx, ring, action, *reason)
		if err != nil {
			return fmt.Errorf("failed to preview the %s ring %s (HTTP operator API): %w", ring, action, err)
		}
		if *previewOnly {
			if *jsonOutput {
				return writeOperatorJSON(out, preview)
			}
			return writeUpdateRingPausePreview(out, preview)
		}
		if !preview.Allowed {
			if err := writeUpdateRingPausePreview(out, preview); err != nil {
				return err
			}
			return fmt.Errorf("rings %s: the Hub would refuse it: %s", action, strings.Join(preview.Blockers, ", "))
		}
		requestKey, err = operator.NewIdempotencyKey("cli-ring-" + action)
		if err != nil {
			return fmt.Errorf("failed to create the ring %s request key: %w", action, err)
		}
		digest, revision = preview.PreviewDigest, preview.Revision
	}
	body := operatorclient.UpdateRingPauseApplyRequest{ExpectedRevision: &revision, PreviewDigest: digest}
	if action == store.UpdateRingActionPause {
		body.Reason = *reason
	}
	result, err := client.ApplyUpdateRingPause(ctx, ring, action, requestKey, body)
	if err != nil {
		return fmt.Errorf("failed to %s the %s ring (HTTP operator API); to retry with the same request pass --idempotency-key %s --preview-digest %s --expected-revision %d: %w",
			action, ring, requestKey, digest, revision, err)
	}
	if *jsonOutput {
		return writeOperatorJSON(out, result)
	}
	return writeUpdateRingPauseResult(out, result)
}

func writeUpdateRingPausePreview(out io.Writer, preview operator.UpdateRingPausePreviewResult) error {
	if preview.Paused && preview.PausedAt != nil {
		if _, err := fmt.Fprintf(out, "The %s ring is paused by %s since %s: %s\n", preview.Ring,
			terminalSafe(preview.PausedBy), preview.PausedAt.UTC().Format(time.RFC3339), terminalSafe(preview.PauseReason)); err != nil {
			return err
		}
	} else if _, err := fmt.Fprintf(out, "The %s ring is not paused.\n", preview.Ring); err != nil {
		return err
	}
	for _, blocker := range preview.Blockers {
		line := blocker
		switch blocker {
		case "ring_already_paused":
			line = "It is already paused. Resume it first to pause it again with another reason."
		case "ring_not_paused":
			line = "It is not paused, so there is nothing to resume."
		}
		if _, err := fmt.Fprintf(out, "Refused: %s\n", line); err != nil {
			return err
		}
	}
	if preview.Allowed {
		var err error
		if preview.Action == store.UpdateRingActionPause {
			_, err = fmt.Fprintf(out, "Pausing it stops these deployments before their next batch; jobs already sent finish (reason: %s):\n",
				terminalSafe(preview.Reason))
		} else {
			_, err = fmt.Fprintln(out, "Resuming it lets new deployments start. These deployments that the pause stopped stay paused until you continue each one:")
		}
		if err != nil {
			return err
		}
		if err := writeUpdateRingPauseDeployments(out, preview.Deployments); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(out, "preview digest %s, ring revision %d\n", preview.PreviewDigest, preview.Revision)
	return err
}

func writeUpdateRingPauseResult(out io.Writer, result operator.UpdateRingPauseResult) error {
	var err error
	if result.Paused {
		_, err = fmt.Fprintf(out, "Paused the %s ring at %s: %s\nNo new deployment starts in it and no new batch opens until it is resumed. Deployments it stops:\n",
			result.Ring, result.AppliedAt.UTC().Format(time.RFC3339), terminalSafe(result.Reason))
	} else {
		_, err = fmt.Fprintf(out, "Resumed the %s ring at %s. New deployments can start. Deployments the pause stopped, still paused until you continue each one:\n",
			result.Ring, result.AppliedAt.UTC().Format(time.RFC3339))
	}
	if err != nil {
		return err
	}
	if err := writeUpdateRingPauseDeployments(out, result.Deployments); err != nil {
		return err
	}
	if result.Replayed {
		_, err = fmt.Fprintln(out, "This answers a retry of the original request; nothing was changed again.")
	}
	return err
}

func writeUpdateRingPauseDeployments(out io.Writer, deployments []store.UpdateRingDeployment) error {
	if len(deployments) == 0 {
		_, err := fmt.Fprintln(out, "  (none)")
		return err
	}
	for _, deployment := range deployments {
		if _, err := fmt.Fprintf(out, "  %s  %s  batch %d of %d  jobs still running %d\n",
			terminalSafe(deployment.DeploymentID), deployment.State, deployment.OpenedBatch, deployment.TotalBatches,
			deployment.JobsRunning); err != nil {
			return err
		}
	}
	return nil
}

func runRingsRead(ctx context.Context, sub string, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("rings "+sub, flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		ringsUsage(errOut)
		fs.PrintDefaults()
	}
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	ring := ""
	if sub == "show" && len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		ring, argv = argv[0], argv[1:]
	}
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if sub == "show" && ring == "" && fs.NArg() == 1 {
		ring = fs.Arg(0)
	} else if fs.NArg() != 0 {
		return fmt.Errorf("rings %s: unexpected arguments %q", sub, strings.Join(fs.Args(), " "))
	}
	if sub == "show" && ring != "canary" && ring != "stable" {
		return errors.New("rings show: name the ring, canary or stable")
	}
	client, err := reportHTTPClient("rings", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	if sub == "list" {
		result, err := client.UpdateRings(ctx)
		if err != nil {
			return fmt.Errorf("failed to read update rings (HTTP operator API): %w", err)
		}
		if *jsonOutput {
			return writeOperatorJSON(out, result)
		}
		return writeUpdateRings(out, result)
	}
	result, err := client.UpdateRing(ctx, ring)
	if err != nil {
		return fmt.Errorf("failed to read the %s ring (HTTP operator API): %w", ring, err)
	}
	if *jsonOutput {
		return writeOperatorJSON(out, result)
	}
	return writeUpdateRing(out, result)
}

func writeUpdateRings(out io.Writer, result operator.UpdateRingsResult) error {
	if _, err := fmt.Fprintf(out, "HTTP operator API; Hub evaluation time %s.\n\n",
		result.EvaluatedAt.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "ORDER\tRING\tMACHINES\tREPORTING\tWAITS_AFTER_CANARY\tPAUSED\tROLLING_OUT\tLATEST_DEPLOYMENT"); err != nil {
		return err
	}
	for _, ring := range result.Rings {
		if _, err := fmt.Fprintf(tw, "%d\t%s\t%d\t%d\t%s\t%s\t%s\t%s\n",
			ring.Ordinal+1, ring.Ring, ring.MemberCount, ring.ReportingCount,
			ringSoakText(ring), ringPausedText(ring), ringActiveText(ring.ActiveDeployments),
			ringDeploymentText(ring.LatestDeployment)); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, ring := range result.Rings {
		if ring.Pause != nil {
			if _, err := fmt.Fprintf(out, "\n%s was paused by %s at %s: %s\n", ring.Ring,
				terminalSafe(ring.Pause.PausedBy), ring.Pause.PausedAt.UTC().Format(time.RFC3339),
				terminalSafe(ring.Pause.Reason)); err != nil {
				return err
			}
		}
	}
	if len(result.NoRing) == 0 {
		_, err := fmt.Fprintln(out, "\nEvery active machine is in a ring.")
		return err
	}
	if _, err := fmt.Fprintf(out, "\n%s in no ring; no deployment reaches %s Canary or Stable:\n\n",
		fleetHealthCount(int64(len(result.NoRing)), "active machine"), ringUntilJoins(len(result.NoRing))); err != nil {
		return err
	}
	return writeUpdateRingMembers(out, result.NoRing)
}

func writeUpdateRing(out io.Writer, result operator.UpdateRingResult) error {
	ring := result.Ring
	if _, err := fmt.Fprintf(out, "HTTP operator API; Hub evaluation time %s.\n",
		result.EvaluatedAt.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	wait := "goes first"
	if ring.SoakBusinessDays != nil {
		wait = "waits " + ringSoakText(ring) + " after Canary"
	}
	if _, err := fmt.Fprintf(out, "Ring %s (step %d of 2): %s, %d reporting; %s; paused: %s.\n",
		ring.Ring, ring.Ordinal+1, fleetHealthCount(int64(ring.MemberCount), "active machine"),
		ring.ReportingCount, wait, ringPausedText(ring)); err != nil {
		return err
	}
	if ring.Pause != nil {
		if _, err := fmt.Fprintf(out, "Paused by %s at %s: %s\n", terminalSafe(ring.Pause.PausedBy),
			ring.Pause.PausedAt.UTC().Format(time.RFC3339), terminalSafe(ring.Pause.Reason)); err != nil {
			return err
		}
	}
	if result.NoRingCount > 0 {
		if _, err := fmt.Fprintf(out, "%s in no ring (clawctl-hub rings list names them).\n",
			fleetHealthCount(int64(result.NoRingCount), "active machine")); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(out, "\nMachines:"); err != nil {
		return err
	}
	if len(result.Members) == 0 {
		if _, err := fmt.Fprintln(out, "No active machine is in this ring."); err != nil {
			return err
		}
	} else if err := writeUpdateRingMembers(out, result.Members); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, "\nRolling out now:"); err != nil {
		return err
	}
	if err := writeUpdateRingDeployments(out, ring.ActiveDeployments, "Nothing is rolling out to this ring."); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, "\nRecent deployments, newest first:"); err != nil {
		return err
	}
	return writeUpdateRingDeployments(out, result.RecentDeployments, "This ring has no deployments yet.")
}

func writeUpdateRingMembers(out io.Writer, members []operator.UpdateRingMember) error {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "MACHINE\tNAME\tSTATE\tLAST_CHECKIN\tOPENCLAW"); err != nil {
		return err
	}
	for _, member := range members {
		checkin := "never"
		if member.LastCheckinReceivedAt != nil {
			checkin = member.LastCheckinReceivedAt.UTC().Format(time.RFC3339)
		}
		openclaw := "not reported"
		if member.OpenClawVersion != nil {
			openclaw = terminalSafe(*member.OpenClawVersion)
		} else if member.OpenClawReportedAt != nil {
			openclaw = "not running"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", terminalSafe(member.MachineID),
			terminalSafe(member.DisplayName), terminalSafe(string(member.State)), checkin, openclaw); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func writeUpdateRingDeployments(out io.Writer, items []operator.DeploymentSummary, none string) error {
	if len(items) == 0 {
		_, err := fmt.Fprintln(out, none)
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "ID\tVERSION\tSTATE\tBATCHES\tCOUNTS\tCREATED"); err != nil {
		return err
	}
	for _, item := range items {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%d/%d\t%s\t%s\n", terminalSafe(item.DeploymentID),
			terminalSafe(ringDeploymentVersion(item)), terminalSafe(item.State), item.OpenedBatch, item.TotalBatches,
			terminalSafe(formatDeploymentStateCounts(item.JobStateCounts)), item.CreatedAt.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func ringSoakText(ring operator.UpdateRingSummary) string {
	if ring.SoakBusinessDays == nil {
		return "-"
	}
	if *ring.SoakBusinessDays == 1 {
		return "1 business day"
	}
	return fmt.Sprintf("%d business days", *ring.SoakBusinessDays)
}

func ringPausedText(ring operator.UpdateRingSummary) string {
	if ring.Paused {
		return "yes"
	}
	return "no"
}

func ringActiveText(items []operator.DeploymentSummary) string {
	switch len(items) {
	case 0:
		return "nothing"
	case 1:
		return terminalSafe(ringDeploymentVersion(items[0])) + " (" + terminalSafe(items[0].State) + ")"
	default:
		return fmt.Sprintf("%d deployments", len(items))
	}
}

func ringDeploymentText(item *operator.DeploymentSummary) string {
	if item == nil {
		return "none"
	}
	return terminalSafe(item.DeploymentID) + " " + terminalSafe(ringDeploymentVersion(*item)) + " " + terminalSafe(item.State)
}

func ringDeploymentVersion(item operator.DeploymentSummary) string {
	if item.Material.Version != nil {
		return *item.Material.Version
	}
	return "unknown version"
}

func ringUntilJoins(n int) string {
	if n == 1 {
		return "it until it joins"
	}
	return "them until they join"
}
