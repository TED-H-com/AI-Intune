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

const signinsUsage = `Usage: clawctl-hub signins [--json] [--hub-url URL]
  Shows accounts that need attention, including saved sign-ins for missing
  CLIs, followed by other missing CLIs and accounts that are signed in.
  It reads status only, never sign-in links or codes. Start a sign-in on the
  console's Sign-ins page; that needs an admin session in a browser.
`

func cmdSignins(argv []string) {
	if err := runSigninsCommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func runSigninsCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runSigninsCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

// runSigninsCommandWithDeps reads the same sign-in groups as the console's
// Sign-ins page through the HTTP operator API.
func runSigninsCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("signins", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprint(errOut, signinsUsage)
		fs.PrintDefaults()
	}
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("signins: positional arguments are not accepted: %q", strings.Join(fs.Args(), " "))
	}
	client, err := reportHTTPClient("signins", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	groups, err := client.Signins(ctx)
	if err != nil {
		return fmt.Errorf("failed to read sign-ins (HTTP operator API): %w", err)
	}
	if *jsonOutput {
		return writeOperatorJSON(out, groups)
	}
	return writeSignins(out, groups)
}

// signinSections keeps saved sign-ins that need attention apart from routine absences.
func signinSections(groups []store.SigninGroup) (attention, saved, notInstalled, signedIn []store.SigninGroup, needs int) {
	needs = len(store.NeedingSignin(groups...))
	for _, g := range groups {
		if g.SavedSigninIssue != "" {
			saved = append(saved, g)
			continue
		}
		installed, absent := g, g
		installed.Hosts, absent.Hosts = nil, nil
		for _, h := range g.Hosts {
			if h.NotInstalled {
				absent.Hosts = append(absent.Hosts, h)
			} else {
				installed.Hosts = append(installed.Hosts, h)
			}
		}
		if len(absent.Hosts) > 0 {
			notInstalled = append(notInstalled, absent)
		}
		if len(installed.Hosts) == 0 {
			continue
		}
		healthy := true
		for _, h := range installed.Hosts {
			if h.Status != "ok" {
				healthy = false
			}
		}
		if healthy {
			signedIn = append(signedIn, installed)
		} else {
			attention = append(attention, installed)
		}
	}
	return attention, saved, notInstalled, signedIn, needs
}

func writeSignins(out io.Writer, groups []store.SigninGroup) error {
	attention, saved, notInstalled, signedIn, needs := signinSections(groups)
	if _, err := fmt.Fprintf(out, "HTTP operator API. %s.\n", signinNeedsText(needs)); err != nil {
		return err
	}
	if len(groups) == 0 {
		_, err := fmt.Fprintln(out, "No machine has reported an AI CLI account yet.")
		return err
	}
	if _, err := fmt.Fprintln(out, "\nAccounts that need a sign-in or attention:"); err != nil {
		return err
	}
	if len(attention) == 0 && len(saved) == 0 {
		if _, err := fmt.Fprintln(out, "No reported accounts need sign-in."); err != nil {
			return err
		}
	} else if len(attention) > 0 {
		if err := writeSigninHosts(out, attention); err != nil {
			return err
		}
	}
	for _, g := range saved {
		if g.SavedSigninIssue == "failed" {
			for _, h := range g.Hosts {
				action := "Last request failed. Install the CLI on the device and sign in again, or remove the saved sign-in from the device."
				if h.Status == "saved_signin_invalid" {
					action = operator.SavedSigninAction
				}
				if _, err := fmt.Fprintln(out, terminalSafe(g.CLI), signinAccountText(g),
					terminalSafe(h.MachineID), terminalSafe(h.DisplayName), "The CLI is not installed.", action); err != nil {
					return err
				}
			}
			continue
		}
		fact := "The saved sign-in needs attention."
		if g.SavedSigninIssue == "expired" {
			fact = "The saved sign-in has expired."
		}
		if _, err := fmt.Fprintln(out, fact, "The CLI is not installed. Install the CLI on the device and sign in again, or remove the saved sign-in from the device."); err != nil {
			return err
		}
		if err := writeAbsentSigninHosts(out, []store.SigninGroup{g}); err != nil {
			return err
		}
	}
	if len(notInstalled) > 0 {
		if _, err := fmt.Fprintf(out, "\nNot installed (%d): the latest check did not find these CLIs on the machines listed, so they need no sign-in.\n", signinRows(notInstalled)); err != nil {
			return err
		}
		if err := writeAbsentSigninHosts(out, notInstalled); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(out, "\nSigned in (%d):\n", signinRows(signedIn)); err != nil {
		return err
	}
	if len(signedIn) == 0 {
		_, err := fmt.Fprintln(out, "No signed-in accounts reported.")
		return err
	}
	return writeSigninHosts(out, signedIn)
}

// signinRows counts the rows a section lists: one per machine of each account.
func signinRows(groups []store.SigninGroup) int {
	n := 0
	for _, g := range groups {
		n += len(g.Hosts)
	}
	return n
}

func writeAbsentSigninHosts(out io.Writer, groups []store.SigninGroup) error {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "CLI\tACCOUNT\tMACHINE\tNAME"); err != nil {
		return err
	}
	for _, g := range groups {
		for _, h := range g.Hosts {
			if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", terminalSafe(g.CLI), signinAccountText(g),
				terminalSafe(h.MachineID), terminalSafe(h.DisplayName)); err != nil {
				return err
			}
		}
	}
	return tw.Flush()
}

