package store

import (
	"context"
	"testing"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

// TestFleetReadinessWriteTakesTheSafeWritePattern: a profile never saved
// reads as revision 1, the first save writes revision 2, a key replays its
// first answer, a stale or missing revision is refused, and an invalid
// profile is refused with its own code.
func TestFleetReadinessWriteTakesTheSafeWritePattern(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	setting, err := s.FleetReadinessSetting()
	if err != nil || setting.Revision != 1 || !setting.Profile.AutoRemediateUserUnits {
		t.Fatalf("unsaved profile: %+v %v", setting, err)
	}
	write := func(key string, p model.FleetReadinessProfile, revision int64) (RevisionedWriteResult, error) {
		return s.WriteFleetReadinessProfile(ctx, FleetReadinessWrite{Profile: p, ExpectedRevision: revision, IdempotencyKey: key, Audit: AuditEntry{At: time.Now().UTC()}})
	}
	direct := model.FleetReadinessProfile{Path: "direct"}
	if _, err := write("fleet-a", direct, 0); operatorCode(err) != OperatorCodePreconditionRequired {
		t.Fatalf("no revision: %v", err)
	}
	first, err := write("fleet-b", direct, 1)
	if err != nil || first.Revision != 2 || first.Replayed {
		t.Fatalf("first save: %+v %v", first, err)
	}
	again, err := write("fleet-b", direct, 1)
	if err != nil || again.Revision != 2 || !again.Replayed {
		t.Fatalf("replay: %+v %v", again, err)
	}
	if _, err := write("fleet-c", model.FleetReadinessProfile{Path: "tailscale"}, 1); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("stale revision: %v", err)
	}
	bad := model.FleetReadinessProfile{ExpectedUserUnits: []string{"not a unit"}}
	if _, err := write("fleet-d", bad, 2); operatorCode(err) != OperatorCodeReadinessInvalid {
		t.Fatalf("invalid profile: %v", err)
	}
	setting, err = s.FleetReadinessSetting()
	if err != nil || setting.Revision != 2 || setting.Profile.Path != "direct" {
		t.Fatalf("after writes: %+v %v", setting, err)
	}
	// The older Save path keeps the revision moving, so a form drawn before
	// it is refused.
	if err := s.SaveFleetReadinessProfile(model.FleetReadinessProfile{Path: "tailscale"}); err != nil {
		t.Fatal(err)
	}
	if _, err := write("fleet-e", direct, 2); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("revision after Save: %v", err)
	}
	ok, failed := auditRows(t, s, AuditFleetReadinessProfile)
	if ok != 2 || failed != 4 {
		t.Fatalf("audit rows ok=%d failed=%d, want 2 and 4", ok, failed)
	}
}

func TestHostReadinessWriteTakesTheSafeWritePattern(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	m := mustEnroll(t, s, "readiness-safe-write", now)
	write := func(key, machine string, c model.ReadinessConfig, revision int64) (RevisionedWriteResult, error) {
		return s.WriteHostReadinessConfig(ctx, HostReadinessWrite{MachineID: machine, Config: c, ExpectedRevision: revision, IdempotencyKey: key, Audit: AuditEntry{At: now}})
	}
	checklist, err := s.HostChecklist(m, now)
	if err != nil || checklist.ConfigRevision != 1 {
		t.Fatalf("unsaved targets: %+v %v", checklist.ConfigRevision, err)
	}
	first, err := write("host-a", m, model.ReadinessConfig{Path: "direct"}, 1)
	if err != nil || first.Revision != 2 || first.Subject != m {
		t.Fatalf("first save: %+v %v", first, err)
	}
	if again, err := write("host-a", m, model.ReadinessConfig{Path: "direct"}, 1); err != nil || !again.Replayed {
		t.Fatalf("replay: %+v %v", again, err)
	}
	if _, err := write("host-b", m, model.ReadinessConfig{Path: "tailscale"}, 1); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("stale revision: %v", err)
	}
	if _, err := write("host-c", m, model.ReadinessConfig{SudoersPath: "/tmp/x"}, 2); operatorCode(err) != OperatorCodeReadinessInvalid {
		t.Fatalf("invalid targets: %v", err)
	}
	if _, err := write("host-d", "no-such-machine", model.ReadinessConfig{Path: "direct"}, 1); operatorCode(err) != OperatorCodeMachineNotFound {
		t.Fatalf("unknown machine: %v", err)
	}
	checklist, err = s.HostChecklist(m, now)
	if err != nil || checklist.ConfigRevision != 2 || checklist.Config.Path != "direct" {
		t.Fatalf("after writes: %+v %+v %v", checklist.ConfigRevision, checklist.Config, err)
	}
	var machine string
	if err := s.DB().QueryRow(`SELECT machine_id FROM audit_log WHERE action=? AND outcome='ok' LIMIT 1`, string(AuditHostReadinessConfig)).Scan(&machine); err != nil || machine != m {
		t.Fatalf("audit machine %q %v", machine, err)
	}
}

func TestHostProfileWriteTakesTheSafeWritePattern(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	yes := true
	write := func(key string, p model.HostProfile, revision int64) (RevisionedWriteResult, error) {
		return s.WriteHostProfile(ctx, HostProfileWrite{Profile: p, ExpectedRevision: revision, IdempotencyKey: key, Audit: AuditEntry{At: now}})
	}
	fleet, err := s.FleetHostProfile(now)
	if err != nil || fleet.Revision != 1 {
		t.Fatalf("unsaved profile: %+v %v", fleet.Revision, err)
	}
	first, err := write("profile-a", model.HostProfile{LidIgnore: &yes}, 1)
	if err != nil || first.Revision != 2 {
		t.Fatalf("first save: %+v %v", first, err)
	}
	if again, err := write("profile-a", model.HostProfile{LidIgnore: &yes}, 1); err != nil || !again.Replayed {
		t.Fatalf("replay: %+v %v", again, err)
	}
	if _, err := write("profile-b", model.HostProfile{}, 1); operatorCode(err) != OperatorCodeRevisionConflict {
		t.Fatalf("stale revision: %v", err)
	}
	fleet, err = s.FleetHostProfile(now)
	if err != nil || fleet.Revision != 2 || fleet.Profile.LidIgnore == nil || !*fleet.Profile.LidIgnore {
		t.Fatalf("after writes: %+v %v", fleet, err)
	}
	if ok, failed := auditRows(t, s, AuditFleetHostProfile); ok != 2 || failed != 1 {
		t.Fatalf("audit rows ok=%d failed=%d, want 2 and 1", ok, failed)
	}
}
