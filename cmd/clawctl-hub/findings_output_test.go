package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/operator"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func findingsRunner(t *testing.T, f jobsFixture) func(...string) string {
	t.Helper()
	base, deps := reportCLIServer(t, f)
	return findingsRunnerWithDeps(t, base, deps)
}

func findingsRunnerWithDeps(t *testing.T, base string, deps machineCommandDeps) func(...string) string {
	t.Helper()
	return func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if !slices.Contains(args, "--hub-url") {
			args = append(args, "--hub-url", base)
		}
		if err := runFindingsCommandWithDeps(t.Context(), args, &out, io.Discard, deps); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
}

func TestFindingsEmptyList(t *testing.T) {
	f := findingsHub(t)
	run := findingsRunner(t, f)
	if got := run("list", "--machine", "sample-host-1", "--status", "quiet", "--code", "disk.space"); got != "No matching items. status=quiet machine=sample-host-1 code=disk.space\n" {
		t.Errorf("filtered %q", got)
	}
	base, deps := reportCLIServer(t, f)
	err := runFindingsCommandWithDeps(t.Context(), []string{"list", "--machine", "missing", "--hub-url", base}, io.Discard, io.Discard, deps)
	if err == nil || err.Error() != "Device not found. Run clawctl-hub machines list." {
		t.Errorf("unknown device: %v", err)
	}
	if _, err := f.store.DB().Exec("DELETE FROM finding_items"); err != nil {
		t.Fatal(err)
	}
	if got := run("list"); got != "The findings queue is empty.\n" {
		t.Errorf("unfiltered %q", got)
	}
}

func TestFindingsCLISharedNames(t *testing.T) {
	f := newJobsFixture(t, "River")
	(&hub{store: f.store}).operatorRoutes(f.mux)
	var shared []string
	for range 2 {
		id, _, err := f.store.CreateEnrollTokenFor("Dune", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		shared = append(shared, id)
	}
	now := f.store.Now()
	for _, at := range []time.Time{now.Add(-5 * time.Minute), now} {
		if err := f.store.ReconcileFleet(at); err != nil {
			t.Fatal(err)
		}
	}
	run := findingsRunner(t, f)
	list := run("list")
	preview := run("acknowledge", "--item", "1,2,3", "--until", "1h", "--reason", "review", "--preview")
	receipt := run(findingConfirmArgs(t, preview)...)
	for _, output := range []string{list, run("list", "--status", "quiet")} {
		for _, id := range shared {
			if strings.Count(output, "  Dune · "+id[:8]+"  ") != 1 {
				t.Error("shared name missing its short ID")
			}
		}
		if strings.Count(output, "  River · "+f.machine.id[:8]+"  ") != 1 {
			t.Error("unique name missing its short ID")
		}
	}
	for _, output := range []string{preview, receipt} {
		for _, id := range shared {
			if strings.Count(output, "  Dune (machine "+id+")  ") != 1 {
				t.Error("shared name missing its full machine ID")
			}
		}
		if !strings.Contains(output, "  River  ") || strings.Contains(output, "River (machine ") {
			t.Error("unique name changed")
		}
	}
	if got := run("list", "--machine", shared[0]); !strings.Contains(got, "  Dune · "+shared[0][:8]+"  ") {
		t.Error("single registration missing its short ID")
	}
	var page operator.FindingPage
	if err := json.Unmarshal([]byte(run("list", "--machine", "Dune", "--json")), &page); err != nil || len(page.Items) != 2 {
		t.Fatal("shared name JSON", err)
	}
	for _, row := range page.Items {
		if row.DisplayName != "Dune" || !slices.Contains(shared, row.MachineID) {
			t.Error("display name or machine ID changed in JSON")
		}
	}
	page.Items[1].MachineID = page.Items[0].MachineID
	var repeated bytes.Buffer
	if err := printFindingRows(&repeated, page, operator.FindingQuery{}); err != nil || strings.Count(repeated.String(), "  Dune · "+page.Items[0].MachineID[:8]+"  ") != 2 {
		t.Errorf("two findings on a single device: %v, %q", err, repeated.String())
	}
}

func TestFindingsShortIDsAcrossPages(t *testing.T) {
	f := findingsHub(t)
	if _, err := f.store.DB().Exec("UPDATE machine_registry SET display_name='Twin' WHERE machine_id<>?", f.machine.id); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mux.ServeHTTP(w, grantedOperatorRequest(r, false, false))
	}))
	t.Cleanup(server.Close)
	base, deps := machineHTTPTestDeps(t, server)
	run := findingsRunnerWithDeps(t, base, deps)
	var page operator.FindingPage
	if err := json.Unmarshal([]byte(run("list", "--machine", "Twin", "--json")), &page); err != nil || len(page.Items) != 2 {
		t.Fatal("expected two Twin registrations", err)
	}
	if page.Items[0].MachineID[:8] == page.Items[1].MachineID[:8] {
		t.Fatal("expected distinct short IDs")
	}
	first := run("list", "--machine", "Twin", "--limit", "1")
	_, cursor, ok := strings.Cut(first, "Continue with the same filters and --cursor ")
	if !ok {
		t.Fatal("missing cursor")
	}
	second := run("list", "--machine", "Twin", "--limit", "1", "--cursor", strings.TrimSpace(cursor))
	for i, output := range []string{first, second} {
		want := "  Twin · " + page.Items[i].MachineID[:8] + "  "
		if strings.Count(output, "  Twin") != 1 || !strings.Contains(output, want) {
			t.Errorf("page %d should show only %q", i+1, want)
		}
	}
}

