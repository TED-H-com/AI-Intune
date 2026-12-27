package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

type jobTimeoutError struct {
	minimum, maximum int
}

func (e jobTimeoutError) Error() string {
	return fmt.Sprintf("Set --timeout to %d through %d seconds.", e.minimum, e.maximum)
}

type jobCreateInputs struct {
	Kind           string
	Machine        string
	Timeout        int
	DefaultTimeout int
	HubURL         string
	DBPath         string
	ConfirmName    string
	Reason         string
	Preview        bool
	JSON           bool
	IdempotencyKey string
	PreviewDigest  string
}

func runJobCreateCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runJobCreateCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

func runJobCreateCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	fs := flag.NewFlagSet("job create", flag.ContinueOnError)
	const usage = "Usage: clawctl-hub job create --kind noop|device-sync|collect-diagnostics --machine <machine-id> [--timeout SECONDS] (--preview | --reason REASON --confirm-name NAME [--idempotency-key KEY --preview-digest DIGEST]) [--json] [--hub-url URL | --db PATH]"
	hubURL := fs.String("hub-url", "", "Hub URL")
	dbPath := fs.String("db", "", "path to SQLite ledger for stopped Hub")
	machine := fs.String("machine", "", "machine ID from clawctl-hub machines list (--db also accepts a display name)")
	kind := fs.String("kind", "", "job type: noop (diagnostic job), device-sync (asks the agent for a full report) or collect-diagnostics (asks the agent for a redacted logs bundle)")
	// The kind may follow --timeout. Check each value once its bounds are known.
	var timeouts []string
	timeoutHelp := fmt.Sprintf("execution timeout in `seconds` (default %d for noop, %d for device-sync, %d for collect-diagnostics)",
		store.OperatorDiagnosticNoopDefaultTimeout, model.DeviceSyncDefaultTimeoutSeconds, model.CollectDiagnosticsDefaultTimeoutSeconds)
	fs.Func("timeout", timeoutHelp, func(value string) error {
		timeouts = append(timeouts, value)
		return nil
	})
	confirmName := fs.String("confirm-name", "", "confirm machine display name")
	reason := fs.String("reason", "", "operation reason")
	previewOnly := fs.Bool("preview", false, "show the job's effect and how to create it without queuing it")
	jsonOutput := fs.Bool("json", false, "output JSON")
	idempotencyKey := fs.String("idempotency-key", "", "use the key from --preview with --preview-digest to repeat the same command safely")
	previewDigest := fs.String("preview-digest", "", "use the digest from --preview with --idempotency-key to create exactly the previewed job")
	if err := parseCommandFlags(fs, argv, errOut, usage, "timeout"); err != nil {
		// A quoted display name can itself look like a removed flag.
		if name := removedJobCreateFlag(argv); name != "" && !errors.Is(err, flag.ErrHelp) {
			if name == "version" || name == "artifact" {
				return fmt.Errorf("job create: --%s is not supported; use deployment create", name)
			}
			return fmt.Errorf("job create: --%s is not supported", name)
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("job create: positional arguments not accepted: %q", strings.Join(fs.Args(), " "))
	}
	seen := map[string]bool{}
	fs.Visit(func(item *flag.Flag) { seen[item.Name] = true })
	if seen["hub-url"] && seen["db"] {
		return errors.New("job create: --hub-url (HTTP mode) and --db (direct mode) cannot both be specified")
	}
	if (seen["hub-url"] && strings.TrimSpace(*hubURL) == "") || (seen["db"] && strings.TrimSpace(*dbPath) == "") {
		return errors.New("job create: specified --hub-url / --db cannot be empty")
	}
	if strings.TrimSpace(*machine) == "" {
		return errors.New("job create: --machine is required")
	}
	if *kind == "openclaw" {
		return errors.New("job create: use deployment create for OpenClaw")
	}
	var timeout, minimum, maximum int
	switch *kind {
	case store.OperatorDiagnosticNoopKind:
		timeout = store.OperatorDiagnosticNoopDefaultTimeout
		minimum, maximum = store.OperatorDiagnosticNoopMinTimeoutSeconds, store.OperatorDiagnosticNoopMaxTimeoutSeconds
	case model.DeviceSyncJobKind:
		timeout = model.DeviceSyncDefaultTimeoutSeconds
		minimum, maximum = model.DeviceSyncMinTimeoutSeconds, model.DeviceSyncMaxTimeoutSeconds
	case model.CollectDiagnosticsJobKind:
		timeout = model.CollectDiagnosticsDefaultTimeoutSeconds
		minimum, maximum = model.CollectDiagnosticsMinTimeoutSeconds, model.CollectDiagnosticsMaxTimeoutSeconds
	default:
		return errors.New("job create: --kind accepts noop, device-sync or collect-diagnostics")
	}
	defaultTimeout := timeout
	for _, raw := range timeouts {
		var err error
		timeout, err = strconv.Atoi(raw)
		if err != nil || timeout < minimum || timeout > maximum {
			return jobTimeoutError{minimum, maximum}
		}
	}
	if seen["idempotency-key"] != seen["preview-digest"] {
		return errors.New("job create: use --idempotency-key and --preview-digest together")
	}
	if *previewOnly && seen["preview-digest"] {
		return errors.New("job create: --preview does not accept --idempotency-key or --preview-digest")
	}
	if *previewOnly && (seen["confirm-name"] || seen["reason"]) {
		return errors.New("job create: --preview does not accept --confirm-name or --reason")
	}
	if !*previewOnly {
		if strings.TrimSpace(*confirmName) == "" {
			return errors.New("job create: --confirm-name is required")
		}
		if strings.TrimSpace(*reason) == "" {
			return errors.New("job create: --reason is required for apply")
		}
	}
	if seen["preview-digest"] && (strings.TrimSpace(*idempotencyKey) == "" || len(*idempotencyKey) > 200 ||
		!validLifecycleRetryDigest(strings.TrimSpace(*previewDigest))) {
		return errors.New("job create: use the --idempotency-key and --preview-digest printed by --preview")
	}
	inputs := jobCreateInputs{
		Kind: *kind, Machine: *machine, Timeout: timeout, ConfirmName: *confirmName, Reason: *reason,
		DefaultTimeout: defaultTimeout, HubURL: *hubURL, DBPath: *dbPath,
		Preview: *previewOnly, JSON: *jsonOutput, IdempotencyKey: strings.TrimSpace(*idempotencyKey),
		PreviewDigest: strings.TrimSpace(*previewDigest),
	}
	if seen["db"] {
		return withDirectOperatorStore(ctx, "job create", *dbPath, deps, func(st *store.Store) error {
			return runJobCreateDirect(st, inputs, out, errOut)
		})
	}
	client, err := machinesHTTPClient(*hubURL, seen["hub-url"], deps)
	if err != nil {
		return fmt.Errorf("job create: %w", err)
	}
	return runJobCreateHTTP(ctx, client, inputs, out, errOut)
}

