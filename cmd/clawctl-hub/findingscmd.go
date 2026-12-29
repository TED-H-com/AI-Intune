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
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

const findingsMachineHelp = "--machine takes a device ID or exact name; a name shared by several devices includes all of them."

func runFindingsCommand(ctx context.Context, args []string, out, errOut io.Writer) error {
	return runFindingsCommandWithDeps(ctx, args, out, errOut, productionMachineCommandDeps())
}

func runFindingsCommandWithDeps(ctx context.Context, args []string, out, errOut io.Writer, deps machineCommandDeps) error {
	if len(args) == 0 {
		return errors.New("choose findings list, acknowledge, defer or reopen")
	}
	if args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(errOut, `Usage
  clawctl-hub findings list [--status needs-action|quiet|resolved] [--machine ID|NAME] [--code CODE] [--limit 1-100] [--cursor TOKEN] [--json] [--hub-url URL]
  `+findingsMachineHelp+`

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
		fs.StringVar(&q.Machine, "machine", "", findingsMachineHelp)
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
		if !q.ValidStatus() {
			return errors.New("set --status to needs-action, quiet or resolved")
		}
	} else {
		if preview == confirm {
			return errors.New("Choose --preview or --confirm.")
		}
		if strings.TrimSpace(ids) == "" {
			return fmt.Errorf("Set --item to 1 to %d comma-separated item IDs from findings list.", store.AttentionLimit)
		}
		if strings.TrimSpace(r.Reason) == "" {
			return errors.New("Set --reason to 1 to 200 characters.")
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
			var api *operatorclient.APIError
			if errors.As(err, &api) {
				switch {
				case api.Code == store.OperatorCodeMachineNotFound:
					return errors.New("Device not found. Run clawctl-hub machines list.")
				case api.Code == "BAD_REQUEST" && api.Message == operator.FindingCursorMessage:
					return errors.New("Run the command again without --cursor, or with the --cursor value printed by the previous page.")
				}
			}
			return err
		}
		if *asJSON {
			return writeOperatorJSON(out, page)
		}
		return printFindings(out, page, q)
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
		var api *operatorclient.APIError
		if errors.As(err, &api) && len(api.Items) > 0 {
			if preview {
				return errors.New(web.FindingPreviewRefusalCLI(api.Code, api.Items))
			}
			return findingChangedError(api.Items)
		}
		return err
	}
	if *asJSON {
		if preview {
			return writeOperatorJSON(out, findingCLIPreview{receipt, key})
		}
		return writeOperatorJSON(out, receipt)
	}
	if receipt.Replayed {
		label = "Decision already recorded at " + receipt.AppliedAt.UTC().Format(time.RFC3339)
	}
	effect := "Reopen"
	if !r.Reopen {
		effect = verb + " until " + receipt.Until.Format(time.RFC3339)
	}
	if _, err := fmt.Fprintf(out, "%s  %s  %s\n", label, effect, findingText(r.Reason)); err != nil {
		return err
	}
	devices := make(findingDevices)
	for _, item := range receipt.Items {
		devices.add(item.DisplayName, item.MachineID)
	}
	for _, item := range receipt.Items {
		if _, err := fmt.Fprintf(out, "%d  %s  %s\n", item.ItemID, devices.label(item.DisplayName, item.MachineID), findingText(web.FindingNameEnglish(web.FindingTargetItem(item)))); err != nil {
			return err
		}
		d := item.CurrentDecision
		if confirm {
			d = item.ReplacedDecision
		}
		if d != nil {
			action := "replaces"
			if r.Reopen {
				action = "ends"
			}
			if _, err := fmt.Fprintf(out, "    %s: %s until %s by %s: %s\n", action, d.Decision, d.Until.UTC().Format(time.RFC3339), findingText(d.ActorName), findingText(d.Reason)); err != nil {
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
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

type findingDevices map[string]map[string]bool

func (devices findingDevices) add(name, id string) {
	name = findingText(name)
	if devices[name] == nil {
		devices[name] = make(map[string]bool)
	}
	devices[name][id] = true
}

func shortDeviceLabel(name, id string) string {
	return fmt.Sprintf("%s · %.8s", name, findingText(id))
}

func (devices findingDevices) shortLabel(name, id string) string {
	name = findingText(name)
	if len(devices[name]) >= 2 {
		return shortDeviceLabel(name, id)
	}
	return name
}

func (devices findingDevices) label(name, id string) string {
	name = findingText(name)
	if len(devices[name]) >= 2 {
		return name + " (machine " + findingText(id) + ")"
	}
	return name
}

func findingChangedError(items []operator.FindingState) error {
	devices := make(findingDevices)
	for _, item := range items {
		devices.add(item.DisplayName, item.MachineID)
	}
	var out strings.Builder
	fmt.Fprintln(&out, "Nothing changed. These items changed since the preview:")
	w := tabwriter.NewWriter(&out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tDEVICE\tFINDING\tCURRENT STATE")
	for _, state := range items {
		item := store.FindingItem{ItemID: state.ItemID, Code: state.Code, Status: state.CurrentState}
		switch state.CurrentState {
		case "cleared", "retired":
			item.Status, item.Resolution = "resolved", state.CurrentState
		case "acknowledged", "deferred":
			item.Status = "quiet"
			item.Decision = &store.FindingDecision{Decision: state.CurrentState, Until: *state.Until}
		}
		device, finding := "-", "-"
		if state.CurrentState != "unavailable" {
			device = devices.label(state.DisplayName, state.MachineID)
			finding = findingText(web.FindingNameEnglish(item))
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", item.ItemID, device, finding, findingText(web.FindingCurrentStateEnglish(item)))
	}
	w.Flush()
	out.WriteString("Run clawctl-hub findings list, then preview again.")
	return errors.New(out.String())
}

func shellMachineID(machine string) string {
	id := findingText(machine)
	if strings.IndexFunc(id, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-", r)
	}) >= 0 {
		return findingShellArg(id)
	}
	return id
}

// shellFileID quotes an AI policy file ID unless it is a plain path of
// letters, digits and "._-/".
func shellFileID(file string) string {
	id := findingText(file)
	if id == "" || strings.IndexFunc(id, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-/", r)
	}) >= 0 {
		return findingShellArg(id)
	}
	return id
}

func findingStep(kind operator.MachineActionKind, machine string) string {
	id := shellMachineID(machine)
	switch kind {
	case operator.MachineActionDeviceSync, operator.MachineActionCollectDiagnostics:
		return "clawctl-hub job create --kind " + strings.ReplaceAll(string(kind), "_", "-") + " --machine " + id + " --preview"
	case operator.MachineActionRetire:
		return "clawctl-hub machine lifecycle --machine " + id + " --set retired --preview"
	case operator.MachineActionIdentityAccept:
		return "clawctl-hub machine identity --machine " + id + " --preview"
	case operator.MachineActionRevokeEnrollToken:
		return "clawctl-hub enroll-token revoke --preview " + id
	case operator.MachineActionConnect, operator.MachineActionOpenTerminal:
		return web.FindingActionPath(findingText(machine), kind)
	}
	return ""
}

// printFindings prints the rows and, for a list the confirming findings will
// join, the notice about them. The notice also follows an empty list.
func printFindings(out io.Writer, page operator.FindingPage, q operator.FindingQuery) error {
	if err := printFindingRows(out, page, q); err != nil {
		return err
	}
	if q.Status != "" && q.Status != "needs-action" {
		return nil
	}
	notice, err := web.FindingConfirmationEnglish(page.Counts)
	if err != nil || notice == "" {
		return err
	}
	_, err = fmt.Fprintln(out, notice)
	return err
}

func printFindingRows(out io.Writer, page operator.FindingPage, q operator.FindingQuery) error {
	if len(page.Items) == 0 {
		var filters []string
		for _, f := range []struct{ name, value string }{{"status", q.Status}, {"machine", q.Machine}, {"code", q.Code}} {
			if f.value != "" {
				filters = append(filters, f.name+"="+findingText(f.value))
			}
		}
		if len(filters) == 0 {
			_, err := fmt.Fprintln(out, "The findings queue is empty.")
			return err
		}
		_, err := fmt.Fprintln(out, "No matching items.", strings.Join(filters, " "))
		return err
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', tabwriter.StripEscape)
	resolved := q.Status == "resolved"
	if resolved {
		fmt.Fprintln(w, "ID\tDEVICE\tFINDING\tOUTCOME\tFIRST SEEN ABSENT\tLEFT THE QUEUE")
	} else {
		fmt.Fprintln(w, "ID\tDEVICE\tSTATUS\tSEVERITY\tCODE\tUNTIL\tLAST CONTACT\tFINDING")
	}
	for _, item := range page.Items {
		// Keep continuation lines inside the last cell for alignment across the page.
		fmt.Fprintf(w, "%d\t%s\t", item.ItemID, shortDeviceLabel(findingText(item.DisplayName), item.MachineID))
		finding := findingText(web.FindingNameEnglish(item.FindingItem))
		if resolved {
			absent, left := "-", "-"
			if item.Resolution == "cleared" && item.ResolvedAt != nil {
				absent = item.ResolvedAt.UTC().Format(time.RFC3339)
			}
			if item.Resolution == "retired" || item.ResolvedAt != nil && item.ChangedAt.After(*item.ResolvedAt) {
				left = item.ChangedAt.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s", finding, item.Resolution, absent, left)
		} else {
			status, until, contact := item.Status, "", ""
			if item.Decision != nil {
				status = item.Decision.Decision
				until = item.Decision.Until.UTC().Format(time.RFC3339)
			}
			if item.LastContactAt != nil {
				contact = item.LastContactAt.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s", status, web.SeverityLabelEnglish(item.Severity), item.Code, until, contact, finding)
			if d := item.Decision; d != nil {
				fmt.Fprintf(w, "\xff\n    %s by %s until %s: %s\xff", d.Decision, findingText(d.ActorName), until, findingText(d.Reason))
			}
		}
		if evidence := web.FindingEvidenceEnglish(item.FindingItem); evidence != "" {
			fmt.Fprintf(w, "\xff\n    %s\xff", evidence)
		}
		if j := item.SyncJob; j != nil {
			at := j.CreatedAt
			if j.FinishedAt != nil {
				at = *j.FinishedAt
			}
			fmt.Fprintf(w, "\xff\n    Device sync: %s  %s  %s\xff", findingText(web.FindingSyncStateEnglish(j.State)), at.UTC().Format(time.RFC3339), findingText(j.JobID))
		}
		if item.ActionsUnavailable {
			fmt.Fprint(w, "\xff\n    Next steps unavailable.\xff")
		} else {
			for _, kind := range item.ActionKinds {
				if step := findingStep(kind, item.MachineID); step != "" {
					fmt.Fprintf(w, "\xff\n    Next: %s\xff", step)
				}
			}
			if item.AIFileRestore != "" {
				fmt.Fprintf(w, "\xff\n    Next: clawctl-hub ai-policy restore --machine %s --file %s\xff", shellMachineID(item.MachineID), shellFileID(item.Subject))
			}
		}
		fmt.Fprintln(w)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if page.NextCursor != "" {
		if _, err := fmt.Fprintf(out, "Continue with the same filters and --cursor %s\n", page.NextCursor); err != nil {
			return err
		}
	}
	return nil
}
