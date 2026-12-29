package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

const (
	usageReservationCooldown  = 6 * time.Hour
	usageMachineHourlyLimit   = 20
	usageGlobalHourlyLimit    = 200
	UsageReservationRetention = 48 * time.Hour
	usageDeliveryLimit        = 100
	usageRecoveryWindow       = 24 * time.Hour
)

type UsageAlertDelivery struct {
	MachineID, DisplayName, EpisodeID, Light, Subject, Lane string
	Value, Threshold                                        int64
	Runs, Failures                                          int
}

// Use the same eligibility predicate for the queue and the last check
// immediately before reserving a delivery.
const usageDueSQL = ` FROM ai_usage_alert_episodes e JOIN machine_registry m ON m.machine_id=e.machine_id
 WHERE m.retired_at IS NULL AND (
 (e.closed_at IS NULL AND e.raise_delivered_at IS NULL) OR
 (e.closed_reason='recovered' AND e.light<>'budget' AND e.raise_delivered_at IS NOT NULL
 AND e.recovery_delivered_at IS NULL AND e.closed_at BETWEEN ? AND ?))`

func (s *Store) DueUsageAlerts(now time.Time) ([]UsageAlertDelivery, error) {
	rows, err := s.rdb.Query(`SELECT e.machine_id,m.display_name,e.episode_id,e.light,e.subject,
 CASE WHEN e.closed_at IS NULL THEN 'raise' ELSE 'recovery' END,e.value,e.threshold,e.runs,e.failures`+
		usageDueSQL+` ORDER BY coalesce(e.closed_at,e.opened_at),e.episode_id LIMIT ?`,
		fmtTime(now.Add(-usageRecoveryWindow)), fmtTime(now), usageDeliveryLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []UsageAlertDelivery
	for rows.Next() {
		var d UsageAlertDelivery
		if err := rows.Scan(&d.MachineID, &d.DisplayName, &d.EpisodeID, &d.Light, &d.Subject, &d.Lane, &d.Value, &d.Threshold, &d.Runs, &d.Failures); err != nil {
			return nil, err
		}
		items = append(items, d)
	}
	return items, rows.Err()
}

func (s *Store) UsageAlertDeliveryEligible(d UsageAlertDelivery, now time.Time) (bool, error) {
	var eligible bool
	err := s.rdb.QueryRow(`SELECT EXISTS(SELECT 1`+usageDueSQL+` AND e.episode_id=? AND e.machine_id=?
 AND CASE WHEN e.closed_at IS NULL THEN 'raise' ELSE 'recovery' END=?)`,
		fmtTime(now.Add(-usageRecoveryWindow)), fmtTime(now), d.EpisodeID, d.MachineID, d.Lane).Scan(&eligible)
	return eligible, err
}

func (s *Store) ReserveUsageAlertDelivery(machine, episode, lane string, now time.Time) (int64, error) {
	tx, err := s.beginWrite(context.Background(), "usage_alert_reserve")
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var blocked bool
	hour := fmtTime(now.Add(-time.Hour))
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM ai_usage_alert_reservations
 WHERE episode_id=? AND lane=? AND (delivered=1 OR completed=0) AND reserved_at>?)
 OR (SELECT count(*) FROM ai_usage_alert_reservations WHERE reserved_at>?)>=?
 OR (SELECT count(*) FROM ai_usage_alert_reservations WHERE machine_id=? AND reserved_at>?)>=?`,
		episode, lane, fmtTime(now.Add(-usageReservationCooldown)), hour, usageGlobalHourlyLimit, machine, hour, usageMachineHourlyLimit).Scan(&blocked)
	if err != nil || blocked {
		return 0, err
	}
	result, err := tx.Exec(`INSERT INTO ai_usage_alert_reservations(machine_id,episode_id,lane,reserved_at)
 VALUES (?,?,?,?)`, machine, episode, lane, fmtTime(now))
	if err != nil {
		return 0, err
	}
	seq, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err = tx.Exec(`DELETE FROM ai_usage_alert_reservations WHERE reserved_at<?`, fmtTime(now.Add(-UsageReservationRetention))); err != nil {
		return 0, err
	}
	return seq, tx.Commit()
}

func markUsageDelivered(tx dbTx, episode, lane string, now time.Time) error {
	_, err := tx.Exec(`UPDATE ai_usage_alert_episodes SET
 raise_delivered_at=CASE WHEN ?='raise' THEN coalesce(raise_delivered_at,?) ELSE raise_delivered_at END,
 recovery_delivered_at=CASE WHEN ?='recovery' THEN coalesce(recovery_delivered_at,?) ELSE recovery_delivered_at END
 WHERE episode_id=?`, lane, fmtTime(now), lane, fmtTime(now), episode)
	return err
}

// MarkUsageAlertDelivered repairs the episode after a successful notification
// whose reservation finish did not commit. It costs no new attempt.
func (s *Store) MarkUsageAlertDelivered(item UsageAlertDelivery, now time.Time) error {
	tx, err := s.beginWrite(context.Background(), "usage_alert_delivered")
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = markUsageDelivered(tx, item.EpisodeID, item.Lane, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) FinishUsageAlertDelivery(sequence int64, delivered bool, now time.Time) error {
	tx, err := s.beginWrite(context.Background(), "usage_alert_finish")
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var episode, lane string
	err = tx.QueryRow(`UPDATE ai_usage_alert_reservations SET completed=1,delivered=?
 WHERE sequence=? AND completed=0 RETURNING episode_id,lane`, delivered, sequence).Scan(&episode, &lane)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if delivered {
		if err = markUsageDelivered(tx, episode, lane, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}
