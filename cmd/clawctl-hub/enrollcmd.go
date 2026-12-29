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

const (
	minEnrollTokenTTL = time.Duration(store.OperatorEnrollTokenMinTTLSeconds) * time.Second
	maxEnrollTokenTTL = time.Duration(store.OperatorEnrollTokenMaxTTLSeconds) * time.Second
)

func runEnrollTokenCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runEnrollTokenCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

// runEnrollTokenCommandWithDeps keeps the normal path HTTP-only. The shared
// dependency bundle is intentional: enrollment and machine-channel direct DB
// modes must pass through the exact same stopped-service proof and lock order.
func runEnrollTokenCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer,
	deps machineCommandDeps,
) error {
	if len(argv) > 0 && argv[0] == "revoke" {
		return runEnrollTokenRevokeCommandWithDeps(ctx, argv[1:], out, errOut, deps)
	}
	fs := flag.NewFlagSet("enroll-token", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: clawctl-hub enroll-token [--ttl 24h] [--preview | [--reason REASON] [--idempotency-key KEY --preview-digest DIGEST]] [--monitor-only] [--hub-url URL | --db PATH] <display-name>")
		fmt.Fprintln(errOut, "      clawctl-hub enroll-token revoke [--reason REASON] [--preview] [--hub-url URL | --db PATH] <machine-id>")
		fmt.Fprintln(errOut, "  If display name happens to be revoke, separate explicitly with `clawctl-hub enroll-token [flags] -- revoke`.")
		fmt.Fprintln(errOut, "  Normal mode uses HTTP operator API: fetch expiry/impact preview first, then create single-use token.")
		fmt.Fprintln(errOut, "  --db is explicit stopped-service direct DB break-glass; requires existing canonical ledger, upgrade+writer locks, and stopped Hub unit.")
		fmt.Fprintln(errOut, "  After ambiguous response, only original name, TTL, reason, --idempotency-key, and --preview-digest may be reused; replay will not redisplay secret.")
		fs.PrintDefaults()
	}
	dbPath := fs.String("db", "", "existing SQLite file location for stopped-service direct DB break-glass")
	hubURL := fs.String("hub-url", "", "HTTP operator API base URL (auto-discovered if omitted)")
	monitorOnly := fs.Bool("monitor-only", false, "enroll with observations only; refuse all machine execution")
	ttl := fs.Duration("ttl", maxEnrollTokenTTL, "token validity duration (1m to 24h, whole seconds)")
	reason := fs.String("reason", "", "enrollment reason (recorded in audit, optional)")
	previewOnly := fs.Bool("preview", false, "preview the device total and token expiry without creating a ticket")
	idempotencyKey := fs.String("idempotency-key", "", "original request key; must be reused with --preview-digest")
	previewDigest := fs.String("preview-digest", "", "original preview digest; must be reused with --idempotency-key")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("enroll-token: exactly one display name must be specified")
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if seen["hub-url"] && seen["db"] {
		return errors.New("enroll-token: --hub-url (HTTP mode) and --db (direct mode) cannot both be specified explicitly")
	}
	if seen["hub-url"] && strings.TrimSpace(*hubURL) == "" {
		return errors.New("enroll-token: --hub-url cannot be empty")
	}
	if seen["db"] && strings.TrimSpace(*dbPath) == "" {
		return errors.New("enroll-token: --db cannot be empty")
	}
	if strings.TrimSpace(*idempotencyKey) == "" && seen["idempotency-key"] {
		return errors.New("enroll-token: --idempotency-key cannot be empty")
	}
	if strings.TrimSpace(*previewDigest) == "" && seen["preview-digest"] {
		return errors.New("enroll-token: --preview-digest cannot be empty")
	}
	if seen["preview-digest"] != seen["idempotency-key"] {
		return errors.New("enroll-token: --idempotency-key and --preview-digest must be provided together; omit both to create new request")
	}
	if *previewOnly && (seen["idempotency-key"] || seen["preview-digest"] || seen["reason"]) {
		return errors.New("enroll-token: --preview does not accept --idempotency-key, --preview-digest, or --reason; it does not create state")
	}
	if *ttl < minEnrollTokenTTL || *ttl > maxEnrollTokenTTL {
		return errors.New("enroll-token: set --ttl to 1m through 24h")
	}
	if *ttl%time.Second != 0 {
		return errors.New("enroll-token: --ttl must be in whole seconds")
	}
	inputs := enrollTokenInputs{
		HubURL: strings.TrimSpace(*hubURL), DBPath: *dbPath,
		DisplayName: fs.Arg(0), TTLSeconds: int64(*ttl / time.Second),
		Reason: *reason, IdempotencyKey: strings.TrimSpace(*idempotencyKey),
		PreviewDigest: strings.TrimSpace(*previewDigest), PreviewOnly: *previewOnly, MonitorOnly: *monitorOnly,
	}
	if seen["db"] {
		return withDirectOperatorStore(ctx, "enroll-token", inputs.DBPath, deps, func(st *store.Store) error {
			return runEnrollTokenDirect(st, inputs, out, errOut)
		})
	}

	selectedURL := inputs.HubURL
	mode := "explicit HTTP operator API"
	if !seen["hub-url"] {
		mode = "discovered HTTP operator API"
		if deps.discoverHubURL == nil {
			return errors.New("enroll-token: Hub discovery not initialized")
		}
		var err error
		selectedURL, err = deps.discoverHubURL()
		if err != nil {
			return fmt.Errorf("enroll-token: unable to discover Hub: %w", err)
		}
	}
	if deps.newOperatorClient == nil {
		return fmt.Errorf("enroll-token: %s client not initialized", mode)
	}
	client, err := deps.newOperatorClient(selectedURL)
	if err != nil {
		return fmt.Errorf("enroll-token: failed to configure %s: %w", mode, err)
	}
	return runEnrollTokenHTTP(ctx, client, selectedURL, inputs, out, errOut)
}

