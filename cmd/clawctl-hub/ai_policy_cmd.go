package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"text/tabwriter"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func cmdAI(argv []string) {
	if err := runAICommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(terminalSafe(err.Error()))
	}
}

func runAICommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runAIWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

func runAIWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	if len(argv) < 2 || isHelpArg(argv[1]) {
		fmt.Fprintln(errOut, `Usage: clawctl-hub ai-role list
       clawctl-hub ai-role show ROLE [--revision N]
       clawctl-hub ai-role publish --file DRAFT --confirm ROLE
       clawctl-hub ai-role assign (--machine ID | --channel CHANNEL) (--role ROLE --revision N | --inherit | --none) --confirm SCOPE
       clawctl-hub ai-policy report [--machine ID]
       clawctl-hub ai-policy helper-install --machine ID
       clawctl-hub ai-policy keygen --out PATH
Hub commands accept --hub-url URL and --json.`)
		if len(argv) < 2 {
			return errors.New("select an AI command")
		}
		return flag.ErrHelp
	}
	command, args := argv[0]+" "+argv[1], argv[2:]
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(errOut)
	var machine, channel, role, file, confirm string
	var revision int64
	var none, inherit bool
	switch command {
	case "ai-policy keygen":
		output := fs.String("out", "", "new private key file")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("supply only --out PATH")
		}
		return generateAIPolicyKey(*output, out)
	case "ai-role list":
	case "ai-role show":
		if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
			role, args = args[0], args[1:]
		}
		fs.Int64Var(&revision, "revision", 0, "published revision")
	case "ai-role publish":
		fs.StringVar(&file, "file", "", "role draft JSON file")
		fs.StringVar(&confirm, "confirm", "", "role name")
	case "ai-role assign":
		fs.StringVar(&machine, "machine", "", "machine ID")
		fs.StringVar(&channel, "channel", "", "canary or stable")
		fs.StringVar(&role, "role", "", "role name")
		fs.Int64Var(&revision, "revision", 0, "published revision")
		fs.BoolVar(&none, "none", false, "clear the role")
		fs.BoolVar(&inherit, "inherit", false, "use the channel assignment")
		fs.StringVar(&confirm, "confirm", "", "scope ID")
	case "ai-policy report", "ai-policy helper-install":
		fs.StringVar(&machine, "machine", "", "machine ID")
	default:
		return errors.New("select a command with --help")
	}
	flags := addSettingsTransportFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if command == "ai-policy helper-install" && machine == "" {
		return errors.New("supply --machine ID")
	}
	client, err := settingsHTTPClient(flags, fs, deps)
	if err != nil {
		return err
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	switch command {
	case "ai-role list":
		list, err := client.AIRoles(ctx)
		if err != nil {
			return err
		}
		if *flags.json {
			return writeSettingsJSON(out, list)
		}
		fmt.Fprintln(out, "Signing", list.Signing.State, list.Signing.KeyID, list.Signing.PublicKey)
		fmt.Fprintln(table, "ROLE\tREVISION\tDIGEST\tASSIGNMENTS")
		for _, r := range list.Roles {
			fmt.Fprintf(table, "%s\t%d\t%s\t%d\n", terminalSafe(r.Role), r.Revision, r.Digest, r.AssignmentCount)
		}
		fmt.Fprintln(table, "SCOPE\tID\tMODE\tROLE\tREVISION")
		for _, a := range list.Assignments {
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%d\n", a.ScopeType, terminalSafe(a.ScopeID), a.Mode, terminalSafe(a.Role), a.RoleRevision)
		}
	case "ai-role show":
		if role == "" {
			return errors.New("supply a role name")
		}
		result, err := client.AIRole(ctx, role, revision)
		if err != nil {
			return err
		}
		if *flags.json {
			return writeSettingsJSON(out, result)
		}
		fmt.Fprintf(out, "Role %s revision %d\n", role, result.Document.Revision)
		for _, r := range result.Revisions {
			fmt.Fprintf(out, "%d %s %s %s\n", r.Revision, r.Digest, r.CreatedAt, terminalSafe(r.CreatedBy))
		}
		for _, target := range result.Targets {
			fmt.Fprintln(out, terminalSafe(string(target.FileID)), target.Mode, terminalSafe(target.Linux), terminalSafe(target.Darwin), terminalSafe(target.Windows))
		}
		return writeSettingsJSON(out, result.Document)
	case "ai-role publish":
		if file == "" {
			return errors.New("supply --file with the role draft")
		}
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		raw, err := io.ReadAll(io.LimitReader(f, aipolicy.MaxDraftBytes+1))
		if err != nil {
			return err
		}
		req := store.AIRoleRequest{Draft: raw}
		p, err := client.PreviewAIRole(ctx, req)
		if err != nil {
			return err
		}
		if confirm != p.Document.Role {
			return errors.New("set --confirm to the draft role name")
		}
		req.ExpectedRevision, req.PreviewDigest = &p.CurrentRevision, p.PreviewDigest
		key, err := catalogMutationKey("", "cli-ai-role")
		if err != nil {
			return err
		}
		r, err := client.PublishAIRole(ctx, key, req)
		if err != nil {
			return err
		}
		if *flags.json {
			return writeSettingsJSON(out, r)
		}
		action := "Published"
		if r.Unchanged {
			action = "Unchanged"
		}
		fmt.Fprintf(out, "%s %s revision %d %s\n", action, r.Role, r.Revision, r.Digest)
	case "ai-role assign":
		if (machine == "") == (channel == "") {
			return errors.New("select one of --machine or --channel")
		}
		req := store.AIAssignmentRequest{ScopeType: "machine", ScopeID: machine, Mode: "role", Role: role, RoleRevision: revision}
		if channel != "" {
			req.ScopeType, req.ScopeID = "channel", channel
		}
		switch {
		case none && inherit, (none || inherit) && (role != "" || revision != 0), inherit && channel != "":
			return errors.New("select one assignment mode for this scope")
		case none:
			req.Mode = "none"
		case inherit:
			req.Mode = "inherit"
		case role == "" || revision < 1:
			return errors.New("supply --role and a positive --revision")
		}
		p, err := client.PreviewAIAssignment(ctx, req)
		if err != nil {
			return err
		}
		if confirm != req.ScopeID {
			return errors.New("set --confirm to the scope ID")
		}
		req.ExpectedAssignmentRevision, req.PreviewDigest = &p.CurrentRevision, p.PreviewDigest
		key, err := catalogMutationKey("", "cli-ai-assign")
		if err != nil {
			return err
		}
		r, err := client.AssignAIRole(ctx, key, req)
		if err != nil {
			return err
		}
		if *flags.json {
			return writeSettingsJSON(out, r)
		}
		fmt.Fprintf(out, "%s %s assignment %d (%s)\n", req.ScopeType, terminalSafe(req.ScopeID), r.Assignment.AssignmentRevision, req.Mode)
	case "ai-policy helper-install":
		d, err := client.AIHelperInstall(ctx, machine)
		if err != nil {
			return err
		}
		if *flags.json {
			return writeSettingsJSON(out, d)
		}
		line := "Run as root:"
		switch d.Platform.OS {
		case "darwin":
			line = "Run in Terminal:"
		case "windows":
			line = "Run in PowerShell as administrator:"
		}
		_, err = fmt.Fprintf(out, "%s\n%sThe download link expires at %s.\n", line, d.Command, d.ExpiresAt)
		return err
	case "ai-policy report":
		report, err := client.AIPolicyReport(ctx, machine)
		if err != nil {
			return err
		}
		if *flags.json {
			return writeSettingsJSON(out, report)
		}
		fmt.Fprintln(table, "MACHINE\tNAME\tROLE\tREVISION\tSOURCE\tDELIVERED\tAPPLIED\tCHECKED\tIN EFFECT\tHELPER")
		for _, m := range report.Machines {
			inEffect := "no"
			if m.InEffect {
				inEffect = "yes"
			}
			// The client accepts only closed-set states, codes, file ids and
			// issue fields, so those print as they are.
			helper := m.Helper.State
			if m.Helper.Version != "" {
				helper += " " + terminalSafe(m.Helper.Version)
			}
			fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\t%s\n",
				terminalSafe(m.MachineID), terminalSafe(m.DisplayName), terminalSafe(m.Effective.Role),
				m.Effective.Revision, m.Effective.Source, aiReceiptCell(m.Delivered),
				aiReceiptCell(m.Applied), aiReceiptCell(m.Checked), inEffect, helper)
			if l := m.Latest; l != nil {
				fmt.Fprintln(table, "Issue", l.Revision, l.Execution, l.Digest, "issued", l.IssuedAt, "expires", l.ExpiresAt)
			}
			for _, f := range m.Files {
				fmt.Fprintln(table, "File", f.FileID, aiFileCell(f.Result), aiFileCell(f.Authority),
					aiFileCell(f.PathState), aiFileCell(f.Content), "secret", aiFileCell(f.Secret))
			}
		}
	}
	return table.Flush()
}

func aiReceiptCell(r store.AIReceipt) string {
	if r.Error != "" {
		return r.State + ":" + r.Error
	}
	return r.State
}

func aiFileCell(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
