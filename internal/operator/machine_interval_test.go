package operator

import (
	"bytes"
	"encoding/json"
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

// The monitor carries the moment the device becomes unreachable without
// another check-in, from the same deadline as the verdict, and carries none
// for a device that never checked in.
func TestMachineDetailMonitorCarriesTheUnreachableTime(t *testing.T) {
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
	want := checkin.Add(11*time.Minute + 30*time.Second)
	if got := result.Monitor.UnreachableAt; got == nil || !got.Equal(want) {
		t.Fatalf("monitor unreachable_at = %v, want %s", got, want.Format(time.RFC3339))
	}
	raw, err := json.Marshal(result.Monitor)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`"unreachable_at":"2026-12-27T17:58:40Z"`)) {
		t.Fatalf("monitor JSON = %s", raw)
	}

	// After the Hub was down, the deadline restarts from when it listened again.
	if err := st.RecordHubStart(checkin.Add(20*time.Minute), checkin.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	result, err = New(st).MachineDetail(machineID, checkin.Add(21*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want = checkin.Add(20*time.Minute + 11*time.Minute + 30*time.Second)
	if got := result.Monitor.UnreachableAt; got == nil || !got.Equal(want) {
		t.Fatalf("monitor unreachable_at after a Hub stop = %v, want %s", got, want.Format(time.RFC3339))
	}
	if result.Item.State == nil || *result.Item.State == state.Unreachable {
		t.Fatalf("a minute after the Hub returned: state %v", result.Item.State)
	}

	quietID, token, err := st.CreateEnrollTokenFor("never-checked-in", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RedeemEnrollToken(token, model.EnrollRequest{
		SchemaVersion: model.SchemaVersion, EnrollToken: token,
		Hostname: "quiet-host", UnixUser: "operator", OS: "linux", Arch: "amd64",
	}, checkin); err != nil {
		t.Fatal(err)
	}
	quiet, err := New(st).MachineDetail(quietID, checkin.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if quiet.Monitor.UnreachableAt != nil {
		t.Fatalf("never checked in: unreachable_at = %s", quiet.Monitor.UnreachableAt.Format(time.RFC3339))
	}
	if raw, err := json.Marshal(quiet.Monitor); err != nil || bytes.Contains(raw, []byte("unreachable_at")) {
		t.Fatalf("never checked in: monitor JSON = %s, %v", raw, err)
	}
}