type enrollTokenInputs struct {
	HubURL         string
	DBPath         string
	MonitorOnly    bool
	DisplayName    string
	TTLSeconds     int64
	Reason         string
	IdempotencyKey string
	PreviewDigest  string
	PreviewOnly    bool
}

func runEnrollTokenHTTP(ctx context.Context, client *operatorclient.Client, hubURL string,
	inputs enrollTokenInputs, out, errOut io.Writer,
) error {
	digest := inputs.PreviewDigest
	if digest == "" {
		preview, err := client.PreviewEnrollToken(ctx, operatorclient.EnrollmentTokenPreviewRequest{
			DisplayName: inputs.DisplayName, TTLSeconds: inputs.TTLSeconds, MonitorOnly: inputs.MonitorOnly,
		})
		if err != nil {
			return fmt.Errorf("enroll-token preview (HTTP operator API) failed: %w", err)
		}
		if inputs.PreviewOnly {
			return writeEnrollTokenPreview(out, operator.EnrollTokenPreviewResult(preview), inputs)
		}
		if err := writeEnrollTokenPreview(errOut, operator.EnrollTokenPreviewResult(preview), inputs); err != nil {
			return err
		}
		digest = preview.PreviewDigest
	}
	key, err := enrollTokenRequestKey(inputs.IdempotencyKey)
	if err != nil {
		return fmt.Errorf("enroll-token: %w", err)
	}
	result, err := client.CreateEnrollToken(ctx, key, operatorclient.EnrollmentTokenCreateRequest{
		DisplayName: inputs.DisplayName, TTLSeconds: inputs.TTLSeconds, MonitorOnly: inputs.MonitorOnly,
		PreviewDigest: digest, Reason: inputs.Reason,
	})
	if err != nil {
		return fmt.Errorf("enroll-token create (HTTP operator API; idempotency-key=%q preview-digest=%q%s) failed: %w",
			key, digest, operatorRejectionReplayNote(err), err)
	}
	return finishEnrollToken(result.MachineID, result.DisplayName, result.EnrollmentToken,
		result.SecretAvailable, result.Replayed, result.RecoveryRequired,
		result.ExpiresAt, key, digest, strings.TrimRight(hubURL, "/"), out, errOut)
}

func runEnrollTokenDirect(st *store.Store, inputs enrollTokenInputs, out, errOut io.Writer) error {
	service := operator.New(st)
	digest := inputs.PreviewDigest
	if digest == "" {
		preview, err := service.PreviewEnrollToken(operator.EnrollTokenPreviewRequest{
			DisplayName: inputs.DisplayName, TTLSeconds: inputs.TTLSeconds, MonitorOnly: inputs.MonitorOnly,
		})
		if err != nil {
			return fmt.Errorf("enroll-token preview (direct DB operator service) failed: %w", err)
		}
		if inputs.PreviewOnly {
			return writeEnrollTokenPreview(out, preview, inputs)
		}
		if err := writeEnrollTokenPreview(errOut, preview, inputs); err != nil {
			return err
		}
		digest = preview.PreviewDigest
	}
	key, err := enrollTokenRequestKey(inputs.IdempotencyKey)
	if err != nil {
		return fmt.Errorf("enroll-token: %w", err)
	}
	result, err := service.CreateEnrollToken(operator.EnrollTokenCreateRequest{
		DisplayName: inputs.DisplayName, TTLSeconds: inputs.TTLSeconds, MonitorOnly: inputs.MonitorOnly,
		PreviewDigest: digest, Reason: inputs.Reason, IdempotencyKey: key,
		Actor: operator.Actor{
			SourceAddr:     "local-cli",
			WhoUnavailable: "direct-db-cli",
			UserAgent:      "clawctl-hub enroll-token", SourceKind: operator.SourceKindDirectDBCLI,
		},
	})
	if err != nil {
		return fmt.Errorf("enroll-token create (direct DB operator service; idempotency-key=%q preview-digest=%q%s) failed: %w",
			key, digest, operatorRejectionReplayNote(err), err)
	}
	return finishEnrollToken(result.MachineID, result.DisplayName, result.EnrollmentToken,
		result.SecretAvailable, result.Replayed, result.RecoveryRequired,
		result.ExpiresAt, key, digest, "", out, errOut)
}

