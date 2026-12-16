package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/operatorclient"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

const schedulesUsage = `Usage:
  clawctl-hub schedules [list] [--json] [--hub-url URL]
  clawctl-hub schedules show <name-or-id> [--json] [--hub-url URL]
  clawctl-hub schedules save --name NAME --script SCRIPT --target MACHINE_ID [--target MACHINE_ID ...]
      --cron "MIN HOUR DAY MONTH WEEKDAY" [--tz ZONE] [--args JSON] [--disabled] [--id ID]
      --reason WHY (--preview | --confirm-name NAME) [--json] [--hub-url URL]
  clawctl-hub schedules enable|disable <name-or-id> --reason WHY (--preview | --confirm-name NAME) [--json] [--hub-url URL]
  clawctl-hub schedules run-now <name-or-id> --confirm-name NAME [--json] [--hub-url URL]

A schedule runs one approved catalog script on its target machines at the
times of a five-field cron spec (UTC unless --tz names a zone). These commands
send the same requests as Tenant > Schedules in the console.

Reading needs view. Saving, enabling, disabling and running a schedule need
operate for a read script and admin for a write script.

save, enable and disable preview first and change nothing until
--confirm-name repeats the schedule's name. save with --id replaces that
schedule's whole definition, so pass every field again.

If the Hub's answer to a change is lost, run the same command again with the
--idempotency-key, --expected-revision and --preview-digest it printed; the Hub
answers with the first result instead of making the change twice. run-now
retries take --idempotency-key and --expected-revision.
`

func cmdSchedules(argv []string) {
	if err := runSchedulesCommand(context.Background(), argv, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		log.Fatal(err)
	}
}

func runSchedulesCommand(ctx context.Context, argv []string, out, errOut io.Writer) error {
	return runSchedulesCommandWithDeps(ctx, argv, out, errOut, productionMachineCommandDeps())
}

type repeatedScheduleTargets []string

func (v *repeatedScheduleTargets) String() string { return strings.Join(*v, ",") }
func (v *repeatedScheduleTargets) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("a target must be a machine ID")
	}
	*v = append(*v, value)
	return nil
}