func TestFindingsResolvedList(t *testing.T) {
	f := findingsHub(t)
	run := findingsRunner(t, f)
	at := f.store.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	left := at.Add(30 * time.Second).Format(time.RFC3339)
	start := at.Format(time.RFC3339)
	for i, outcome := range []string{"cleared", "retired"} {
		absent := start
		if outcome == "retired" {
			absent = left
		}
		if _, err := f.store.DB().Exec("UPDATE finding_items SET resolution=?,resolved_at=?,changed_at=? WHERE item_id=?", outcome, absent, left, i+1); err != nil {
			t.Fatal(err)
		}
	}
	got := run("list", "--status", "resolved")
	var data struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(run("list", "--status", "resolved", "--json")), &data); err != nil || len(data.Items) != 2 {
		t.Fatal("resolved JSON", err)
	}
	for _, item := range data.Items {
		for _, k := range []string{"last_contact_at", "evidence_at", "device_state"} {
			if _, ok := item[k]; ok {
				t.Errorf("resolved JSON includes %s", k)
			}
		}
	}
	want := "ID  DEVICE                    FINDING          OUTCOME  FIRST SEEN ABSENT     LEFT THE QUEUE\n" +
		"2   " + data.Items[0]["display_name"].(string) + " · " + data.Items[0]["machine_id"].(string)[:8] + "  No check-in yet  retired  -                     " + left + "\n" +
		"1   " + data.Items[1]["display_name"].(string) + " · " + data.Items[1]["machine_id"].(string)[:8] + "  No check-in yet  cleared  " + start + "  " + left + "\n"
	if got != want {
		t.Errorf("resolved rows %q, want %q", got, want)
	}
}

func TestFindingsDecisionLines(t *testing.T) {
	f := findingsHub(t)
	run := findingsRunner(t, f)
	if _, err := f.store.DB().Exec("UPDATE machine_registry SET display_name=? WHERE machine_id=(SELECT machine_id FROM finding_items WHERE item_id=1)", "sample-\u202ehost-1"); err != nil {
		t.Fatal(err)
	}
	subject := "sample\u200b-cli"
	if _, err := f.store.DB().Exec("UPDATE finding_items SET kind='credential',code='credential.health',subject=?,finding_key=? WHERE item_id=1", subject, "credential|credential.health|"+subject); err != nil {
		t.Fatal(err)
	}
	preview := run("acknowledge", "--item", "1", "--until", "1h", "--reason", "inspection", "--preview")
	line := "1  sample-host-1  Credential needs review · sample-cli\n"
	if !strings.Contains(preview, "\n"+line+"To apply exactly this decision, run:\n") {
		t.Error("preview missing English name and subject")
	}
	args := findingConfirmArgs(t, preview)
	first := run(args...)
	again := run(args...)
	var receipt store.FindingReceipt
	if err := json.Unmarshal([]byte(run(append(args, "--json")...)), &receipt); err != nil || receipt.AppliedAt == nil || !receipt.Replayed || receipt.Until == nil {
		t.Fatal("replay receipt", err)
	}
	tail := "  acknowledge until " + receipt.Until.UTC().Format(time.RFC3339) + "  inspection\n" + line
	if first != "Applied"+tail || again != "Decision already recorded at "+receipt.AppliedAt.UTC().Format(time.RFC3339)+tail {
		t.Errorf("first %q, replay %q", first, again)
	}
}

