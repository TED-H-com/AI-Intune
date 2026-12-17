package operator

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	appcatalog "github.com/TED-H-com/AI-Intune/internal/catalog"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// Exercise reachable enrollment and publication paths, including a profile
// published for amd64 but assigned to arm64. No corrupt catalog rows are needed
// to distinguish a resolver failure from an unsupported machine platform.
func TestProfileAssignmentRejectionsKeepTheirCauseThroughPreviewApplyAndReplay(t *testing.T) {
	t.Run("stored Windows identity", checkProfileAssignmentUsesStoredWindowsIdentityInsteadOfLinuxPackages)
	t.Run("Windows identity after Linux pin", checkWindowsIdentityCannotReuseOrExtendALinuxPinnedAssignment)
	for _, test := range []struct {
		name       string
		os         string
		arch       string
		unenrolled bool
		revision   int64
		code       string
		sentinel   error
		status     int
		cause      string
	}{
		{"never enrolled", "", "", true, 1, store.OperatorCodeMachinePlatformUnknown, store.ErrMachinePlatformUnknown, http.StatusConflict, "operating system or architecture"},
		{"missing OS", "", "amd64", false, 1, store.OperatorCodeMachinePlatformUnknown, store.ErrMachinePlatformUnknown, http.StatusConflict, "operating system or architecture"},
		{"missing architecture", "macOS 15.1", "", false, 1, store.OperatorCodeMachinePlatformUnknown, store.ErrMachinePlatformUnknown, http.StatusConflict, "operating system or architecture"},
		{"malformed architecture", "Linux", " amd64", false, 1, store.OperatorCodeMachinePlatformUnknown, store.ErrMachinePlatformUnknown, http.StatusConflict, "operating system or architecture"},
		{"Mac arm with Linux-only profile", "macOS 15.1", "arm64", false, 1, store.OperatorCodeMachineProfileUnresolvable, store.ErrMachineProfileUnresolvable, http.StatusBadRequest, "cannot be resolved"},
		{"Mac x86 with Linux-only profile", "macOS 15.1", "x86_64", false, 1, store.OperatorCodeMachineProfileUnresolvable, store.ErrMachineProfileUnresolvable, http.StatusBadRequest, "cannot be resolved"},
		{"unsupported architecture", "Linux", "riscv64", false, 1, store.OperatorCodeMachinePlatformUnsupported, store.ErrMachinePlatformUnsupported, http.StatusConflict, "runnable package"},
		{"Windows 11 x86", "Windows 11 Pro", "x86_64", false, 1, store.OperatorCodeMachineProfileUnresolvable, store.ErrMachineProfileUnresolvable, http.StatusBadRequest, "cannot be resolved"},
		{"windows tailscale amd64", "windows", "amd64", false, 1, store.OperatorCodeMachineProfileUnresolvable, store.ErrMachineProfileUnresolvable, http.StatusBadRequest, "cannot be resolved"},
		{"Windows Server arm", "Windows Server 2022", "aarch64", false, 1, store.OperatorCodeMachineProfileUnresolvable, store.ErrMachineProfileUnresolvable, http.StatusBadRequest, "cannot be resolved"},
		{"Microsoft Windows 10", "Microsoft Windows 10", "x86_64", false, 1, store.OperatorCodeMachineProfileUnresolvable, store.ErrMachineProfileUnresolvable, http.StatusBadRequest, "cannot be resolved"},
		{"missing profile revision", "Ubuntu 26.04 LTS", "x86_64", false, 2, store.OperatorCodeMachineProfileNotFound, store.ErrMachineProfileNotFound, http.StatusNotFound, "Profile version"},
		{"profile platform mismatch", "Linux", "aarch64", false, 1, store.OperatorCodeMachineProfileUnresolvable, store.ErrMachineProfileUnresolvable, http.StatusBadRequest, "cannot be resolved"},
	} {
		t.Run(test.name, func(t *testing.T) {
			service, st, _, record := catalogManifestService(t)
			manifest := catalogManifestRequest(record, "rejection-manifest")
			manifest.Manifest.Platforms = []appcatalog.Platform{{OS: "linux", Arch: "amd64"}}
			if _, err := service.PublishCatalogManifest(t.Context(), manifest); err != nil {
				t.Fatal(err)
			}
			profile := machineProfileRequest(manifest.Manifest, "rejection-profile")
			if _, err := service.PublishMachineProfile(t.Context(), profile); err != nil {
				t.Fatal(err)
			}
			machineID, token, err := st.CreateEnrollTokenFor("profile-rejection-target", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if !test.unenrolled {
				if _, _, err := st.RedeemEnrollToken(token, model.EnrollRequest{
					SchemaVersion: model.SchemaVersion, Hostname: "profile-rejection-target",
					UnixUser: "profile-test", OS: test.os, Arch: test.arch, AgentVersion: "test",
				}, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
			}
			machine, err := st.GetMachine(machineID)
			if err != nil || machine.OS != test.os || machine.Arch != test.arch {
				t.Fatalf("stored identity OS=%q arch=%q err=%v", machine.OS, machine.Arch, err)
			}

			assertRejection := func(err error, audited, replayed bool) *store.OperatorRequestError {
				t.Helper()
				var rejection *store.OperatorRequestError
				if !errors.As(err, &rejection) || rejection.Code != test.code ||
					rejection.Audited != audited || rejection.Replayed != replayed || !errors.Is(err, test.sentinel) {
					t.Fatalf("rejection=%+v err=%v; want code=%s audited=%t replayed=%t", rejection, err, test.code, audited, replayed)
				}
				status, code, detail := HTTPError(err)
				if status != test.status || code != test.code || detail != rejection.Detail {
					t.Fatalf("HTTP error=(%d,%q,%q)", status, code, detail)
				}
				if !replayed && (!strings.Contains(detail, test.cause) || detail == code) {
					t.Fatalf("operator message does not identify the cause: %q", detail)
				}
				return rejection
			}
			_, err = service.PreviewMachineProfileAssignment(t.Context(), MachineProfileAssignmentPreviewRequest{
				MachineID: machineID, ProfileID: profile.Profile.ID, ProfileRevision: test.revision,
			})
			preview := assertRejection(err, false, false)
			request := MachineProfileAssignmentRequest{
				MachineID: machineID, ProfileID: profile.Profile.ID, ProfileRevision: test.revision,
				Reason: "inspect assignment rejection", IdempotencyKey: "rejection-assignment", Actor: verifiedDeploymentActor(),
			}
			_, err = service.AssignMachineProfile(t.Context(), request)
			applied := assertRejection(err, true, false)
			if preview.Detail != applied.Detail {
				t.Fatalf("preview=%q apply=%q", preview.Detail, applied.Detail)
			}
			var outcome, code, detail, auditDetail string
			if err := st.DB().QueryRow(`SELECT outcome,error_code,error_detail FROM operator_idempotency
				WHERE idempotency_key=?`, request.IdempotencyKey).Scan(&outcome, &code, &detail); err != nil {
				t.Fatal(err)
			}
			if err := st.DB().QueryRow(`SELECT detail FROM audit_log WHERE idempotency_key=?`, request.IdempotencyKey).Scan(&auditDetail); err != nil {
				t.Fatal(err)
			}
			if outcome != "rejected" || code != test.code || auditDetail != detail ||
				!strings.HasSuffix(detail, "; "+applied.Detail) || !strings.Contains(detail, "code="+test.code) {
				t.Fatalf("receipt=(%q,%q,%q) audit=%q", outcome, code, detail, auditDetail)
			}
			_, err = service.AssignMachineProfile(t.Context(), request)
			replayed := assertRejection(err, true, true)
			if !strings.Contains(replayed.Detail, test.code) || !strings.Contains(replayed.Detail, "original") {
				t.Fatalf("replay must describe the historical decision: %q", replayed.Detail)
			}
			for _, table := range []string{"machine_profile_assignments", "machine_profile_assignment_packages", "desired_state", "jobs"} {
				if count := countOperatorRows(t, st, table); count != 0 {
					t.Errorf("rejected assignment wrote %d rows to %s", count, table)
				}
			}
		})
	}
}

func TestProfileAssignmentUsesStoredMacIdentityInsteadOfCallingItUnknown(t *testing.T) {
	service, st, _, record := catalogManifestService(t)
	manifest := catalogManifestRequest(record, "observed-mac-identity-manifest")
	manifest.Manifest.Platforms = []appcatalog.Platform{{OS: "linux", Arch: "amd64"}}
	if _, err := service.PublishCatalogManifest(t.Context(), manifest); err != nil {
		t.Fatal(err)
	}
	profile := machineProfileRequest(manifest.Manifest, "observed-mac-identity-profile")
	if _, err := service.PublishMachineProfile(t.Context(), profile); err != nil {
		t.Fatal(err)
	}

	machineID, token, err := st.CreateEnrollTokenFor("observed-mac-identity", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, _, err := st.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, Hostname: "observed-mac-identity",
		UnixUser: "profile-test", Arch: "arm64", AgentVersion: "old",
	}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordObservation(machineID, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		Identity: model.Identity{Hostname: "observed-mac-identity", OS: "macOS 15.7", Arch: "arm64"},
	}, now); err != nil {
		t.Fatal(err)
	}

	_, err = service.PreviewMachineProfileAssignment(t.Context(), MachineProfileAssignmentPreviewRequest{
		MachineID: machineID, ProfileID: profile.Profile.ID, ProfileRevision: profile.Profile.Revision,
	})
	var rejection *store.OperatorRequestError
	if !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeMachineProfileUnresolvable ||
		!errors.Is(err, store.ErrMachineProfileUnresolvable) {
		t.Fatalf("stored mac identity rejection=%+v err=%v; want %s, not a false request for another agent report",
			rejection, err, store.OperatorCodeMachineProfileUnresolvable)
	}
	if strings.Contains(rejection.Detail, "Check what the agent reports") {
		t.Fatalf("Hub 已保存 macOS identity evidence，卻仍建議等待 agent 回報：%q", rejection.Detail)
	}
}

func checkProfileAssignmentUsesStoredWindowsIdentityInsteadOfLinuxPackages(t *testing.T) {
	service, st, _, record := catalogManifestService(t)
	manifest := catalogManifestRequest(record, "observed-windows-identity-manifest")
	manifest.Manifest.Platforms = []appcatalog.Platform{{OS: "linux", Arch: "amd64"}}
	if _, err := service.PublishCatalogManifest(t.Context(), manifest); err != nil {
		t.Fatal(err)
	}
	profile := machineProfileRequest(manifest.Manifest, "observed-windows-identity-profile")
	if _, err := service.PublishMachineProfile(t.Context(), profile); err != nil {
		t.Fatal(err)
	}

	machineID, token, err := st.CreateEnrollTokenFor("observed-windows-identity", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, _, err := st.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, Hostname: "observed-windows-identity",
		UnixUser: "profile-test", Arch: "amd64", AgentVersion: "old",
	}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordObservation(machineID, model.ObservationBatch{
		SchemaVersion: model.SchemaVersion, MeasuredAt: now,
		Identity: model.Identity{Hostname: "observed-windows-identity", OS: "Windows 11 Pro", Arch: "amd64"},
	}, now); err != nil {
		t.Fatal(err)
	}

	_, err = service.PreviewMachineProfileAssignment(t.Context(), MachineProfileAssignmentPreviewRequest{
		MachineID: machineID, ProfileID: profile.Profile.ID, ProfileRevision: profile.Profile.Revision,
	})
	var rejection *store.OperatorRequestError
	if !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeMachineProfileUnresolvable ||
		!errors.Is(err, store.ErrMachineProfileUnresolvable) {
		t.Fatalf("stored windows identity rejection=%+v err=%v; want %s, not a linux package pin",
			rejection, err, store.OperatorCodeMachineProfileUnresolvable)
	}
	if strings.Contains(rejection.Detail, "Check what the agent reports") {
		t.Fatalf("Hub 已保存 Windows identity evidence，卻仍建議等待 agent 回報：%q", rejection.Detail)
	}
	for _, table := range []string{"machine_profile_assignments", "machine_profile_assignment_packages", "desired_state", "jobs"} {
		if count := countOperatorRows(t, st, table); count != 0 {
			t.Errorf("Windows identity wrote %d rows to %s", count, table)
		}
	}
}

// A Mac whose latest check-in does not say openclaw_launchd_v1 has an Agent
// that cannot install OpenClaw, so a profile with OpenClaw is refused with
// its own code through preview and apply and writes no job. Once the Mac's
// latest check-in says it, the same preview passes.
func TestMacOpenClawAssignmentWaitsForTheLaunchdAgent(t *testing.T) {
	service, st, _, record := catalogManifestService(t)
	manifest := catalogManifestRequest(record, "mac-openclaw-manifest")
	manifest.Manifest.Platforms = []appcatalog.Platform{{OS: "linux", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"}}
	if _, err := service.PublishCatalogManifest(t.Context(), manifest); err != nil {
		t.Fatal(err)
	}
	profile := machineProfileRequest(manifest.Manifest, "mac-openclaw-profile")
	if _, err := service.PublishMachineProfile(t.Context(), profile); err != nil {
		t.Fatal(err)
	}
	machineID, token, err := st.CreateEnrollTokenFor("mac-openclaw", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, _, err := st.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, Hostname: "mac-openclaw",
		UnixUser: "profile-test", OS: "macOS 15.2", Arch: "arm64", AgentVersion: "test",
	}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	checkin := func(sent time.Time, launchd bool) {
		t.Helper()
		if err := st.RecordCheckin(machineID, model.Checkin{
			SchemaVersion: model.SchemaVersion, SentAt: sent, AgentVersion: "test",
			AgentStartedAt: now.Add(-time.Hour), JobsEnabled: enabledCheckin(), OpenClawLaunchdV1: launchd,
		}, sent); err != nil {
			t.Fatal(err)
		}
	}
	checkin(now.Add(-30*time.Second), false)
	preview := MachineProfileAssignmentPreviewRequest{
		MachineID: machineID, ProfileID: profile.Profile.ID, ProfileRevision: profile.Profile.Revision,
	}
	_, err = service.PreviewMachineProfileAssignment(t.Context(), preview)
	var rejection *store.OperatorRequestError
	if !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeOpenClawLaunchdUnconfirmed ||
		!errors.Is(err, store.ErrOpenClawLaunchdUnconfirmed) {
		t.Fatalf("older Mac Agent preview rejection=%+v err=%v", rejection, err)
	}
	if status, code, detail := HTTPError(err); status != http.StatusConflict || code != store.OperatorCodeOpenClawLaunchdUnconfirmed ||
		!strings.Contains(detail, "Update the Agent") {
		t.Fatalf("HTTP error=(%d,%q,%q)", status, code, detail)
	}
	_, err = service.AssignMachineProfile(t.Context(), MachineProfileAssignmentRequest{
		MachineID: machineID, ProfileID: profile.Profile.ID, ProfileRevision: profile.Profile.Revision,
		Reason: "install OpenClaw on a Mac", IdempotencyKey: "mac-openclaw-assignment", Actor: verifiedDeploymentActor(),
	})
	if !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeOpenClawLaunchdUnconfirmed || !rejection.Audited {
		t.Fatalf("older Mac Agent apply rejection=%+v err=%v", rejection, err)
	}
	for _, table := range []string{"machine_profile_assignments", "desired_state", "jobs"} {
		if count := countOperatorRows(t, st, table); count != 0 {
			t.Errorf("refused Mac assignment wrote %d rows to %s", count, table)
		}
	}

	checkin(now.Add(-10*time.Second), true)
	if _, err := service.PreviewMachineProfileAssignment(t.Context(), preview); err != nil {
		t.Fatalf("Mac Agent with openclaw_launchd_v1: preview err=%v", err)
	}
}

// A Windows device runs OpenClaw in the task the Agent installer registers.
// Until its latest check-in says openclaw_scheduled_task_v1 and its latest
// OpenClaw measurement found that task with the installer's action, a profile
// with OpenClaw is refused with its own code, through preview and apply, and
// writes no job. Once both hold, the same preview passes.
func TestWindowsOpenClawAssignmentWaitsForTheGatewayTask(t *testing.T) {
	service, st, _, record := catalogManifestService(t)
	manifest := catalogManifestRequest(record, "windows-openclaw-manifest")
	manifest.Manifest.Platforms = []appcatalog.Platform{{OS: "linux", Arch: "amd64"}, {OS: "windows", Arch: "amd64"}}
	if _, err := service.PublishCatalogManifest(t.Context(), manifest); err != nil {
		t.Fatal(err)
	}
	profile := machineProfileRequest(manifest.Manifest, "windows-openclaw-profile")
	if _, err := service.PublishMachineProfile(t.Context(), profile); err != nil {
		t.Fatal(err)
	}
	machineID, token, err := st.CreateEnrollTokenFor("windows-openclaw", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, _, err := st.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, Hostname: "windows-openclaw",
		UnixUser: "profile-test", OS: "Windows 11 Pro", Arch: "amd64", AgentVersion: "test",
	}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	at := now.Add(-50 * time.Second)
	checkin := func(capable bool) {
		t.Helper()
		at = at.Add(time.Second)
		if err := st.RecordCheckin(machineID, model.Checkin{
			SchemaVersion: model.SchemaVersion, SentAt: at, AgentVersion: "test",
			AgentStartedAt: now.Add(-time.Hour), JobsEnabled: enabledCheckin(), OpenClawScheduledTaskV1: capable,
		}, at); err != nil {
			t.Fatal(err)
		}
	}
	measure := func(found, managed bool) {
		t.Helper()
		at = at.Add(time.Second)
		if err := st.RecordObservation(machineID, model.ObservationBatch{
			SchemaVersion: model.SchemaVersion, MeasuredAt: at,
			Identity: model.Identity{Hostname: "windows-openclaw", OS: "Windows 11 Pro", Arch: "amd64"},
			OpenClaw: model.OpenClaw{Install: &model.OpenClawInstall{Service: model.OpenClawServiceScheduledTask,
				UnitFound: found, UnitManaged: managed}},
		}, at); err != nil {
			t.Fatal(err)
		}
	}
	preview := MachineProfileAssignmentPreviewRequest{
		MachineID: machineID, ProfileID: profile.Profile.ID, ProfileRevision: profile.Profile.Revision,
	}
	refused := func(name string) {
		t.Helper()
		_, err := service.PreviewMachineProfileAssignment(t.Context(), preview)
		var rejection *store.OperatorRequestError
		if !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeOpenClawScheduledTaskUnconfirmed ||
			!errors.Is(err, store.ErrOpenClawScheduledTaskUnconfirmed) {
			t.Fatalf("%s: preview rejection=%+v err=%v", name, rejection, err)
		}
		if status, code, detail := HTTPError(err); status != http.StatusConflict ||
			code != store.OperatorCodeOpenClawScheduledTaskUnconfirmed || !strings.Contains(detail, "install-agent-windows.ps1") {
			t.Fatalf("%s: HTTP error=(%d,%q,%q)", name, status, code, detail)
		}
	}

	checkin(false)
	measure(true, true)
	refused("older Windows Agent with the task")
	_, err = service.AssignMachineProfile(t.Context(), MachineProfileAssignmentRequest{
		MachineID: machineID, ProfileID: profile.Profile.ID, ProfileRevision: profile.Profile.Revision,
		Reason: "install OpenClaw on Windows", IdempotencyKey: "windows-openclaw-assignment", Actor: verifiedDeploymentActor(),
	})
	var rejection *store.OperatorRequestError
	if !errors.As(err, &rejection) || rejection.Code != store.OperatorCodeOpenClawScheduledTaskUnconfirmed || !rejection.Audited {
		t.Fatalf("older Windows Agent apply rejection=%+v err=%v", rejection, err)
	}
	for _, table := range []string{"machine_profile_assignments", "desired_state", "jobs"} {
		if count := countOperatorRows(t, st, table); count != 0 {
			t.Errorf("refused Windows assignment wrote %d rows to %s", count, table)
		}
	}

	checkin(true)
	measure(false, false)
	refused("current Agent, no task registered")
	measure(true, false)
	refused("current Agent, task with another action")
	measure(true, true)
	if _, err := service.PreviewMachineProfileAssignment(t.Context(), preview); err != nil {
		t.Fatalf("Windows Agent with openclaw_scheduled_task_v1 and the installer's task: preview err=%v", err)
	}
}
