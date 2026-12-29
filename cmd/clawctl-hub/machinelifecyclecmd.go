package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type machineLifecycleInputs struct {
	Machine          string
	DesiredState     store.MachineLifecycleState
	ConfirmName      string
	Reason           string
	Preview          bool
	JSON             bool
	IdempotencyKey   string
	ExpectedRevision *int64
	PreviewDigest    string
	// TransportFlag and TransportValue repeat an explicit --hub-url or --db
	// in the commands the CLI prints.
	TransportFlag, TransportValue string
}

func runMachineLifecycleSubcommand(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("machine lifecycle", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() {
		fmt.Fprintln(errOut, "Usage: clawctl-hub machine lifecycle --machine <name|id> [--set active|retired (--preview | --reason REASON --confirm-name NAME)] [--json] [--hub-url URL | --db PATH]")
		fmt.Fprintln(errOut, "  Omit --set: read lifecycle; --preview: show impact, state unchanged.")
		fmt.Fprintln(errOut, "  discovery: --hub-url, CLAWCTL_HUB_URL, operator.json.")
		fmt.Fprintln(errOut, "  transport: HTTP; --db for stopped Hub.")
		fmt.Fprintln(errOut, "  retry: reuse --idempotency-key, --expected-revision, --preview-digest.")
		fs.PrintDefaults()
	}
	dbPath := fs.String("db", "", "Existing SQLite file path for stopped-service direct DB break-glass")
	hubURL := fs.String("hub-url", "", "HTTP operator API base URL (auto-discovered if omitted)")
	machine := fs.String("machine", "", machineTargetHelp)
	set := fs.String("set", "", "Desired lifecycle: active or retired; omit for read-only")
	confirmName := fs.String("confirm-name", "", "Exact display_name match required when applying")
	reason := fs.String("reason", "", "Reason for lifecycle change (required when applying)")
	preview := fs.Bool("preview", false, "Preview impact only without applying")
	jsonOutput := fs.Bool("json", false, "Output stable operator JSON DTO")
	idempotencyKey := fs.String("idempotency-key", "", "Original request key for ambiguous response retries")
	expectedRevision := fs.Int64("expected-revision", 0, "Explicit lifecycle revision; required when retrying receipt")
	previewDigest := fs.String("preview-digest", "", "Original preview digest for ambiguous response retries")
	if err := fs.Parse(argv); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("machine lifecycle: unexpected positional arguments: %q", strings.Join(fs.Args(), " "))
	}
	seen := make(map[string]bool)
	fs.Visit(func(item *flag.Flag) { seen[item.Name] = true })
	if strings.TrimSpace(*machine) == "" {
		return errors.New("machine lifecycle: --machine is required")
	}
	if seen["hub-url"] && seen["db"] {
		return errors.New("machine lifecycle: --hub-url (HTTP mode) and --db (direct mode) cannot both be specified")
	}
	if (seen["hub-url"] && strings.TrimSpace(*hubURL) == "") ||
		(seen["db"] && strings.TrimSpace(*dbPath) == "") {
		return errors.New("machine lifecycle: explicit --hub-url / --db cannot be empty")
	}
	if !seen["set"] {
		for _, name := range []string{"confirm-name", "reason", "preview", "idempotency-key", "expected-revision", "preview-digest"} {
			if seen[name] {
				return fmt.Errorf("machine lifecycle: read-only mode does not accept --%s; specify --set active|retired first", name)
			}
		}
	} else if *set != string(store.MachineLifecycleActive) && *set != string(store.MachineLifecycleRetired) {
		return errors.New("machine lifecycle: --set only accepts active or retired")
	}
	privateCount := 0
	for _, name := range []string{"idempotency-key", "preview-digest"} {
		if seen[name] {
			privateCount++
		}
	}
	if privateCount > 0 && (!seen["idempotency-key"] || !seen["preview-digest"] || !seen["expected-revision"]) {
		return errors.New("machine lifecycle: retry must provide original --idempotency-key, --expected-revision, and --preview-digest together")
	}
	if *preview && privateCount > 0 {
		return errors.New("machine lifecycle: --preview does not accept apply retry key/digest")
	}
	if *preview && (seen["confirm-name"] || seen["reason"]) {
		return errors.New("machine lifecycle: --preview does not accept --confirm-name or --reason; it does not create state")
	}
	if seen["expected-revision"] && *expectedRevision < 0 {
		return errors.New("machine lifecycle: --expected-revision cannot be negative")
	}
	if !*preview && seen["set"] {
		if strings.TrimSpace(*confirmName) == "" {
			return errors.New("machine lifecycle: --confirm-name is required for apply, and will not be auto-populated by GET")
		}
		if strings.TrimSpace(*reason) == "" {
			return errors.New("machine lifecycle: --reason is required for apply")
		}
	}
	if seen["idempotency-key"] && (strings.TrimSpace(*idempotencyKey) == "" || len(*idempotencyKey) > 200 ||
		!validLifecycleRetryDigest(strings.TrimSpace(*previewDigest))) {
		return errors.New("machine lifecycle: retry key cannot be empty and max 200 bytes; preview digest must be canonical sha256")
	}
	inputs := machineLifecycleInputs{
		Machine: *machine, DesiredState: store.MachineLifecycleState(*set),
		ConfirmName: *confirmName, Reason: *reason, Preview: *preview, JSON: *jsonOutput,
		IdempotencyKey: strings.TrimSpace(*idempotencyKey), PreviewDigest: strings.TrimSpace(*previewDigest),
	}
	if seen["expected-revision"] {
		inputs.ExpectedRevision = expectedRevision
	}
	switch {
	case seen["hub-url"]:
		inputs.TransportFlag, inputs.TransportValue = "--hub-url", *hubURL
	case seen["db"]:
		inputs.TransportFlag, inputs.TransportValue = "--db", *dbPath
	}
	if seen["db"] {
		return runMachineLifecycleDirect(ctx, *dbPath, inputs, out, errOut, deps)
	}
	client, err := machinesHTTPClient(*hubURL, seen["hub-url"], deps)
	if err != nil {
		return fmt.Errorf("machine lifecycle: %w", err)
	}
	return runMachineLifecycleHTTP(ctx, client, inputs, out, errOut)
}

