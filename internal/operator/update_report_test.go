package operator

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/deploy"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// updateReportFixture enrolls three Canary devices with a paused Canary
// deployment, one Stable device in a paused ring and one device in no ring.
func updateReportFixture(t *testing.T) (*Service, *store.Store, DeploymentMutationResult, time.Time) {
	t.Helper()
	svc, st, _, _, created, _ := deploymentActionFixture(t, 3, 1)
	now := time.Now().UTC().Truncate(time.Second)
	// node-b still runs the older release; node-a and node-c run the new one.
	observeDeploymentMachine(t, st, "machine-b", "node-b", "canary", "24.15.0", "2026.9.5", now.Add(time.Second))
	observeDeploymentMachine(t, st, "machine-stable", "stable-box", "stable", "24.15.0", "2026.9.5", now)
	if err := st.UpsertMachine(store.Machine{MachineID: "machine-loose", DisplayName: "loose-box", Expected: true}); err != nil {
		t.Fatal(err)
	}
	pausedAt := now.Add(-time.Hour)
	db := st.DB()
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`UPDATE deployments SET state='paused',paused_at=? WHERE deployment_id=?`, []any{pausedAt.Format(time.RFC3339Nano), created.DeploymentID}},
		{`INSERT INTO deployment_boundary_pauses(deployment_id,opened_batch,kind,reason,paused_at) VALUES(?,1,?,?,?)`,
			[]any{created.DeploymentID, store.DeploymentPauseOperator, "holding for the OpenClaw fix", pausedAt.Format(time.RFC3339Nano)}},
		{`UPDATE machine_registry SET execution_policy='monitor_only' WHERE machine_id='machine-c'`, nil},
		{`UPDATE update_rings SET paused=1,paused_at=?,paused_by=?,pause_reason=?,revision=revision+1 WHERE ring_id='stable'`,
			[]any{pausedAt.Format(time.RFC3339), "user:ted@example.com", "quarter close"}},
		{`UPDATE machine_registry SET hostname=?,unix_user=?,tailscale_ip=?,notes=? WHERE machine_id='machine-a'`,
			[]any{"RAW_PRIVATE_HOST", "RAW_PRIVATE_USER", "100.64.0.9", "RAW_PRIVATE_NOTE"}},
	} {
		if _, err := db.Exec(statement.query, statement.args...); err != nil {
			t.Fatalf("%s: %v", statement.query, err)
		}
	}
	return svc, st, created, now
}

