package operator

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestOpenClawInstallsReadsEachActiveMachine(t *testing.T) {
	st := fleetHealthStore(t)
	enrolled := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	managed := fleetHealthEnroll(t, st, "managed-box", enrolled)
	own := fleetHealthEnroll(t, st, "own-box", enrolled)
	same := fleetHealthEnroll(t, st, "same-version", enrolled)
	odd := fleetHealthEnroll(t, st, "odd-text", enrolled)
	old := fleetHealthEnroll(t, st, "old-agent", enrolled)
	silent := fleetHealthEnroll(t, st, "never-reported", enrolled)
	retired := fleetHealthEnroll(t, st, "retired-box", enrolled)
	// The Store stamps created_at with its own wall clock while it enrolls, and
	// refuses a retirement before that time. The test clock is read after the
	// last enrollment: read before them, a second ending in between left it
	// one second behind the newest created_at, and RetireMachine refused it.
	now := time.Now().UTC().Truncate(time.Second)

	observe := func(id string, oc model.OpenClaw, at time.Time) {
		t.Helper()
		if err := st.RecordObservation(id, model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: at.Add(-time.Second), OpenClaw: oc}, at); err != nil {
			t.Fatalf("observation %s: %v", id, err)
		}
	}
	releases := "/home/example-user/.local/share/clawctl/openclaw/releases"
	observe(managed, model.OpenClaw{Present: true, Install: &model.OpenClawInstall{
		UnitFound: true, RunningDir: releases + "/2026.9.8", ReleasesDir: releases, RunningDirVersion: "2026.9.8", NodeVersion: "24.15.0",
	}}, now.Add(-30*time.Minute))
	observe(own, model.OpenClaw{Present: true, Install: &model.OpenClawInstall{
		RunningDir: "/usr/lib/node_modules/openclaw", ReleasesDir: releases, RunningDirVersion: "2026.9.1", NodeVersion: "22.11.0",
	}}, now.Add(-20*time.Minute))
	observe(same, model.OpenClaw{Present: true, Install: &model.OpenClawInstall{
		RunningDir: releases + "/2026.9.8", ReleasesDir: releases, RunningDirVersion: "2026.9.8",
	}}, now.Add(-10*time.Minute))
	observe(odd, model.OpenClaw{Present: true, Install: &model.OpenClawInstall{
		UnitFound: true, RunningDir: "relative\x1b[2J", ReleasesDir: releases, RunningDirVersion: "../../etc", NodeVersion: strings.Repeat("9", 200),
	}}, now.Add(-5*time.Minute))
	observe(old, model.OpenClaw{Present: true}, now.Add(-15*time.Minute))
	observe(retired, model.OpenClaw{Present: true, Install: &model.OpenClawInstall{RunningDirVersion: "2026.1.1"}}, now.Add(-time.Hour))
	if err := st.SetMachineChannel(managed, "canary"); err != nil {
		t.Fatal(err)
	}
	if err := st.RetireMachine(retired, now); err != nil {
		t.Fatal(err)
	}
	finished := now.Add(-40 * time.Minute)
	for revision, row := range []struct{ job, state, kind string }{
		{"job-openclaw-ok", "succeeded", "openclaw"},
		{"job-openclaw-failed", "failed", "openclaw"},
		{"job-script-ok", "succeeded", "script_v1"},
	} {
		if _, err := st.DB().Exec(`INSERT INTO desired_state(desired_id,scope_type,scope_id,resource_kind,resource_id,revision,spec,created_at,created_by)
VALUES(?,?,?,?,?,?,'{}',?,'test')`, "desired-"+row.job, "machine", managed, row.kind, "openclaw", revision+1, finished.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB().Exec(`INSERT INTO jobs(job_id,machine_id,desired_id,revision,state,created_at,terminal_at) VALUES(?,?,?,?,?,?,?)`,
			row.job, managed, "desired-"+row.job, revision+1, row.state, finished.Add(-time.Minute).Format(time.RFC3339), finished.Format(time.RFC3339)); err != nil {
			t.Fatal(err)
		}
	}

	result, err := New(st).OpenClawInstalls(now)
	if err != nil {
		t.Fatal(err)
	}
	if result.SchemaVersion != OpenClawInstallsSchemaVersion || !result.EvaluatedAt.Equal(now) {
		t.Fatalf("header = %d %s", result.SchemaVersion, result.EvaluatedAt)
	}
	if result.ActiveMachines != 6 || len(result.Items) != 6 || result.VersionKnown != 3 || result.ManagedReleases != 2 {
		t.Fatalf("counts = active %d items %d known %d managed %d", result.ActiveMachines, len(result.Items), result.VersionKnown, result.ManagedReleases)
	}
	if len(result.Versions) != 2 || result.Versions[0] != (OpenClawVersionCount{"2026.9.8", 2}) || result.Versions[1] != (OpenClawVersionCount{"2026.9.1", 1}) {
		t.Fatalf("versions = %+v", result.Versions)
	}
	byID := map[string]OpenClawInstallRecord{}
	for _, item := range result.Items {
		byID[item.MachineID] = item
	}
	if _, ok := byID[retired]; ok {
		t.Fatal("a retired machine is listed")
	}
	m := byID[managed]
	if m.State != OpenClawInstallReported || m.Release != OpenClawReleaseAIIntune || pointerValue(m.Version) != "2026.9.8" ||
		pointerValue(m.NodeVersion) != "24.15.0" || pointerValue(m.Channel) != "canary" || m.ReceivedAt == nil || m.MeasuredAt == nil ||
		m.GatewayUnitFound == nil || !*m.GatewayUnitFound {
		t.Fatalf("managed = %+v", m)
	}
	if m.LastSucceededJob == nil || m.LastSucceededJob.JobID != "job-openclaw-ok" || m.LastSucceededJob.FinishedAt == nil ||
		!m.LastSucceededJob.FinishedAt.Equal(finished) {
		t.Fatalf("managed job = %+v", m.LastSucceededJob)
	}
	if o := byID[same]; o.GatewayUnitFound == nil || *o.GatewayUnitFound {
		t.Fatalf("an install without a gateway unit = %+v", o)
	}
	if o := byID[own]; o.Release != OpenClawReleaseOther || pointerValue(o.Version) != "2026.9.1" || o.Channel != nil || o.LastSucceededJob != nil {
		t.Fatalf("own = %+v", o)
	}
	if o := byID[odd]; o.State != OpenClawInstallReported || o.Version != nil || o.NodeVersion != nil || o.Release != OpenClawReleaseUnknown {
		t.Fatalf("Agent text that is not safe to show came back: %+v", o)
	}
	if o := byID[old]; o.State != OpenClawInstallNotMeasured || o.Version != nil || o.Release != OpenClawReleaseUnknown || o.ReceivedAt == nil ||
		o.GatewayUnitFound != nil {
		t.Fatalf("old Agent = %+v", o)
	}
	if o := byID[silent]; o.State != OpenClawInstallNoReport || o.ReceivedAt != nil || o.MeasuredAt != nil || o.Version != nil {
		t.Fatalf("never reported = %+v", o)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "\\u001b") || strings.Contains(string(raw), "../../etc") {
		t.Fatalf("raw Agent text reached the JSON: %s", raw)
	}
}

