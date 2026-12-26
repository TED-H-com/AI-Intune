package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func runFindingsCommand(ctx context.Context, args []string, out, errOut io.Writer) error {
	return runFindingsCommandWithDeps(ctx, args, out, errOut, productionMachineCommandDeps())
}

func runFindingsCommandWithDeps(ctx context.Context, args []string, out, errOut io.Writer, deps machineCommandDeps) error {
	if len(args) == 0 {
		return errors.New("choose findings list, acknowledge, defer or reopen")
	}
	if args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(errOut, `Usage
  Choose a future RFC3339 deadline or a duration from 1 hour to 7 days for acknowledgement or 30 days for deferral.
  clawctl-hub findings list [--status needs-action|quiet|resolved] [--machine ID] [--json]
  clawctl-hub findings acknowledge|defer --item ID[,ID...] --until RFC3339|24h|7d --reason TEXT (--preview | --confirm)
  clawctl-hub findings reopen --item ID[,ID...] --reason TEXT (--preview | --confirm)`)
		return flag.ErrHelp
	}
	verb := args[0]
	fs := flag.NewFlagSet("findings "+verb, flag.ContinueOnError)
	fs.SetOutput(errOut)
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "Hub URL")
	asJSON := fs.Bool("json", false, "Print JSON")
	var q operator.FindingQuery
	var ids, deadline string
	var preview, confirm bool
	var r store.FindingRequest
	switch verb {
	case "list":
		fs.StringVar(&q.Status, "status", "", "Filter by needs-action, quiet or resolved")
		fs.StringVar(&q.Machine, "machine", "", "Device ID or name")
		fs.StringVar(&q.Code, "code", "", "Finding code")
		fs.StringVar(&q.Cursor, "cursor", "", "Continue from a previous page")
		fs.IntVar(&q.Limit, "limit", 50, "Items per page (1 to 100)")
	case "acknowledge", "defer", "reopen":
		fs.StringVar(&ids, "item", "", "One to 50 comma-separated item IDs")
		fs.StringVar(&r.Reason, "reason", "", "Reason for the decision (1 to 200 characters)")
		fs.BoolVar(&preview, "preview", false, "Show the proposed decision")
		fs.BoolVar(&confirm, "confirm", false, "Apply the decision")
		r.Reopen = verb == "reopen"
		if !r.Reopen {
			fs.StringVar(&deadline, "until", "", "Future RFC3339 deadline or duration from 1h to 7d for acknowledgement or 30d for deferral")
			r.Decision = "acknowledged"
			if verb == "defer" {
				r.Decision = "deferred"
			}
		}
	default:
		return errors.New("choose findings list, acknowledge, defer or reopen")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("use flags after the findings command")
	}
	if verb == "list" {
		if q.Limit < 1 || q.Limit > 100 {
			return errors.New("set --limit to 1 through 100")
		}
	} else {
		if preview == confirm || ids == "" || r.Reason == "" {
			return errors.New("supply --item, --reason and either --preview or --confirm")
		}
		for _, id := range strings.Split(ids, ",") {
			value, err := strconv.ParseInt(id, 10, 64)
			if err != nil || value <= 0 {
				return errors.New("supply positive item IDs separated by commas")
			}
			r.ItemIDs = append(r.ItemIDs, value)
		}
		if !r.Reopen {
			if at, err := time.Parse(time.RFC3339, deadline); err == nil {
				r.Until = &at
			} else {
				seconds, err := findingDuration(deadline)
				if err != nil {
					return err
				}
				r.ForSeconds = &seconds
			}

		}
	}
	client, err := reportHTTPClient("findings", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	if verb == "list" {
		page, err := client.Findings(ctx, q)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeOperatorJSON(out, page)
		}
		return printFindings(out, page)
	}
	receipt, err := client.PreviewFindings(ctx, r)
	if err != nil {
		return err
	}
	label := "Preview"
	if confirm {
		key, err := operator.NewIdempotencyKey("findings")
		if err != nil {
			return err
		}
		r.ForSeconds = nil
		r.Until = receipt.Until
		r.PreviewDigest = receipt.PreviewDigest
		receipt, err = client.ApplyFindings(ctx, r, key)
		if err != nil {
			return err
		}
		label = "Applied"
	}
	if *asJSON {
		return writeOperatorJSON(out, receipt)
	}
	effect := "Reopen"
	if !r.Reopen {
		effect = verb + " until " + receipt.Until.Format(time.RFC3339)
	}
	if _, err := fmt.Fprintf(out, "%s  %s  %s\n", label, effect, r.Reason); err != nil {
		return err
	}
	for _, item := range receipt.Items {
		if _, err := fmt.Fprintf(out, "%d  %s  %s\n", item.ItemID, findingText(item.DisplayName), findingText(item.FindingKey)); err != nil {
			return err
		}
	}
	if preview {
		_, err = fmt.Fprintln(out, "Use --confirm to apply this decision.")
	}
	return err
}

func findingDuration(raw string) (int64, error) {
	if days, ok := strings.CutSuffix(raw, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 && n <= 30 {
			return int64(n) * 86400, nil
		}
	} else if d, err := time.ParseDuration(raw); err == nil && d > 0 && d%time.Second == 0 {
		return int64(d / time.Second), nil
	}
	return 0, errors.New("set --until to an RFC3339 deadline or a whole-second duration such as 24h or 7d")
}
func findingText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func printFindings(out io.Writer, page operator.FindingPage) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tDEVICE\tSTATUS\tSEVERITY\tCODE\tUNTIL\tFINDING")
	for _, item := range page.Items {
		until := ""
		if item.Decision != nil {
			until = item.Decision.Until.Format(time.RFC3339)
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%d\t%s\t%s\t%s\n", item.ItemID, findingText(item.DisplayName), item.Status, item.Severity, item.Code, until, findingText(item.Message))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if page.NextCursor != "" {
		_, err := fmt.Fprintf(out, "Continue with the same filters and --cursor %s\n", page.NextCursor)
		return err
	}
	return nil
}