func TestUpdateReportListsEveryDeviceWithWhatHoldsIt(t *testing.T) {
	svc, _, created, now := updateReportFixture(t)
	report, err := svc.UpdateReport(UpdateReportRequest{}, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if report.SchemaVersion != UpdateReportSchemaVersion || report.Machines != 5 || report.Held != 4 ||
		report.Filter.Ring != nil || report.Filter.HeldOnly || report.Caveat != UpdateReportCaveat {
		t.Fatalf("envelope = %+v", report)
	}
	order := []string{}
	for _, row := range report.Rows {
		order = append(order, row.DisplayName)
	}
	if got := strings.Join(order, ","); got != "node-b,node-c,stable-box,loose-box,node-a" {
		t.Fatalf("row order = %s, want held first by ring then name", got)
	}
	byName := map[string]UpdateReportRow{}
	for _, row := range report.Rows {
		byName[row.DisplayName] = row
	}

	a := byName["node-a"]
	if a.Held || len(a.Holds) != 0 || a.Ring == nil || *a.Ring != "canary" ||
		a.DesiredVersion == nil || *a.DesiredVersion != deploymentTestVersion || a.DesiredScope == nil || *a.DesiredScope != "ring" ||
		a.RunningVersion == nil || *a.RunningVersion != deploymentTestVersion || a.LastCheckinReceivedAt == nil ||
		a.LastDeployment == nil || a.LastDeployment.DeploymentID != created.DeploymentID || a.LastDeployment.BatchNo != 1 ||
		a.LastDeployment.State != store.DeploymentPaused || a.LastDeployment.JobState == nil {
		t.Fatalf("node-a = %+v deployment %+v", a, a.LastDeployment)
	}

	b := byName["node-b"]
	if !b.Held || len(b.Holds) != 1 || b.RunningVersion == nil || *b.RunningVersion != "2026.9.5" ||
		b.LastDeployment == nil || b.LastDeployment.BatchNo != 2 || b.LastDeployment.JobState != nil {
		t.Fatalf("node-b = %+v deployment %+v", b, b.LastDeployment)
	}
	hold := b.Holds[0]
	if hold.Kind != UpdateHoldDeploymentPaused || hold.DeploymentID == nil || *hold.DeploymentID != created.DeploymentID ||
		hold.Code == nil || *hold.Code != store.DeploymentPauseOperator || hold.Reason == nil || *hold.Reason != "holding for the OpenClaw fix" ||
		!strings.Contains(hold.Sentence, "paused by a person before this device's batch: holding for the OpenClaw fix") {
		t.Fatalf("node-b hold = %+v", hold)
	}

	// node-c already runs the version it was asked for, so the paused
	// deployment holds nothing there; monitor only still does.
	c := byName["node-c"]
	if !c.Held || len(c.Holds) != 1 || c.Holds[0].Kind != UpdateHoldMonitorOnly || c.Holds[0].DeploymentID != nil {
		t.Fatalf("node-c holds = %+v", c.Holds)
	}

	stable := byName["stable-box"]
	if !stable.Held || len(stable.Holds) != 1 || stable.DesiredVersion != nil || stable.DesiredScope != nil || stable.LastDeployment != nil {
		t.Fatalf("stable-box = %+v", stable)
	}
	ringHold := stable.Holds[0]
	if ringHold.Kind != UpdateHoldRingPaused || ringHold.Reason == nil || *ringHold.Reason != "quarter close" ||
		ringHold.PausedBy == nil || *ringHold.PausedBy != "user:ted@example.com" || ringHold.PausedAt == nil ||
		ringHold.Sentence != "The Stable ring is paused: quarter close" {
		t.Fatalf("stable-box hold = %+v", ringHold)
	}

	loose := byName["loose-box"]
	if !loose.Held || loose.Ring != nil || loose.State != state.NeverReported || loose.RunningVersion != nil ||
		len(loose.Holds) != 1 || loose.Holds[0].Kind != UpdateHoldNoRing {
		t.Fatalf("loose-box = %+v", loose)
	}

	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"RAW_PRIVATE_HOST", "RAW_PRIVATE_USER", "100.64.0.9", "RAW_PRIVATE_NOTE", "RAW_SPEC_SENTINEL"} {
		if bytes.Contains(raw, []byte(forbidden)) {
			t.Fatalf("update report disclosed %q: %s", forbidden, raw)
		}
	}
	if !bytes.Contains(raw, []byte(`"holds":[]`)) || bytes.Contains(raw, []byte(`"holds":null`)) {
		t.Fatalf("a device with no holds must read as an empty list: %s", raw)
	}
}

func TestUpdateReportFiltersByRingAndHeld(t *testing.T) {
	svc, _, _, now := updateReportFixture(t)
	at := now.Add(2 * time.Minute)
	cases := []struct {
		req  UpdateReportRequest
		want string
	}{
		{UpdateReportRequest{Ring: "canary"}, "node-b,node-c,node-a"},
		{UpdateReportRequest{Ring: "canary", HeldOnly: true}, "node-b,node-c"},
		{UpdateReportRequest{Ring: "stable"}, "stable-box"},
		{UpdateReportRequest{Ring: UpdateReportRingNone}, "loose-box"},
		{UpdateReportRequest{HeldOnly: true}, "node-b,node-c,stable-box,loose-box"},
	}
	for _, tc := range cases {
		report, err := svc.UpdateReport(tc.req, at)
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, row := range report.Rows {
			names = append(names, row.DisplayName)
		}
		if got := strings.Join(names, ","); got != tc.want {
			t.Fatalf("%+v rows = %s, want %s", tc.req, got, tc.want)
		}
		// The counts describe the whole fleet, not the filtered rows.
		if report.Machines != 5 || report.Held != 4 || report.Filter.HeldOnly != tc.req.HeldOnly ||
			(tc.req.Ring == "") != (report.Filter.Ring == nil) {
			t.Fatalf("%+v envelope = %+v", tc.req, report)
		}
	}
	if _, err := svc.UpdateReport(UpdateReportRequest{Ring: "beta"}, at); !errors.Is(err, ErrInvalidUpdateReport) {
		t.Fatalf("unknown ring error = %v", err)
	}
	if _, err := svc.UpdateReport(UpdateReportRequest{}, time.Time{}); !errors.Is(err, ErrInvalidUpdateReport) {
		t.Fatalf("zero evaluation time error = %v", err)
	}
}

