package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operatorauth"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// schedulesCLI runs the schedules command against the real operator routes and
// Store of a fixture whose machine has checked in able to run catalog scripts.
func schedulesCLI(t *testing.T) (jobsFixture, func(args ...string) (string, string, error)) {
	t.Helper()
	f := observedOperatorFixture(t)
	now := jobsTestNow
	enabled := true
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: now, AgentVersion: "test", BootID: "boot-schedules", AgentSeq: 1,
		AgentStartedAt: now.Add(-time.Hour), JobsEnabled: &enabled, ScriptV1: true,
	}, now); err != nil {
		t.Fatal(err)
	}
	// The parity probe's principal: a tailnet admin, as clawctl-hub on an
	// admin's machine would be.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mux.ServeHTTP(w, verifiedOperatorRequest(r, operatorauth.Admin))
	}))
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	return f, func(args ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		err := runSchedulesCommandWithDeps(t.Context(), append(append([]string(nil), args...), "--hub-url", base), &out, &errOut, deps)
		return out.String(), errOut.String(), err
	}
}

func storedSchedules(t *testing.T, f jobsFixture) []store.Schedule {
	t.Helper()
	items, err := f.store.ScheduleList()
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestSchedulesCLIManagesAScheduleThroughTheHub(t *testing.T) {
	f, run := schedulesCLI(t)
	text, _, err := run("list")
	if err != nil || !strings.Contains(text, "No schedules yet") {
		t.Fatalf("empty list: %q %v", text, err)
	}

	save := []string{"save", "--name", "nightly-probe", "--script", "fleet-probe-v1", "--target", f.machine.id,
		"--cron", "0 2 * * *", "--reason", "nightly facts"}
	text, _, err = run(append(save, "--preview")...)
	if err != nil || !strings.Contains(text, "Preview only: nothing is saved") || !strings.Contains(text, "Preview digest: ") ||
		!strings.Contains(text, "--confirm-name \"nightly-probe\"") || !strings.Contains(text, "Upcoming runs (UTC): ") {
		t.Fatalf("preview: %q %v", text, err)
	}
	if len(storedSchedules(t, f)) != 0 {
		t.Fatal("a preview saved a schedule")
	}
	if _, _, err = run(save...); err == nil || !strings.Contains(err.Error(), "--confirm-name") {
		t.Fatalf("save without --preview or --confirm-name: %v", err)
	}
	if _, _, err = run(append(save, "--confirm-name", "nightly")...); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("save with the wrong name: %v", err)
	}
	if len(storedSchedules(t, f)) != 0 {
		t.Fatal("a wrong --confirm-name saved a schedule")
	}
	text, _, err = run(append(save, "--confirm-name", "nightly-probe")...)
	if err != nil || !strings.Contains(text, "Saved schedule \"nightly-probe\"; it is now at revision 1.") {
		t.Fatalf("save: %q %v", text, err)
	}
	items := storedSchedules(t, f)
	if len(items) != 1 || items[0].Name != "nightly-probe" || !items[0].Enabled || items[0].Revision != 1 ||
		items[0].Cron != "0 2 * * *" || len(items[0].Targets) != 1 || items[0].Targets[0] != f.machine.id {
		t.Fatalf("stored schedule %+v", items)
	}
	id := items[0].ID

	text, _, err = run("list")
	if err != nil || !strings.Contains(text, "NAME") || !strings.Contains(text, "\"nightly-probe\"") || !strings.Contains(text, "enabled") {
		t.Fatalf("list: %q %v", text, err)
	}
	text, _, err = run("list", "--json")
	var list store.ScheduleListResponse
	if err != nil || json.Unmarshal([]byte(text), &list) != nil || len(list.Items) != 1 || list.Items[0].ID != id {
		t.Fatalf("list --json: %q %v", text, err)
	}
	for _, ref := range []string{"nightly-probe", id} {
		text, _, err = run("show", ref)
		if err != nil || !strings.Contains(text, "Schedule \"nightly-probe\"") || !strings.Contains(text, "Cron: \"0 2 * * *\" in \"UTC\"") ||
			!strings.Contains(text, "Script: \"fleet-probe-v1\" (\"read\")") {
			t.Fatalf("show %s: %q %v", ref, text, err)
		}
	}
	if _, _, err = run("show", "missing-schedule"); err == nil || !strings.Contains(err.Error(), "no schedule is named or has the ID") {
		t.Fatalf("show missing: %v", err)
	}

	text, _, err = run("disable", "nightly-probe", "--reason", "pause for maintenance", "--preview")
	if err != nil || !strings.Contains(text, "The Hub would disable this schedule") || !strings.Contains(text, "Upcoming runs: none") {
		t.Fatalf("disable preview: %q %v", text, err)
	}
	if items = storedSchedules(t, f); !items[0].Enabled || items[0].Revision != 1 {
		t.Fatalf("disable preview changed the schedule: %+v", items[0])
	}
	text, _, err = run("disable", "nightly-probe", "--reason", "pause for maintenance", "--confirm-name", "nightly-probe")
	if err != nil || !strings.Contains(text, "Disabled schedule \"nightly-probe\"; it is now at revision 2.") {
		t.Fatalf("disable: %q %v", text, err)
	}
	if items = storedSchedules(t, f); items[0].Enabled || items[0].Revision != 2 {
		t.Fatalf("disable did not apply: %+v", items[0])
	}
	text, _, err = run("enable", id, "--reason", "maintenance done", "--confirm-name", "nightly-probe")
	if err != nil || !strings.Contains(text, "Enabled schedule \"nightly-probe\"; it is now at revision 3.") {
		t.Fatalf("enable: %q %v", text, err)
	}
	if items = storedSchedules(t, f); !items[0].Enabled || items[0].Revision != 3 {
		t.Fatalf("enable did not apply: %+v", items[0])
	}

	if _, _, err = run("run-now", "nightly-probe"); err == nil || !strings.Contains(err.Error(), "--confirm-name") {
		t.Fatalf("run-now without confirmation: %v", err)
	}
	_, errText, err := run("run-now", "nightly-probe", "--confirm-name", "nightly-probe", "--idempotency-key", "cli-test-stale", "--expected-revision", "1")
	if err == nil || !strings.Contains(errText, "Retry the same request with --idempotency-key cli-test-stale --expected-revision 1") {
		t.Fatalf("run-now against a stale revision: %q %v", errText, err)
	}
	text, _, err = run("run-now", "nightly-probe", "--confirm-name", "nightly-probe", "--idempotency-key", "cli-test-run", "--expected-revision", "3")
	if err != nil || !strings.Contains(text, "Started 1 job(s) for schedule \"nightly-probe\"") || !strings.Contains(text, "clawctl-hub job show") {
		t.Fatalf("run-now: %q %v", text, err)
	}
	text, _, err = run("run-now", "nightly-probe", "--confirm-name", "nightly-probe", "--idempotency-key", "cli-test-run", "--expected-revision", "3", "--json")
	var ran store.ScheduleRunNowResponse
	if err != nil || json.Unmarshal([]byte(text), &ran) != nil || !ran.Replayed || len(ran.JobIDs) != 1 {
		t.Fatalf("run-now replay: %q %v", text, err)
	}
	jobs, err := f.store.ScheduleJobIDs(id)
	if err != nil || len(jobs) != 1 || jobs[0] != ran.JobIDs[0] {
		t.Fatalf("scheduled jobs %v %v, want %v", jobs, err, ran.JobIDs)
	}
}