func runMachineLifecycleHTTP(ctx context.Context, client *operatorclient.Client, inputs machineLifecycleInputs,
	out, errOut io.Writer,
) error {
	if inputs.IdempotencyKey != "" {
		id, err := machineReplayID(ctx, client, inputs.Machine)
		if err != nil {
			return err
		}
		inputs.Machine = id
		return applyMachineLifecycleHTTP(ctx, client, inputs, *inputs.ExpectedRevision,
			inputs.PreviewDigest, inputs.IdempotencyKey, out, errOut)
	}
	id, current, err := readMachineTarget(ctx, client, inputs.Machine, client.MachineLifecycle)
	if err != nil {
		return fmt.Errorf("failed to read machine lifecycle (HTTP operator API): %w", err)
	}
	inputs.Machine = id
	if inputs.DesiredState == "" {
		if inputs.JSON {
			return writeLifecycleJSON(out, current)
		}
		return writeLifecycleRead(out, "HTTP operator API", current.MachineID, current.DisplayName,
			current.State, current.LifecycleRevision, current.InDenominator,
			current.AgentCredentialPresent, current.AgentAuthenticationAllowed,
			current.PendingEnrollmentTokenCount, current.PendingEnrollmentTokenExpiredCount,
			current.PendingEnrollmentRedemptionAllowed, current.ActiveJobCount, current.Meta.ETag)
	}
	revision := current.LifecycleRevision
	if inputs.ExpectedRevision != nil {
		revision = *inputs.ExpectedRevision
	}
	preview, err := client.PreviewMachineLifecycle(ctx, inputs.Machine, operatorclient.MachineLifecyclePreviewRequest{
		DesiredState: inputs.DesiredState, ExpectedRevision: revision,
	})
	if err != nil {
		return fmt.Errorf("failed to preview machine lifecycle (HTTP operator API; expected-revision=%d): %w", revision, err)
	}
	review := lifecycleReview{
		MachineID: preview.MachineID, DisplayName: preview.DisplayName,
		Current: preview.CurrentState, Desired: preview.DesiredState,
		DenominatorDelta: preview.DenominatorDelta, HistoryPreserved: preview.HistoryPreserved,
		AuthBefore: preview.AgentAuthenticationBefore, AuthAfter: preview.AgentAuthenticationAfter,
		Pending: preview.PendingEnrollmentTokenCount, PendingExpired: preview.PendingEnrollmentTokenExpiredCount,
		RedemptionBefore: preview.PendingEnrollmentRedemptionBefore, RedemptionAfter: preview.PendingEnrollmentRedemptionAfter,
		OpenSessions: preview.OpenAgentSessionCount, Blockers: preview.Blockers,
		AttentionClosed: preview.AttentionItemsClosed, AttentionQuiet: preview.AttentionItemsQuiet,
		QueuedWithdrawn: preview.QueuedJobsWithdrawn,
	}
	if inputs.Preview {
		if inputs.JSON {
			return writeLifecycleJSON(out, preview)
		}
		return writeLifecyclePreview(out, review, inputs.TransportFlag, inputs.TransportValue)
	}
	if len(review.Blockers) != 0 {
		return lifecycleBlocked(review)
	}
	key, err := operator.NewIdempotencyKey("cli-machine-lifecycle")
	if err != nil {
		return fmt.Errorf("generate machine lifecycle request key: %w", err)
	}
	return applyMachineLifecycleHTTP(ctx, client, inputs, revision, preview.PreviewDigest, key, out, errOut)
}