func TestUpdateReportHoldsNameEachDeploymentPauseAndExclusion(t *testing.T) {
	older, newer := "2026.9.5", "2026.9.8"
	row := UpdateReportRow{DesiredVersion: &newer, RunningVersion: &older}
	cases := []struct {
		last         store.MachineLastDeployment
		kind         UpdateHoldKind
		code, reason string
		sentence     string
	}{
		{store.MachineLastDeployment{DeploymentID: "dep-1", State: store.DeploymentRunning, BatchNo: 0, ExcludedReason: "missing_package"},
			UpdateHoldExcluded, "missing_package", "",
			"Deployment dep-1 left this device out of its plan: its Node version does not meet the release's requirement."},
		{store.MachineLastDeployment{DeploymentID: "dep-2", State: store.DeploymentPaused, BatchNo: 3, OpenedBatch: 2, StuckJobs: 1, PauseAfterCanary: true},
			UpdateHoldDeploymentPaused, UpdateDeploymentPauseFailedBatch, "",
			"Deployment dep-2 paused after a job in an earlier batch failed, before this device's batch."},
		// The canary batch succeeded and the deployment waits for Continue:
		// no boundary row, no failed job.
		{store.MachineLastDeployment{DeploymentID: "dep-6", State: store.DeploymentPaused, BatchNo: 2, OpenedBatch: 1, PauseAfterCanary: true},
			UpdateHoldDeploymentPaused, UpdateDeploymentPauseCanaryHold, "",
			"Deployment dep-6 paused after its canary batch succeeded and waits for Continue before this device's batch."},
		// A failed canary job is a failed batch, not a canary hold.
		{store.MachineLastDeployment{DeploymentID: "dep-7", State: store.DeploymentPaused, BatchNo: 2, OpenedBatch: 1, StuckJobs: 1, PauseAfterCanary: true},
			UpdateHoldDeploymentPaused, UpdateDeploymentPauseFailedBatch, "",
			"Deployment dep-7 paused after a job in an earlier batch failed, before this device's batch."},
		{store.MachineLastDeployment{DeploymentID: "dep-3", State: store.DeploymentPaused, BatchNo: 2,
			PauseKind: store.DeploymentPauseRing, PauseReason: "quarter close"},
			UpdateHoldDeploymentPaused, store.DeploymentPauseRing, "quarter close",
			"Deployment dep-3 stopped before this device's batch because its ring was paused: quarter close"},
		{store.MachineLastDeployment{DeploymentID: "dep-4", State: store.DeploymentPaused, BatchNo: 2,
			PauseKind: store.DeploymentPausePromoteLocked, PauseReason: "internal: promote lock held"},
			UpdateHoldDeploymentPaused, store.DeploymentPausePromoteLocked, "",
			"Deployment dep-4 paused before this device's batch (promote_locked)."},
		// The device's own job ended without the update. No deployment
		// retries it, so it is held until a person acts.
		{store.MachineLastDeployment{DeploymentID: "dep-8", State: store.DeploymentPaused, BatchNo: 1, JobID: "job-8", JobState: deploy.Failed},
			UpdateHoldJobFailed, "failed", "",
			"This device's job in deployment dep-8 did not succeed: it failed."},
		{store.MachineLastDeployment{DeploymentID: "dep-9", State: store.DeploymentFinished, BatchNo: 2, JobID: "job-9", JobState: deploy.Rejected},
			UpdateHoldJobFailed, "rejected", "",
			"This device's job in deployment dep-9 did not succeed: the device rejected it."},
		{store.MachineLastDeployment{DeploymentID: "dep-10", State: store.DeploymentPaused, BatchNo: 1, JobID: "job-10", JobState: deploy.LeaseExpired},
			UpdateHoldJobFailed, "lease_expired", "",
			"This device's job in deployment dep-10 did not succeed: its lease expired before the device reported back."},
		{store.MachineLastDeployment{DeploymentID: "dep-11", State: store.DeploymentPaused, BatchNo: 1, JobID: "job-11", JobState: deploy.ManualIntervention},
			UpdateHoldJobFailed, "manual_intervention", "",
			"This device's job in deployment dep-11 did not succeed: it needs manual intervention."},
	}
	for _, tc := range cases {
		holds := updateReportHolds(row, "canary", store.UpdateRing{RingID: "canary"}, tc.last, false, false)
		if len(holds) != 1 {
			t.Fatalf("%+v holds = %+v", tc.last, holds)
		}
		hold := holds[0]
		if hold.Kind != tc.kind || hold.Code == nil || *hold.Code != tc.code || hold.DeploymentID == nil ||
			*hold.DeploymentID != tc.last.DeploymentID || hold.Sentence != tc.sentence {
			t.Fatalf("%+v hold = %+v", tc.last, hold)
		}
		// The Hub's own safety pause text is internal and never shown back.
		if (tc.reason == "") != (hold.Reason == nil) || (hold.Reason != nil && *hold.Reason != tc.reason) {
			t.Fatalf("%+v reason = %v, want %q", tc.last, hold.Reason, tc.reason)
		}
	}
	// A running deployment whose batch already opened for the device holds
	// nothing: the job is on its way.
	opened := store.MachineLastDeployment{DeploymentID: "dep-5", State: store.DeploymentRunning, BatchNo: 1, JobID: "job-1", JobState: "queued"}
	if holds := updateReportHolds(row, "canary", store.UpdateRing{RingID: "canary"}, opened, false, false); len(holds) != 0 {
		t.Fatalf("opened batch holds = %+v", holds)
	}
	// A job that succeeded holds nothing even before the device reports the
	// new version, and a failed job holds nothing once the device runs the
	// version it was asked for anyway.
	succeeded := store.MachineLastDeployment{DeploymentID: "dep-12", State: store.DeploymentRunning, BatchNo: 1, JobID: "job-12", JobState: deploy.Succeeded}
	if holds := updateReportHolds(row, "canary", store.UpdateRing{RingID: "canary"}, succeeded, false, false); len(holds) != 0 {
		t.Fatalf("succeeded job holds = %+v", holds)
	}
	current := UpdateReportRow{DesiredVersion: &newer, RunningVersion: &newer}
	failed := store.MachineLastDeployment{DeploymentID: "dep-13", State: store.DeploymentPaused, BatchNo: 1, JobID: "job-13", JobState: deploy.Failed}
	if holds := updateReportHolds(current, "canary", store.UpdateRing{RingID: "canary"}, failed, false, false); len(holds) != 0 {
		t.Fatalf("failed job on a current device holds = %+v", holds)
	}
	// A noncompliant device in no ring lists both, in the fixed order.
	holds := updateReportHolds(row, "", store.UpdateRing{}, store.MachineLastDeployment{}, false, true)
	if len(holds) != 2 || holds[0].Kind != UpdateHoldNoRing || holds[1].Kind != UpdateHoldNoncompliant {
		t.Fatalf("no ring and noncompliant holds = %+v", holds)
	}
}

