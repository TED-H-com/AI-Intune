package operator

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/settingpolicy"
	"github.com/TED-H-com/AI-Intune/internal/state"
	"github.com/TED-H-com/AI-Intune/internal/store"
)

// slowCheckinMachine enrolls one device, assigns it a 600 s check-in policy and
// records one check-in that reports running it.
func slowCheckinMachine(t *testing.T, st *store.Store, checkin time.Time) string {
	t.Helper()
	machineID, token, err := st.CreateEnrollTokenFor("slow-detail", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: token,
		Hostname: "slow-host", UnixUser: "operator", OS: "linux", Arch: "amd64",
	}, checkin.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	slow := settingpolicy.Settings{SchemaVersion: settingpolicy.SchemaVersion,
		CheckinIntervalSeconds: 600, ObservationIntervalSeconds: 1800}
	expected := int64(0)
	preview, err := store.SettingPolicyPreviewDigest("slow", expected, slow)
	if err != nil {
		t.Fatal(err)
	}
	published, err := st.ApplyOperatorSettingPolicy(store.OperatorSettingPolicyRequest{
		PolicyID: "slow", Settings: slow, ExpectedRevision: &expected, PreviewDigest: preview,
		ConfirmPolicyID: "slow", Reason: "test", PublishedBy: "tester", IdempotencyKey: "publish-slow",
		RequestDigest: "sha256:" + strings.Repeat("a", 64), Audit: store.AuditEntry{SourceAddr: "test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOperatorSettingAssignment(store.OperatorSettingAssignmentRequest{
		Scope: settingpolicy.ScopeMachine, ScopeID: machineID, PolicyID: "slow",
		PolicyRevision: published.Revision,
		PreviewDigest: store.SettingAssignmentPreviewDigest(settingpolicy.ScopeMachine, machineID,
			"slow", published.Revision),
		ConfirmScopeID: machineID, Reason: "test", AssignedBy: "tester", IdempotencyKey: "assign-slow",
		RequestDigest: "sha256:" + strings.Repeat("b", 64), Audit: store.AuditEntry{SourceAddr: "test"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordCheckin(machineID, model.Checkin{
		SchemaVersion: model.SchemaVersion, SentAt: checkin, AgentVersion: "test",
		SettingsDigest: published.Digest,
	}, checkin); err != nil {
		t.Fatal(err)
	}
	return machineID
}

// The device page reads the check-in interval from the monitor. A device on
// a 600 s policy shows 600 s, not the product default.
func TestMachineDetailMonitorShowsTheIntervalTheDeviceIsHeldTo(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	checkin := time.Date(2026, 12, 27, 17, 47, 10, 0, time.UTC)
	machineID := slowCheckinMachine(t, st, checkin)

	result, err := New(st).MachineDetail(machineID, checkin.Add(9*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if result.Monitor.CheckinIntervalSeconds != 600 {
		t.Fatalf("monitor check-in interval = %d s, want 600", result.Monitor.CheckinIntervalSeconds)
	}
	if result.Item.State == nil || *result.Item.State == state.Unreachable {
		t.Fatalf("9 min after a check-in on a 600 s policy: state %v", result.Item.State)
	}
}