// runSchedulesCommandWithDeps lists, shows, saves, enables, disables and runs
// schedules through the HTTP operator API only: every change is previewed by
// the Hub, applied with the preview digest and an idempotency key, and audited
// the same way as the console.
func runSchedulesCommandWithDeps(ctx context.Context, argv []string, out, errOut io.Writer, deps machineCommandDeps) error {
	action := "list"
	rest := argv
	if len(argv) > 0 && !strings.HasPrefix(argv[0], "-") {
		action, rest = argv[0], argv[1:]
	}
	switch action {
	case "help":
		fmt.Fprint(errOut, schedulesUsage)
		return flag.ErrHelp
	case "list", "show", "save", "enable", "disable", "run-now":
	default:
		fmt.Fprint(errOut, schedulesUsage)
		return fmt.Errorf("schedules: unknown action %q; use list, show, save, enable, disable or run-now", action)
	}
	ref := ""
	if action == "show" || action == "enable" || action == "disable" || action == "run-now" {
		if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
			if len(rest) > 0 && (rest[0] == "-h" || rest[0] == "--help") {
				fmt.Fprint(errOut, schedulesUsage)
				return flag.ErrHelp
			}
			return fmt.Errorf("schedules %s: name the schedule by its name or ID, for example clawctl-hub schedules %s nightly-probe", action, action)
		}
		ref, rest = rest[0], rest[1:]
	}

	fs := flag.NewFlagSet("schedules "+action, flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.Usage = func() { fmt.Fprint(errOut, schedulesUsage) }
	var hubURL auditStringFlag
	fs.Var(&hubURL, "hub-url", "HTTP operator API base URL (discovered automatically when omitted)")
	jsonOutput := fs.Bool("json", false, "output the operator JSON document")
	var targets repeatedScheduleTargets
	name := fs.String("name", "", "schedule name: lower-case letters, digits and hyphens")
	script := fs.String("script", "", "catalog script ID, for example fleet-probe-v1")
	fs.Var(&targets, "target", "machine ID to run on; repeat for each machine (1 to 50)")
	cron := fs.String("cron", "", "five-field cron spec; runs at most every five minutes")
	tz := fs.String("tz", "", "IANA time zone for the cron spec (default UTC)")
	args := fs.String("args", "", "script arguments as a JSON object (default {})")
	disabled := fs.Bool("disabled", false, "save the schedule without enabling it")
	id := fs.String("id", "", "ID of the schedule that save replaces")
	reason := fs.String("reason", "", "why you are making this change; recorded in the audit log")
	preview := fs.Bool("preview", false, "show what the Hub would save and change nothing")
	confirmName := fs.String("confirm-name", "", "repeat the schedule's name to apply the change")
	key := fs.String("idempotency-key", "", "retry: the key the earlier attempt printed")
	digest := fs.String("preview-digest", "", "retry: the preview digest the earlier attempt printed")
	revision := fs.Int64("expected-revision", -1, "retry: the revision the earlier attempt printed")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("schedules %s: unexpected arguments %q", action, strings.Join(fs.Args(), " "))
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	allowed := map[string][]string{
		"list":    {"hub-url", "json"},
		"show":    {"hub-url", "json"},
		"save":    {"hub-url", "json", "name", "script", "target", "cron", "tz", "args", "disabled", "id", "reason", "preview", "confirm-name", "idempotency-key", "preview-digest", "expected-revision"},
		"enable":  {"hub-url", "json", "reason", "preview", "confirm-name", "idempotency-key", "preview-digest", "expected-revision"},
		"disable": {"hub-url", "json", "reason", "preview", "confirm-name", "idempotency-key", "preview-digest", "expected-revision"},
		"run-now": {"hub-url", "json", "confirm-name", "idempotency-key", "expected-revision"},
	}[action]
	for flagName := range seen {
		ok := false
		for _, allowedName := range allowed {
			ok = ok || flagName == allowedName
		}
		if !ok {
			return fmt.Errorf("schedules %s does not take --%s", action, flagName)
		}
	}

	// Check everything that needs no Hub first, so a mistyped command fails
	// the same way whether or not a Hub is reachable.
	retry := seen["idempotency-key"] || seen["preview-digest"] || seen["expected-revision"]
	operation := "set-enabled"
	var req store.ScheduleRequest
	switch action {
	case "run-now":
		if retry && (*key == "" || *revision < 1) {
			return errors.New("schedules run-now: a retry needs both --idempotency-key and --expected-revision from the earlier attempt")
		}
	case "save", "enable", "disable":
		if retry && (*preview || *key == "" || *digest == "" || *revision < 0) {
			return fmt.Errorf("schedules %s: a retry needs --idempotency-key, --preview-digest and --expected-revision from the earlier attempt, and no --preview", action)
		}
		if err := validateScheduleCLIText(action, "reason", *reason, 500); err != nil {
			return err
		}
		if *preview && seen["confirm-name"] {
			return fmt.Errorf("schedules %s: use --preview or --confirm-name, not both", action)
		}
		if !*preview && !seen["confirm-name"] {
			return fmt.Errorf("schedules %s: add --preview to see the change, or --confirm-name with the schedule's name to apply it", action)
		}
		if action == "save" {
			operation = "upsert"
			var err error
			if req, err = scheduleSaveRequest(*name, *script, targets, *cron, *tz, *args, *disabled, *id, *reason); err != nil {
				return err
			}
			if req.ID == "" && seen["expected-revision"] && *revision != 0 {
				return errors.New("schedules save: a new schedule has revision 0; pass --id to replace an existing one")
			}
		}
	}

	client, err := reportHTTPClient("schedules", hubURL.value, hubURL.set, deps)
	if err != nil {
		return err
	}
	switch action {
	case "list":
		items, err := readScheduleList(ctx, client)
		if err != nil {
			return err
		}
		if *jsonOutput {
			return writeOperatorJSON(out, store.ScheduleListResponse{Items: items})
		}
		return writeScheduleList(out, items)
	case "show":
		schedule, err := resolveSchedule(ctx, client, ref)
		if err != nil {
			return err
		}
		if *jsonOutput {
			return writeOperatorJSON(out, schedule)
		}
		return writeSchedule(out, schedule)
	}

	if action == "run-now" {
		schedule, err := resolveSchedule(ctx, client, ref)
		if err != nil {
			return err
		}
		if err := checkScheduleConfirmName(action, *confirmName, schedule.Name); err != nil {
			return err
		}
		if !retry {
			*revision = schedule.Revision
			if *key, err = operator.NewIdempotencyKey("cli-schedule-run"); err != nil {
				return err
			}
		}
		raw, err := client.ScheduleRunNow(ctx, schedule.ID, *key, *revision)
		if err != nil {
			fmt.Fprintf(errOut, "Retry the same request with --idempotency-key %s --expected-revision %d\n", *key, *revision)
			return fmt.Errorf("schedules run-now: %w", err)
		}
		result, ok := raw.(store.ScheduleRunNowResponse)
		if !ok {
			return errors.New("schedules run-now: the Hub answered with an unexpected document")
		}
		if *jsonOutput {
			return writeOperatorJSON(out, result)
		}
		return writeScheduleRunNow(out, schedule, result)
	}

	var confirmTarget string
	if action == "save" {
		confirmTarget = req.Name
		if req.ID == "" {
			*revision = 0
		} else if !retry {
			current, err := readScheduleByID(ctx, client, req.ID)
			if err != nil {
				return err
			}
			*revision = current.Revision
		}
	} else {
		schedule, err := resolveSchedule(ctx, client, ref)
		if err != nil {
			return err
		}
		if !retry {
			*revision = schedule.Revision
		}
		req = store.ScheduleRequest{ID: schedule.ID, Enabled: action == "enable", Reason: *reason}
		confirmTarget = schedule.Name
	}
	req.ExpectedRevision = *revision

	if !retry {
		result, err := client.ScheduleManage(ctx, req, operation, false, "")
		if err != nil {
			return fmt.Errorf("schedules %s preview: %w", action, err)
		}
		if *preview {
			if *jsonOutput {
				return writeOperatorJSON(out, result)
			}
			return writeSchedulePreview(out, action, result)
		}
		*digest = result.PreviewDigest
		if *key, err = operator.NewIdempotencyKey("cli-schedule-" + action); err != nil {
			return err
		}
	}
	if err := checkScheduleConfirmName(action, *confirmName, confirmTarget); err != nil {
		return err
	}
	req.PreviewDigest = *digest
	result, err := client.ScheduleManage(ctx, req, operation, true, *key)
	if err != nil {
		fmt.Fprintf(errOut, "Retry the same request with --idempotency-key %s --expected-revision %d --preview-digest %s\n", *key, *revision, *digest)
		return fmt.Errorf("schedules %s: %w", action, err)
	}
	if *jsonOutput {
		return writeOperatorJSON(out, result)
	}
	return writeScheduleApplied(out, action, result)
}

