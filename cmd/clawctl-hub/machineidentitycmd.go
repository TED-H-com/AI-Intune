package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const machineIdentityUsage = "clawctl-hub machine identity --machine <name|id> ([--keep <hint>] --preview | --keep <hint> --reason REASON --confirm-name NAME [--preview-digest DIGEST]) [--json] [--hub-url URL | --db PATH]"

func runMachineIdentitySubcommand(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("machine identity", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() { fmt.Fprintln(errOut, "Usage: "+machineIdentityUsage); fs.PrintDefaults() }
	var hubURL, dbPath auditStringFlag
	fs.Var(&hubURL, "hub-url", "Hub URL")
	fs.Var(&dbPath, "db", "Database of a stopped Hub")
	machine := fs.String("machine", "", "Device name or ID")
	keep := fs.String("keep", "", "Identity to keep (a preview without it proposes the most recently seen)")
	preview := fs.Bool("preview", false, "Review identities and impact")
	reason := fs.String("reason", "", "Reason for accepting the identity")
	confirm := fs.String("confirm-name", "", "Exact device name")
	asJSON := fs.Bool("json", false, "Print JSON")
	key := fs.String("idempotency-key", "", "Original request key for a retry")
	digest := fs.String("preview-digest", "", "Reviewed preview digest")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if fs.NArg() != 0 || strings.TrimSpace(*machine) == "" || seen["keep"] && strings.TrimSpace(*keep) == "" {
		return errors.New("Usage: " + machineIdentityUsage)
	}
	if hubURL.set && dbPath.set || hubURL.set && strings.TrimSpace(hubURL.value) == "" || dbPath.set && strings.TrimSpace(dbPath.value) == "" {
		return errors.New("Specify one Hub URL or database path.")
	}
	if *preview && (seen["reason"] || seen["confirm-name"] || seen["idempotency-key"] || seen["preview-digest"]) || !*preview && (strings.TrimSpace(*reason) == "" || strings.TrimSpace(*confirm) == "") {
		return errors.New("Choose --preview or supply --reason and --confirm-name.")
	}
	// Accepting names the identity: the newest one can change between the
	// review and the confirmation.
	if !*preview && !seen["keep"] {
		return errors.New("Name the identity to keep with --keep. Run --preview to list the identities.")
	}
	if seen["idempotency-key"] && (strings.TrimSpace(*key) == "" || len(*key) > 200 || !seen["preview-digest"]) || seen["preview-digest"] && (!validLifecycleRetryDigest(*digest) || *keep == "") {
		return errors.New("Use the original --keep and --preview-digest with a retry key.")
	}

	run := func(id string,
		review func(string, operator.MachineIdentityPreviewInput) (operator.MachineIdentityPreviewResult, error),
		apply func(string, string, operator.MachineIdentityInput) (operator.MachineIdentityResult, error),
	) error {
		input := operator.MachineIdentityInput{KeptHint: *keep, ConfirmDisplayName: *confirm, Reason: *reason, PreviewDigest: *digest}
		if input.PreviewDigest == "" {
			p, err := review(id, operator.MachineIdentityPreviewInput{KeptHint: *keep})
			if err != nil {
				return err
			}
			if *preview {
				if *asJSON {
					return json.NewEncoder(out).Encode(p)
				}
				return writeIdentityPreview(out, p)
			}
			input.PreviewDigest, input.KeptHint = p.PreviewDigest, p.KeptHint
		}
		requestKey := *key
		if requestKey == "" {
			var err error
			requestKey, err = operator.NewIdempotencyKey("cli-machine-identity")
			if err != nil {
				return err
			}
		}
		if words, ok := identityShellWords(id, input.KeptHint, requestKey); ok {
			fmt.Fprintf(errOut, "Retry with --machine %s --keep %s --idempotency-key %s --preview-digest %s and the same reason and confirmation.\n", words[0], words[1], words[2], input.PreviewDigest)
		}
		result, err := apply(id, requestKey, input)
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(out).Encode(result)
		}
		_, err = fmt.Fprintf(out, "Device %s (%s) accepted identity %s at %s. Replayed=%t\n", terminalSafe(result.DisplayName), terminalSafe(result.MachineID), terminalSafe(result.KeptHint), machineReadTime(&result.DecidedAt), result.Replayed)
		return err
	}
	if dbPath.set {
		return withDirectOperatorStore(ctx, "machine identity", dbPath.value, deps, func(st *store.Store) error {
			target, err := resolveMachine(st, *machine, true)
			if err != nil {
				return err
			}
			service := operator.New(st)
			return run(target.MachineID, service.PreviewMachineIdentity, func(id, key string, input operator.MachineIdentityInput) (operator.MachineIdentityResult, error) {
				return service.AcceptMachineIdentity(id, key, input, operator.Actor{SourceAddr: "local-cli", WhoUnavailable: "direct-db-cli", UserAgent: "clawctl-hub machine identity", SourceKind: operator.SourceKindDirectDBCLI})
			})
		})
	}
	client, err := machinesHTTPClient(hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	id, err := identityMachineID(ctx, client, *machine)
	if err != nil {
		return err
	}
	return run(id, func(id string, input operator.MachineIdentityPreviewInput) (operator.MachineIdentityPreviewResult, error) {
		return client.PreviewMachineIdentity(ctx, id, input)
	}, func(id, key string, input operator.MachineIdentityInput) (operator.MachineIdentityResult, error) {
		return client.PutMachineIdentity(ctx, id, key, input)
	})
}

// identityShellWords quotes values for a command the operator may paste. A
// device reports its own identity text, so a value with a character that is
// not printable yields no command at all.
func identityShellWords(values ...string) ([]string, bool) {
	words := make([]string, len(values))
	for i, v := range values {
		if v == "" || strings.IndexFunc(v, func(r rune) bool { return !unicode.IsGraphic(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
			return nil, false
		}
		words[i] = findingShellArg(v)
	}
	return words, true
}

func identityMachineID(ctx context.Context, c *operatorclient.Client, target string) (string, error) {
	// An enrolled machine's ID goes directly to the admin route. Only
	// display-name resolution needs the separate fleet view permission.
	if len(target) == 32 {
		if _, err := hex.DecodeString(target); err == nil {
			return target, nil
		}
	}
	matches, err := c.ListMachines(ctx, operator.MachineListRequest{DisplayName: target, Limit: 2})
	if err != nil {
		return "", err
	}
	if matches.MatchedTotal > 1 {
		return "", errors.New("Multiple devices share this name. Specify the device ID.")
	}
	if len(matches.Items) == 0 {
		return target, nil
	}
	return matches.Items[0].MachineID, nil
}

func writeIdentityPreview(out io.Writer, p operator.MachineIdentityPreviewResult) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Device %s (%s)\n", terminalSafe(p.DisplayName), terminalSafe(p.MachineID))
	for _, h := range p.Hints {
		fmt.Fprintf(&b, "%s  first=%s last=%s reports=%d registered=%t active=%t\n", terminalSafe(h.Hint), machineReadTime(h.FirstSeen), machineReadTime(h.LastSeen), h.ReportCount, h.FromRegistry, h.Active)
	}
	fmt.Fprintf(&b, "Keep %s. The conflict ends now. A report from another identity brings the conflict back.\n", terminalSafe(p.KeptHint))
	if p.UnreachableAfter {
		b.WriteString("The device will show as Unreachable. The offline alert follows on the next sweep.\n")
	}
	fmt.Fprintf(&b, "preview-digest=%s\n", p.PreviewDigest)
	if words, ok := identityShellWords(p.MachineID, p.KeptHint, p.DisplayName); ok {
		fmt.Fprintf(&b, "To accept exactly this review, run:\n  clawctl-hub machine identity --machine %s --keep %s --preview-digest %s --reason REASON --confirm-name %s\n", words[0], words[1], p.PreviewDigest, words[2])
	}
	_, err := io.WriteString(out, b.String())
	return err
}
