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
	"github.com/TED-H-com/AI-Intune/internal/web"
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
  clawctl-hub findings list [--status needs-action|quiet|resolved] [--machine ID] [--code CODE] [--limit 1-100] [--cursor TOKEN] [--json] [--hub-url URL]

1. Preview the decision
  clawctl-hub findings acknowledge|defer --item ID[,ID...] --until DURATION|RFC3339 --reason TEXT --preview
  clawctl-hub findings reopen --item ID[,ID...] --reason TEXT --preview
  acknowledge: --until DURATION from 1h to 7d, or a future RFC 3339 deadline within 7 days
  defer: --until DURATION from 1h to 30d, or a future RFC 3339 deadline within 30 days

2. Run the printed command to apply the reviewed decision
  clawctl-hub findings acknowledge|defer --item ID[,ID...] --until RFC3339 --reason TEXT --preview-digest DIGEST --idempotency-key KEY --confirm
  clawctl-hub findings reopen --item ID[,ID...] --reason TEXT --preview-digest DIGEST --idempotency-key KEY --confirm
  Add --hub-url URL to choose the Hub or --json to print only the receipt.`)
		return flag.ErrHelp
	}
	verb := args[0]
	fs := flag.NewFlagSet("findings "+verb, flag.ContinueOnError)
	fs.SetOutput(errOut)
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "Hub URL")
	asJSON := fs.Bool("json", false, "Print JSON")
	var q operator.FindingQuery
	var ids, deadline, key string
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
		fs.StringVar(&ids, "item", "", fmt.Sprintf("One to %d comma-separated item IDs", store.AttentionLimit))
		fs.StringVar(&r.Reason, "reason", "", "Reason for the decision (1 to 200 characters)")
		fs.BoolVar(&preview, "preview", false, "Show the proposed decision")
		fs.BoolVar(&confirm, "confirm", false, "Apply the reviewed decision")
		fs.StringVar(&r.PreviewDigest, "preview-digest", "", "Digest from the preview")
		fs.StringVar(&key, "idempotency-key", "", "Request key from the preview, reused for retries")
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
		if preview && (r.PreviewDigest != "" || key != "") {
			return errors.New("Use --preview-digest and --idempotency-key with --confirm only.")
		}
		const reviewFirst = "Run the command with --preview first, then run the confirm line it prints."
		if confirm && strings.TrimSpace(r.PreviewDigest) == "" {
			return errors.New(reviewFirst)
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
				// A retry can replay a decision even after its deadline.
				if preview {
					if err := r.CheckFindingDeadline(time.Now().UTC()); err != nil {
						return err
					}
				}
			} else if confirm {
				return errors.New(reviewFirst)
			} else {
				seconds := findingDuration(deadline)
				r.ForSeconds = &seconds
				if err := r.CheckFindingDuration(); err != nil {
					return err
				}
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
	if key == "" {
		key, err = operator.NewIdempotencyKey("findings")
		if err != nil {
			return err
		}
	}
	var receipt store.FindingReceipt
	label := "Preview"
	if confirm {
		receipt, err = client.ApplyFindings(ctx, r, key)
		label = "Applied"
	} else {
		receipt, err = client.PreviewFindings(ctx, r)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		if preview {
			return writeOperatorJSON(out, findingCLIPreview{receipt, key})
		}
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
		if d := item.CurrentDecision; d != nil {
			if _, err := fmt.Fprintf(out, "    replaces: %s until %s by %s: %s\n", d.Decision, d.Until.UTC().Format(time.RFC3339), findingText(d.ActorName), findingText(d.Reason)); err != nil {
				return err
			}
		}
	}
	if preview {
		line := "clawctl-hub findings " + verb + " --item " + ids
		if receipt.Until != nil {
			line += " --until " + receipt.Until.UTC().Format(time.RFC3339)
		}
		line += " --reason " + findingShellArg(r.Reason)
		if hubURL.set {
			line += " --hub-url " + findingShellArg(hubURL.value)
		}
		_, err = fmt.Fprintf(out, "To apply exactly this decision, run:\n  %s --preview-digest %s --idempotency-key %s --confirm\n", line, receipt.PreviewDigest, key)
	}
	return err
}

type findingCLIPreview struct {
	store.FindingReceipt
	IdempotencyKey string `json:"idempotency_key"`
}

func findingShellArg(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func findingDuration(raw string) int64 {
	if days, ok := strings.CutSuffix(raw, "d"); ok {
		if n, err := strconv.ParseInt(days, 10, 32); err == nil {
			return n * 86400
		}
	} else if d, err := time.ParseDuration(raw); err == nil && d%time.Second == 0 {
		return int64(d / time.Second)
	}
	return 0
}

func findingText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func findingCell(item operator.FindingItem) string {
	text := item.Message
	if text == "" {
		text = strings.ReplaceAll(item.Subject, "\x1f", " / ")
	}
	if text == "" {
		text = item.Code
	}
	switch item.EvidenceState {
	case "clearing":
		text += " (clearing)"
	case "not-reporting":
		text += " (device not reporting)"
	case "not-evaluated":
		text += " (not evaluated)"
	}
	return findingText(text)
}

func printFindings(out io.Writer, page operator.FindingPage) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', tabwriter.StripEscape)
	fmt.Fprintln(w, "ID\tDEVICE\tSTATUS\tSEVERITY\tCODE\tUNTIL\tEVIDENCE\tFINDING")
	for _, item := range page.Items {
		status, until, evidence := item.Status, "", ""
		if item.Decision != nil {
			status = item.Decision.Decision
			until = item.Decision.Until.UTC().Format(time.RFC3339)
		}
		if item.EvidenceAt != nil {
			evidence = item.EvidenceAt.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s", item.ItemID, findingText(item.DisplayName), status, web.SeverityLabelEnglish(item.Severity), item.Code, until, evidence, findingCell(item))
		if d := item.Decision; d != nil {
			// Keep the indented line in the final cell so tabwriter aligns
			// columns across the entire page.
			fmt.Fprintf(w, "\xff\n    %s by %s until %s: %s\xff", d.Decision, findingText(d.ActorName), until, findingText(d.Reason))
		}
		fmt.Fprintln(w)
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
