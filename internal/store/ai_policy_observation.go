package store

import (
	"encoding/json"

	"github.com/TED-H-com/AI-Intune/internal/aipolicy"
	"github.com/TED-H-com/AI-Intune/internal/model"
)

type aiPolicyObservation struct {
	applyJSON, applyKey, checkJSON string
	usageReceiver                  string
}

func prepareAIPolicyObservation(apply *model.AIPolicyApply, check *model.AIFileCheck, receiver string) (aiPolicyObservation, error) {
	var obs aiPolicyObservation
	if model.ValidUsageReceiver(receiver) {
		obs.usageReceiver = receiver
	}
	if apply != nil && apply.Valid() {
		report := *apply
		raw, err := json.Marshal(report)
		if err != nil {
			return obs, err
		}
		obs.applyJSON = string(raw)
		// A later check of the same helper state keeps its original since time.
		if report.Status != nil {
			status := *report.Status
			status.CheckedAt = ""
			report.Status = &status
			raw, err = json.Marshal(report)
			if err != nil {
				return obs, err
			}
		}
		obs.applyKey = aipolicy.Digest(raw)
	}
	if check != nil && check.Valid() {
		raw, err := json.Marshal(*check)
		if err != nil {
			return obs, err
		}
		obs.checkJSON = string(raw)
	}
	return obs, nil
}

func (obs aiPolicyObservation) record(tx dbTx, machineID, now string) error {
	if obs.applyJSON != "" {
		_, err := tx.Exec(`INSERT INTO ai_policy_machine_state(machine_id,apply_json,apply_key,apply_received_at,apply_since)
 VALUES(?,?,?,?,?)
 ON CONFLICT(machine_id) DO UPDATE SET
 apply_since=CASE WHEN ai_policy_machine_state.apply_key=excluded.apply_key THEN ai_policy_machine_state.apply_since ELSE excluded.apply_since END,
 apply_json=excluded.apply_json, apply_key=excluded.apply_key, apply_received_at=excluded.apply_received_at`,
			machineID, obs.applyJSON, obs.applyKey, now, now)
		if err != nil {
			return err
		}
	}
	if obs.checkJSON != "" {
		_, err := tx.Exec(`INSERT INTO ai_policy_machine_state(machine_id,check_json,check_received_at,check_since)
 VALUES(?,?,?,?)
 ON CONFLICT(machine_id) DO UPDATE SET
 check_since=CASE WHEN ai_policy_machine_state.check_json=excluded.check_json THEN ai_policy_machine_state.check_since ELSE excluded.check_since END,
 check_json=excluded.check_json, check_received_at=excluded.check_received_at`,
			machineID, obs.checkJSON, now, now)
		if err != nil {
			return err
		}
	}
	if obs.usageReceiver != "" {
		_, err := tx.Exec(`INSERT INTO ai_policy_machine_state(machine_id,usage_receiver,usage_receiver_at)
 VALUES(?,?,?)
 ON CONFLICT(machine_id) DO UPDATE SET
 usage_receiver=excluded.usage_receiver, usage_receiver_at=excluded.usage_receiver_at`,
			machineID, obs.usageReceiver, now)
		return err
	}
	return nil
}