func removedJobCreateFlag(argv []string) string {
	for _, arg := range argv {
		name := strings.TrimPrefix(arg, "--")
		if name == arg {
			continue
		}
		if before, _, ok := strings.Cut(name, "="); ok {
			name = before
		}
		switch name {
		case "spec", "version", "artifact", "irreversible", "by":
			return name
		}
	}
	return ""
}

func runJobCreateHTTP(ctx context.Context, client *operatorclient.Client, inputs jobCreateInputs, out, errOut io.Writer) error {
	if strings.TrimSpace(inputs.Machine) == "" {
		return errors.New("job create (HTTP operator API): --machine must be machine_id")
	}
	if inputs.Kind == model.DeviceSyncJobKind {
		return runDeviceSyncCreateHTTP(ctx, client, inputs, out, errOut)
	}
	if inputs.Kind == model.CollectDiagnosticsJobKind {
		return runCollectDiagnosticsCreateHTTP(ctx, client, inputs, out, errOut)
	}
	if inputs.PreviewDigest == "" {
		preview, err := client.PreviewDiagnosticNoop(ctx, inputs.Machine, operatorclient.DiagnosticNoopPreviewRequest{
			ExecutionTimeoutSeconds: inputs.Timeout,
		})
		if err != nil {
			return fmt.Errorf("job create preview (HTTP operator API) failed: %w", err)
		}
		if next, err := inputs.previewStep(out, errOut, preview); err != nil || !next {
			return err
		}
	}
	result, err := client.CreateDiagnosticNoop(ctx, inputs.Machine, inputs.IdempotencyKey, operatorclient.DiagnosticNoopRequest{
		ExecutionTimeoutSeconds: inputs.Timeout, ConfirmDisplayName: inputs.ConfirmName,
		PreviewDigest: inputs.PreviewDigest, Reason: inputs.Reason,
	})
	if err != nil {
		return inputs.createError(err)
	}
	if inputs.JSON {
		return json.NewEncoder(out).Encode(result)
	}
	return inputs.writeReceipt(out, result.JobID, result.DisplayName, result.MachineID, result.Replayed)
}

