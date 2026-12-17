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
// catalog's allowed_os list. A Mac's OpenClaw job waits for an Agent that
// says it can run it.
func jobDispatchAllowedTx(tx dbTx, jobID, machineID string) (bool, error) {
	var osName, raw string
	err := tx.QueryRow(`SELECT COALESCE(m.os,''),d.spec FROM jobs j
 JOIN machine_registry m ON m.machine_id=j.machine_id
 JOIN desired_state d ON d.desired_id=j.desired_id
 WHERE j.job_id=? AND j.machine_id=?`, jobID, machineID).Scan(&osName, &raw)
	if err != nil {
		return false, err
	}
	switch scriptcatalog.OSFamily(osName) {
	case "windows":
		return windowsJobAllowed(raw), nil
	case "darwin":
		if !openClawJobSpec(raw) {
			return true, nil
		}
		return openClawLaunchdReadyTx(tx, machineID)
	}
	return true, nil
}

func openClawJobSpec(raw string) bool {
	var spec struct {
		Kind string `json:"kind"`
	}
	return json.Unmarshal([]byte(raw), &spec) == nil && spec.Kind == agentadapter.ExecutorKindOpenClaw
}

// openClawLaunchdReadyTx says whether the machine's latest check-in reports
// model.OpenClawLaunchdCapability. A Mac Agent without it has no OpenClaw
// executor and could only refuse the job, so the Hub keeps the job, plans
// the Mac as one whose Node it does not know, and refuses to assign it a
// profile with OpenClaw.
func openClawLaunchdReadyTx(q interface {
	QueryRow(string, ...any) *sql.Row
}, machineID string) (bool, error) {
	var supported sql.NullInt64
	err := q.QueryRow(`SELECT cap.supported FROM machine_checkins c
  LEFT JOIN machine_job_capabilities cap
    ON cap.machine_id=c.machine_id AND cap.sent_at=c.sent_at AND cap.capability=?
 WHERE c.machine_id=? ORDER BY c.received_at DESC, c.rowid DESC LIMIT 1`,
		model.OpenClawLaunchdCapability, machineID).Scan(&supported)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return supported.Valid && supported.Int64 == 1, nil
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
	case "noop", model.DeviceSyncJobKind, model.CollectDiagnosticsJobKind:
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

// OpenClawLaunchdReady says whether the machine's latest check-in reports
// openclaw_launchd_v1.
func (s *Store) OpenClawLaunchdReady(machineID string) (bool, error) {
	ok, err := openClawLaunchdReadyTx(s.rdb, machineID)
	if err != nil {
		return false, fmt.Errorf("store: read OpenClaw LaunchAgent capability: %w", err)
	}
	return ok, nil
}

// openClawLaunchdMacs reads openclaw_launchd_v1 from the latest check-in of
// each Mac among members; other systems need no capability for OpenClaw.
func (s *Store) openClawLaunchdMacs(members []Machine) (map[string]bool, error) {
	out := map[string]bool{}
	for _, m := range members {
		if scriptcatalog.OSFamily(m.OS) != "darwin" {
			continue
		}
		ok, err := openClawLaunchdReadyTx(s.rdb, m.MachineID)
		if err != nil {
			return nil, fmt.Errorf("store: read OpenClaw LaunchAgent capability: %w", err)
		}
		out[m.MachineID] = ok
	}
	return out, nil
}
