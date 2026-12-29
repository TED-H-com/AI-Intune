package store

import (
	"context"
	"time"
)

const (
	usageRateHold         = 30 * time.Minute
	usageEvaluationGap    = 2 * time.Minute
	UsageEpisodeRetention = 30 * 24 * time.Hour
)

type usageEpisode struct {
	id, light, subject       string
	anchor, below, evaluated string
}

func openUsageEpisodes(db settingsQueryer, machine string) (map[string][]usageEpisode, error) {
	rows, err := db.Query(`SELECT machine_id,episode_id,light,subject,anchor_at,below_since,evaluated_at
 FROM ai_usage_alert_episodes WHERE closed_at IS NULL AND (?='' OR machine_id=?)`, machine, machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string][]usageEpisode{}
	for rows.Next() {
		var id string
		var e usageEpisode
		if err := rows.Scan(&id, &e.id, &e.light, &e.subject, &e.anchor, &e.below, &e.evaluated); err != nil {
			return nil, err
		}
		result[id] = append(result[id], e)
	}
	return result, rows.Err()
}

// Evaluate the existing episode against the current rules. Preserve the
// original threshold and counts for delivery, even if settings have changed.
func (e *usageEpisode) evaluate(v UsageAlertValues, r usageReading, day string, now time.Time) string {
	switch e.light {
	case "budget":
		switch {
		case e.subject != day:
			return "day_ended"
		case v.DailyBudgetTokens == nil:
			return "light_off"
		case r.today < *v.DailyBudgetTokens:
			return "threshold_changed"
		}
	case "rate":
		if v.Rate15mTokens == nil {
			return "light_off"
		}
		if r.recent*5 < *v.Rate15mTokens*4 {
			if e.below == "" || now.Sub(parseTime(e.evaluated)) > usageEvaluationGap {
				e.below = fmtTime(now)
			} else if now.Sub(parseTime(e.below)) >= usageRateHold {
				return "recovered"
			}
		} else {
			e.below = ""
		}
	case "stall":
		job := r.jobs[e.subject]
		if job == nil {
			return "no_data"
		}
		if job.lastOK.After(parseTime(e.anchor)) {
			return "recovered"
		}
	}
	return ""
}

type usageRaise struct {
	light, subject   string
	value, threshold int64
	runs, failures   int
	anchor           string
}

func usageRaises(v UsageAlertValues, r usageReading, day string, now time.Time) []usageRaise {
	var raises []usageRaise
	if usageBudgetState(v.DailyBudgetTokens, r.today, false) == "over" {
		raises = append(raises, usageRaise{light: "budget", subject: day, value: r.today, threshold: *v.DailyBudgetTokens})
	}
	if usageRateState(v.Rate15mTokens, r.recent, r.minutes, false) == "high" {
		raises = append(raises, usageRaise{light: "rate", value: r.recent, threshold: *v.Rate15mTokens})
	}
	for name, job := range r.jobs {
		if !usageStalled(v, name, job, now) {
			continue
		}
		var tokens int64
		for _, run := range job.runs[:v.StallRuns] {
			tokens = usageSum(tokens, run.tokens)
		}
		raises = append(raises, usageRaise{light: "stall", subject: name, value: tokens, threshold: int64(v.StallHours),
			runs: v.StallRuns, failures: v.StallFailures, anchor: fmtTime(job.runs[0].at)})
	}
	return raises
}

func (s *Store) EvaluateUsageAlerts(now time.Time) error {
	settings, err := s.UsageAlertSettings()
	if err != nil {
		return err
	}
	zone, err := time.LoadLocation(settings.DayZone)
	if err != nil {
		return err
	}
	v := settings.UsageAlertValues
	now = now.UTC().Truncate(time.Second)
	readings, err := s.usageReadings("", now, zone, v)
	if err != nil {
		return err
	}
	day := now.In(zone).Format(time.DateOnly)
	at := fmtTime(now)
	tx, err := s.beginWrite(context.Background(), "usage_alert_sweep")
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Retirement can race the readings. Check it both for existing episodes
	// and on insertion in this writer snapshot.
	if _, err = tx.Exec(`UPDATE ai_usage_alert_episodes SET closed_at=?,closed_reason='machine_retired'
 WHERE closed_at IS NULL AND machine_id IN (SELECT machine_id FROM machine_registry WHERE retired_at IS NOT NULL)`, at); err != nil {
		return err
	}
	open, err := openUsageEpisodes(tx, "")
	if err != nil {
		return err
	}
	for id, r := range readings {
		for _, e := range open[id] {
			reason := e.evaluate(v, r, day, now)
			if _, err = tx.Exec(`UPDATE ai_usage_alert_episodes SET below_since=?,evaluated_at=?,
 closed_reason=nullif(?,''),closed_at=CASE WHEN ?<>'' THEN ? END WHERE episode_id=?`,
				e.below, at, reason, reason, at, e.id); err != nil {
				return err
			}
		}
		for _, a := range usageRaises(v, r, day, now) {
			_, err = tx.Exec(`INSERT INTO ai_usage_alert_episodes
 (episode_id,machine_id,light,subject,opened_at,value,threshold,runs,failures,anchor_at,evaluated_at)
 SELECT ?,machine_id,?,?,?,?,?,?,?,?,? FROM machine_registry WHERE machine_id=? AND retired_at IS NULL
 ON CONFLICT(machine_id,light,subject) WHERE closed_at IS NULL DO NOTHING`,
				newID(), a.light, a.subject, at, a.value, a.threshold, a.runs, a.failures, a.anchor, at, id)
			if err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec(`DELETE FROM ai_usage_alert_episodes WHERE closed_at<?`, fmtTime(now.Add(-UsageEpisodeRetention))); err != nil {
		return err
	}
	return tx.Commit()
}
