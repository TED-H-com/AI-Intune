package main

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// runJobDiagnostics is `job diagnostics <job-id>`: it prints the redacted
// bundle a collect diagnostics job sent, or says that none has arrived yet.
func runJobDiagnostics(ctx context.Context, jobID, hubURL, dbPath string,
	seen map[string]bool, jsonOutput bool, out io.Writer, deps machineCommandDeps,
) error {
	if seen["db"] {
		return withDirectOperatorStore(ctx, "job diagnostics", dbPath, deps, func(st *store.Store) error {
			result, err := operator.New(st).JobDiagnostics(jobID)
			if err != nil {
				return fmt.Errorf("failed to read job diagnostics (direct DB operator service): %w", err)
			}
			return writeJobDiagnostics(out, result, jsonOutput, "direct DB operator service")
		})
	}
	client, err := jobHTTPClient(hubURL, seen["hub-url"], deps)
	if err != nil {
		return err
	}
	result, err := client.JobDiagnostics(ctx, jobID)
	if err != nil {
		return fmt.Errorf("failed to read job diagnostics (HTTP operator API): %w", err)
	}
	return writeJobDiagnostics(out, result, jsonOutput, "HTTP operator API")
}

func writeJobDiagnostics(out io.Writer, result operator.JobDiagnosticsResult, jsonOutput bool, source string) error {
	if jsonOutput {
		return writeJobJSON(out, result)
	}
	if _, err := fmt.Fprintf(out, "%s.\njob: %s; machine: %s (%s); state: %s\n",
		source, terminalSafe(result.JobID), terminalSafe(result.DisplayName),
		terminalSafe(result.MachineID), terminalSafe(result.State)); err != nil {
		return err
	}
	if !result.Received || result.Bundle == nil || result.ReceivedAt == nil {
		_, err := fmt.Fprintln(out, "bundle: not received yet")
		return err
	}
	bundle := result.Bundle
	agent, host := bundle.Agent, bundle.Host
	if _, err := fmt.Fprintf(out,
		"bundle: received_at %s; collected_at %s\nagent: version %s; platform %s; go %s; started_at %s; runs_as_root %t\nhost: uptime %s; root disk free %d of %d bytes; last observation age %s\n",
		result.ReceivedAt.UTC().Format(time.RFC3339), bundle.CollectedAt.UTC().Format(time.RFC3339),
		terminalSafe(agent.Version), terminalSafe(agent.OS+"/"+agent.Arch), terminalSafe(agent.GoVersion),
		agent.StartedAt.UTC().Format(time.RFC3339), agent.RunsAsRoot,
		diagnosticsSeconds(host.UptimeSeconds), host.RootDiskFreeBytes, host.RootDiskTotalBytes,
		diagnosticsSeconds(host.LastObservationAgeSeconds)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "journal: %d resource(s), %d omitted\n", len(bundle.Journal), bundle.JournalOmitted); err != nil {
		return err
	}
	for _, entry := range bundle.Journal {
		if _, err := fmt.Fprintf(out, "  %s: seen %d, applied %d\n",
			terminalSafe(entry.ResourceKind+"/"+entry.ResourceID), entry.MaxSeen, entry.MaxApplied); err != nil {
			return err
		}
	}
	recent := bundle.RecentLog
	if _, err := fmt.Fprintf(out, "recent log: %d line(s), %d older omitted, %d redacted\n",
		len(recent.Lines), recent.OmittedLines, recent.RedactedLines); err != nil {
		return err
	}
	for _, line := range recent.Lines {
		if _, err := fmt.Fprintf(out, "  %s\n", terminalSafe(line)); err != nil {
			return err
		}
	}
	return nil
}

func diagnosticsSeconds(value *int64) string {
	if value == nil {
		return "unknown"
	}
	return strconv.FormatInt(*value, 10) + "s"
}