func runJobCreateDirect(st *store.Store, inputs jobCreateInputs, out, errOut io.Writer) error {
	machine, err := resolveMachine(st, inputs.Machine, true)
	if err != nil {
		return fmt.Errorf("job create (direct DB operator service) failed to resolve machine: %w", err)
	}
	service := operator.New(st)
	if inputs.Kind == model.DeviceSyncJobKind {
		return runDeviceSyncCreateDirect(service, machine.MachineID, inputs, out, errOut)
	}
	if inputs.Kind == model.CollectDiagnosticsJobKind {
		return runCollectDiagnosticsCreateDirect(service, machine.MachineID, inputs, out, errOut)
	}
	if inputs.PreviewDigest == "" {
		preview, err := service.PreviewDiagnosticNoop(operator.DiagnosticNoopPreviewRequest{
			MachineID: machine.MachineID, ExecutionTimeoutSeconds: inputs.Timeout,
		})
		if err != nil {
			return fmt.Errorf("job create preview (direct DB operator service) failed: %w", err)
		}
		if next, err := inputs.previewStep(out, errOut, preview); err != nil || !next {
			return err
		}
	}
	result, err := service.CreateDiagnosticNoop(operator.DiagnosticNoopRequest{
		MachineID: machine.MachineID, ExecutionTimeoutSeconds: inputs.Timeout,
		ConfirmDisplayName: inputs.ConfirmName, PreviewDigest: inputs.PreviewDigest, Reason: inputs.Reason,
		IdempotencyKey: inputs.IdempotencyKey, Actor: operator.Actor{
			SourceAddr: "local-cli", WhoUnavailable: "direct-db-cli",
			UserAgent: "clawctl-hub job create", SourceKind: operator.SourceKindDirectDBCLI,
		},
	})
	if err != nil {
		return inputs.createError(err)
	}
	if inputs.JSON {
		return json.NewEncoder(out).Encode(result)
	}
	return inputs.writeReceipt(out, result.JobID, result.DisplayName, result.MachineID, result.Replayed)
}

