package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/errlog"
	"github.com/TED-H-com/AI-Intune/internal/operator"
)

func runErrorReportCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runErrorReportCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

func runErrorReportCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	const usage = "Use clawctl-hub report errors top|devices|limits|show [--since 24h|7d|30d] [--machine ID] [--component NAME] [--json] [--hub-url URL]. For show, include --fingerprint VALUE or --fingerprint-encoded VALUE."
	if len(argv) == 0 {
		return errors.New(usage)
	}
	cmd := argv[0]
	switch cmd {
	case "top", "devices", "limits", "show":
	case "--help", "-h":
		fmt.Fprintln(errOut, usage)
		return flag.ErrHelp
	default:
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("report errors "+cmd, flag.ContinueOnError)
	var hubURL, since, machine, component, fp, encoded, cursor auditStringFlag
	var asJSON auditBoolFlag
	fs.Var(&hubURL, "hub-url", "Hub operator API base URL")
	fs.Var(&since, "since", "Receipt window (24h, 7d or 30d)")
	fs.Var(&machine, "machine", "Device ID")
	if cmd != "limits" {
		fs.Var(&component, "component", "Exact component")
	}
	if cmd == "show" {
		fs.Var(&fp, "fingerprint", "Exact fingerprint")
		fs.Var(&encoded, "fingerprint-encoded", "Percent-encoded fingerprint from top")
		fs.Var(&cursor, "cursor", "Next page cursor")
	}
	fs.Var(&asJSON, "json", "Print JSON")
	valueFlag := "since"
	if cmd == "show" {
		switch argv[len(argv)-1] {
		case "--cursor", "-cursor":
			valueFlag = "cursor"
		case "--fingerprint", "-fingerprint":
			valueFlag = "fingerprint"
		case "--fingerprint-encoded", "-fingerprint-encoded":
			valueFlag = "fingerprint-encoded"
		}
	}
	if err := parseCommandFlags(fs, argv[1:], errOut, usage, valueFlag); err != nil {
		return err
	}
	if since.set && since.value == "" {
		return errorReportCLIError(operator.ErrErrorReportPeriod)
	}
	if fs.NArg() != 0 {
		return errors.New(usage)
	}
	if hubURL.set && validateReportChangeCLIText("hub-url", hubURL.value, 2048) != nil {
		return errors.New("Enter a valid Hub URL.")
	}
	if encoded.set {
		if fp.set {
			return errors.New("Use either --fingerprint or --fingerprint-encoded.")
		}
		value, err := url.PathUnescape(encoded.value)
		if err != nil || !utf8.ValidString(value) || strings.TrimSpace(value) == "" {
			return errors.New("Set --fingerprint-encoded to a percent-encoded fingerprint from top.")
		}
		if len(value) > errlog.MaxFingerprintBytes {
			return fmt.Errorf("Set --fingerprint-encoded to a fingerprint of at most %d bytes before encoding.", errlog.MaxFingerprintBytes)
		}
		fp.value = value
	}
	q := operator.ErrorReportRequest{Since: since.value, Machine: machine.value, Component: component.value, Fingerprint: fp.value, Cursor: cursor.value}
	if _, err := operator.ParseErrorReportQuery(q.Query(), cmd == "show"); err != nil {
		return errorReportCLIError(err)
	}
	if cursor.set && cursor.value == "" {
		return errorReportCLIError(operator.ErrErrorReportCursor)
	}
	client, err := reportHTTPClient("report errors", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	var report any
	switch cmd {
	case "top":
		report, err = client.ErrorSummary(ctx, q)
	case "devices":
		report, err = client.ErrorDevices(ctx, q)
	case "limits":
		report, err = client.ErrorLimits(ctx, q)
	case "show":
		report, err = client.ErrorRecords(ctx, q)
	}
	if err != nil {
		return errorReportCLIError(err)
	}
	if asJSON.value {
		return writeOperatorJSON(out, report)
	}
	return writeErrorReport(out, report)
}

func errorReportCLIError(err error) error {
	switch {
	case errors.Is(err, operator.ErrErrorReportPeriod):
		return errors.New("Set --since to 24h, 7d or 30d.")
	case errors.Is(err, operator.ErrErrorReportFingerprint):
		return errors.New("Use --fingerprint to select error records.")
	case errors.Is(err, operator.ErrErrorReportFingerprintLength):
		return fmt.Errorf("Set --fingerprint to at most %d bytes.", errlog.MaxFingerprintBytes)
	case errors.Is(err, operator.ErrErrorReportCursor):
		return errors.New("This cursor is not valid for these filters. Run the command again without --cursor.")
	default:
		return err
	}
}

func errorDeviceLabel(d operator.ErrorDevice) string {
	switch d.State {
	case operator.ErrorDeviceUnknown:
		return d.MachineID + " (Unknown device)"
	case operator.ErrorDeviceRetired:
		return d.Name.Text + " (" + d.MachineID + ", Retired)"
	default:
		return d.Name.Text + " (" + d.MachineID + ")"
	}
}

func errorFilterArg(value string) string {
	if strings.IndexFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 {
		return shellMachineID(value)
	}
	// Keep control characters out of the terminal and preserve them in the filter.
	quoted := strconv.QuoteToASCII(value)
	return "$'" + strings.ReplaceAll(quoted[1:len(quoted)-1], "'", `\'`) + "'"
}

func writeErrorSelectors(w io.Writer, rows []operator.ErrorSummaryRow) {
	heading := false
	for _, row := range rows {
		if row.FingerprintTooLong {
			continue
		}
		link, err := url.Parse(row.RecordsURL)
		if err != nil {
			continue
		}
		q := link.Query()
		fp := q.Get("fingerprint")
		if fp == row.Fingerprint.Text && fp == strings.TrimSpace(fp) {
			continue
		}
		if !heading {
			fmt.Fprintln(w, "To list records for fingerprints shown inexactly:")
			heading = true
		}
		// QueryEscape leaves only unreserved bytes, except that spaces become '+'.
		encoded := strings.ReplaceAll(url.QueryEscape(fp), "+", "%20")
		fmt.Fprint(w, "clawctl-hub report errors show --fingerprint-encoded ", encoded)
		for _, name := range []string{"since", "machine", "component"} {
			if value := q.Get(name); value != "" {
				fmt.Fprintf(w, " --%s %s", name, errorFilterArg(value))
			}
		}
		fmt.Fprintln(w)
	}
}

func writeErrorReport(out io.Writer, report any) error {
	w := bufio.NewWriter(out)
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	more, empty := false, false
	switch v := report.(type) {
	case operator.ErrorSummary:
		empty, more = len(v.Rows) == 0, v.More
		fmt.Fprintln(table, "OCCURRENCES\tRECORDS\tDEVICES\tFIRST RECEIPT\tLAST RECEIPT\tFINGERPRINT\tCOMPONENT\tLEVEL\tCODE\tMESSAGE")
		for _, r := range v.Rows {
			if r.FingerprintTooLong {
				fmt.Fprintf(table, "%d\t%d\t%d\t%s\t%s\t%s\n", r.Occurrences, r.Records, r.Devices, r.FirstReceipt, r.LastReceipt, r.Fingerprint.Text)
				continue
			}
			fmt.Fprintf(table, "%d\t%d\t%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Occurrences, r.Records, r.Devices, r.FirstReceipt, r.LastReceipt, r.Fingerprint.Text, r.Component.Text, r.Level.Text, r.Code.Text, r.Message.Text)
		}
	case operator.ErrorDevices:
		empty, more = len(v.Rows) == 0, v.More
		fmt.Fprintln(table, "DEVICE\tCOMPONENT\tRECORDS\tOCCURRENCES\tLAST RECEIPT")
		for _, r := range v.Rows {
			fmt.Fprintf(table, "%s\t%s\t%d\t%d\t%s\n", errorDeviceLabel(r.Device), r.Component.Text, r.Records, r.Occurrences, r.LastReceipt)
		}
	case operator.ErrorLimits:
		if len(v.Rows) == 0 {
			_, err := fmt.Fprintln(out, "No records were refused in this window.")
			return err
		}
		fmt.Fprintln(table, "DEVICE\tNOT STORED\tOCCURRENCES\tLATEST HOUR (UTC)")
		for _, r := range v.Rows {
			fmt.Fprintf(table, "%s\t%d\t%d\t%s\n", errorDeviceLabel(r.Device), r.Records, r.Occurrences, r.LastHour)
		}
	case operator.ErrorRecords:
		empty = len(v.Rows) == 0
		for _, r := range v.Rows {
			version := r.Version.Text
			if version == "" {
				version = "Version not reported"
			}
			context := string(r.Context)
			if !r.HasContext() {
				context = "No context supplied"
			}
			fmt.Fprintf(w, "Received %s · Record time %s · %s\n%s %s · %s · %s · Occurrences %d\n%s\n%s\n", r.ReceivedAt, r.TS.Format(time.RFC3339Nano), errorDeviceLabel(r.Device), r.Component.Text, version, r.Level.Text, r.Code.Text, r.Count, r.Message.Text, context)
			if r.ContextTruncated {
				fmt.Fprintln(w, "Context truncated.")
			}
		}
		if v.NextCursor != "" {
			fmt.Fprintln(w, "Next page with --cursor", v.NextCursor)
		}
	}
	if empty {
		fmt.Fprintln(w, "No error records in this window.")
	} else if err := table.Flush(); err != nil {
		return err
	}
	if summary, ok := report.(operator.ErrorSummary); ok {
		writeErrorSelectors(w, summary.Rows)
	}
	if more {
		fmt.Fprintln(w, "Showing the first 200 rows. Narrow the filters to see more.")
	}
	return w.Flush()
}
