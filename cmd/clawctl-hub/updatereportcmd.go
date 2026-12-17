package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
)

// cmdReportUpdates prints, for every device, which OpenClaw version its ring
// asks for, which one it runs, where its newest deployment stands and what
// holds it back. Held devices come first, so the rows that need a person are
// the ones on screen.
func cmdReportUpdates(argv []string) {
	if err := runUpdateReportCommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil &&
		!errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func runUpdateReportCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runUpdateReportCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

func runUpdateReportCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer,
	deps machineCommandDeps,
) error {
	fs := flag.NewFlagSet("report updates", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: clawctl-hub report updates [--ring canary|stable|none] [--held] [--json | --csv] [--hub-url URL]")
		fmt.Fprintln(errOut, "  List each device's ring, the OpenClaw version it is asked for and the one it runs, its last deployment, and what holds it back.")
		fmt.Fprintln(errOut, "  discovery: --hub-url, CLAWCTL_HUB_URL, operator.json.")
		fs.PrintDefaults()
	}
	var hubURL, ring auditStringFlag
	var jsonOutput, csvOutput, heldOnly auditBoolFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	fs.Var(&ring, "ring", "only devices in this ring: canary, stable, or none for devices in no ring")
	fs.Var(&heldOnly, "held", "only devices that something holds back")
	fs.Var(&jsonOutput, "json", "output stable operator JSON DTO")
	fs.Var(&csvOutput, "csv", "output safe UTF-8 CSV")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("report updates: positional arguments are not accepted: %q", strings.Join(fs.Args(), " "))
	}
	if jsonOutput.value && csvOutput.value {
		return errors.New("report updates: --json and --csv cannot be used together")
	}
	if ring.set && (ring.value == "" || !operator.ValidUpdateReportRing(ring.value)) {
		return fmt.Errorf("report updates: --ring takes canary, stable or none, not %q", ring.value)
	}
	if hubURL.set {
		if err := validateReportChangeCLIText("hub-url", hubURL.value, 2048); err != nil {
			return errors.New(strings.NewReplacer("report changes:", "report updates:").Replace(err.Error()))
		}
	}
	client, err := reportHTTPClient("report updates", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	report, err := client.UpdateReport(ctx, operator.UpdateReportRequest{Ring: ring.value, HeldOnly: heldOnly.value})
	if err != nil {
		return fmt.Errorf("failed to read the update report (HTTP operator API): %w", err)
	}
	if jsonOutput.value {
		return writeOperatorJSON(out, report)
	}
	if csvOutput.value {
		body, err := operator.ReportCSV(operator.UpdateReportCSV(report))
		if err != nil {
			return fmt.Errorf("failed to generate the update report CSV: %w", err)
		}
		_, err = io.WriteString(out, body)
		return err
	}
	return writeUpdateReport(out, report)
}

func writeUpdateReport(out io.Writer, report operator.UpdateReport) error {
	headline := fmt.Sprintf("%d of %d devices held back from the next OpenClaw update.", report.Held, report.Machines)
	if report.Held == 0 {
		headline = fmt.Sprintf("Nothing holds back any of %d devices from the next OpenClaw update.", report.Machines)
	}
	if _, err := fmt.Fprintln(out, headline); err != nil {
		return err
	}
	// The limit is printed with the counts, not after the table, where it would
	// scroll away.
	if _, err := fmt.Fprintln(out, report.Caveat); err != nil {
		return err
	}
	if filter := updateReportFilterText(report.Filter); filter != "" {
		if _, err := fmt.Fprintf(out, "Showing %d %s.\n", len(report.Rows), filter); err != nil {
			return err
		}
	}
	if len(report.Rows) == 0 {
		_, err := fmt.Fprintln(out, "\nNo device matches.")
		return err
	}
	if _, err := fmt.Fprintln(out); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DEVICE\tRING\tASKED FOR\tRUNNING\tLAST DEPLOYMENT\tLAST CHECK-IN\tHELD BY")
	for _, row := range report.Rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			updateReportText(row.DisplayName), updateReportRingCell(row.Ring), updateReportDesiredCell(row),
			updateReportRunningCell(row), updateReportDeploymentCell(row.LastDeployment),
			updateReportTimeCell(row.LastCheckinReceivedAt), updateReportHoldKinds(row.Holds))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	held := false
	for _, row := range report.Rows {
		if !row.Held {
			continue
		}
		if !held {
			if _, err := fmt.Fprintln(out, "\nWhat holds each device:"); err != nil {
				return err
			}
			held = true
		}
		for _, hold := range row.Holds {
			if _, err := fmt.Fprintf(out, "  %s: %s\n", updateReportText(row.DisplayName), updateReportText(hold.Sentence)); err != nil {
				return err
			}
		}
	}
	return nil
}

// updateReportText prints a value as it is when it holds nothing a terminal
// would act on, and quoted with escapes when it does: a device name is the
// operator's own text and can carry control characters.
func updateReportText(value string) string {
	quoted := strconv.QuoteToGraphic(value)
	if quoted == `"`+value+`"` && !strings.ContainsAny(value, "\t") {
		return value
	}
	return quoted
}

func updateReportFilterText(filter operator.UpdateReportFilter) string {
	parts := []string{}
	if filter.HeldOnly {
		parts = append(parts, "held")
	}
	parts = append(parts, "devices")
	if filter.Ring != nil {
		if *filter.Ring == operator.UpdateReportRingNone {
			parts = append(parts, "in no ring")
		} else {
			parts = append(parts, "in the "+updateReportRingName(*filter.Ring)+" ring")
		}
	}
	if !filter.HeldOnly && filter.Ring == nil {
		return ""
	}
	return strings.Join(parts, " ")
}

func updateReportRingName(ring string) string {
	switch ring {
	case "canary":
		return "Canary"
	case "stable":
		return "Stable"
	}
	return updateReportText(ring)
}

func updateReportRingCell(ring *string) string {
	if ring == nil {
		return "none"
	}
	return updateReportRingName(*ring)
}

func updateReportDesiredCell(row operator.UpdateReportRow) string {
	switch {
	case row.DesiredRemoval:
		return "removal"
	case row.DesiredVersion != nil:
		return updateReportText(*row.DesiredVersion)
	case row.DesiredScope != nil:
		return "no version named"
	}
	return "nothing asked"
}

func updateReportRunningCell(row operator.UpdateReportRow) string {
	if row.RunningVersion == nil {
		return "not measured"
	}
	return updateReportText(*row.RunningVersion)
}

func updateReportDeploymentCell(deployment *operator.UpdateReportDeployment) string {
	if deployment == nil {
		return "none"
	}
	cell := updateReportText(deployment.DeploymentID) + " " + updateReportText(deployment.State)
	if deployment.Expedited {
		cell += " (expedited)"
	}
	if deployment.JobState != nil {
		cell += ", job " + updateReportText(*deployment.JobState)
	}
	return cell
}

func updateReportTimeCell(at *time.Time) string {
	if at == nil {
		return "never"
	}
	return at.UTC().Format(time.RFC3339)
}

func updateReportHoldKinds(holds []operator.UpdateHold) string {
	if len(holds) == 0 {
		return "-"
	}
	kinds := make([]string, 0, len(holds))
	for _, hold := range holds {
		kinds = append(kinds, string(hold.Kind))
	}
	return strings.Join(kinds, ", ")
}