func scheduleSaveRequest(name, script string, targets []string, cron, tz, args string, disabled bool, id, reason string) (store.ScheduleRequest, error) {
	if name == "" || script == "" || len(targets) == 0 || strings.TrimSpace(cron) == "" {
		return store.ScheduleRequest{}, errors.New("schedules save: --name, --script, at least one --target and --cron are required")
	}
	entry, ok := scriptcatalog.Lookup(script)
	if !ok {
		known := make([]string, 0)
		for _, candidate := range scriptcatalog.List() {
			known = append(known, candidate.ID)
		}
		sort.Strings(known)
		return store.ScheduleRequest{}, fmt.Errorf("schedules save: %s is not a catalog script; this Hub knows %s", terminalSafe(script), strings.Join(known, ", "))
	}
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(args), &object); err != nil || object == nil {
		return store.ScheduleRequest{}, errors.New("schedules save: --args must be a JSON object, for example '{}'")
	}
	return store.ScheduleRequest{
		ID: id, Name: name, ScriptID: entry.ID, ScriptSHA256: entry.SHA256, Args: json.RawMessage(args),
		Targets: append([]string(nil), targets...), Cron: cron, TZ: tz, Enabled: !disabled, Reason: reason,
	}, nil
}

func validateScheduleCLIText(action, name, value string, maxBytes int) error {
	if value == "" || value != strings.TrimSpace(value) || len(value) > maxBytes || !utf8.ValidString(value) {
		return fmt.Errorf("schedules %s: --%s is required: say why in up to %d bytes, without leading or trailing spaces", action, name, maxBytes)
	}
	for _, char := range value {
		if unicode.IsControl(char) || unicode.Is(unicode.Cf, char) {
			return fmt.Errorf("schedules %s: --%s must not contain control or invisible formatting characters", action, name)
		}
	}
	return nil
}