func TestOpenClawInstallsWithNoMachinesHasEmptyLists(t *testing.T) {
	result, err := New(fleetHealthStore(t)).OpenClawInstalls(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"versions":[]`) || !strings.Contains(string(raw), `"items":[]`) || result.ActiveMachines != 0 {
		t.Fatalf("empty read = %s", raw)
	}
}

func pointerValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// TestOpenClawRunsFromReleasesDirReadsWindowsPaths: a Windows Agent reports
// Windows paths, and a Linux Hub still tells a release AI-Intune installed
// from the user's own copy.
func TestOpenClawRunsFromReleasesDirReadsWindowsPaths(t *testing.T) {
	releases := `C:\Users\Ann Lee\.local\share\clawctl\openclaw\releases`
	for _, tc := range []struct {
		name, service, running string
		want                   bool
	}{
		{"a release", model.OpenClawServiceScheduledTask, releases + `\2026.9.8`, true},
		{"other letter case and slashes", model.OpenClawServiceScheduledTask, `c:/users/ann lee/.LOCAL/share/clawctl/openclaw/RELEASES/2026.9.8`, true},
		{"the releases folder itself", model.OpenClawServiceScheduledTask, releases, false},
		{"a folder beside releases", model.OpenClawServiceScheduledTask, releases + `-old\2026.9.8`, false},
		{"climbing out", model.OpenClawServiceScheduledTask, releases + `\..\..\openclaw-own`, false},
		{"the user's own copy", model.OpenClawServiceScheduledTask, `C:\Users\Ann Lee\AppData\Roaming\npm\node_modules\openclaw`, false},
		{"Windows paths read as Linux paths when the service is not the task", "", releases + `\2026.9.8`, false},
	} {
		got := OpenClawRunsFromReleasesDir(model.OpenClawInstall{Service: tc.service, ReleasesDir: releases, RunningDir: tc.running})
		if got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
