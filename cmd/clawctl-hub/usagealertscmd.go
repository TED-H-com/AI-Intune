package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/boundedtext"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func cmdUsageAlerts(argv []string) {
	if err := runUsageAlertsCommand(context.Background(), argv, os.Stdout, os.Stderr, productionMachineCommandDeps()); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

const usageAlertsHelp = "Use clawctl-hub usage-alerts [--day-zone ZONE] [--daily-budget N|off] [--rate-15m N|off] [--stall-runs N] [--stall-failures N] [--stall-hours N] [--preview] [--reason TEXT --confirm 'USAGE ALERTS'] [--hub-url URL]."

var usageFlagErrors = map[string]string{
	"day_zone":            "Set --day-zone to an IANA time zone such as UTC or America/New_York.",
	"daily_budget_tokens": "Set --daily-budget to off or a whole number from 1 to 1000000000000.",
	"rate_15m_tokens":     "Set --rate-15m to off or a whole number from 1 to 1000000000000.",
	"stall_runs":          "Set --stall-runs to a whole number from 1 to 20.",
	"stall_failures":      "Set --stall-failures to a whole number from 1 to 20.",
	"stall_hours":         "Set --stall-hours to a whole number from 1 to 168.",
}

func usageAPIError(err error) error {
	var api *operatorclient.APIError
	if errors.As(err, &api) && api.Message != "" {
		return errors.New(api.Message)
	}
	return err
}

func runUsageAlertsCommand(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("usage-alerts", flag.ContinueOnError)
	var hubURL, zone, budget, rate, runs, failures, hours, reason, confirm, key, digest, revision auditStringFlag
	fs.Var(&hubURL, "hub-url", "Hub operator API base URL")
	fs.Var(&zone, "day-zone", "IANA time zone")
	fs.Var(&budget, "daily-budget", "Daily tokens per device or off")
	fs.Var(&rate, "rate-15m", "Tokens per device in 15 minutes or off")
	fs.Var(&runs, "stall-runs", "Runs that used tokens (1 to 20)")
	fs.Var(&failures, "stall-failures", "Failed runs (1 to 20)")
	fs.Var(&hours, "stall-hours", "Hours without a successful run (1 to 168)")
	preview := fs.Bool("preview", false, "Preview without applying")
	fs.Var(&reason, "reason", "Change reason")
	fs.Var(&confirm, "confirm", "Type USAGE ALERTS to apply")
	fs.Var(&key, "idempotency-key", "Original request key")
	fs.Var(&digest, "preview-digest", "Original preview digest")
	fs.Var(&revision, "expected-revision", "Original expected revision")
	// A final value flag with no argument gets the same field refusal as "".
	var valueFlag string
	if len(argv) > 0 {
		name := strings.TrimLeft(argv[len(argv)-1], "-")
		switch name {
		case "day-zone", "daily-budget", "rate-15m", "stall-runs", "stall-failures", "stall-hours":
			valueFlag = name
		}
	}
	if err := parseCommandFlags(fs, argv, errOut, usageAlertsHelp, valueFlag); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errors.New(usageAlertsHelp)
	}
	if fs.NArg() != 0 {
		return errors.New(usageAlertsHelp)
	}
	count := 0
	for _, f := range []auditStringFlag{zone, budget, rate, runs, failures, hours} {
		if f.set {
			count++
		}
	}
	retry := key.set || digest.set || revision.set
	if count == 0 && (*preview || reason.set || confirm.set || retry) {
		return errors.New("Set at least one of --day-zone, --daily-budget, --rate-15m, --stall-runs, --stall-failures or --stall-hours.")
	}
	rev, err := strconv.ParseInt(revision.value, 10, 64)
	if retry && (*preview || count != 6 || key.value == "" || digest.value == "" || err != nil || rev < 0) {
		return errors.New("A retry needs --idempotency-key, --preview-digest, --expected-revision and all six value flags, without --preview.")
	}
	client, err := reportHTTPClient("usage-alerts", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	encode := json.NewEncoder(out).Encode
	var v store.UsageAlertValues
	if count < 6 {
		current, err := client.UsageAlertSettings(ctx)
		if err != nil {
			return usageAPIError(err)
		}
		if count == 0 {
			return encode(current)
		}
		v = current.UsageAlertValues
		rev = current.Revision
	}
	if zone.set {
		v.DayZone = zone.value
	}
	tokens := func(f auditStringFlag, old *int64) *int64 {
		if !f.set {
			return old
		}
		if f.value == "off" {
			return nil
		}
		n, err := strconv.ParseInt(f.value, 10, 64)
		if err != nil || strconv.FormatInt(n, 10) != f.value {
			n = 0
		}
		return &n
	}
	v.DailyBudgetTokens = tokens(budget, v.DailyBudgetTokens)
	v.Rate15mTokens = tokens(rate, v.Rate15mTokens)
	countValue := func(f auditStringFlag, old int) int {
		if !f.set {
			return old
		}
		n, err := strconv.Atoi(f.value)
		if err != nil || strconv.Itoa(n) != f.value {
			return 0
		}
		return n
	}
	v.StallRuns = countValue(runs, v.StallRuns)
	v.StallFailures = countValue(failures, v.StallFailures)
	v.StallHours = countValue(hours, v.StallHours)
	if field := store.InvalidUsageAlertField(v); field != "" {
		return errors.New(usageFlagErrors[field])
	}
	if !retry {
		p, err := client.PreviewUsageAlertSettings(ctx, v)
		if err != nil {
			return usageAPIError(err)
		}
		// Don't overwrite an omitted field changed between the read and preview.
		if count < 6 && rev != p.Current.Revision {
			return errors.New("The usage alert settings changed after your preview. Preview again.")
		}
		if *preview {
			return encode(p)
		}
		rev = p.Current.Revision
		digest.value = p.PreviewDigest
		key.value, err = operator.NewIdempotencyKey("cli-usage-alerts")
		if err != nil {
			return err
		}
	}
	if confirm.value != "USAGE ALERTS" {
		return errors.New("Set --confirm 'USAGE ALERTS' to apply.")
	}
	if _, err := boundedtext.Reason(reason.value); err != nil {
		return err
	}
	result, err := client.ApplyUsageAlertSettings(ctx, key.value, store.UsageAlertSettingsRequest{UsageAlertValues: v, ExpectedRevision: &rev, PreviewDigest: digest.value, Reason: reason.value, Confirm: confirm.value})
	if err != nil {
		fmt.Fprintf(errOut, "Retry the same request with --idempotency-key %s --expected-revision %d --preview-digest %s and the same value flags.\n", key.value, rev, digest.value)
		return usageAPIError(err)
	}
	return encode(result)
}