func checkScheduleConfirmName(action, given, want string) error {
	if given == "" {
		return fmt.Errorf("schedules %s: --confirm-name %s is required to apply the change", action, terminalSafe(want))
	}
	if given != want {
		return fmt.Errorf("schedules %s: --confirm-name %s does not match the schedule's name %s", action, terminalSafe(given), terminalSafe(want))
	}
	return nil
}

func readScheduleList(ctx context.Context, client *operatorclient.Client) ([]store.Schedule, error) {
	raw, err := client.ScheduleRead(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("failed to read schedules (HTTP operator API): %w", err)
	}
	items, ok := raw.([]store.Schedule)
	if !ok {
		return nil, errors.New("schedules: the Hub answered with an unexpected document")
	}
	return items, nil
}

func readScheduleByID(ctx context.Context, client *operatorclient.Client, id string) (store.Schedule, error) {
	raw, err := client.ScheduleRead(ctx, id)
	if err != nil {
		var apiErr *operatorclient.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			return store.Schedule{}, fmt.Errorf("schedules: no schedule is named or has the ID %s; list them with clawctl-hub schedules", terminalSafe(id))
		}
		return store.Schedule{}, fmt.Errorf("failed to read schedule %s (HTTP operator API): %w", terminalSafe(id), err)
	}
	schedule, ok := raw.(store.Schedule)
	if !ok {
		return store.Schedule{}, errors.New("schedules: the Hub answered with an unexpected document")
	}
	return schedule, nil
}

// resolveSchedule accepts the name people see in the console or the ID the
// API uses. A name is matched exactly against the list; anything else is read
// as an ID.
func resolveSchedule(ctx context.Context, client *operatorclient.Client, ref string) (store.Schedule, error) {
	items, err := readScheduleList(ctx, client)
	if err != nil {
		return store.Schedule{}, err
	}
	for _, item := range items {
		if item.Name == ref {
			return readScheduleByID(ctx, client, item.ID)
		}
	}
	return readScheduleByID(ctx, client, ref)
}

func scheduleState(schedule store.Schedule) string {
	switch {
	case schedule.PausedReason != "":
		return "paused: " + terminalSafe(schedule.PausedReason)
	case schedule.Enabled:
		return "enabled"
	default:
		return "disabled"
	}
}

func scheduleTime(value time.Time) string {
	if value.IsZero() {
		return "-"
	}
	return value.UTC().Format(time.RFC3339)
}

