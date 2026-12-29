package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"text/tabwriter"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func runUsageReportCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runUsageReportCommandWithDeps(ctx, args, stdout, stderr, productionMachineCommandDeps())
}

func runUsageReportCommandWithDeps(ctx context.Context, args []string, stdout, stderr io.Writer, deps machineCommandDeps) error {
	const usage = "Use clawctl-hub report usage [--machine ID] [--days N] [--json | --csv] [--hub-url URL]."
	fs := flag.NewFlagSet("report usage", flag.ContinueOnError)
	var machine, period, hubURL auditStringFlag
	var asJSON, asCSV auditBoolFlag
	fs.Var(&machine, "machine", "Machine ID for daily counts")
	fs.Var(&period, "days", "UTC calendar days including today (1 to 30, default 7)")
	fs.Var(&asJSON, "json", "Print JSON")
	fs.Var(&asCSV, "csv", "Export CSV")
	fs.Var(&hubURL, "hub-url", "Hub operator API base URL")
	if err := parseCommandFlags(fs, args, stderr, usage, "days"); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(usage)
	}
	if asJSON.value && asCSV.value {
		return errors.New("Use either --json or --csv.")
	}
	if machine.set && !validOperatorChangeQueryText(machine.value, 256) {
		return errors.New("Enter a valid machine ID.")
	}
	if hubURL.set && validateReportChangeCLIText("hub-url", hubURL.value, 2048) != nil {
		return errors.New("Enter a valid Hub URL.")
	}
	var days int
	if period.set {
		n, err := strconv.Atoi(period.value)
		if err != nil || n < 1 || n > operator.MaxUsageReportDays || strconv.Itoa(n) != period.value {
			return errors.New("Set --days to an integer from 1 to 30.")
		}
		days = n
	}
	client, err := reportHTTPClient("report usage", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	report, err := client.UsageReport(ctx, machine.value, days)
	if err != nil {
		var api *operatorclient.APIError
		if errors.As(err, &api) && api.Message != "" {
			return errors.New(api.Message)
		}
		return err
	}
	if asJSON.value {
		return writeOperatorJSON(stdout, report)
	}
	if asCSV.value {
		body, err := operator.ReportCSV(operator.UsageReportCSV(report))
		if err != nil {
			return err
		}
		_, err = io.WriteString(stdout, body)
		return err
	}
	return writeUsageReport(stdout, report)
}

func usageStateLabel(state string) string {
	switch state {
	case store.UsageStateData:
		return "Data"
	case store.UsageStateNoData:
		return "No data"
	case store.UsageStateOff:
		return "Off"
	case store.UsageStateNotInstalled:
		return "Not installed"
	case "listening":
		return "Collecting"
	case "unavailable":
		return "Unavailable. Local port 19877 could not be opened. The agent retries every 5 minutes."
	default:
		return "Not reported"
	}
}

func usageTotalLabel(tokens *int64, partial bool) string {
	if tokens == nil {
		if partial {
			return "No data"
		}
		return "Not collected"
	}
	n := strconv.FormatInt(*tokens, 10)
	if partial {
		n += " Partial"
	}
	return n
}

func writeUsageReport(out io.Writer, report store.UsageReport) error {
	first, last := operator.UsageDates(report)
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "UTC days", first, "to", last)
	if len(report.Machines) == 1 && report.Machines[0].ByDay != nil {
		m := report.Machines[0]
		receiver := "Not reported"
		if m.Receiver != nil {
			receiver = usageStateLabel(m.Receiver.State)
		}
		fmt.Fprintln(w, "Usage collection\t"+receiver)
		fmt.Fprintln(w, "Claude Code\t"+usageStateLabel(m.Claude.State))
		fmt.Fprintln(w, "OpenClaw\t"+usageStateLabel(m.OpenClaw.State))
		fmt.Fprintln(w, "DAY (UTC)\tINPUT\tCACHE READ\tCACHE WRITE\tOUTPUT\tSESSIONS\tOPENCLAW RUNS\tFAILED\tOPENCLAW TOKENS\tTOTAL")
		for _, d := range m.ByDay {
			fmt.Fprint(w, d.Day)
			if c := d.Claude; c != nil {
				fmt.Fprintf(w, "\t%d\t%d\t%d\t%d\t%d", c.InputUncached, c.CacheRead, c.CacheWrite, c.Output, c.Sessions)
			} else {
				fmt.Fprint(w, "\tNo data\tNo data\tNo data\tNo data\tNo data")
			}
			if o := d.OpenClaw; o != nil {
				fmt.Fprintf(w, "\t%d\t%d\t%d", o.Runs, o.Failed, o.Tokens)
			} else {
				fmt.Fprint(w, "\tNo data\tNo data\tNo data")
			}
			fmt.Fprintln(w, "\t"+usageTotalLabel(d.TotalTokens, d.TotalTokens == nil))
		}
		return w.Flush()
	}
	fmt.Fprintln(w, "MACHINE\tCLAUDE CODE\tSESSIONS\tOPENCLAW RUNS\tFAILED\tOPENCLAW TOKENS\tTOTAL")
	row := func(name string, c store.UsageClaude, o store.UsageOpenClaw, total *int64, partial bool) {
		fmt.Fprint(w, name)
		if v := c.Counts; v != nil {
			fmt.Fprintf(w, "\t%d\t%d", v.Total, v.Sessions)
		} else {
			fmt.Fprintf(w, "\t%s\t%s", usageStateLabel(c.State), usageStateLabel(c.State))
		}
		if v := o.Counts; v != nil {
			fmt.Fprintf(w, "\t%d\t%d\t%d", v.Runs, v.Failed, v.Tokens)
		} else {
			label := usageStateLabel(o.State)
			fmt.Fprintf(w, "\t%s\t%s\t%s", label, label, label)
		}
		fmt.Fprintln(w, "\t"+usageTotalLabel(total, partial))
	}
	for _, m := range report.Machines {
		row(m.MachineID, m.Claude, m.OpenClaw, m.TotalTokens, m.Partial)
	}
	t := report.Totals
	row("All machines", t.Claude, t.OpenClaw, t.TotalTokens, t.Partial)
	return w.Flush()
}