func applyMachineLifecycleHTTP(ctx context.Context, client *operatorclient.Client, inputs machineLifecycleInputs,
	revision int64, digest, key string, out, errOut io.Writer,
) error {
	result, err := client.PutMachineLifecycle(ctx, inputs.Machine, key, operatorclient.MachineLifecycleRequest{
		DesiredState: inputs.DesiredState, ExpectedRevision: revision,
		ConfirmDisplayName: inputs.ConfirmName, PreviewDigest: digest, Reason: inputs.Reason,
	})
	if err != nil {
		// No answer, or a Hub failure other than busy: the change may have
		// been applied, so the same request key asks again.
		var api *operatorclient.APIError
		if !errors.As(err, &api) || (api.StatusCode >= 500 && api.Code != model.ErrHubBusy) {
			return lifecycleUnanswered(inputs, revision, digest, key, err)
		}
		if lifecycleReplayedError(err) {
			if current, readErr := client.MachineLifecycle(ctx, inputs.Machine); readErr == nil {
				_ = writeLifecycleRead(errOut, "HTTP operator API authoritative current", current.MachineID,
					current.DisplayName, current.State, current.LifecycleRevision, current.InDenominator,
					current.AgentCredentialPresent, current.AgentAuthenticationAllowed,
					current.PendingEnrollmentTokenCount, current.PendingEnrollmentTokenExpiredCount,
					current.PendingEnrollmentRedemptionAllowed, current.ActiveJobCount, current.Meta.ETag)
			} else {
				return fmt.Errorf("apply machine lifecycle received historical rejection replay, but failed to re-read authoritative current: %w (original replay: %v)", readErr, err)
			}
		}
		return lifecycleRefusal(inputs.DesiredState, err)
	}
	if !inputs.JSON {
		if !result.Replayed {
			return writeLifecycleResult(out, result.MachineID, result.DisplayName, result.State, result.Changed)
		}
		current, err := client.MachineLifecycle(ctx, inputs.Machine)
		if err != nil {
			return fmt.Errorf("failed to read machine lifecycle (HTTP operator API): %w", err)
		}
		return writeLifecycleReplay(out, inputs, result.MachineID, result.DisplayName, result.State, result.Changed,
			current.State, current.DisplayName)
	}
	var current *operatorclient.MachineLifecycleReadResponse
	if result.Replayed {
		read, err := client.MachineLifecycle(ctx, inputs.Machine)
		if err != nil {
			return fmt.Errorf("machine lifecycle replayed historical receipt, but failed to re-read authoritative current: %w", err)
		}
		current = &read
	}
	return writeLifecycleJSON(out, struct {
		operatorclient.MachineLifecycleResponse
		AuthoritativeCurrent *operatorclient.MachineLifecycleReadResponse `json:"authoritative_current,omitempty"`
	}{MachineLifecycleResponse: result, AuthoritativeCurrent: current})
}

