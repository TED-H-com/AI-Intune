package store

import (
	"errors"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestWindowsJobTypeGate(t *testing.T) {
	// OpenClaw runs on Windows in the Agent installer's gateway task; the
	// registry loop below covers it, and jobDispatchAllowedTx adds the
	// readiness check (TestWindowsOpenClawJobWaitsForTheGatewayTask).
	for _, kind := range []string{"systemd", "apt", "disk-cleanup", "maintenance", "maintenance-disk-clean", "bat-server", "hermes-agent", "tailscale", "future-unknown-job"} {
		if windowsJobAllowed(`{"kind":"` + kind + `","target_os":"windows"}`) {
			t.Errorf("Linux/unknown job accepted: %s", kind)
		}
	}
	for _, contract := range agentadapter.Contracts() {
		for _, osName := range []string{"windows", "linux", "darwin", ""} {
			raw := `{"kind":"` + contract.ExecutorKind + `","target_os":"` + osName + `"}`
			want := osName == "windows" && agentadapter.ExecutorAvailableOnGOOS(contract.ExecutorKind, "windows")
			if got := windowsJobAllowed(raw); got != want {
				t.Errorf("%s on %s: %t want %t", contract.ExecutorKind, osName, got, want)
			}
		}
	}
	for _, raw := range []string{`{"kind":"noop"}`, model.DeviceSyncSpecJSON, model.CollectDiagnosticsSpecJSON} {
		if !windowsJobAllowed(raw) {
			t.Errorf("portable job rejected: %s", raw)
		}
	}
	// A removal goes to a Windows machine only for a package whose removal
	// is supported there.
	for _, packageID := range agentadapter.RemovablePackages() {
		for _, osName := range []string{"windows", "linux", "darwin", ""} {
			raw := `{"kind":"` + model.PackageRemovalJobKind + `","schema_version":1,"package_id":"` + packageID + `","target_os":"` + osName + `"}`
			want := osName == "windows" && agentadapter.RemovalSupported(packageID, "windows")
			if got := windowsJobAllowed(raw); got != want {
				t.Errorf("removal of %s on %s: %t want %t", packageID, osName, got, want)
			}
		}
	}
	if !windowsJobAllowed(`{"kind":"` + model.PackageRemovalJobKind + `","schema_version":1,"package_id":"grok","target_os":"windows"}`) {
		t.Error("Grok removal not dispatched to Windows")
	}
	if windowsJobAllowed(`{"kind":"` + model.PackageRemovalJobKind + `","schema_version":1,"package_id":"hermes-agent","target_os":"windows"}`) {
		t.Error("Hermes removal dispatched to Windows")
	}
	for _, raw := range []string{`{`, `{}`, `{"kind":"script_v1","script_id":"fleet-probe-v1"}`} {
		if windowsJobAllowed(raw) {
			t.Errorf("invalid/Linux script accepted: %s", raw)
		}
	}
}

func TestWindowsDispatchAndClaimRecheckMachineOS(t *testing.T) {
	s := newDeployTestStore(t)
	registerDeployMachine(t, s, "machine-a")
	makeJob := func(resource, spec string) string {
		t.Helper()
		desired, rev, err := s.CreateDesiredState("machine", "machine-a", "app", resource, `{}`, "test")
		if err != nil {
			t.Fatal(err)
		}
		id, err := s.CreateJob("machine-a", desired, rev, NewJob{})
		if err != nil {
			t.Fatal(err)
		}
		// Model an existing queued job, including legacy jobs predating OS gating.
		if _, err := s.DB().Exec(`UPDATE desired_state SET spec=? WHERE desired_id=?`, spec, desired); err != nil {
			t.Fatal(err)
		}
		return id
	}
	linuxJob := makeJob("linux-only", `{"kind":"openclaw"}`)
	portableJob := makeJob("portable", `{"kind":"noop"}`)
	if _, err := s.DB().Exec(`UPDATE machine_registry SET os='linux' WHERE machine_id='machine-a'`); err != nil {
		t.Fatal(err)
	}
	if job, ok, err := s.NextJobForMachine("machine-a"); err != nil || !ok || job.JobID != linuxJob {
		t.Fatal("Linux job unavailable", err)
	}
	// A queued job can outlive platform identity updates. Claim must recheck.
	if _, err := s.DB().Exec(`UPDATE machine_registry SET os='Windows 11 Pro' WHERE machine_id='machine-a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimJob(linuxJob, "machine-a", deployTestNow, time.Minute); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("Windows claimed Linux job: %v", err)
	}
	if job, ok, err := s.NextJobForMachine("machine-a"); err != nil || !ok || job.JobID != portableJob {
		t.Fatal("blocked job starved portable job", err)
	}
	if _, err := s.ClaimJob(portableJob, "machine-a", deployTestNow, time.Minute); err != nil {
		t.Fatal("portable job claim failed", err)
	}
	if _, ok, err := s.NextJobForMachine("machine-a"); err != nil || ok {
		t.Fatal("Linux job dispatched to Windows", err)
	}
}

// TestMacOpenClawJobWaitsForTheLaunchdAgent holds a Mac's OpenClaw job at
// dispatch and claim until the Mac's latest check-in reports
// openclaw_launchd_v1, and holds it again when a newer check-in drops it.
// Other jobs on the Mac, and OpenClaw on Linux, are not held.
func TestMacOpenClawJobWaitsForTheLaunchdAgent(t *testing.T) {
	s := newDeployTestStore(t)
	registerDeployMachine(t, s, "mac-1")
	if _, err := s.DB().Exec(`UPDATE machine_registry SET os='macOS 15.2' WHERE machine_id='mac-1'`); err != nil {
		t.Fatal(err)
	}
	makeJob := func(resource, spec string) string {
		t.Helper()
		desired, rev, err := s.CreateDesiredState("machine", "mac-1", "app", resource, `{}`, "test")
		if err != nil {
			t.Fatal(err)
		}
		id, err := s.CreateJob("mac-1", desired, rev, NewJob{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB().Exec(`UPDATE desired_state SET spec=? WHERE desired_id=?`, spec, desired); err != nil {
			t.Fatal(err)
		}
		return id
	}
	uptime := int64(60)
	checkin := func(sent time.Time, launchd bool) {
		t.Helper()
		if err := s.RecordCheckin("mac-1", model.Checkin{
			SchemaVersion: model.SchemaVersion, SentAt: sent, AgentVersion: "test", BootID: "boot",
			UptimeSeconds: &uptime, OpenClawLaunchdV1: launchd,
		}, sent); err != nil {
			t.Fatal(err)
		}
	}
	openclawJob := makeJob("openclaw", `{"kind":"openclaw"}`)
	portableJob := makeJob("portable", `{"kind":"noop"}`)

	// No check-in yet: the Mac is not known to run OpenClaw jobs.
	if job, ok, err := s.NextJobForMachine("mac-1"); err != nil || !ok || job.JobID != portableJob {
		t.Fatalf("Mac with no check-in: next job %v %t %v, want the portable job", job.JobID, ok, err)
	}
	if _, err := s.ClaimJob(openclawJob, "mac-1", deployTestNow, time.Minute); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("Mac with no check-in claimed OpenClaw: %v", err)
	}
	// An older Mac Agent checks in without the capability.
	checkin(deployTestNow, false)
	if _, err := s.ClaimJob(openclawJob, "mac-1", deployTestNow, time.Minute); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("older Mac Agent claimed OpenClaw: %v", err)
	}
	// The newer Agent says it can.
	checkin(deployTestNow.Add(time.Minute), true)
	if job, ok, err := s.NextJobForMachine("mac-1"); err != nil || !ok || job.JobID != openclawJob {
		t.Fatalf("Mac with openclaw_launchd_v1: next job %v %t %v, want OpenClaw", job.JobID, ok, err)
	}
	// A later check-in without it (an Agent rolled back, or running as root)
	// holds the job again.
	checkin(deployTestNow.Add(2*time.Minute), false)
	if _, err := s.ClaimJob(openclawJob, "mac-1", deployTestNow, time.Minute); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("Mac whose latest check-in dropped the capability claimed OpenClaw: %v", err)
	}
	checkin(deployTestNow.Add(3*time.Minute), true)
	if _, err := s.ClaimJob(openclawJob, "mac-1", deployTestNow, time.Minute); err != nil {
		t.Fatalf("Mac with openclaw_launchd_v1 could not claim OpenClaw: %v", err)
	}

	// OpenClaw on Linux needs no capability.
	registerDeployMachine(t, s, "linux-1")
	if _, err := s.DB().Exec(`UPDATE machine_registry SET os='linux' WHERE machine_id='linux-1'`); err != nil {
		t.Fatal(err)
	}
	desired, rev, err := s.CreateDesiredState("machine", "linux-1", "app", "openclaw", `{}`, "test")
	if err != nil {
		t.Fatal(err)
	}
	linuxJob, err := s.CreateJob("linux-1", desired, rev, NewJob{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`UPDATE desired_state SET spec='{"kind":"openclaw"}' WHERE desired_id=?`, desired); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimJob(linuxJob, "linux-1", deployTestNow, time.Minute); err != nil {
		t.Fatalf("Linux OpenClaw job held: %v", err)
	}
}

// TestWindowsOpenClawJobWaitsForTheGatewayTask holds a Windows device's
// OpenClaw job at dispatch and claim until its latest check-in reports
// openclaw_scheduled_task_v1 and its latest OpenClaw measurement found the
// installer's gateway task, and holds it again when either goes. Before
// either, the job does not dispatch at all: OpenClaw's spec names no
// target_os, so it is not one Windows takes by default.
func TestWindowsOpenClawJobWaitsForTheGatewayTask(t *testing.T) {
	s := newDeployTestStore(t)
	registerDeployMachine(t, s, "win-1")
	if _, err := s.DB().Exec(`UPDATE machine_registry SET os='Windows 11 Pro' WHERE machine_id='win-1'`); err != nil {
		t.Fatal(err)
	}
	desired, rev, err := s.CreateDesiredState("machine", "win-1", "app", "openclaw", `{}`, "test")
	if err != nil {
		t.Fatal(err)
	}
	job, err := s.CreateJob("win-1", desired, rev, NewJob{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`UPDATE desired_state SET spec='{"kind":"openclaw"}' WHERE desired_id=?`, desired); err != nil {
		t.Fatal(err)
	}
	uptime := int64(60)
	at := deployTestNow
	checkin := func(capable bool) {
		t.Helper()
		at = at.Add(time.Minute)
		if err := s.RecordCheckin("win-1", model.Checkin{
			SchemaVersion: model.SchemaVersion, SentAt: at, AgentVersion: "test", BootID: "boot",
			UptimeSeconds: &uptime, OpenClawScheduledTaskV1: capable,
		}, at); err != nil {
			t.Fatal(err)
		}
	}
	measure := func(install *model.OpenClawInstall) {
		t.Helper()
		at = at.Add(time.Minute)
		if err := s.RecordObservation("win-1", model.ObservationBatch{SchemaVersion: model.SchemaVersion, MeasuredAt: at,
			OpenClaw: model.OpenClaw{Install: install}}, at); err != nil {
			t.Fatal(err)
		}
	}
	held := func(name string) {
		t.Helper()
		if next, ok, err := s.NextJobForMachine("win-1"); err != nil || ok {
			t.Fatalf("%s: next job %v %t %v, want none", name, next.JobID, ok, err)
		}
		if _, err := s.ClaimJob(job, "win-1", deployTestNow, time.Minute); !errors.Is(err, ErrJobNotFound) {
			t.Fatalf("%s: claimed OpenClaw: %v", name, err)
		}
	}
	task := func(found, managed bool) *model.OpenClawInstall {
		return &model.OpenClawInstall{Service: model.OpenClawServiceScheduledTask, UnitFound: found, UnitManaged: managed}
	}

	held("no check-in")
	checkin(false)
	measure(task(true, true))
	held("older Windows Agent")
	checkin(true)
	measure(nil)
	held("no OpenClaw measurement")
	measure(task(false, false))
	held("no gateway task")
	measure(task(true, false))
	held("gateway task with another action")
	measure(&model.OpenClawInstall{UnitFound: true, UnitManaged: true})
	held("a systemd unit, not the Windows task")
	measure(task(true, true))
	if next, ok, err := s.NextJobForMachine("win-1"); err != nil || !ok || next.JobID != job {
		t.Fatalf("ready Windows device: next job %v %t %v, want OpenClaw", next.JobID, ok, err)
	}
	checkin(false)
	held("a later check-in without the capability")
	checkin(true)
	if _, err := s.ClaimJob(job, "win-1", deployTestNow, time.Minute); err != nil {
		t.Fatalf("ready Windows device could not claim OpenClaw: %v", err)
	}
}