func enrollTokenRequestKey(supplied string) (string, error) {
	if supplied != "" {
		return supplied, nil
	}
	return operator.NewIdempotencyKey("cli-enroll-token")
}

func writeEnrollTokenPreview(w io.Writer, preview operator.EnrollTokenPreviewResult, inputs enrollTokenInputs) error {
	if preview.MonitorOnly {
		if _, err := fmt.Fprintln(w, "Profile: Monitor only; all machine execution is refused."); err != nil {
			return err
		}
	}
	if preview.AtLimit {
		_, err := fmt.Fprintf(w, "%s cannot be enrolled now: %d active devices of %d allowed. Retire unused devices or raise the limit, then preview again.\n",
			preview.DisplayName, preview.InDenominator, preview.LimitMaxMachines)
		return err
	}
	_, err := fmt.Fprintf(w, "%s joins the registry when you confirm and counts toward the device total at once (%d → %d). The token expires %s after creation (around %s if created now).\n",
		preview.DisplayName, preview.InDenominator, preview.InDenominator+1, fleetHealthSpan(preview.TTLSeconds),
		preview.ExpiresAtIfCreatedNow.UTC().Format(time.RFC3339))
	// A create command already proceeds with this preview. Only a standalone
	// preview needs a new key and a command to create the ticket.
	if err != nil || !inputs.PreviewOnly {
		return err
	}
	key, err := enrollTokenRequestKey("")
	if err != nil {
		return err
	}
	d := time.Duration(preview.TTLSeconds) * time.Second
	ttl := d.String()
	if d%time.Hour == 0 {
		ttl = fmt.Sprintf("%dh", d/time.Hour)
	} else if d%time.Minute == 0 {
		ttl = fmt.Sprintf("%dm", d/time.Minute)
	}
	var b strings.Builder
	b.WriteString("Replace REASON with your reason in quotes.\nTo create exactly this ticket, run:\n")
	fmt.Fprintf(&b, "  clawctl-hub enroll-token --ttl %s --reason REASON --idempotency-key %s --preview-digest %s", ttl, key, preview.PreviewDigest)
	if preview.MonitorOnly {
		b.WriteString(" --monitor-only")
	}
	if inputs.DBPath != "" {
		b.WriteString(" --db " + findingShellArg(inputs.DBPath))
	} else if inputs.HubURL != "" {
		b.WriteString(" --hub-url " + findingShellArg(inputs.HubURL))
	}
	if strings.HasPrefix(preview.DisplayName, "-") || preview.DisplayName == "revoke" {
		b.WriteString(" --")
	}
	fmt.Fprintln(&b, " "+findingShellArg(preview.DisplayName))
	_, err = io.WriteString(w, b.String())
	return err
}

func finishEnrollToken(machineID, displayName, token string, secretAvailable, replayed,
	recoveryRequired bool, expiresAt time.Time, key, digest, hubURL string, out, errOut io.Writer,
) error {
	if replayed || recoveryRequired || !secretAvailable || token == "" {
		return fmt.Errorf("enroll-token completed; token cannot be redisplayed; machine_id=%s; idempotency-key=%q; revoke: clawctl-hub enroll-token revoke %s",
			machineID, key, machineID)
	}
	// stdout has exactly one secret-bearing write. In particular, do not repeat
	// token in the example command or an error string.
	if _, err := fmt.Fprintln(out, token); err != nil {
		return fmt.Errorf("token delivery failed; machine_id=%s; idempotency-key=%q; revoke: clawctl-hub enroll-token revoke %s: %w",
			machineID, key, machineID, err)
	}
	base := hubURL
	if base == "" {
		base = "http://<Hub literal Tailscale IP>:<CLAWCTL_LISTEN port>"
	}
	_, err := fmt.Fprintf(errOut,
		"\n%s added to roster (machine_id %s).\n"+
			"token expires at %s and can only be used once.\n"+
			"./install-agent.sh --hub %s\n"+
			"./install-agent-macos.sh --hub %s\n"+
			".\\install-agent-windows.ps1 --hub %s\n"+
			"Retry flags: --idempotency-key %s --preview-digest %s\n",
		displayName, machineID, expiresAt.UTC().Format(time.RFC3339), base, base, base, key, digest)
	return err
}