func writeScheduleList(out io.Writer, items []store.Schedule) error {
	if len(items) == 0 {
		_, err := fmt.Fprintln(out, "No schedules yet. Create one with clawctl-hub schedules save; see clawctl-hub schedules help.")
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "NAME\tID\tSCRIPT\tMODE\tSTATE\tCRON\tTZ\tNEXT_RUN\tTARGETS\tREVISION"); err != nil {
		return err
	}
	for _, item := range items {
		next := "-"
		if item.Enabled && item.PausedReason == "" {
			next = scheduleTime(item.NextRunAt)
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%d\n", terminalSafe(item.Name), terminalSafe(item.ID),
			terminalSafe(item.ScriptID), terminalSafe(item.ExecutionMode), scheduleState(item), terminalSafe(item.Cron),
			terminalSafe(item.TZ), next, len(item.Targets), item.Revision); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func writeSchedule(out io.Writer, schedule store.Schedule) error {
	targets := make([]string, 0, len(schedule.Targets))
	for _, target := range schedule.Targets {
		targets = append(targets, terminalSafe(target))
	}
	lastRun := "never"
	if schedule.LastRunAt != nil {
		lastRun = scheduleTime(*schedule.LastRunAt)
		if len(schedule.LastJobIDs) > 0 {
			jobs := make([]string, 0, len(schedule.LastJobIDs))
			for _, job := range schedule.LastJobIDs {
				jobs = append(jobs, terminalSafe(job))
			}
			lastRun += " (jobs " + strings.Join(jobs, ", ") + ")"
		}
	}
	next := "none while the schedule is not enabled"
	if schedule.Enabled && schedule.PausedReason == "" {
		next = scheduleTime(schedule.NextRunAt)
	}
	args := strings.TrimSpace(string(schedule.Args))
	if args == "" {
		args = "{}"
	}
	lines := []string{
		fmt.Sprintf("Schedule %s (%s), revision %d", terminalSafe(schedule.Name), terminalSafe(schedule.ID), schedule.Revision),
		"State: " + scheduleState(schedule),
		fmt.Sprintf("Script: %s (%s), sha256 %s", terminalSafe(schedule.ScriptID), terminalSafe(schedule.ExecutionMode), terminalSafe(schedule.ScriptSHA256)),
		"Arguments: " + terminalSafe(args),
		"Targets: " + strings.Join(targets, ", "),
		fmt.Sprintf("Cron: %s in %s", terminalSafe(schedule.Cron), terminalSafe(schedule.TZ)),
		"Next run: " + next,
		"Last run: " + lastRun,
	}
	if schedule.CreatedBy != "" {
		lines = append(lines, fmt.Sprintf("Created by %s at %s; updated %s", terminalSafe(schedule.CreatedBy), scheduleTime(schedule.CreatedAt), scheduleTime(schedule.UpdatedAt)))
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

func writeScheduleUpcoming(out io.Writer, result store.ScheduleResult) error {
	if len(result.UpcomingRuns) == 0 {
		_, err := fmt.Fprintln(out, "Upcoming runs: none while the schedule is not enabled")
		return err
	}
	runs := make([]string, 0, len(result.UpcomingRuns))
	for _, run := range result.UpcomingRuns {
		runs = append(runs, scheduleTime(run))
	}
	_, err := fmt.Fprintln(out, "Upcoming runs (UTC): "+strings.Join(runs, ", "))
	return err
}

func writeSchedulePreview(out io.Writer, action string, result store.ScheduleResult) error {
	if _, err := fmt.Fprintf(out, "Preview only: nothing is saved. The Hub would %s this schedule:\n", map[string]string{
		"save": "save", "enable": "enable", "disable": "disable",
	}[action]); err != nil {
		return err
	}
	if err := writeSchedule(out, result.Schedule); err != nil {
		return err
	}
	if err := writeScheduleUpcoming(out, result); err != nil {
		return err
	}
	_, err := fmt.Fprintf(out, "Preview digest: %s\nTo apply it, run the same command with --confirm-name %s instead of --preview.\n",
		terminalSafe(result.PreviewDigest), terminalSafe(result.Schedule.Name))
	return err
}

func writeScheduleApplied(out io.Writer, action string, result store.ScheduleResult) error {
	verb := map[string]string{"save": "Saved", "enable": "Enabled", "disable": "Disabled"}[action]
	lead := fmt.Sprintf("%s schedule %s; it is now at revision %d.", verb, terminalSafe(result.Schedule.Name), result.Schedule.Revision)
	if result.Replayed {
		lead = fmt.Sprintf("The Hub had already applied this request, so nothing changed again; schedule %s is at revision %d.",
			terminalSafe(result.Schedule.Name), result.Schedule.Revision)
	}
	if _, err := fmt.Fprintln(out, lead); err != nil {
		return err
	}
	if err := writeSchedule(out, result.Schedule); err != nil {
		return err
	}
	return writeScheduleUpcoming(out, result)
}

func writeScheduleRunNow(out io.Writer, schedule store.Schedule, result store.ScheduleRunNowResponse) error {
	jobs := make([]string, 0, len(result.JobIDs))
	for _, job := range result.JobIDs {
		jobs = append(jobs, terminalSafe(job))
	}
	lead := fmt.Sprintf("Started %d job(s) for schedule %s: %s", len(jobs), terminalSafe(schedule.Name), strings.Join(jobs, ", "))
	if result.Replayed {
		lead = fmt.Sprintf("The Hub had already started this run, so no new jobs were made; schedule %s has job(s) %s", terminalSafe(schedule.Name), strings.Join(jobs, ", "))
	}
	if len(jobs) == 0 {
		lead = fmt.Sprintf("The Hub made no jobs for schedule %s.", terminalSafe(schedule.Name))
	}
	if _, err := fmt.Fprintln(out, lead); err != nil {
		return err
	}
	if len(jobs) > 0 {
		if _, err := fmt.Fprintf(out, "Follow a job with clawctl-hub job show %s\n", jobs[0]); err != nil {
			return err
		}
	}
	return nil
}
