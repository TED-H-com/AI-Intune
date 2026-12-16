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

func cmdOpenClawInstalls(argv []string) {
	if err := runOpenClawInstallsCommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func runOpenClawInstallsCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runOpenClawInstallsCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

// runOpenClawInstallsCommandWithDeps reads the same OpenClaw observations as
// the console's Apps > OpenClaw page.
func runOpenClawInstallsCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("openclaw-installs", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: clawctl-hub openclaw-installs [--json] [--hub-url URL]")
		fmt.Fprintln(errOut, "  Shows the OpenClaw version each active machine last reported, whether it runs a release AI-Intune installed,")
		fmt.Fprintln(errOut, "  its Node version and its last OpenClaw job that succeeded, then how many machines run each version.")
		fs.PrintDefaults()
	}
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("openclaw-installs: positional arguments are not accepted: %q", strings.Join(fs.Args(), " "))
	}
	client, err := reportHTTPClient("openclaw-installs", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	result, err := client.OpenClawInstalls(ctx)
	if err != nil {
		return fmt.Errorf("failed to read OpenClaw installs (HTTP operator API): %w", err)
	}
	if *jsonOutput {
		return writeOperatorJSON(out, result)
	}
	return writeOpenClawInstalls(out, result)
}

func writeOpenClawInstalls(out io.Writer, result operator.OpenClawInstallsResult) error {
	if _, err := fmt.Fprintf(out, "HTTP operator API; Hub evaluation time %s.\n",
		result.EvaluatedAt.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	if len(result.Items) == 0 {
		_, err := fmt.Fprintln(out, "The registry has no active machines.")
		return err
	}
	if _, err := fmt.Fprintf(out, "%s; the OpenClaw version is known on %d, and %d run a release AI-Intune installed.\n\n",
		fleetHealthCount(int64(result.ActiveMachines), "active machine"), result.VersionKnown, result.ManagedReleases); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "MACHINE\tNAME\tVERSION\tAI_INTUNE_RELEASE\tNODE\tCHANNEL\tLAST_SUCCEEDED_JOB\tREPORTED"); err != nil {
		return err
	}
	for _, item := range result.Items {
		job := "none"
		if item.LastSucceededJob != nil {
			job = terminalSafe(item.LastSucceededJob.JobID)
			if item.LastSucceededJob.FinishedAt != nil {
				job += " " + item.LastSucceededJob.FinishedAt.UTC().Format(time.RFC3339)
			}
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			terminalSafe(item.MachineID), terminalSafe(item.DisplayName),
			openClawVersionText(item), openClawReleaseText(item.Release),
			openClawInstallText(item.NodeVersion, "unknown"), openClawInstallText(item.Channel, "unassigned"),
			job, openClawReportedText(item)); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(result.Versions) == 0 {
		_, err := fmt.Fprintln(out, "\nNo machine reported an OpenClaw version.")
		return err
	}
	if _, err := fmt.Fprintln(out, "\nMachines per OpenClaw version:"); err != nil {
		return err
	}
	tw = tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "VERSION\tMACHINES"); err != nil {
		return err
	}
	for _, version := range result.Versions {
		if _, err := fmt.Fprintf(tw, "%s\t%d\n", terminalSafe(version.Version), version.Machines); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func openClawInstallText(value *string, missing string) string {
	if value == nil {
		return missing
	}
	return terminalSafe(*value)
}

// openClawVersionText says "no gateway" for a machine whose Agent looked and
// found no openclaw-gateway unit, so it does not read as an unknown version.
func openClawVersionText(item operator.OpenClawInstallRecord) string {
	if item.Version == nil && item.GatewayUnitFound != nil && !*item.GatewayUnitFound {
		return "no gateway"
	}
	return openClawInstallText(item.Version, "unknown")
}

func openClawReleaseText(release string) string {
	switch release {
	case operator.OpenClawReleaseAIIntune:
		return "yes"
	case operator.OpenClawReleaseOther:
		return "no"
	default:
		return "unknown"
	}
}

// openClawReportedText says when the observation arrived, or why there is
// none.
func openClawReportedText(item operator.OpenClawInstallRecord) string {
	switch {
	case item.State == operator.OpenClawInstallNoReport:
		return "never"
	case item.State == operator.OpenClawInstallNotMeasured:
		return "Agent does not measure OpenClaw"
	case item.ReceivedAt != nil:
		return item.ReceivedAt.UTC().Format(time.RFC3339)
	default:
		return "unknown"
	}
}