// previewStep binds the printed key and digest to the request if this command
// is also creating the job. An explicit preview ends here, even when blocked.
func (inputs *jobCreateInputs) previewStep(out, errOut io.Writer, value any) (bool, error) {
	if inputs.Preview && inputs.JSON {
		return false, json.NewEncoder(out).Encode(value)
	}
	var action operator.MachineActionKind
	var machineID, name string
	var blockers []string
	var wait store.JobWait
	switch p := value.(type) {
	case operator.DeviceSyncPreviewResult:
		action = operator.MachineActionDeviceSync
		machineID, name, inputs.PreviewDigest = p.MachineID, p.DisplayName, p.PreviewDigest
		blockers, wait = operator.DeviceSyncBlockerMessages(p.OperatorDeviceSyncImpact), p.JobWait
	case operator.CollectDiagnosticsPreviewResult:
		action = operator.MachineActionCollectDiagnostics
		machineID, name, inputs.PreviewDigest = p.MachineID, p.DisplayName, p.PreviewDigest
		blockers, wait = operator.CollectDiagnosticsBlockerMessages(p.OperatorCollectDiagnosticsImpact), p.JobWait
	case operatorclient.DiagnosticNoopPreviewResponse:
		action = operator.MachineActionDiagnosticNoop
		machineID, name, inputs.PreviewDigest = p.MachineID, p.DisplayName, p.PreviewDigest
		blockers, wait = operator.DiagnosticNoopBlockerMessages(p.Blockers, p.ActiveJobCount), p.JobWait
	case operator.DiagnosticNoopPreviewResult:
		action = operator.MachineActionDiagnosticNoop
		machineID, name, inputs.PreviewDigest = p.MachineID, p.DisplayName, p.PreviewDigest
		blockers, wait = operator.DiagnosticNoopBlockerMessages(p.Blockers, p.ActiveJobCount), p.JobWait
	default:
		return false, errors.New("Job preview unavailable. Run the preview again.")
	}

	w := errOut
	if inputs.Preview {
		w = out
	}
	if _, err := fmt.Fprintf(w, "%s (%s), timeout %ds. %s\n",
		findingText(name), findingText(machineID), inputs.Timeout, operator.MachineActionEffect(action)); err != nil {
		return false, err
	}
	if len(blockers) > 0 {
		for _, message := range blockers {
			if _, err := fmt.Fprintln(w, message); err != nil {
				return false, err
			}
		}
		if inputs.Preview {
			return false, nil
		}
		return false, errors.New("Job not created. Preview again after completing these steps.")
	}
	for _, message := range operator.JobWaitMessages(wait) {
		if _, err := fmt.Fprintln(w, message); err != nil {
			return false, err
		}
	}

	key, err := operator.NewIdempotencyKey("cli-" + strings.ReplaceAll(string(action), "_", "-"))
	if err != nil {
		return false, err
	}
	inputs.IdempotencyKey = key
	reason, lead := "REASON", "Replace REASON with your reason in quotes.\nTo create exactly this job, run:"
	if !inputs.Preview {
		// This command creates the job next; the printed line repeats it safely.
		reason, lead = findingShellArg(inputs.Reason), "To repeat this request safely, run:"
	}
	line := inputs.jobCommand(machineID) + " --reason " + reason + " --confirm-name " + findingShellArg(name)
	line += " --idempotency-key " + key + " --preview-digest " + inputs.PreviewDigest
	_, err = fmt.Fprintf(w, "%s\n  %s%s\n", lead, line, inputs.targetFlags())
	return !inputs.Preview, err
}

func (inputs jobCreateInputs) jobCommand(machineID string) string {
	line := "clawctl-hub job create --kind " + inputs.Kind + " --machine " + shellMachineID(machineID)
	if inputs.Timeout != inputs.DefaultTimeout {
		line += " --timeout " + strconv.Itoa(inputs.Timeout)
	}
	return line
}

func (inputs jobCreateInputs) targetFlags() string {
	if inputs.DBPath != "" {
		return " --db " + findingShellArg(inputs.DBPath)
	}
	if inputs.HubURL != "" {
		return " --hub-url " + findingShellArg(inputs.HubURL)
	}
	return ""
}

type jobPreviewStaleError struct {
	command string
	cause   error
}

func (e jobPreviewStaleError) Error() string {
	return "Job not created. The preview is stale. Run " + e.command
}

func (e jobPreviewStaleError) Unwrap() error { return e.cause }

func (inputs jobCreateInputs) createError(err error) error {
	if inputs.JSON {
		transport := "HTTP operator API"
		if inputs.DBPath != "" {
			transport = "direct DB operator service"
		}
		return fmt.Errorf("job create (%s; idempotency-key=%q preview-digest=%q%s) failed: %w",
			transport, inputs.IdempotencyKey, inputs.PreviewDigest, operatorRejectionReplayNote(err), err)
	}
	var api *operatorclient.APIError
	var rejection *store.OperatorRequestError
	var code string
	switch {
	case errors.As(err, &api):
		code = api.Code
	case errors.As(err, &rejection):
		code = rejection.Code
	}
	switch code {
	case store.OperatorCodeDiagnosticPreviewStale, store.OperatorCodeDeviceSyncPreviewStale, store.OperatorCodeCollectDiagnosticsPreviewStale:
		return jobPreviewStaleError{inputs.jobCommand(inputs.Machine) + " --preview" + inputs.targetFlags(), err}
	}
	return fmt.Errorf("Job creation failed: %w", err)
}

func (inputs jobCreateInputs) writeReceipt(w io.Writer, jobID, name, machineID string, replayed bool) error {
	state := "was created"
	if replayed {
		state = "already exists"
	}
	_, err := fmt.Fprintf(w, "Job %s %s for %s (%s).\nTo check its status, run:\n  clawctl-hub job show%s %s\n",
		findingText(jobID), state, findingText(name), findingText(machineID), inputs.targetFlags(), findingShellArg(jobID))
	return err
}