func runMachineLifecycleDirect(ctx context.Context, dbPath string, inputs machineLifecycleInputs,
	out, errOut io.Writer, deps machineCommandDeps,
) error {
	return withDirectOperatorStore(ctx, "machine lifecycle", dbPath, deps, func(st *store.Store) error {
		machine, err := resolveMachine(st, inputs.Machine, true)
		if err != nil {
			return fmt.Errorf("machine lifecycle direct target: %w", err)
		}
		service := operator.New(st)
		if inputs.DesiredState == "" {
			result, err := service.MachineLifecycle(machine.MachineID)
			if err != nil {
				return err
			}
			if inputs.JSON {
				return writeLifecycleJSON(out, result)
			}
			return writeLifecycleRead(out, "direct DB operator service", result.MachineID, result.DisplayName,
				result.State, result.LifecycleRevision, result.InDenominator,
				result.AgentCredentialPresent, result.AgentAuthenticationAllowed,
				result.PendingEnrollmentTokenCount, result.PendingEnrollmentTokenExpiredCount,
				result.PendingEnrollmentRedemptionAllowed, result.ActiveJobCount, "")
		}
		revision := machine.LifecycleRevision
		if inputs.ExpectedRevision != nil {
			revision = *inputs.ExpectedRevision
		}
		digest, key := inputs.PreviewDigest, inputs.IdempotencyKey
		if key == "" {
			preview, err := service.PreviewMachineLifecycle(operator.MachineLifecyclePreviewRequest{
				MachineID: machine.MachineID, DesiredState: inputs.DesiredState, ExpectedRevision: &revision,
			})
			if err != nil {
				return fmt.Errorf("failed to preview machine lifecycle (direct DB operator service; expected-revision=%d): %w", revision, err)
			}
			blockers := make([]string, len(preview.Blockers))
			for i := range preview.Blockers {
				blockers[i] = string(preview.Blockers[i])
			}
			review := lifecycleReview{
				MachineID: preview.MachineID, DisplayName: preview.DisplayName,
				Current: preview.CurrentState, Desired: preview.DesiredState,
				DenominatorDelta: preview.DenominatorDelta, HistoryPreserved: preview.HistoryPreserved,
				AuthBefore: preview.AgentAuthenticationBefore, AuthAfter: preview.AgentAuthenticationAfter,
				Pending: preview.PendingEnrollmentTokenCount, PendingExpired: preview.PendingEnrollmentTokenExpiredCount,
				RedemptionBefore: preview.PendingEnrollmentRedemptionBefore, RedemptionAfter: preview.PendingEnrollmentRedemptionAfter,
				OpenSessions: preview.OpenAgentSessionCount, Blockers: blockers,
				AttentionClosed: preview.AttentionItemsClosed, AttentionQuiet: preview.AttentionItemsQuiet,
				QueuedWithdrawn: preview.QueuedJobsWithdrawn,
			}
			if inputs.Preview {
				if inputs.JSON {
					return writeLifecycleJSON(out, preview)
				}
				return writeLifecyclePreview(out, review, inputs.TransportFlag, inputs.TransportValue)
			}
			if len(blockers) != 0 {
				return lifecycleBlocked(review)
			}
			digest = preview.PreviewDigest
			key, err = operator.NewIdempotencyKey("cli-machine-lifecycle")
			if err != nil {
				return err
			}
		}
		result, err := service.ChangeMachineLifecycle(operator.MachineLifecycleRequest{
			MachineID: machine.MachineID, DesiredState: inputs.DesiredState, ExpectedRevision: &revision,
			ConfirmDisplayName: inputs.ConfirmName, PreviewDigest: digest, Reason: inputs.Reason,
			IdempotencyKey: key, Actor: operator.Actor{
				SourceAddr: "local-cli", WhoUnavailable: "direct-db-cli",
				UserAgent: "clawctl-hub machine lifecycle", SourceKind: operator.SourceKindDirectDBCLI,
			},
		})
		if err != nil {
			if lifecycleReplayedError(err) {
				if current, readErr := service.MachineLifecycle(machine.MachineID); readErr == nil {
					_ = writeLifecycleRead(errOut, "direct DB operator service authoritative current",
						current.MachineID, current.DisplayName, current.State, current.LifecycleRevision,
						current.InDenominator, current.AgentCredentialPresent,
						current.AgentAuthenticationAllowed, current.PendingEnrollmentTokenCount,
						current.PendingEnrollmentTokenExpiredCount, current.PendingEnrollmentRedemptionAllowed,
						current.ActiveJobCount, "")
				} else {
					return fmt.Errorf("machine lifecycle received historical rejection replay, but failed to re-read authoritative current: %w (original replay: %v)", readErr, err)
				}
			}
			return lifecycleRefusal(inputs.DesiredState, err)
		}
		if !inputs.JSON {
			if !result.Replayed {
				return writeLifecycleResult(out, result.MachineID, result.DisplayName, result.State, result.Changed)
			}
			current, err := service.MachineLifecycle(machine.MachineID)
			if err != nil {
				return fmt.Errorf("failed to read machine lifecycle (direct DB operator service): %w", err)
			}
			return writeLifecycleReplay(out, inputs, result.MachineID, result.DisplayName, result.State, result.Changed,
				current.State, current.DisplayName)
		}
		var current *operator.MachineLifecycleReadResult
		if result.Replayed {
			read, err := service.MachineLifecycle(machine.MachineID)
			if err != nil {
				return fmt.Errorf("machine lifecycle replayed historical receipt, but failed to re-read authoritative current: %w", err)
			}
			current = &read
		}
		return writeLifecycleJSON(out, struct {
			operator.MachineLifecycleResult
			AuthoritativeCurrent *operator.MachineLifecycleReadResult `json:"authoritative_current,omitempty"`
		}{MachineLifecycleResult: result, AuthoritativeCurrent: current})
	})
}

