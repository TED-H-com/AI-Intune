package store

import (
	"errors"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

func TestWindowsJobTypeGate(t *testing.T) {
	for _, kind := range []string{"systemd", "apt", "disk-cleanup", "maintenance", "maintenance-disk-clean", "bat-server", "hermes-agent", "openclaw", "tailscale", "future-unknown-job"} {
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