func TestUpdateReportCSVExportsTheFilteredRows(t *testing.T) {
	svc, _, created, now := updateReportFixture(t)
	report, err := svc.UpdateReport(UpdateReportRequest{Ring: "canary"}, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	document := UpdateReportCSV(report)
	body, err := ReportCSV(document)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(strings.TrimPrefix(body, reportCSVByteOrderMark), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("CSV lines = %d:\n%s", len(lines), body)
	}
	wantHeader := "Device,machine_id,Ring,Desired OpenClaw version,Asked through,Running version,Running version reported," +
		"Last deployment,Last deployment state,Skipped the Stable wait,This device's job,Held,What holds it,Last check-in,Limits of this report"
	if lines[0] != wantHeader {
		t.Fatalf("header = %s", lines[0])
	}
	if !strings.HasPrefix(lines[1], "node-b,machine-b,Canary,2026.9.8,ring,2026.9.5,") ||
		!strings.Contains(lines[1], created.DeploymentID+",paused,No,,Yes,Deployment "+created.DeploymentID+" was paused by a person") {
		t.Fatalf("held row = %s", lines[1])
	}
	if !strings.HasPrefix(lines[3], "node-a,machine-a,Canary,2026.9.8,ring,2026.9.8,") || !strings.Contains(lines[3], ",No,,") {
		t.Fatalf("clear row = %s", lines[3])
	}
	if got := UpdateReportExportPath(UpdateReportRequest{Ring: "canary", HeldOnly: true}); got != "/reports/updates.csv?ring=canary&held=1" {
		t.Fatalf("export path = %s", got)
	}
	if got := UpdateReportExportPath(UpdateReportRequest{}); got != "/reports/updates.csv" {
		t.Fatalf("export path = %s", got)
	}
}

// A Stable deployment that skipped the wait after Canary says so on every
// device it planned, in the read and in the export, as the deployment page
// does.
func TestUpdateReportCarriesTheExpeditedMark(t *testing.T) {
	last := store.MachineLastDeployment{DeploymentID: "dep-stable", Channel: "stable", State: store.DeploymentRunning,
		BatchNo: 1, JobID: "job-1", JobState: deploy.Running, Expedited: true}
	deployment := updateReportDeployment(last)
	if !deployment.Expedited {
		t.Fatalf("deployment = %+v, want it marked expedited", deployment)
	}
	raw, err := json.Marshal(deployment)
	if err != nil || !bytes.Contains(raw, []byte(`"expedited":true`)) {
		t.Fatalf("deployment JSON = %s, %v", raw, err)
	}
	ring := "stable"
	report := UpdateReport{Machines: 1, Rows: []UpdateReportRow{{
		MachineID: "machine-1", DisplayName: "stable-1", Ring: &ring, Holds: []UpdateHold{}, LastDeployment: deployment,
	}}}
	body, err := ReportCSV(UpdateReportCSV(report))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body, ",dep-stable,running,Yes,running,No,") {
		t.Fatalf("CSV does not mark the expedited deployment:\n%s", body)
	}
}