func validLifecycleRetryDigest(value string) bool {
	if len(value) != len("sha256:")+64 || !strings.HasPrefix(value, "sha256:") {
		return false
	}
	for _, char := range value[len("sha256:"):] {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

func lifecycleReplayedError(err error) bool {
	var apiErr *operatorclient.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Replayed
	}
	var rejection *store.OperatorRequestError
	return errors.As(err, &rejection) && rejection.Replayed
}

func writeLifecycleJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func writeLifecycleRead(out io.Writer, source, machineID, displayName string, state store.MachineLifecycleState,
	revision int64, denominator, credential, authentication bool,
	pending, pendingExpired int64, redemption bool, activeJobs int64, etag string,
) error {
	if etag != "" {
		etag = "; ETag=" + etag
	}
	_, err := fmt.Fprintf(out,
		"%s: %s (%s) lifecycle=%s revision=%d%s\ndenominator=%t; agent credential present=%t authentication allowed=%t; pending tickets=%d expired=%d redemption allowed=%t; nonterminal jobs=%d\n",
		source, terminalSafe(displayName), terminalSafe(machineID), state, revision, etag,
		denominator, credential, authentication, pending, pendingExpired, redemption, activeJobs)
	return err
}

// lifecycleReview is what a preview says about one lifecycle change.
type lifecycleReview struct {
	MachineID, DisplayName            string
	Current, Desired                  store.MachineLifecycleState
	DenominatorDelta                  int64
	HistoryPreserved                  bool
	AuthBefore, AuthAfter             bool
	Pending, PendingExpired           int64
	RedemptionBefore, RedemptionAfter bool
	OpenSessions                      int64
	AttentionClosed, AttentionQuiet   int64
	QueuedWithdrawn                   int64
	Blockers                          []string
}

func lifecycleVerb(desired store.MachineLifecycleState) string {
	if desired == store.MachineLifecycleRetired {
		return "Retire"
	}
	return "Restore"
}

func lifecycleNoChange(name string, state store.MachineLifecycleState) string {
	if state == store.MachineLifecycleRetired {
		return "No change: " + name + " is already retired."
	}
	return "No change: " + name + " is already in service."
}

// lifecycleBlockerText says what keeps the change from being applied.
func lifecycleBlockerText(blocker string) string {
	if blocker == string(store.MachineLifecycleBlockerNonterminalJobs) {
		return "This device has jobs that are still running. Retire it after they end."
	}
	return "Blocked: " + findingText(blocker) + "."
}

// writeLifecyclePreview states each effect of the change in one sentence,
// then the command that applies it.
func writeLifecyclePreview(out io.Writer, r lifecycleReview, transportFlag, transportValue string) error {
	name := findingText(r.DisplayName)
	if r.Current == r.Desired {
		_, err := fmt.Fprintln(out, lifecycleNoChange(name, r.Desired))
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Device %s (%s)\n", name, findingText(r.MachineID))
	switch {
	case r.DenominatorDelta < 0:
		b.WriteString("It leaves the device total.\n")
	case r.DenominatorDelta > 0:
		b.WriteString("It returns to the device total.\n")
	}
	switch {
	case r.AuthBefore && !r.AuthAfter:
		b.WriteString("Its agent can no longer sign in.\n")
	case !r.AuthBefore && r.AuthAfter:
		b.WriteString("Its agent can sign in again.\n")
	}
	if r.HistoryPreserved {
		b.WriteString("Its history is kept.\n")
	}
	if r.RedemptionBefore != r.RedemptionAfter {
		tickets := "Its pending enrollment ticket"
		if n := r.Pending - r.PendingExpired; n != 1 {
			tickets = fmt.Sprintf("Its %d pending enrollment tickets", n)
		}
		if r.RedemptionAfter {
			fmt.Fprintf(&b, "%s can be used again.\n", tickets)
		} else {
			fmt.Fprintf(&b, "%s cannot be used while it is retired.\n", tickets)
		}
	}
	if r.Desired == store.MachineLifecycleRetired && r.OpenSessions == 1 {
		b.WriteString("Its open terminal session ends.\n")
	} else if r.Desired == store.MachineLifecycleRetired && r.OpenSessions > 1 {
		fmt.Fprintf(&b, "Its %d open terminal sessions end.\n", r.OpenSessions)
	}
	if r.Desired == store.MachineLifecycleRetired && r.AttentionClosed > 0 {
		items := "Attention items"
		if r.AttentionClosed == 1 {
			items = "Attention item"
		}
		fmt.Fprintf(&b, "Closes %d %s (%d needing action, %d acknowledged or deferred).\n",
			r.AttentionClosed, items, r.AttentionClosed-r.AttentionQuiet, r.AttentionQuiet)
	}
	if r.Desired == store.MachineLifecycleRetired && r.QueuedWithdrawn == 1 {
		b.WriteString("Withdraws 1 queued job that has not started.\n")
	} else if r.Desired == store.MachineLifecycleRetired && r.QueuedWithdrawn > 1 {
		fmt.Fprintf(&b, "Withdraws %d queued jobs that have not started.\n", r.QueuedWithdrawn)
	}
	if r.Desired == store.MachineLifecycleActive {
		b.WriteString("Current findings return as new Attention items after five minutes.\n")
	}
	for _, blocker := range r.Blockers {
		b.WriteString(lifecycleBlockerText(blocker) + "\n")
	}
	if len(r.Blockers) == 0 {
		values := []string{r.MachineID, r.DisplayName}
		if transportFlag != "" {
			values = append(values, transportValue)
		}
		if words, ok := identityShellWords(values...); ok {
			fmt.Fprintf(&b, "Apply: clawctl-hub machine lifecycle --machine %s --set %s --reason REASON --confirm-name %s%s\n",
				words[0], r.Desired, words[1], lifecycleTransportWords(transportFlag, words[2:]))
		}
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func lifecycleTransportWords(flag string, value []string) string {
	if flag == "" {
		return ""
	}
	return " " + flag + " " + value[0]
}

// lifecycleBlocked refuses an apply whose preview lists a blocker.
func lifecycleBlocked(r lifecycleReview) error {
	texts := make([]string, len(r.Blockers))
	for i, blocker := range r.Blockers {
		texts[i] = lifecycleBlockerText(blocker)
	}
	return fmt.Errorf("%s refused. Nothing changed. %s", lifecycleVerb(r.Desired), strings.Join(texts, " "))
}

// lifecycleUnanswered states an apply whose answer never arrived and the
// command that asks again with the same request key.
func lifecycleUnanswered(inputs machineLifecycleInputs, revision int64, digest, key string, err error) error {
	verb := lifecycleVerb(inputs.DesiredState)
	values := []string{inputs.Machine, inputs.Reason, inputs.ConfirmName, key}
	if inputs.TransportFlag != "" {
		values = append(values, inputs.TransportValue)
	}
	words, ok := identityShellWords(values...)
	if !ok {
		return fmt.Errorf("%s unconfirmed. %w", verb, err)
	}
	command := fmt.Sprintf("clawctl-hub machine lifecycle --machine %s --set %s --reason %s --confirm-name %s --idempotency-key %s --expected-revision %d --preview-digest %s",
		words[0], inputs.DesiredState, words[1], words[2], words[3], revision, digest)
	if inputs.JSON {
		command += " --json"
	}
	command += lifecycleTransportWords(inputs.TransportFlag, words[4:])
	return fmt.Errorf("%s unconfirmed. %w\nRetry: %s", verb, err, command)
}

// lifecycleRefusal states an apply that was answered without the change.
func lifecycleRefusal(desired store.MachineLifecycleState, err error) error {
	verb := lifecycleVerb(desired)
	var api *operatorclient.APIError
	var rejection *store.OperatorRequestError
	if !errors.As(err, &api) && !errors.As(err, &rejection) {
		return fmt.Errorf("%s failed. %w", verb, err)
	}
	return fmt.Errorf("%s refused%s. Nothing changed. %w", verb, operatorRejectionReplayNote(err), err)
}

// writeLifecycleReplay states the outcome a retried request recorded. When
// the device has changed since, it says what the device is now and gives the
// command that applies the requested state again, addressed by machine ID and
// confirmed with the name the device has now.
func writeLifecycleReplay(out io.Writer, inputs machineLifecycleInputs, machineID, displayName string,
	recorded store.MachineLifecycleState, changed bool, current store.MachineLifecycleState, currentName string,
) error {
	if current == recorded {
		return writeLifecycleResult(out, machineID, displayName, recorded, changed)
	}
	name, id := findingText(displayName), findingText(machineID)
	now := "in service"
	if current == store.MachineLifecycleRetired {
		now = "retired"
	}
	var line string
	switch {
	case changed && recorded == store.MachineLifecycleRetired:
		line = fmt.Sprintf("This request retired %s (%s) earlier; it is %s now.", name, id, now)
	case changed:
		line = fmt.Sprintf("This request restored %s (%s) earlier; it is %s now.", name, id, now)
	case recorded == store.MachineLifecycleRetired:
		line = fmt.Sprintf("This request found %s (%s) already retired; it is %s now.", name, id, now)
	default:
		line = fmt.Sprintf("This request found %s (%s) already in service; it is %s now.", name, id, now)
	}
	values := []string{machineID, inputs.Reason, currentName}
	if inputs.TransportFlag != "" {
		values = append(values, inputs.TransportValue)
	}
	if words, ok := identityShellWords(values...); ok {
		line += fmt.Sprintf("\n%s again: clawctl-hub machine lifecycle --machine %s --set %s --reason %s --confirm-name %s",
			lifecycleVerb(inputs.DesiredState), words[0], inputs.DesiredState, words[1], words[2]) +
			lifecycleTransportWords(inputs.TransportFlag, words[3:])
	}
	_, err := fmt.Fprintln(out, line)
	return err
}

// writeLifecycleResult states the outcome of an apply in one sentence.
func writeLifecycleResult(out io.Writer, machineID, displayName string, state store.MachineLifecycleState, changed bool) error {
	name := findingText(displayName)
	line := lifecycleNoChange(name, state)
	if changed && state == store.MachineLifecycleRetired {
		line = fmt.Sprintf("Retired %s (%s).", name, findingText(machineID))
	} else if changed {
		line = fmt.Sprintf("Restored %s (%s).", name, findingText(machineID))
	}
	_, err := fmt.Fprintln(out, line)
	return err
}