// An apply whose answer was lost is sent again with the printed coordinates;
// the Hub answers with the first result and saves nothing twice.
func TestSchedulesCLISaveRetryReplaysTheFirstAnswer(t *testing.T) {
	f, run := schedulesCLI(t)
	save := []string{"save", "--name", "weekly-probe", "--script", "fleet-probe-v1", "--target", f.machine.id,
		"--cron", "30 6 * * 1", "--tz", "Asia/Taipei", "--disabled", "--reason", "weekly facts"}
	text, _, err := run(append(save, "--preview", "--json")...)
	var preview store.ScheduleResult
	if err != nil || json.Unmarshal([]byte(text), &preview) != nil || preview.PreviewDigest == "" || preview.Schedule.Enabled {
		t.Fatalf("preview --json: %q %v", text, err)
	}
	retry := append(save, "--confirm-name", "weekly-probe", "--idempotency-key", "cli-test-save",
		"--preview-digest", preview.PreviewDigest, "--expected-revision", "0")
	text, _, err = run(retry...)
	if err != nil || !strings.Contains(text, "Saved schedule \"weekly-probe\"; it is now at revision 1.") ||
		!strings.Contains(text, "State: disabled") || !strings.Contains(text, "in \"Asia/Taipei\"") {
		t.Fatalf("first apply: %q %v", text, err)
	}
	text, _, err = run(retry...)
	if err != nil || !strings.Contains(text, "The Hub had already applied this request") {
		t.Fatalf("replayed apply: %q %v", text, err)
	}
	if items := storedSchedules(t, f); len(items) != 1 || items[0].Revision != 1 || items[0].TZ != "Asia/Taipei" {
		t.Fatalf("stored after replay %+v", items)
	}
	_, errText, err := run(append(save, "--confirm-name", "weekly-probe", "--idempotency-key", "cli-test-save-2",
		"--preview-digest", preview.PreviewDigest, "--expected-revision", "0")...)
	if err == nil || !strings.Contains(errText, "Retry the same request with --idempotency-key cli-test-save-2 --expected-revision 0 --preview-digest "+preview.PreviewDigest) {
		t.Fatalf("second create under the same name: %q %v", errText, err)
	}
}

