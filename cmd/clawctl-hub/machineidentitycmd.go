package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"unicode"

	"github.com/TED-H-com/AI-Intune/internal/model"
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
	machine := fs.String("machine", "", machineTargetHelp)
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
	if strings.TrimSpace(*machine) == "" {
		return errors.New("--machine is required")
	}
	if fs.NArg() != 0 || *preview && seen["keep"] && strings.TrimSpace(*keep) == "" {
		return errors.New("Usage: " + machineIdentityUsage)
	}
	if hubURL.set && dbPath.set || hubURL.set && strings.TrimSpace(hubURL.value) == "" || dbPath.set && strings.TrimSpace(dbPath.value) == "" {
		return errors.New("Specify one Hub URL or database path.")
	}
	if *preview && (seen["reason"] || seen["confirm-name"] || seen["idempotency-key"] || seen["preview-digest"]) {
		return errors.New("Choose --preview or supply --reason and --confirm-name.")
	}
	// Accepting names the identity: the newest one can change between the
	// review and the confirmation.
	if !*preview && !seen["keep"] {
		return errors.New("Identity refused. Nothing changed. Name the identity to keep with --keep. Run --preview to list the identities.")
	}
	input := operator.MachineIdentityInput{KeptHint: *keep, ConfirmDisplayName: *confirm, Reason: *reason, PreviewDigest: *digest}
	if !*preview {
		if err := operatorclient.ValidateMachineIdentityConfirmation(input); err != nil {
			return fmt.Errorf("Identity refused. Nothing changed. %w", err)
		}
	}
	if seen["idempotency-key"] && (strings.TrimSpace(*key) == "" || len(*key) > 200) {
		return errors.New("Identity refused. Nothing changed. Use the original --idempotency-key of up to 200 bytes.")
	}
	if (seen["idempotency-key"] || seen["preview-digest"]) && !validLifecycleRetryDigest(*digest) {
		return errors.New("Identity refused. Nothing changed. Set --preview-digest to the SHA-256 digest from the identity preview.")
	}

	run := func(id, name string,
		review func(string, operator.MachineIdentityPreviewInput) (operator.MachineIdentityPreviewResult, error),
		apply func(string, string, operator.MachineIdentityInput) (operator.MachineIdentityResult, error),
	) error {
		if input.PreviewDigest == "" {
			p, err := review(id, operator.MachineIdentityPreviewInput{KeptHint: *keep})
			if p.DisplayName != "" {
				name = p.DisplayName
			}
			if err != nil {
				failure := identityRefusal(err, name, false)
				if !*preview && retryIdentity(err) {
					return fmt.Errorf("%w\nRetry this command.", failure)
				}
				return failure
			}
			if *preview {
				if *asJSON {
					return json.NewEncoder(out).Encode(p)
				}
				return writeIdentityPreview(out, p)
			}
			id, input.PreviewDigest, input.KeptHint = p.MachineID, p.PreviewDigest, p.KeptHint
		}
		requestKey := *key
		if requestKey == "" {
			var err error
			requestKey, err = operator.NewIdempotencyKey("cli-machine-identity")
			if err != nil {
				return err
			}
		}
		result, err := apply(id, requestKey, input)
		if err != nil {
			failure := identityRefusal(err, name, true)
			if retryIdentity(err) {
				if words, ok := identityShellWords(id, input.KeptHint, requestKey); ok {
					return fmt.Errorf("%w\nRetry with --machine %s --keep %s --idempotency-key %s --preview-digest %s and the same reason and confirmation.", failure, words[0], words[1], words[2], input.PreviewDigest)
				}
			}
			return failure
		}
		if *asJSON {
			return json.NewEncoder(out).Encode(result)
		}
		replay := ""
		if result.Replayed {
			replay = " Previous decision returned."
		}
		_, err = fmt.Fprintf(out, "Identity accepted for %s (%s). Identity on record is %s as of %s.%s\n", terminalSafe(result.DisplayName), terminalSafe(result.MachineID), terminalSafe(result.KeptHint), machineReadTime(&result.DecidedAt), replay)
		return err
	}
	if dbPath.set {
		return withDirectOperatorStore(ctx, "machine identity", dbPath.value, deps, func(st *store.Store) error {
			target, err := resolveMachine(st, *machine, true)
			if err != nil {
				return err
			}
			service := operator.New(st)
			return run(target.MachineID, target.DisplayName, service.PreviewMachineIdentity, func(id, key string, input operator.MachineIdentityInput) (operator.MachineIdentityResult, error) {
				return service.AcceptMachineIdentity(id, key, input, operator.Actor{SourceAddr: "local-cli", WhoUnavailable: "direct-db-cli", UserAgent: "clawctl-hub machine identity", SourceKind: operator.SourceKindDirectDBCLI})
			})
		})
	}
	client, err := machinesHTTPClient(hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	id := *machine
	if input.PreviewDigest != "" {
		id, err = machineReplayID(ctx, client, id)
		if err != nil {
			return err
		}
	}
	return run(id, *machine, func(target string, input operator.MachineIdentityPreviewInput) (operator.MachineIdentityPreviewResult, error) {
		_, preview, err := readMachineTarget(ctx, client, target, func(ctx context.Context, id string) (operator.MachineIdentityPreviewResult, error) {
			return client.PreviewMachineIdentity(ctx, id, input)
		})
		return preview, err
	}, func(id, key string, input operator.MachineIdentityInput) (operator.MachineIdentityResult, error) {
		return client.PutMachineIdentity(ctx, id, key, input)
	})
}

func identityRefusal(err error, name string, submitted bool) error {
	var api *operatorclient.APIError
	var rejection *store.OperatorRequestError
	var code string
	switch {
	case errors.As(err, &api):
		code = api.Code
	case errors.As(err, &rejection):
		code = rejection.Code
	case store.IsBusy(err):
		code = model.ErrHubBusy
	}
	switch code {
	case store.OperatorCodeIdentityNoConflict:
		return fmt.Errorf("%s has no identity conflict. Nothing changed.", findingText(name))
	case store.OperatorCodeConfirmationMismatch:
		return errors.New("Identity refused. Nothing changed. Set --confirm-name to the exact device name.")
	case store.OperatorCodeIdentityHintInvalid:
		return errors.New("Identity refused. Nothing changed. Set --keep to an identity listed by --preview.")
	case model.ErrHubBusy:
		return errors.New("Identity refused. Nothing changed. The Hub is busy.")
	}
	if submitted && (api != nil && api.StatusCode >= 500 || api == nil && rejection == nil) {
		return fmt.Errorf("Identity acceptance unconfirmed. %w", err)
	}
	return fmt.Errorf("Identity refused. Nothing changed. %w", err)
}

func retryIdentity(err error) bool {
	var api *operatorclient.APIError
	if errors.As(err, &api) {
		if api.Replayed {
			return false
		}
		switch api.StatusCode {
		case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusInternalServerError,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	var network net.Error
	return store.IsBusy(err) || errors.As(err, &network) && network.Timeout() || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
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
