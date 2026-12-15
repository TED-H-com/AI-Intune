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
)

func cmdUpdates(argv []string) {
	if err := runUpdatesCommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func runUpdatesCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runUpdatesCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

// runUpdatesCommandWithDeps reads the same Updates overview as the console's
// Updates page: each channel's machines, its latest deployment, and what a
// deployment of each fetched artifact would reach.
func runUpdatesCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("updates", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: clawctl-hub updates [--channel canary|stable] [--status STATUS] [--version VERSION] [--limit N] [--cursor CURSOR] [--json] [--hub-url URL]")
		fmt.Fprintln(errOut, "  Shows each channel's machines, its latest deployment and what deploying each fetched artifact would reach.")
		fs.PrintDefaults()
	}
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	channel := fs.String("channel", "", "show only canary or stable")
	status := fs.String("status", "", "filter artifacts by available_unverified, unavailable, or invalid")
	version := fs.String("version", "", "filter artifacts by exact version")
	limit := fs.Int("limit", operator.DefaultArtifactReadLimit, "maximum artifacts per page (1..100)")
	cursor := fs.String("cursor", "", "opaque next cursor returned from the previous page")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("updates: positional arguments are not accepted: %q", strings.Join(fs.Args(), " "))
	}
	if *channel != "" && *channel != "canary" && *channel != "stable" {
		return errors.New("updates: --channel must be canary or stable")
	}
	client, err := reportHTTPClient("updates", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	result, err := client.Updates(ctx, operator.UpdateReadRequest{
		Channel: *channel, Status: operator.ArtifactReadStatus(*status), Version: *version, Limit: *limit, Cursor: *cursor,
	})
	if err != nil {
		return fmt.Errorf("failed to read updates (HTTP operator API): %w", err)
	}
	if *jsonOutput {
		return writeOperatorJSON(out, result)
	}
	return writeUpdates(out, result)
}

func writeUpdates(out io.Writer, result operator.UpdateReadResult) error {
	if _, err := fmt.Fprintf(out, "HTTP operator API; %s consistency; Hub evaluation time %s; %d artifacts matched.\n",
		terminalSafe(result.Consistency), result.EvaluatedAt.UTC().Format(time.RFC3339Nano), result.Artifacts.Total); err != nil {
		return err
	}
	for _, channel := range result.Channels {
		latest := "none"
		if deployment := channel.LatestDeployment; deployment != nil {
			latest = fmt.Sprintf("%s (%s, batch %d of %d)", terminalSafe(deployment.DeploymentID), terminalSafe(deployment.State),
				deployment.OpenedBatch, deployment.TotalBatches)
		}
		if _, err := fmt.Fprintf(out, "\n%s: %d machines; latest deployment: %s\n", terminalSafe(channel.Name), channel.MemberCount, latest); err != nil {
			return err
		}
		if len(channel.Previews) == 0 {
			if _, err := fmt.Fprintln(out, "no artifacts matched the filter"); err != nil {
				return err
			}
			continue
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(tw, "VERSION\tSTATUS\tREACHES\tCONFLICTS\tMISSING_PACKAGES\tUNKNOWN_NODE\tBATCHES\tBLOCKERS"); err != nil {
			return err
		}
		for _, preview := range channel.Previews {
			reaches, conflicts, missing, unknown, batches := "-", "-", "-", "-", "-"
			if plan := preview.Plan; plan != nil {
				reaches, conflicts, missing, unknown, batches = fmt.Sprint(plan.Impact), fmt.Sprint(plan.Conflicts),
					fmt.Sprint(plan.MissingPackages), fmt.Sprint(plan.UnknownNodes), fmt.Sprint(plan.TotalBatches)
			}
			blockers := "none"
			if len(preview.Blockers) > 0 {
				blockers = terminalSafe(strings.Join(preview.Blockers, ","))
			}
			if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", artifactReadText(preview.Artifact.Version),
				terminalSafe(string(preview.Artifact.Status)), reaches, conflicts, missing, unknown, batches, blockers); err != nil {
				return err
			}
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if result.Artifacts.NextCursor != nil {
		if _, err := fmt.Fprintf(out, "next cursor: %s\n", terminalSafe(*result.Artifacts.NextCursor)); err != nil {
			return err
		}
	}
	return nil
}