func TestParseUpdateReportQueryRefusesWhatItDoesNotKnow(t *testing.T) {
	good := map[string]UpdateReportRequest{
		"":                   {},
		"ring=canary":        {Ring: "canary"},
		"ring=none&held=1":   {Ring: UpdateReportRingNone, HeldOnly: true},
		"held=1":             {HeldOnly: true},
		"held=1&ring=stable": {Ring: "stable", HeldOnly: true},
	}
	for raw, want := range good {
		got, err := ParseUpdateReportQuery(raw)
		if err != nil || got != want {
			t.Fatalf("ParseUpdateReportQuery(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
		if raw != "" {
			if back, err := ParseUpdateReportQuery(strings.TrimPrefix(UpdateReportExportPath(got), "/reports/updates.csv?")); err != nil || back != want {
				t.Fatalf("export path for %q does not read back: %+v, %v", raw, back, err)
			}
		}
	}
	for _, raw := range []string{"ring=", "ring=beta", "ring=canary&ring=stable", "held=0", "held=true", "held", "sort=name", "%zz"} {
		if _, err := ParseUpdateReportQuery(raw); !errors.Is(err, ErrInvalidUpdateReport) {
			t.Fatalf("ParseUpdateReportQuery(%q) error = %v, want ErrInvalidUpdateReport", raw, err)
		}
	}
}
