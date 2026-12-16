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
	fmt.Fprintln(errOut, "  Shows the update rings in the order a version reaches them: each ring's machines, whether it is paused,")
	fmt.Fprintln(errOut, "  how long Stable waits after Canary, and what is rolling out to it. list also names the machines in no ring.")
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
	default:
		ringsUsage(errOut)
		return fmt.Errorf("rings: unknown subcommand %q; choose list or show", argv[0])
	}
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
