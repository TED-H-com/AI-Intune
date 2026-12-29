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

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
	"github.com/TED-H-com/AI-Intune/internal/web"
)

var errAIConfirm = errors.New("Set --confirm to the machine ID to apply.")

func cmdAI(argv []string) {
	if code := aiExitCode(runAICommand(context.Background(), argv, os.Stdout, os.Stderr)); code != 0 {
		os.Exit(code)
	}
}

func aiExitCode(err error) int {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if errors.Is(err, errAIConfirm) {
		return 2
	}
	log.Print(terminalSafe(err.Error()))
	return 1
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
       clawctl-hub ai-policy restore --machine ID --file FILE_ID [--confirm MACHINE_ID]
       clawctl-hub ai-policy restores --machine ID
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
	case "ai-policy restore":
		fs.StringVar(&file, "file", "", "policy file ID")
		fs.StringVar(&confirm, "confirm", "", "machine ID")
		fallthrough
	case "ai-policy report", "ai-policy restores", "ai-policy helper-install":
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
	refuseConfirm := func() error {
		fmt.Fprintln(errOut, errAIConfirm)
		return errAIConfirm
	}
	if command == "ai-policy restore" || command == "ai-policy restores" {
		if machine == "" {
			return errors.New("supply --machine with the machine ID")
		}
		if command == "ai-policy restore" {
			supplied := false
			fs.Visit(func(f *flag.Flag) {
				if f.Name == "confirm" {
					supplied = true
				}
			})
			if supplied && confirm != machine {
				return refuseConfirm()
			}
			if file == "" {
				return errors.New("supply --file with the policy file ID")
			}
		}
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
	case "ai-policy restore":
		req := store.AIFileRestoreRequest{MachineID: machine, FileID: aipolicy.FileID(file)}
		p, err := client.PreviewAIFileRestore(ctx, req)
		if err != nil {
			return err
		}
		if *flags.json {
			if confirm == "" {
				if err := writeSettingsJSON(out, p); err != nil {
					return err
				}
			}
		} else {
			detail, err := client.Machine(ctx, machine)
			if err != nil {
				return err
			}
			var osName string
			if v := detail.Identity.Value; v != nil {
				osName = scriptcatalog.OSFamily(v.OS.Text)
			}
			target, _ := aipolicy.TargetByID(p.FileID)
			label, op, effect, _ := web.AIFileRestoreLabels(p.FileID, p.Operation, "")
			fmt.Fprintln(out, "Machine", terminalSafe(p.DisplayName), p.MachineID)
			fmt.Fprintln(out, "File", label, target.DisplayPath(osName))
			fmt.Fprintln(out, "Operation", op)
			fmt.Fprintln(out, "Effect", effect)
			if len(p.Drift) > 0 {
				fmt.Fprintln(out, "Changed", strings.Join(p.Drift, ", "))
			}
			if p.SecretFound {
				fmt.Fprintln(out, "Next step: Rotate the credential in this file.")
			}
		}
		if confirm == "" {
			return refuseConfirm()
		}
		key, err := catalogMutationKey("", "cli-ai-restore")
		if err != nil {
			return err
		}
		req.PreviewDigest, req.ConfirmMachineID = p.PreviewDigest, confirm
		result, err := client.ApplyAIFileRestore(ctx, key, req)
		if err != nil {
			return err
		}
		if *flags.json {
			return writeSettingsJSON(out, result)
		}
		fmt.Fprintln(out, "Job", result.JobID)
	case "ai-policy restores":
		list, err := client.AIFileRestores(ctx, machine)
		if err != nil {
			return err
		}
		if *flags.json {
			return writeSettingsJSON(out, list)
		}
		fmt.Fprintln(table, "FILE\tOPERATION\tOUTCOME\tCREATED\tJOB")
		for _, r := range list.Restores {
			_, op, _, outcome := web.AIFileRestoreLabels(r.FileID, r.Operation, r.Outcome)
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\n", r.FileID, op, outcome, r.CreatedAt, r.JobID)
		}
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