func TestFindingsListSteps(t *testing.T) {
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	for _, state := range []string{"not_started", "succeeded"} {
		t.Run(state, func(t *testing.T) {
			sync := &store.FindingSyncJob{State: state, CreatedAt: at, JobID: "sample-job"}
			when := "Not started  2026-01-02T12:00:00Z"
			if state == "succeeded" {
				finish := at.Add(time.Minute)
				sync.FinishedAt = &finish
				when = "Succeeded  2026-01-02T12:01:00Z"
			}
			row := operator.FindingItem{FindingItem: store.FindingItem{ItemID: 1, MachineID: "sample-id", DisplayName: "sample-\u202ehost-1", Status: "needs-action", Severity: 2, Code: "workload.artifact", Subject: "worker\x1fout\u2066put\nfile", SyncJob: sync},
				ActionKinds: []operator.MachineActionKind{operator.MachineActionDeviceSync, operator.MachineActionCollectDiagnostics, operator.MachineActionRetire, operator.MachineActionIdentityAccept, operator.MachineActionRevokeEnrollToken, operator.MachineActionConnect, operator.MachineActionOpenTerminal}}
			var out bytes.Buffer
			if err := printFindings(&out, operator.FindingPage{Items: []operator.FindingItem{row}}, operator.FindingQuery{}); err != nil {
				t.Fatal(err)
			}
			want := "ID  DEVICE                    STATUS        SEVERITY  CODE               UNTIL  LAST CONTACT  FINDING\n" +
				"1   sample-host-1 · sample-i  needs-action  Warning   workload.artifact                       Workload output problem · worker / output file\n" +
				"    Device sync: " + when + "  sample-job\n" +
				"    Next: clawctl-hub job create --kind device-sync --machine sample-id --preview\n" +
				"    Next: clawctl-hub job create --kind collect-diagnostics --machine sample-id --preview\n" +
				"    Next: clawctl-hub machine lifecycle --machine sample-id --set retired --preview\n" +
				"    Next: clawctl-hub machine identity --machine sample-id --preview\n" +
				"    Next: clawctl-hub enroll-token revoke --preview sample-id\n" +
				"    Next: /machines/sample-id?section=actions#action-connect\n" +
				"    Next: /machines/sample-id?section=actions#action-terminal\n"
			if out.String() != want {
				t.Errorf("rows %q", out.String())
			}
			row.ActionKinds = nil
			out.Reset()
			if err := printFindings(&out, operator.FindingPage{Items: []operator.FindingItem{row}}, operator.FindingQuery{}); err != nil || out.String() != strings.Split(want, "    Next:")[0] {
				t.Error("unexpected action or missing sync")
			}
			row.ActionsUnavailable = true
			out.Reset()
			unavailable := strings.Split(want, "    Next:")[0] + "    Next steps unavailable.\n"
			if err := printFindings(&out, operator.FindingPage{Items: []operator.FindingItem{row}}, operator.FindingQuery{}); err != nil || out.String() != unavailable {
				t.Errorf("missing exact unavailable line after sync: %v", err)
			}
		})
	}
}

func TestFindingsCLISharedSync(t *testing.T) {
	const name = "sample-host-1"
	f := newJobsFixture(t, name)
	(&hub{store: f.store}).operatorRoutes(f.mux)
	run := findingsRunner(t, f)
	id := f.machine.id
	now := f.store.Now().UTC().Truncate(time.Second)
	stamp := func(ago time.Duration) string { return now.Add(-ago).Format(time.RFC3339) }
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := f.store.DB().Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO finding_items(machine_id,finding_key,kind,code,subject,first_seen_at,severity,changed_at)
 VALUES(?1,'credential|credential.health|sample','credential','credential.health','sample',?2,2,?2),
       (?1,'reachability|reachability.unreachable|','reachability','reachability.unreachable','',?3,3,?3)`,
		id, stamp(3*time.Minute), stamp(time.Minute))
	requested := stamp(2 * time.Minute)
	exec(`INSERT INTO desired_state VALUES('sample-sync','machine',?,'device','sync',1,'{}',?,'operator')`, id, requested)
	exec(`INSERT INTO jobs(job_id,machine_id,desired_id,revision,state,created_at) VALUES('sample-job',?,'sample-sync',1,'not_started',?)`, id, requested)
	check := func(state, label, when string) {
		t.Helper()
		out := run("list", "--machine", name)
		line := "    Device sync: " + label + "  " + when + "  sample-job\n"
		if strings.Count(out, line) != 2 {
			t.Errorf("want %q for both items, got %q", line, out)
		}
		var page operator.FindingPage
		if err := json.Unmarshal([]byte(run("list", "--machine", name, "--json")), &page); err != nil || len(page.Items) != 2 {
			t.Fatalf("got %d items, want two: %v", len(page.Items), err)
		}
		for _, item := range page.Items {
			if j := item.SyncJob; j == nil || j.JobID != "sample-job" || j.State != state {
				t.Errorf("%s sync = %+v, want sample-job in %s", item.Code, j, state)
			}
		}
	}
	check("not_started", "Not started", requested)
	exec("UPDATE jobs SET state='succeeded',terminal_at=? WHERE job_id='sample-job'", stamp(0))
	check("succeeded", "Succeeded", stamp(0))
}

func TestFindingsContactJSON(t *testing.T) {
	f := findingsHub(t)
	at := f.store.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	if err := f.store.RecordCheckin(f.machine.id, model.Checkin{SchemaVersion: model.SchemaVersion, SentAt: at.Add(-time.Second)}, at); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecordObservation(f.machine.id, model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: at.Add(time.Second)}, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	run := findingsRunner(t, f)
	var page struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal([]byte(run("list", "--machine", f.machine.id, "--json")), &page); err != nil || len(page.Items) != 1 {
		t.Fatal("open JSON", err)
	}
	item := page.Items[0]
	if item["last_contact_at"] != at.Format(time.RFC3339) || item["device_state"] == nil || item["evidence_at"] != nil {
		t.Error("missing check-in receipt or unexpected observation time")
	}
}
