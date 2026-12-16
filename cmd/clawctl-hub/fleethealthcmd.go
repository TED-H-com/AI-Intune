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

func cmdFleetHealth(argv []string) {
	if err := runFleetHealthCommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func runFleetHealthCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runFleetHealthCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

// errFleetHealthIncomplete is returned after the output is written when a
// section could not be read, so a script does not take a partial read for a
// clean fleet.
var errFleetHealthIncomplete = errors.New("fleet-health: some checks could not be read, so their result is unknown; the Hub's process log names the reason")

// runFleetHealthCommandWithDeps reads the same fleet-wide checks the console
// dashboard shows: evidence that stopped arriving, machines with more than one
// Agent, and the Hub's own log.
func runFleetHealthCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("fleet-health", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: clawctl-hub fleet-health [--json] [--hub-url URL]")
		fmt.Fprintln(errOut, "  Shows evidence that stopped arriving, machines where more than one Agent reports, and the Hub's own log for the last 24 hours.")
		fmt.Fprintln(errOut, "  The first two list problems only: an empty list means none was found, not that the evidence is healthy.")
		fmt.Fprintln(errOut, "  Exits non-zero, after printing, when a check could not be read.")
		fs.PrintDefaults()
	}
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("fleet-health: positional arguments are not accepted: %q", strings.Join(fs.Args(), " "))
	}
	client, err := reportHTTPClient("fleet-health", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	result, err := client.FleetHealth(ctx)
	if err != nil {
		return fmt.Errorf("failed to read fleet health (HTTP operator API): %w", err)
	}
	if *jsonOutput {
		err = writeOperatorJSON(out, result)
	} else {
		err = writeFleetHealth(out, result)
	}
	if err != nil {
		return err
	}
	if !result.DeadSignals.Available || !result.DoubleAgents.Available || !result.HubEvents.Available {
		return errFleetHealthIncomplete
	}
	return nil
}

const fleetHealthUnreadable = "could not be read, so it is unknown whether anything is wrong; the Hub's process log names the reason"

func writeFleetHealth(out io.Writer, result operator.FleetHealthResult) error {
	if _, err := fmt.Fprintf(out, "HTTP operator API; Hub evaluation time %s.\n",
		result.EvaluatedAt.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	if err := writeFleetDeadSignals(out, result.DeadSignals); err != nil {
		return err
	}
	if err := writeFleetDoubleAgents(out, result.DoubleAgents); err != nil {
		return err
	}
	return writeFleetHubEvents(out, result.HubEvents)
}

func writeFleetDeadSignals(out io.Writer, section operator.FleetDeadSignalSection) error {
	if _, err := fmt.Fprintf(out, "\nEvidence that stopped arriving (last %s, machines with at least %d records): ",
		fleetHealthSpan(section.WindowSeconds), section.MinRows); err != nil {
		return err
	}
	switch {
	case !section.Available:
		_, err := fmt.Fprintln(out, fleetHealthUnreadable+".")
		return err
	case len(section.Items) == 0:
		_, err := fmt.Fprintln(out, "none found. This check lists problems only, so this does not mean the evidence is healthy.")
		return err
	}
	if _, err := fmt.Fprintf(out, "%d found.\n", len(section.Items)); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "MACHINE\tNAME\tCOLUMN\tROWS\tREASON"); err != nil {
		return err
	}
	for _, item := range section.Items {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", terminalSafe(item.MachineID), terminalSafe(item.DisplayName),
			terminalSafe(item.Table+"."+item.Column), item.Rows, terminalSafe(item.Reason)); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func writeFleetDoubleAgents(out io.Writer, section operator.FleetDoubleAgentSection) error {
	if _, err := fmt.Fprintf(out, "\nMore than one Agent on a machine (last %s, overlapping at least %s): ",
		fleetHealthSpan(section.WindowSeconds), fleetHealthSpan(section.MinOverlapSeconds)); err != nil {
		return err
	}
	switch {
	case !section.Available:
		_, err := fmt.Fprintln(out, fleetHealthUnreadable+".")
		return err
	case len(section.Items) == 0:
		_, err := fmt.Fprintln(out, "none found. This check lists problems only, so this does not mean each machine runs one Agent.")
		return err
	}
	if _, err := fmt.Fprintf(out, "%d found.\n", len(section.Items)); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "MACHINE\tNAME\tAT_ONCE\tFROM\tUNTIL\tOVERLAP\tSTILL_HAPPENING\tAGENT_STARTS"); err != nil {
		return err
	}
	for _, item := range section.Items {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%t\t%d\n", terminalSafe(item.MachineID), terminalSafe(item.DisplayName),
			item.Peak, item.From.UTC().Format(time.RFC3339), item.Until.UTC().Format(time.RFC3339),
			fleetHealthSpan(item.OverlapSeconds), item.Ongoing, len(item.Runs)); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func writeFleetHubEvents(out io.Writer, section operator.FleetHubEventSection) error {
	if _, err := fmt.Fprintf(out, "\nHub log from %s to %s: ",
		section.From.UTC().Format(time.RFC3339), section.To.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	switch {
	case !section.Available:
		_, err := fmt.Fprintln(out, fleetHealthUnreadable+".")
		return err
	case len(section.Items) == 0:
		_, err := fmt.Fprintln(out, "no events.")
		return err
	case section.Truncated:
		if _, err := fmt.Fprintf(out, "%d events, showing the newest %d.\n", section.Total, len(section.Items)); err != nil {
			return err
		}
	default:
		if _, err := fmt.Fprintf(out, "%s.\n", fleetHealthCount(int64(section.Total), "event")); err != nil {
			return err
		}
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "AT\tKIND\tDETAIL"); err != nil {
		return err
	}
	for _, item := range section.Items {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\n", item.At.UTC().Format(time.RFC3339), terminalSafe(item.Kind),
			terminalSafe(item.Detail)); err != nil {
			return err
		}
	}
	return tw.Flush()
}

// fleetHealthSpan writes a whole number of hours or minutes in words and any
// other length as Go writes a duration.
// fleetHealthCount writes "1 event" or "2 events".
func fleetHealthCount(n int64, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func fleetHealthSpan(seconds int64) string {
	d := time.Duration(seconds) * time.Second
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fleetHealthCount(int64(d/time.Hour), "hour")
	case d >= time.Minute && d%time.Minute == 0:
		return fleetHealthCount(int64(d/time.Minute), "minute")
	default:
		return d.String()
	}
}