func TestSchedulesCLIRefusesIncompleteRequests(t *testing.T) {
	f, run := schedulesCLI(t)
	save := []string{"save", "--name", "probe", "--script", "fleet-probe-v1", "--target", f.machine.id, "--cron", "0 2 * * *"}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"rename"}, "unknown action \"rename\""},
		{[]string{"list", "--reason", "x"}, "does not take --reason"},
		{[]string{"show"}, "name the schedule"},
		{[]string{"show", "probe", "extra"}, "unexpected arguments"},
		{[]string{"save", "--name", "probe", "--script", "fleet-probe-v1", "--reason", "x", "--preview"}, "--name, --script, at least one --target and --cron are required"},
		{append(append([]string(nil), save...), "--preview"), "--reason is required"},
		{append(append([]string(nil), save...), "--reason", " padded", "--preview"), "--reason is required"},
		{[]string{"save", "--name", "probe", "--script", "no-such-script", "--target", f.machine.id, "--cron", "0 2 * * *", "--reason", "x", "--preview"}, "is not a catalog script; this Hub knows"},
		{append(append([]string(nil), save...), "--args", "[1]", "--reason", "x", "--preview"), "--args must be a JSON object"},
		{append(append([]string(nil), save...), "--reason", "x", "--preview", "--confirm-name", "probe"), "--preview or --confirm-name, not both"},
		{append(append([]string(nil), save...), "--reason", "x", "--confirm-name", "probe", "--idempotency-key", "k"), "a retry needs --idempotency-key, --preview-digest and --expected-revision"},
		{append(append([]string(nil), save...), "--reason", "x", "--confirm-name", "probe", "--expected-revision", "2", "--idempotency-key", "k", "--preview-digest", "sha256:x"), "a new schedule has revision 0"},
		{[]string{"enable", "probe", "--preview"}, "--reason is required"},
		{[]string{"disable", "probe", "--reason", "x", "--name", "probe", "--preview"}, "does not take --name"},
		{[]string{"run-now", "probe", "--confirm-name", "probe", "--idempotency-key", "k"}, "needs both --idempotency-key and --expected-revision"},
		{[]string{"run-now", "probe", "--reason", "x"}, "does not take --reason"},
	} {
		if _, _, err := run(tc.args...); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err=%v, want %q", tc.args, err, tc.want)
		}
	}
	if items := storedSchedules(t, f); len(items) != 0 {
		t.Fatalf("a refused request saved %+v", items)
	}
	for _, args := range [][]string{{"help"}, {"--help"}, {"show", "--help"}} {
		_, errText, err := run(args...)
		if !errors.Is(err, flag.ErrHelp) || !strings.Contains(errText, "clawctl-hub schedules run-now <name-or-id> --confirm-name NAME") {
			t.Errorf("%v: err=%v usage=%q", args, err, errText)
		}
	}
}
