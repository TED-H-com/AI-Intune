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
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const joinsUsage = `Usage: clawctl-hub joins [--json] [--hub-url URL]
  Lists the devices waiting to join this Hub, the same way as the console's
  Waiting to join page: each device's join code, host name, the name it will
  get, its system, user and address, the request expiry, the last
  installer contact and the approval state.
  Match the code shown on the new device before you approve it.
  Approving or rejecting a device needs an admin on that page.
`

func cmdJoins(argv []string) {
	if err := runJoinsCommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func runJoinsCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runJoinsCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps(), time.Now)
}

// runJoinsCommandWithDeps reads the same join requests as the console's
// Waiting to join page through the HTTP operator API.
func runJoinsCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps, now func() time.Time) error {
	fs := flag.NewFlagSet("joins", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprint(errOut, joinsUsage)
		fs.PrintDefaults()
	}
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("joins: positional arguments are not accepted: %q", strings.Join(fs.Args(), " "))
	}
	client, err := reportHTTPClient("joins", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	rows, err := client.JoinRequestsList(ctx)
	if err != nil {
		return fmt.Errorf("failed to read devices waiting to join (HTTP operator API): %w", err)
	}
	if *jsonOutput {
		if rows == nil {
			rows = []store.JoinRequest{}
		}
		return writeOperatorJSON(out, operator.JoinRequestsResult{Requests: rows})
	}
	return writeJoins(out, rows, now())
}

func writeJoins(out io.Writer, rows []store.JoinRequest, now time.Time) error {
	if len(rows) == 0 {
		_, err := fmt.Fprintln(out, "HTTP operator API. No devices are waiting to join.")
		return err
	}
	if _, err := fmt.Fprintf(out, "HTTP operator API. %s\n", joinsHeadline(rows)); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "CODE\tHOST\tNAME IF APPROVED\tSYSTEM\tUSER\tSOURCE\tEXPIRES\tLAST CONTACT\tSTATE")
	for _, j := range rows {
		contact := "-"
		if j.LastContactAt != nil {
			contact = j.LastContactAt.UTC().Format(time.RFC3339)
		}
		// An approved request shows the name it was approved with.
		name := operator.JoinDisplayName(j.Hostname)
		if j.ApprovedName != "" {
			name = j.ApprovedName
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			terminalSafe(j.Code),
			terminalSafe(j.Hostname),
			terminalSafe(name),
			terminalSafe(j.OS+"/"+j.Arch),
			terminalSafe(j.User),
			terminalSafe(j.ClientIP),
			joinExpiresText(j.ExpiresAt, now),
			contact, joinStateText(j),
		)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if expiry, full := store.JoinQueueFullUntil(rows); full {
		if _, err := fmt.Fprintf(out, "\nAll %d join slots are taken. Approve or reject a waiting device below, or wait until %s UTC, when the oldest request expires.\n", store.JoinQueueCapacity, expiry.Format("15:04")); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(out, "\nMatch the code shown on each new device before you approve it. An admin approves or rejects devices on the console's Waiting to join page, and can change the name there first.")
	return err
}

// joinsHeadline counts the requests waiting for approval, as the console
// does. Every listed request stays in the table under it.
func joinsHeadline(rows []store.JoinRequest) string {
	n := 0
	for _, j := range rows {
		if j.WaitingForApproval() {
			n++
		}
	}
	switch n {
	case 0:
		return "No device is waiting for approval."
	case 1:
		return "1 device is waiting to join."
	}
	return fmt.Sprintf("%d devices are waiting to join.", n)
}

// joinStateText says where a request stands, in the console's words. An
// approval the installer has not collected created a registration that stays
// on the roster, and the row says so as the console does.
func joinStateText(j store.JoinRequest) string {
	var state string
	switch j.State {
	case "pending":
		if j.LastContactAt == nil {
			return "The installer has not asked since the Hub started. Run clawctl-hub joins again in a few seconds. If it still has not asked, run the join command on the device again and approve the new code."
		}
		if !j.InstallerWaiting {
			return "The installer stopped asking at " + j.LastContactAt.UTC().Format(time.RFC3339) + ". Run the join command on the device again and approve the new code."
		}
		return "Waiting for approval."
	case "approved":
		state = "Approved. The installer has not collected the approval."
	case "approval_expired":
		if j.InstallerWaiting && j.LastContactAt != nil {
			return "Approval expired. Approve again to create a new registration. " + joinFirstRegistrationText
		}
		state = "Approval expired."
	default:
		return terminalSafe(j.State)
	}
	switch {
	case j.LastContactAt == nil:
		state += " The installer has not asked since the Hub started."
	case !j.InstallerWaiting:
		state += " Run the join command on the device again and approve the new code."
	default:
		// Approved while the installer waits: it collects the approval next.
		return state
	}
	if j.State == "approved" {
		return state + " The registration this approval created stays on the roster until you retire it."
	}
	return state + " " + joinFirstRegistrationText
}

const joinFirstRegistrationText = "The registration the first approval created stays on the roster until you retire it."

// joinExpiresText states the time left the way the console does: whole
// minutes, never rounded up, and "in under a minute" in the last minute, so
// the operator knows whether there is time to compare the code and approve.
func joinExpiresText(expires, now time.Time) string {
	if expires.IsZero() {
		return "-"
	}
	left := expires.Sub(now)
	if left <= 0 {
		return "expired"
	}
	if left < time.Minute {
		return "in under a minute"
	}
	return fmt.Sprintf("in %d min", int(left/time.Minute))
}
