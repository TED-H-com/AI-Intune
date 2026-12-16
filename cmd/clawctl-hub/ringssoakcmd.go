package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// runRingsSoak previews a change to how long Stable waits after Canary, then
// applies what the preview showed with a fresh idempotency key, the same two
// steps as the console's Stable ring page.
func runRingsSoak(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("rings soak", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		ringsUsage(errOut)
		fs.PrintDefaults()
	}
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	previewOnly := fs.Bool("preview", false, "show what would change without applying it")
	days := fs.Int("business-days", 0, fmt.Sprintf("full business days Stable waits after Canary finishes (%d to %d)",
		store.UpdateRingSoakMinDays, store.UpdateRingSoakMaxDays))
	reason := fs.String("reason", "", "why the wait changes (required, at most 500 bytes); kept in the audit log")
	key := fs.String("idempotency-key", "", "original request key, to retry an apply whose answer was lost")
	previewDigest := fs.String("preview-digest", "", "original preview digest, to retry an apply whose answer was lost")
	expectedRevision := fs.Int64("expected-revision", 0, "ring revision the original preview read, to retry an apply whose answer was lost")
	ring := ""
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		ring, argv = argv[0], argv[1:]
	}
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if ring == "" && fs.NArg() == 1 {
		ring = fs.Arg(0)
	} else if fs.NArg() != 0 {
		return fmt.Errorf("rings soak: unexpected arguments %q", strings.Join(fs.Args(), " "))
	}
	if ring != "stable" {
		return errors.New("rings soak: only the stable ring waits after another ring; name it: rings soak stable")
	}
	if *days < store.UpdateRingSoakMinDays || *days > store.UpdateRingSoakMaxDays {
		return fmt.Errorf("rings soak: --business-days must be %d to %d", store.UpdateRingSoakMinDays, store.UpdateRingSoakMaxDays)
	}
	if *reason == "" || *reason != strings.TrimSpace(*reason) || len(*reason) > 500 || containsDeploymentControl(*reason) {
		return errors.New("rings soak: --reason is required, at most 500 bytes, with no leading or trailing spaces or control characters; the audit log keeps it")
	}
	seen := map[string]bool{}
	fs.Visit(func(item *flag.Flag) { seen[item.Name] = true })
	replay := 0
	for _, name := range []string{"idempotency-key", "preview-digest", "expected-revision"} {
		if seen[name] {
			replay++
		}
	}
	if replay != 0 && replay != 3 {
		return errors.New("rings soak: --idempotency-key, --preview-digest and --expected-revision go together")
	}
	if *previewOnly && replay != 0 {
		return errors.New("rings soak: --preview does not take the retry flags")
	}
	if replay == 3 {
		if err := validateDeploymentIdempotencyKey(*key); err != nil {
			return fmt.Errorf("rings soak: %w", err)
		}
		if !validDeploymentPreviewDigest(*previewDigest) || *expectedRevision < 1 {
			return errors.New("rings soak: --preview-digest must be sha256: and 64 lowercase hex characters, and --expected-revision at least 1")
		}
	}
	client, err := reportHTTPClient("rings", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	requestKey, digest, revision := *key, *previewDigest, *expectedRevision
	if replay == 0 {
		preview, err := client.PreviewUpdateRingSoak(ctx, ring, *days, *reason)
		if err != nil {
			return fmt.Errorf("failed to preview the stable ring's wait (HTTP operator API): %w", err)
		}
		if *previewOnly {
			if *jsonOutput {
				return writeOperatorJSON(out, preview)
			}
			return writeUpdateRingSoakPreview(out, preview)
		}
		if !preview.Allowed {
			if err := writeUpdateRingSoakPreview(out, preview); err != nil {
				return err
			}
			return fmt.Errorf("rings soak: the Hub would refuse it: %s", strings.Join(preview.Blockers, ", "))
		}
		requestKey, err = operator.NewIdempotencyKey("cli-ring-soak")
		if err != nil {
			return fmt.Errorf("failed to create the ring soak request key: %w", err)
		}
		digest, revision = preview.PreviewDigest, preview.Revision
	}
	result, err := client.ApplyUpdateRingSoak(ctx, ring, requestKey, operatorclient.UpdateRingSoakApplyRequest{
		BusinessDays: *days, Reason: *reason, ExpectedRevision: &revision, PreviewDigest: digest,
	})
	if err != nil {
		return fmt.Errorf("failed to change the stable ring's wait (HTTP operator API); to retry with the same request pass --idempotency-key %s --preview-digest %s --expected-revision %d: %w",
			requestKey, digest, revision, err)
	}
	if *jsonOutput {
		return writeOperatorJSON(out, result)
	}
	return writeUpdateRingSoakResult(out, result)
}

func businessDaysPhrase(days int) string {
	if days == 1 {
		return "1 full business day"
	}
	return fmt.Sprintf("%d full business days", days)
}

func writeUpdateRingSoakPreview(out io.Writer, preview operator.UpdateRingSoakPreviewResult) error {
	if _, err := fmt.Fprintf(out, "Stable waits %s after Canary finishes before a promotion.\n",
		businessDaysPhrase(preview.BusinessDays)); err != nil {
		return err
	}
	for _, blocker := range preview.Blockers {
		line := blocker
		if blocker == "soak_unchanged" {
			line = "It already waits that long, so nothing would change."
		}
		if _, err := fmt.Fprintf(out, "Refused: %s\n", line); err != nil {
			return err
		}
	}
	if preview.Allowed {
		if _, err := fmt.Fprintf(out, "Changing it to %s (reason: %s).\n",
			businessDaysPhrase(preview.NewBusinessDays), terminalSafe(preview.Reason)); err != nil {
			return err
		}
	}
	if c := preview.Candidate; c != nil {
		if _, err := fmt.Fprintf(out, "Latest Canary release %s (%s) finished at %s.\n",
			terminalSafe(c.Version), terminalSafe(c.DeploymentID), c.CanaryFinishedAt.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
		var line string
		switch {
		case c.AllowedNow && !c.AllowedNew:
			line = "The change holds it back: it can reach Stable now, and after the change it cannot yet:"
		case !c.AllowedNow && c.AllowedNew:
			line = "The change lets it through: after the change it can be promoted to Stable right away."
		case c.AllowedNew:
			line = "It can reach Stable now either way."
		default:
			line = "It cannot reach Stable yet either way. After the change:"
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
		for _, reason := range c.ReasonsNew {
			if _, err := fmt.Fprintf(out, "  - %s\n", terminalSafe(reason)); err != nil {
				return err
			}
		}
	} else if _, err := fmt.Fprintln(out, "No Canary release has finished yet, so no version is waiting on this change."); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "preview digest %s, ring revision %d\n", preview.PreviewDigest, preview.Revision)
	return err
}

func writeUpdateRingSoakResult(out io.Writer, result operator.UpdateRingSoakResult) error {
	if _, err := fmt.Fprintf(out, "Changed the stable ring at %s: Stable now waits %s after Canary finishes; it waited %s. Reason: %s\n",
		result.AppliedAt.UTC().Format(time.RFC3339), businessDaysPhrase(result.BusinessDays),
		businessDaysPhrase(result.PreviousBusinessDays), terminalSafe(result.Reason)); err != nil {
		return err
	}
	if result.Replayed {
		_, err := fmt.Fprintln(out, "This answers a retry of the original request; nothing was changed again.")
		return err
	}
	return nil
}
