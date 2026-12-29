package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/store"
)

const machineReadinessUsage = `Usage: clawctl-hub machine readiness --machine <name|id> [--json] [--hub-url URL]
  Shows one machine's host readiness checklist, the same way as the console's
  Readiness page: what needs you, what is fixing itself and what is done, each
  with its next step, and the Agent's service user and last report. An admin
  changes the machine's readiness targets on that page.
`

// runMachineReadinessSubcommand reads the checklist the console's Readiness
// page draws for one machine, through the HTTP operator API.
func runMachineReadinessSubcommand(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("machine readiness", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprint(errOut, machineReadinessUsage)
		fs.PrintDefaults()
	}
	var machine, hubURL auditStringFlag
	fs.Var(&machine, "machine", machineTargetHelp)
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("machine readiness: positional arguments are not accepted: %q", strings.Join(fs.Args(), " "))
	}
	if strings.TrimSpace(machine.value) == "" {
		return errors.New("machine readiness: --machine is required")
	}
	for _, field := range []struct {
		name  string
		value auditStringFlag
		max   int
	}{{"machine", machine, 256}, {"hub-url", hubURL, 2048}} {
		if field.value.set {
			if err := validateReportChangeCLIText(field.name, field.value.value, field.max); err != nil {
				return errors.New(strings.NewReplacer("report changes:", "machine readiness:").Replace(err.Error()))
			}
		}
	}
	client, err := reportHTTPClient("machine readiness", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	_, checklist, err := readMachineTarget(ctx, client, machine.value, client.MachineReadiness)
	if err != nil {
		return fmt.Errorf("failed to read host readiness (HTTP operator API): %w", err)
	}
	if *jsonOutput {
		return writeOperatorJSON(out, checklist)
	}
	return writeMachineReadiness(out, checklist)
}

// readinessBucketOrder and readinessBucketHeading follow the console page:
// what needs a person first, then what is fixing itself, then what is done.
var readinessBucketOrder = []string{"needs_you", "auto", "done"}

func readinessBucketHeading(bucket string, c store.HostChecklist) string {
	switch bucket {
	case "needs_you":
		return fmt.Sprintf("Needs you (%d):", c.NeedsYou)
	case "auto":
		return fmt.Sprintf("Fixing itself (%d):", c.Auto)
	default:
		return fmt.Sprintf("Done (%d):", c.Done)
	}
}

func writeMachineReadiness(out io.Writer, c store.HostChecklist) error {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP operator API. Host readiness of %s (machine %s).\n", terminalSafe(c.DisplayName), terminalSafe(c.MachineID))
	user := "unknown"
	if c.Facts != nil && c.Facts.ServiceUser != "" {
		user = terminalSafe(c.Facts.ServiceUser)
	}
	report := "Waiting for the first report."
	if c.ReceivedAt != nil {
		report = "Last report: " + c.ReceivedAt.UTC().Format(time.RFC3339) + "."
	}
	fmt.Fprintf(&b, "Agent service user: %s. %s\n", user, report)
	fmt.Fprintf(&b, "Disks ready to set up: %d\n", c.ReadyDisks)
	for _, bucket := range readinessBucketOrder {
		fmt.Fprintf(&b, "\n%s\n", readinessBucketHeading(bucket, c))
		listed := 0
		for _, item := range c.Items {
			if item.Bucket != bucket {
				continue
			}
			listed++
			fmt.Fprintf(&b, "  - %s: %s\n", readinessItemLabel(item), readinessItemStatus(item))
			if bucket != "done" && item.Doc != "" {
				fmt.Fprintf(&b, "    Instructions: %s\n", readinessPlain(item.Doc))
			}
		}
		if listed == 0 {
			b.WriteString("  (none)\n")
		}
	}
	var closing []string
	if c.NeedsYou == 0 {
		closing = append(closing, "Nothing needs you right now.")
	}
	if c.Facts != nil && c.Facts.BackupLastSuccess != nil {
		closing = append(closing, "Backup last completed OK: "+c.Facts.BackupLastSuccess.UTC().Format(time.RFC3339))
	}
	if len(closing) > 0 {
		b.WriteString("\n" + strings.Join(closing, "\n") + "\n")
	}
	if c.NeedsYou > 0 {
		b.WriteString("\nAn admin sets this machine's readiness targets (access path, scoped sudoers drop-in, backup unit) on the console's Readiness page; a step that says \"below\" means that form.\n")
	}
	_, err := io.WriteString(out, b.String())
	return err
}

// readinessItemLabel names an item the way the console does: by its key,
// keeping the CLI, unit or access path in it as data.
func readinessItemLabel(item store.ReadinessItem) string {
	switch {
	case item.Key == "checkin":
		return "Agent check-in"
	case item.Key == "sudoers":
		return "Scoped sudoers"
	case item.Key == "notifications":
		return "Notification bindings"
	case item.Key == "backup_unit":
		return "Backup job"
	case item.Key == "backup_recent":
		return "Backup last completed OK"
	case item.Key == "reachability":
		if path, ok := strings.CutPrefix(item.Name, "Reachability ("); ok && strings.HasSuffix(path, ")") {
			return "Reachability (" + readinessPlain(strings.TrimSuffix(path, ")")) + ")"
		}
		return "Reachability"
	case strings.HasPrefix(item.Key, "signin:"):
		return readinessPlain(strings.TrimPrefix(item.Key, "signin:")) + " signed in"
	case strings.HasPrefix(item.Key, "unit:"):
		return readinessPlain(strings.TrimPrefix(item.Key, "unit:")) + " on"
	}
	return readinessPlain(item.Name)
}

// readinessItemStatus is the console's status sentence: the status alone when
// the item passes, otherwise the status and the next step.
func readinessItemStatus(item store.ReadinessItem) string {
	status := "Unknown"
	switch item.Status {
	case "pass":
		return "Pass"
	case "fail":
		status = "Fail"
	case "not_assigned":
		status = "Not assigned"
	}
	if item.NextAction == "" {
		return status
	}
	return status + ". " + readinessPlain(item.NextAction)
}

// readinessPlain prints Hub text as it is when every character is printable,
// and quoted with escapes otherwise, so no control or direction character in
// a unit name or an Agent's reason reaches the terminal.
func readinessPlain(value string) string {
	for _, r := range value {
		if !strconv.IsGraphic(r) {
			return terminalSafe(value)
		}
	}
	return value
}
