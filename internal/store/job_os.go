package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/TED-H-com/AI-Intune/internal/agentadapter"
	"github.com/TED-H-com/AI-Intune/internal/model"
	"github.com/TED-H-com/AI-Intune/internal/scriptcatalog"
)

// Recheck at both dispatch and claim: persisted jobs can predate an OS change.
// Windows is fail-closed; new executors must advertise Windows support in the
// shared adapter registry (RemovalOS for a package removal), or in the script
// catalog's allowed_os list. An OpenClaw job on a Mac or a Windows device
// waits until its Agent can run it (openClawReadyTx).
func jobDispatchAllowedTx(tx dbTx, jobID, machineID string) (bool, error) {
	var osName, raw string
	err := tx.QueryRow(`SELECT COALESCE(m.os,''),d.spec FROM jobs j
 JOIN machine_registry m ON m.machine_id=j.machine_id
 JOIN desired_state d ON d.desired_id=j.desired_id
 WHERE j.job_id=? AND j.machine_id=?`, jobID, machineID).Scan(&osName, &raw)
	if err != nil {
		return false, err
	}
	family := scriptcatalog.OSFamily(osName)
	if openClawJobSpec(raw) && (family == "darwin" || family == "windows") {
		return openClawReadyTx(tx, machineID, family)
	}
	if family == "windows" {
		return windowsJobAllowed(raw), nil
	}
	return true, nil
}

func openClawJobSpec(raw string) bool {
	var spec struct {
		Kind string `json:"kind"`
	}
	return json.Unmarshal([]byte(raw), &spec) == nil && spec.Kind == agentadapter.ExecutorKindOpenClaw
}

type rowQueryer interface {
	QueryRow(string, ...any) *sql.Row
}

// openClawReadyTx says whether the Agent on a machine of this system family
// can run the OpenClaw job now. A Mac's latest check-in must report
// model.OpenClawLaunchdCapability. A Windows device's latest check-in must
// report model.OpenClawScheduledTaskCapability, and its latest OpenClaw
// measurement must have found the task the Agent installer registers; an
// Agent installed by an older installer has no such task to run OpenClaw in.
// An Agent that cannot run the job could only refuse it, so the Hub keeps
// the job, plans the machine as one whose Node it does not know, and refuses
// to assign it a profile with OpenClaw. Every other system needs nothing.
func openClawReadyTx(q rowQueryer, machineID, family string) (bool, error) {
	switch family {
	case "darwin":
		return openClawCapabilityTx(q, machineID, model.OpenClawLaunchdCapability)
	case "windows":
		ok, err := openClawCapabilityTx(q, machineID, model.OpenClawScheduledTaskCapability)
		if err != nil || !ok {
			return false, err
		}
		return openClawGatewayTaskMeasuredTx(q, machineID)
	}
	return true, nil
}

// openClawCapabilityTx says whether the machine's latest check-in reports
// capability.
func openClawCapabilityTx(q rowQueryer, machineID, capability string) (bool, error) {
	var supported sql.NullInt64
	err := q.QueryRow(`SELECT cap.supported FROM machine_checkins c
  LEFT JOIN machine_job_capabilities cap
    ON cap.machine_id=c.machine_id AND cap.sent_at=c.sent_at AND cap.capability=?
 WHERE c.machine_id=? ORDER BY c.received_at DESC, c.rowid DESC LIMIT 1`,
		capability, machineID).Scan(&supported)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return supported.Valid && supported.Int64 == 1, nil
}

// openClawGatewayTaskMeasuredTx says whether the machine's latest OpenClaw
// measurement found \clawctl\openclaw-gateway with the one action the
// Agent installer registers.
func openClawGatewayTaskMeasuredTx(q rowQueryer, machineID string) (bool, error) {
	var payload string
	err := q.QueryRow(`SELECT payload FROM observed_latest WHERE machine_id=? AND kind=? AND subject=?`,
		machineID, KindOpenClaw, KindOpenClaw).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var oc model.OpenClaw
	if json.Unmarshal([]byte(payload), &oc) != nil || oc.Install == nil {
		return false, nil
	}
	return oc.Install.Service == model.OpenClawServiceScheduledTask && oc.Install.UnitFound && oc.Install.UnitManaged, nil
}

func windowsJobAllowed(raw string) bool {
	var spec struct {
		Kind      string `json:"kind"`
		TargetOS  string `json:"target_os"`
		PackageID string `json:"package_id"`
	}
	if json.Unmarshal([]byte(raw), &spec) != nil {
		return false
	}
	switch spec.Kind {
	case "noop", model.DeviceSyncJobKind, model.CollectDiagnosticsJobKind, model.AIFileRestoreJobKind:
		return true
	case model.PackageRemovalJobKind:
		// A removal names its package; the adapter registry says on which
		// systems the Agent can remove it.
		return spec.TargetOS == "windows" && agentadapter.RemovalSupported(spec.PackageID, "windows")
	case scriptcatalog.Kind:
		script, err := scriptcatalog.Decode([]byte(raw))
		if err != nil {
			return false
		}
		entry, ok := scriptcatalog.Lookup(script.ScriptID)
		return ok && entry.AllowsOS("windows")
	default:
		return spec.TargetOS == "windows" && agentadapter.ExecutorAvailableOnGOOS(spec.Kind, "windows")
	}
}

// OpenClawReady says whether the Agent on a machine of the given system
// family can run the OpenClaw job now (openClawReadyTx).
func (s *Store) OpenClawReady(machineID, family string) (bool, error) {
	ok, err := openClawReadyTx(s.rdb, machineID, family)
	if err != nil {
		return false, fmt.Errorf("store: read whether the Agent can run OpenClaw: %w", err)
	}
	return ok, nil
}

// openClawReadyMachines says, for each Mac and Windows device among members,
// whether its Agent can run the OpenClaw job now; other systems need nothing.
func (s *Store) openClawReadyMachines(members []Machine) (map[string]bool, error) {
	out := map[string]bool{}
	for _, m := range members {
		family := scriptcatalog.OSFamily(m.OS)
		if family != "darwin" && family != "windows" {
			continue
		}
		ok, err := s.OpenClawReady(m.MachineID, family)
		if err != nil {
			return nil, err
		}
		out[m.MachineID] = ok
	}
	return out, nil
}