func writeSigninHosts(out io.Writer, groups []store.SigninGroup) error {
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "CLI\tACCOUNT\tMACHINE\tNAME\tSTATUS\tLAST_SUCCESS\tNOTE"); err != nil {
		return err
	}
	for _, g := range groups {
		for _, h := range g.Hosts {
			last := "not yet observed"
			if h.LastSuccessAt != nil {
				last = h.LastSuccessAt.UTC().Format(time.RFC3339)
			}
			if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(g.CLI), signinAccountText(g),
				terminalSafe(h.MachineID), terminalSafe(h.DisplayName), signinStatusText(h.Status), last, signinNoteText(h)); err != nil {
				return err
			}
		}
	}
	return tw.Flush()
}

func signinNeedsText(needs int) string {
	if needs == 1 {
		return "1 machine needs a sign-in"
	}
	return fmt.Sprintf("%d machines need a sign-in", needs)
}

func signinAccountText(g store.SigninGroup) string {
	if g.Account != "" {
		return terminalSafe(g.Account)
	}
	return fmt.Sprintf("slot %d", g.Slot)
}

// signinStatusText uses the console's English words for each status.
func signinStatusText(status string) string {
	switch status {
	case "ok":
		return "Signed in"
	case "expiring":
		return "Expires soon"
	case "logged_out":
		return "Signed out"
	case "saved_signin_invalid":
		return "Saved sign-in invalid"
	case "failing":
		return "Recent sign-in failure"
	case "unknown", "":
		return "Unknown"
	default:
		return terminalSafe(status)
	}
}

// signinNoteText adds what the console shows under the status: the Agent's
// reason, monitor-only, and a version the probe could not read.
func signinNoteText(h store.SigninHost) string {
	var notes []string
	if h.Reason == "Saved sign-in invalid" {
		notes = append(notes, operator.SavedSigninAction)
	} else if reason := strings.TrimSpace(h.Reason); reason != "" {
		notes = append(notes, terminalSafe(reason))
	}
	if h.MonitorOnly {
		notes = append(notes, "monitor only, so the Hub starts no sign-in")
	}
	if h.VersionUnread {
		notes = append(notes, "version not read, so the Hub starts no sign-in; update or reinstall the CLI")
	}
	if len(notes) == 0 {
		return "-"
	}
	return strings.Join(notes, "; ")
}
