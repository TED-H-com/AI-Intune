package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/TED-H-com/AI-Intune/internal/model"
)

func checkFixedActionHistory(q fixedActionQueryer, a *fixedDeviceAction, machineID string) error {
	invalid := errors.New("store: " + a.noun + " target projection is invalid")
	rows, err := q.Query(`SELECT received_at FROM machine_checkins WHERE machine_id=?`, machineID)
	if err != nil {
		return fmt.Errorf("store: inspect operator %s check-in times: %w", a.noun, err)
	}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return fmt.Errorf("store: inspect operator %s check-in time: %w", a.noun, err)
		}
		if _, canonical := parseCanonicalOperatorDeviceSyncStoredTime(raw); !canonical {
			rows.Close()
			return invalid
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("store: inspect operator %s check-in times: %w", a.noun, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("store: close operator %s check-in times: %w", a.noun, err)
	}
	return nil
}

// OperatorFixedActionImpacts keeps independent target errors separate so a
// damaged resource revision cannot hide the other action on the device page.
type OperatorFixedActionImpacts struct {
	Sync                    OperatorDeviceSyncImpact
	Diagnostics             OperatorCollectDiagnosticsImpact
	SyncErr, DiagnosticsErr error
}

// ReadOperatorFixedActions validates receipt times once in the same snapshot
// as both action targets. The form previews use the same target and decision.
func (s *Store) ReadOperatorFixedActions(ctx context.Context, machineID string, sync, diagnostics bool) (OperatorFixedActionImpacts, error) {
	var result OperatorFixedActionImpacts
	tx, err := s.rdb.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	first := deviceSyncAction
	if !sync {
		first = collectDiagnosticsAction
	}
	if err := checkFixedActionHistory(tx, first, machineID); err != nil {
		return result, err
	}
	now := s.now().UTC().Truncate(time.Second)
	if sync {
		target, err := loadFixedActionTarget(tx, deviceSyncAction, machineID)
		result.SyncErr = err
		if err == nil {
			result.Sync = operatorDeviceSyncPublicImpact(deviceSyncAction.preview(target, model.DeviceSyncDefaultTimeoutSeconds, now).Impact)
		}
	}
	if diagnostics {
		target, err := loadFixedActionTarget(tx, collectDiagnosticsAction, machineID)
		result.DiagnosticsErr = err
		if err == nil {
			result.Diagnostics = operatorCollectDiagnosticsPublicImpact(collectDiagnosticsAction.preview(target, model.CollectDiagnosticsDefaultTimeoutSeconds, now).Impact)
		}
	}
	return result, tx.Commit()
}
