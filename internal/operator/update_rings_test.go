package operator

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

func TestUpdateRingsListsBothRingsTheirDeploymentsAndMachinesInNoRing(t *testing.T) {
	svc, st, _, _, created, _ := deploymentActionFixture(t, 2, 1)
	now := time.Now().UTC().Truncate(time.Second)
	observeDeploymentMachine(t, st, "machine-stable", "stable-box", "stable", "24.15.0", "2026.9.5", now)
	if err := st.UpsertMachine(store.Machine{MachineID: "machine-loose", DisplayName: "loose-box", Expected: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMachine(store.Machine{MachineID: "machine-gone", DisplayName: "gone-box", Expected: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.RetireMachine("machine-gone", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE machine_registry SET hostname=?,unix_user=?,tailscale_ip=?,notes=? WHERE machine_id=?`,
		"RAW_PRIVATE_HOST", "RAW_PRIVATE_USER", "100.64.0.9", "RAW_PRIVATE_NOTE", "machine-a"); err != nil {
		t.Fatal(err)
	}

	result, err := svc.UpdateRings(now.Add(2 * time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if result.SchemaVersion != UpdateRingsSchemaVersion || result.Consistency != UpdateReadConsistencyLive || len(result.Rings) != 2 {
		t.Fatalf("envelope = %+v", result)
	}
	canary, stable := result.Rings[0], result.Rings[1]
	if canary.Ring != "canary" || canary.Ordinal != 0 || canary.SoakBusinessDays != nil || canary.Paused || canary.Pause != nil ||
		canary.Revision != 1 || canary.MemberCount != 2 || canary.ReportingCount != 2 {
		t.Fatalf("canary ring = %+v", canary)
	}
	if len(canary.ActiveDeployments) != 1 || canary.ActiveDeployments[0].DeploymentID != created.DeploymentID ||
		canary.LatestDeployment == nil || canary.LatestDeployment.DeploymentID != created.DeploymentID {
		t.Fatalf("canary deployments = active %+v latest %+v", canary.ActiveDeployments, canary.LatestDeployment)
	}
	if stable.Ring != "stable" || stable.Ordinal != 1 || stable.SoakBusinessDays == nil || *stable.SoakBusinessDays != 1 ||
		stable.MemberCount != 1 || stable.ActiveDeployments == nil || len(stable.ActiveDeployments) != 0 || stable.LatestDeployment != nil {
		t.Fatalf("stable ring = %+v", stable)
	}
	if len(result.NoRing) != 1 {
		t.Fatalf("machines in no ring = %+v, want only the active machine with no channel", result.NoRing)
	}
	loose := result.NoRing[0]
	if loose.MachineID != "machine-loose" || loose.State != state.NeverReported || loose.Reporting ||
		loose.EnrolledAt != nil || loose.LastCheckinReceivedAt != nil || loose.OpenClawVersion != nil || loose.OpenClawReportedAt != nil {
		t.Fatalf("machine in no ring = %+v", loose)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"RAW_PRIVATE_HOST", "RAW_PRIVATE_USER", "100.64.0.9", "RAW_PRIVATE_NOTE", "gone-box"} {
		if bytes.Contains(raw, []byte(forbidden)) {
			t.Fatalf("update rings read disclosed %q: %s", forbidden, raw)
		}
	}
}

func TestUpdateRingReadsMembersRecentDeploymentsAndPause(t *testing.T) {
	svc, st, _, _, created, _ := deploymentActionFixture(t, 2, 1)
	now := time.Now().UTC().Truncate(time.Second)
	if err := st.UpsertMachine(store.Machine{MachineID: "machine-loose", DisplayName: "loose-box", Expected: true}); err != nil {
		t.Fatal(err)
	}
	pausedAt := now.Add(-time.Hour)
	if _, err := st.DB().Exec(`UPDATE update_rings SET paused=1,paused_at=?,paused_by=?,pause_reason=?,revision=2 WHERE ring_id='canary'`,
		pausedAt.Format(time.RFC3339), "user:ted@example.com", "waiting on the OpenClaw fix"); err != nil {
		t.Fatal(err)
	}

	result, err := svc.UpdateRing("canary", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if result.Ring.Ring != "canary" || !result.Ring.Paused || result.Ring.Pause == nil || result.Ring.Revision != 2 ||
		!result.Ring.Pause.PausedAt.Equal(pausedAt) || result.Ring.Pause.PausedBy != "user:ted@example.com" ||
		result.Ring.Pause.Reason != "waiting on the OpenClaw fix" {
		t.Fatalf("paused canary ring = %+v pause %+v", result.Ring, result.Ring.Pause)
	}
	if len(result.Members) != 2 || result.Members[0].MachineID != "machine-a" || result.Members[1].MachineID != "machine-b" {
		t.Fatalf("members = %+v", result.Members)
	}
	for _, member := range result.Members {
		if member.OpenClawVersion == nil || *member.OpenClawVersion != deploymentTestVersion || member.OpenClawReportedAt == nil ||
			!member.Reporting || member.LastCheckinReceivedAt == nil || member.State == state.NeverReported {
			t.Fatalf("member = %+v", member)
		}
	}
	if len(result.RecentDeployments) != 1 || result.RecentDeployments[0].DeploymentID != created.DeploymentID || result.NoRingCount != 1 {
		t.Fatalf("recent deployments %+v, no ring %d", result.RecentDeployments, result.NoRingCount)
	}

	empty, err := svc.UpdateRing("stable", now.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if empty.Members == nil || len(empty.Members) != 0 || empty.RecentDeployments == nil || len(empty.RecentDeployments) != 0 {
		t.Fatalf("an empty ring must read as empty lists, got members %#v deployments %#v", empty.Members, empty.RecentDeployments)
	}
	if _, err := svc.UpdateRing("beta", now); !errors.Is(err, ErrUnknownUpdateRing) {
		t.Fatalf("unknown ring error = %v", err)
	}
	if _, err := svc.UpdateRings(time.Time{}); !errors.Is(err, ErrInvalidUpdateRingRead) {
		t.Fatalf("zero evaluation time error = %v", err)
	}
}
